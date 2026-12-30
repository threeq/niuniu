package agentproxy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentproxy/adapter"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type codexAppServerRuntime struct {
	command        string
	env            []string
	model          string
	sandboxMode    string
	approvalPolicy string
	runtimeRoots   []string
	// configArgs 是 -c 覆盖（provider 网关的 model_provider 声明），必须位于
	// app-server 子命令之前传给 codex 根命令。
	configArgs []string
}

func (s *WorkspaceSession) runCodexAppServerTurn(ctx context.Context, workDir, content, msgId string) error {
	runtime, err := s.buildCodexAppServerRuntime(ctx, workDir)
	if err != nil {
		s.finishOneShotTurn(ctx, msgId, true, err.Error())
		return err
	}
	if err := s.ensureCodexAppServer(ctx, workDir, runtime); err != nil {
		slog.Error("codex app-server: ensure failed", "workspaceID", s.workspaceID, "workDir", workDir, "err", err)
		// running/status is loop-scoped (owned by SendLoop); only flag the turn error here.
		s.mu.Lock()
		s.lastTurnError = true
		s.mu.Unlock()
		s.handleEvent(ctx, ParsedEvent{Type: "result", IsError: true, Result: "Failed to start Codex app-server: " + err.Error()}, msgId)
		return err
	}

	s.procMu.Lock()
	client := s.codexApp
	threadID := s.codexThreadID
	s.procMu.Unlock()
	if client == nil || threadID == "" {
		err := fmt.Errorf("codex app-server thread is not initialized")
		s.finishOneShotTurn(ctx, msgId, true, err.Error())
		return err
	}

	params := codexAppServerTurnStartParams{
		ThreadID:       threadID,
		Input:          []map[string]any{{"type": "text", "text": content}},
		Cwd:            workDir,
		Model:          runtime.model,
		ApprovalPolicy: runtime.approvalPolicy,
		SandboxPolicy:  codexAppServerSandboxPolicy(runtime.sandboxMode, runtime.runtimeRoots),
		RuntimeRoots:   runtime.runtimeRoots,
	}
	if _, err := client.StartTurn(ctx, params); err != nil {
		s.finishOneShotTurn(ctx, msgId, true, "Codex turn failed to start: "+err.Error())
		return err
	}

	s.mu.Lock()
	s.lastActivityAt = time.Now() // baseline: starting the turn counts as activity
	s.mu.Unlock()
	// Same inactivity watchdog as the claude path: a wedged/lost app-server can
	// never block this turn forever.
	return s.waitForTurnComplete(ctx, "codex app-server")
}

func (s *WorkspaceSession) ensureCodexAppServer(ctx context.Context, workDir string, runtime codexAppServerRuntime) error {
	// Serialize the whole check→spawn→store span. The alive check and the store
	// of the new client are far apart (spawn does JSON-RPC initialize + thread
	// resume, none of it under procMu), so two concurrent entries could both
	// pass the check and start TWO app-servers — the second's thread resume
	// then collides with the first process's writer lock.
	s.codexSpawnMu.Lock()
	defer s.codexSpawnMu.Unlock()

	sig := codexAppServerRuntimeSignature(runtime)
	var retiring *codexAppServerClient
	s.procMu.Lock()
	if s.codexApp != nil {
		if s.alive && s.codexThreadID != "" && s.codexApp.runtimeSig == sig {
			s.procMu.Unlock()
			return nil
		}
		// The live app-server was started with a DIFFERENT runtime: provider
		// bound/unbound/cleaned, model or env edited, sandbox/approval/MCP
		// args changed. Keeping it would silently run the stale provider/model
		// config forever (the "provider 清理过后还存在" symptom). Retire it and
		// start a fresh one; keep s.codexThreadID so resume reattaches the
		// existing thread when possible.
		retiring = s.codexApp
		s.codexApp = nil
		s.cmd = nil
		s.stdin = nil
		s.reader = nil
		s.stderrBuf = nil
		s.alive = false
	}
	s.procMu.Unlock()
	if retiring != nil {
		retiring.killRequested.Store(true)
		_ = retiring.Close()
		if retiring.loopDone != nil {
			select {
			case <-retiring.loopDone:
			case <-time.After(2 * time.Second):
			}
		}
		slog.Info("codex app-server: runtime changed; respawned with fresh config",
			"workspaceID", s.workspaceID)
	}

	if info, err := os.Stat(workDir); err != nil {
		return fmt.Errorf("workspace directory not found: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("workspace path is not a directory: %s", workDir)
	}

	app, err := startCodexAppServerClient(ctx, runtime.command, runtime.configArgs, runtime.env)
	if err != nil {
		return err
	}
	app.runtimeSig = sig

	s.mu.Lock()
	sessionID := s.sessionId
	s.mu.Unlock()

	var started codexAppServerThreadStartResponse
	if sessionID != "" {
		resumeParams := codexAppServerThreadResumeParams{
			ThreadID:       sessionID,
			Cwd:            workDir,
			Model:          runtime.model,
			Sandbox:        runtime.sandboxMode,
			ApprovalPolicy: runtime.approvalPolicy,
			RuntimeRoots:   runtime.runtimeRoots,
			ExcludeTurns:   true,
		}
		started, err = app.ResumeThread(ctx, resumeParams)
		if err != nil && isCodexThreadLockConflict(err) {
			// A SIGKILLed app-server (idle reaper / watchdog / server restart)
			// leaks <CODEX_HOME>/thread-writer-locks/<thread-id>.lock and codex
			// has no lock takeover, so every later resume of that thread fails
			// forever. This spawn's predecessor is already dead (killProcess
			// waits out Close, crashes were observed by the event loop), so the
			// lock is stale — remove it and retry once before giving up the
			// thread's history and starting fresh.
			removeStaleCodexThreadLock(runtime.env, sessionID)
			started, err = app.ResumeThread(ctx, resumeParams)
		}
		if err != nil {
			slog.Warn("codex app-server: resume failed; starting fresh thread",
				"workspaceID", s.workspaceID, "threadID", sessionID, "err", err)
		}
	}
	if started.Thread.ID == "" {
		started, err = app.StartThread(ctx, codexAppServerThreadStartParams{
			Cwd:                workDir,
			Ephemeral:          false,
			SessionStartSource: "startup",
			Model:              runtime.model,
			Sandbox:            runtime.sandboxMode,
			ApprovalPolicy:     runtime.approvalPolicy,
			RuntimeRoots:       runtime.runtimeRoots,
		})
		if err != nil {
			_ = app.Close()
			return err
		}
	}

	threadID := started.Thread.ID
	if threadID == "" {
		threadID = started.Thread.SessionID
	}
	if threadID == "" {
		_ = app.Close()
		return fmt.Errorf("codex app-server returned empty thread id")
	}

	s.procMu.Lock()
	s.codexApp = app
	s.codexThreadID = threadID
	s.alive = true
	s.cmd = app.cmd
	s.stdin = nil
	s.reader = nil
	s.stderrBuf = nil
	s.workDir = workDir
	s.procMu.Unlock()

	s.mu.Lock()
	isNewSession := s.sessionId != threadID
	s.sessionId = threadID
	if isNewSession {
		s.driftChecked = false
	}
	s.workDir = workDir
	s.mu.Unlock()
	_ = s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
		AgentSessionID:     sql.NullString{String: threadID, Valid: true},
		AgentRuntimeStatus: sql.NullString{String: string(StatusRunning), Valid: true},
		ID:            s.workspaceID,
	})
	_ = s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{Int64: int64(app.cmd.Process.Pid), Valid: true},
		AgentStatus: sql.NullString{String: "running", Valid: true},
		ID:          s.workspaceID,
	})
	s.rebindTopLevelAgent(ctx)
	s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventSystemInfo, "session started", "", "system", s.workspaceID))

	app.loopDone = make(chan struct{})
	go func() {
		defer close(app.loopDone)
		s.codexAppServerEventLoop(ctx, app)
	}()
	return nil
}

// codexAppServerRuntimeSignature fingerprints everything that must be in place
// when the app-server process starts. Two runtimes with the same signature can
// safely reuse the live process; any difference retires it so a stale provider
// credential/model/env can never outlive the workspace configuration that
// produced it.
func codexAppServerRuntimeSignature(r codexAppServerRuntime) string {
	h := sha256.New()
	write := func(parts ...string) {
		for _, p := range parts {
			_, _ = h.Write([]byte(p))
			_, _ = h.Write([]byte{0})
		}
	}
	write("cmd", r.command)
	write("model", r.model)
	write("sandbox", r.sandboxMode)
	write("approval", r.approvalPolicy)
	write("configArgs", strings.Join(r.configArgs, "\x01"))
	write("roots", strings.Join(r.runtimeRoots, "\x01"))
	write("env", strings.Join(r.env, "\x01"))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *WorkspaceSession) codexAppServerEventLoop(ctx context.Context, app *codexAppServerClient) {
	cliAdapter := s.cliAdapter
	if cliAdapter == nil {
		cliAdapter = adapter.CodexAdapter{}
	}
	// Burst batching: while the channel has buffered notifications, drain up to
	// codexPersistBatchLimit of them into ONE persist-batch window — N event
	// writes then commit ONCE instead of N times (each commit is a round-trip
	// to PostgreSQL; per-row commits were the consumer bottleneck that
	// saturated the events channel). Idle streams dispatch immediately (no
	// added latency).
	closed := false
	for !closed {
		// Blocking wait for the next notification — the loop's heartbeat. It
		// ONLY ends when the channel is truly CLOSED (process exited); a
		// momentarily-empty channel below merely ends the current batch.
		// (Regression: the old drain's select-default set closed=true on an
		// idle gap, killing the whole loop — and the exit path then reported
		// the still-alive app-server as "exited unexpectedly" — right after
		// thread/started, i.e. on every session start.)
		notif, ok := <-app.Events()
		if !ok {
			break
		}
		batch := []codexAppServerNotification{notif}
	drain:
		for len(batch) < codexPersistBatchLimit {
			select {
			case n, ok := <-app.Events():
				if !ok {
					closed = true
					break drain
				}
				batch = append(batch, n)
			default:
				break drain // momentarily empty — end the BATCH, not the loop
			}
		}
		s.flushCodexBatch(ctx, app, cliAdapter, batch)
	}

	// The app-server process exited (events channel closed): clear the stale
	// session plumbing and surface the crash as a turn result when a real main
	// turn was in flight.
	s.procMu.Lock()
	if s.codexApp == app {
		s.codexApp = nil
		s.alive = false
	}
	s.procMu.Unlock()
	_ = s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{Valid: false},
		AgentStatus: sql.NullString{String: "idle", Valid: true},
		ID:          s.workspaceID,
	})

	// Deliberate kills (user Stop / idle reaper / turn watchdog, all funneling
	// through killProcess) are not failures: the stderr remnants are shutdown
	// diagnostics, and treating them as errors made every idle reaping log an
	// ERROR and flash "exited unexpectedly" in the chat right after a routine
	// reap. Keep the plumbing cleanup above; skip the failure surface below.
	if app.killRequested.Load() {
		slog.Info("codex app-server stopped intentionally", "workspace_id", s.workspaceID)
		s.emitBgTaskNotify()
		return
	}

	// The REAL reason lives on stderr (bad flag / broken config / auth error
	// all print there — stdout carries only the JSON protocol). Log it and
	// attach the tail to the surfaced error so the user sees why, not just
	// that it died.
	stderrTail := strings.TrimSpace(app.StderrTail(800))
	if stderrTail != "" {
		slog.Error("codex app-server exited — stderr tail",
			"workspace_id", s.workspaceID, "stderr", truncate(stderrTail, 800))
	}

	s.mu.Lock()
	wasRunning := s.running
	msgId := s.turnMsgId
	s.mu.Unlock()
	if wasRunning {
		result := "Codex app-server exited unexpectedly"
		if stderrTail != "" {
			result += "：" + truncate(stderrTail, 400)
		}
		s.handleEvent(ctx, ParsedEvent{
			Type:    "result",
			IsError: true,
			Result:  result,
		}, msgId)
		return
	}
	s.emitBgTaskNotify()
}

// codexPersistBatchLimit caps one persist-batch window.
const codexPersistBatchLimit = 32

// flushCodexBatch parses a batch of notifications and dispatches their events
// inside ONE persist-batch transaction (when the session has a db wired).
// Terminal notifications end the batch early: their result-side writes (cost,
// stats) must commit with the batch, not after it.
func (s *WorkspaceSession) flushCodexBatch(ctx context.Context, app *codexAppServerClient, cliAdapter adapter.Adapter, batch []codexAppServerNotification) {
	if len(batch) == 0 {
		return
	}
	var all []adapter.ParsedEvent
	for _, notif := range batch {
		if len(notif.ID) > 0 {
			// Server->client request (approval).
			go s.handleCodexAppServerRequest(ctx, app, notif)
			continue
		}
		line, err := json.Marshal(map[string]any{
			"method": notif.Method,
			"params": json.RawMessage(notif.Params),
		})
		if err != nil {
			continue
		}
		events, parseErr := cliAdapter.ParseLine(string(line))
		if parseErr != nil {
			slog.Warn("codex app-server: parse error",
				"workspaceID", s.workspaceID, "method", notif.Method, "err", parseErr)
			continue
		}
		events = s.enrichCodexErrors(events, app)
		all = append(all, events...)
	}
	if len(all) == 0 {
		return
	}
	// NOTE: no transaction window here. Wrapping handleEvent's heterogeneous
	// writes (agent messages, session columns, tasks, stats — only SOME via
	// writeQ) in an external tx deadlocks SQLite's single connection (the tx
	// holds the only conn while non-tx writes inside handleEvent wait for it)
	// and splits writes across tx/non-tx on PostgreSQL. Batching for write
	// throughput must live INSIDE persistEvent, never around handleEvent.
	s.dispatchCodexEvents(ctx, all)
}

// dispatchCodexEvents routes parsed app-server events to the normal turn handler.
func (s *WorkspaceSession) dispatchCodexEvents(ctx context.Context, events []adapter.ParsedEvent) {
	s.mu.Lock()
	msgId := s.turnMsgId
	s.lastActivityAt = time.Now() // feed the turn inactivity watchdog
	s.mu.Unlock()
	for _, ev := range events {
		s.handleEvent(ctx, ev, msgId)
	}
}

// enrichCodexErrors fills in empty codex error messages with actionable context.
// codex emits `error` notifications with an absent message on network failures
// (e.g. it cannot reach chatgpt.com), which used to surface as bare "Error:"
// bubbles. The app-server's stderr carries the real reason (model refresh
// timeout / HTTP request failure) — attach its tail; when stderr has nothing
// yet, fall back to a connectivity hint.
func (s *WorkspaceSession) enrichCodexErrors(events []adapter.ParsedEvent, app *codexAppServerClient) []adapter.ParsedEvent {
	for i, ev := range events {
		if !ev.IsError || strings.TrimSpace(ev.Result) != "" {
			continue
		}
		if tail := strings.TrimSpace(app.StderrTail(400)); tail != "" {
			events[i].Result = "Codex error, cause visible in stderr: " + truncate(tail, 400)
			continue
		}
		events[i].Result = "Codex returned an empty error, usually because it cannot connect to the model service (e.g. chatgpt.com). Please check network connectivity or proxy settings"
	}
	return events
}

func (s *WorkspaceSession) handleCodexAppServerRequest(ctx context.Context, app *codexAppServerClient, req codexAppServerNotification) {
	var args map[string]any
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &args)
	}
	if args == nil {
		args = map[string]any{}
	}

	tool := codexAppServerApprovalTool(req.Method)
	if tool == "" {
		slog.Warn("codex app-server: unsupported server request; returning empty result",
			"workspaceID", s.workspaceID, "method", req.Method)
		_ = app.respond(req.ID, map[string]any{})
		return
	}

	approved := false
	if s.permissionGate != nil {
		s.mu.Lock()
		sessionID := s.sessionId
		s.mu.Unlock()
		behavior, err := s.permissionGate.Request(ctx, s.workspaceID, s.ownerType, s.ownerID,
			sessionID, "codex:"+tool, args)
		if err != nil {
			slog.Warn("codex app-server approval: PermissionService.Request failed; denying",
				"workspaceID", s.workspaceID, "tool", tool, "err", err)
		} else if behavior == "allow" {
			approved = true
		}
	} else {
		slog.Warn("codex app-server approval: no PermissionGate wired; denying",
			"workspaceID", s.workspaceID, "tool", tool)
	}

	if err := app.respond(req.ID, codexAppServerApprovalResponse(req.Method, approved)); err != nil {
		slog.Warn("codex app-server approval: response write failed",
			"workspaceID", s.workspaceID, "method", req.Method, "err", err)
	}
}

func codexAppServerApprovalTool(method string) string {
	switch method {
	case "item/commandExecution/requestApproval", "execCommandApproval":
		return "exec"
	case "item/fileChange/requestApproval", "applyPatchApproval":
		return "patch"
	case "item/permissions/requestApproval":
		return "permissions"
	default:
		return ""
	}
}

func codexAppServerApprovalResponse(method string, approved bool) map[string]any {
	switch method {
	case "execCommandApproval", "applyPatchApproval":
		decision := "denied"
		if approved {
			decision = "approved"
		}
		return map[string]any{"decision": decision}
	case "item/permissions/requestApproval":
		if approved {
			return map[string]any{
				"permissions": map[string]any{
					"fileSystem": map[string]any{},
					"network":    map[string]any{"enabled": true},
				},
				"scope": "turn",
			}
		}
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}
	default:
		decision := "decline"
		if approved {
			decision = "accept"
		}
		return map[string]any{"decision": decision}
	}
}

func (s *WorkspaceSession) buildCodexAppServerRuntime(ctx context.Context, workDir string) (codexAppServerRuntime, error) {
	command, _, env, err := s.buildOneShotExec(ctx, workDir)
	if err != nil {
		return codexAppServerRuntime{}, err
	}
	out := codexAppServerRuntime{
		command:        command,
		env:            env,
		sandboxMode:    "danger-full-access",
		approvalPolicy: "never",
		runtimeRoots:   codexAppendRuntimeRoot(nil, workDir),
	}

	if cfg, cfgErr := s.q.GetSessionCodexConfig(ctx, s.workspaceID); cfgErr == nil {
		if cfg.CodexSandboxMode != "" {
			out.sandboxMode = cfg.CodexSandboxMode
		}
		if cfg.CodexApprovalPolicy != "" {
			out.approvalPolicy = cfg.CodexApprovalPolicy
		}
	} else if !errors.Is(cfgErr, sql.ErrNoRows) {
		slog.Warn("codex app-server: failed to read codex config from workspace; using defaults",
			"workspaceID", s.workspaceID, "err", cfgErr)
	}

	wsEnvVars, envErr := sceneenv.Resolve(ctx, s.q, s.workspaceID)
	if envErr != nil {
		return codexAppServerRuntime{}, fmt.Errorf("fetch workspace env vars: %w", envErr)
	}
	openaiBase, openaiKey, openaiModel := "", "", ""
	compactBudget := int64(0)
	for _, e := range wsEnvVars {
		switch {
		case e.Key == "NIUNIU_MODEL" && e.Value != "":
			out.model = e.Value
			s.mu.Lock()
			s.modelName = e.Value
			s.mu.Unlock()
		case e.Key == "OPENAI_MODEL":
			openaiModel = e.Value
		case e.Key == "OPENAI_BASE_URL":
			openaiBase = e.Value
		case e.Key == "OPENAI_API_KEY":
			openaiKey = e.Value
		case e.Key == "NIUNIU_AUTO_COMPACT_BUDGET":
			if v, perr := strconv.ParseInt(e.Value, 10, 64); perr == nil {
				compactBudget = v
			}
		}
	}
	// provider 中转接入：生成官方式 CODEX_HOME（config.toml + models.json，
	// wire_api=responses），codex 以 CODEX_HOME 指向它。环境变量切换不了
	// wire_api——codex-cli ≥0.13x 已移除 wire_api="chat"（discussion #7782，
	// 强行 -c 注入实测会让 app-server 启动即退出）。
	providerModel := out.model
	if providerModel == "" {
		providerModel = openaiModel
	}
	if homeDir, herr := prepareCodexProviderHome(s.workspaceID, codexProviderEnv{
		BaseURL: openaiBase, APIKey: openaiKey, Model: providerModel, ContextWindow: compactBudget,
	}); herr != nil {
		slog.Warn("codex app-server: prepare provider home failed", "workspaceID", s.workspaceID, "err", herr)
	} else if homeDir != "" {
		out.env = append(out.env, "CODEX_HOME="+homeDir)
	}

	// Wire the niuniu MCP server into the app-server. The one-shot (codex exec)
	// path passes GenerateCodexConfigArgs as `-c` overrides; without the same
	// overrides here the app-server starts with no niuniu tools, so the agent's
	// start_workspace / list_issues calls fail as "unsupported call".
	if s.mcpWriter != nil {
		projectID := sessionProjectID(ctx, s.q, s.workspaceID)
		mcpOpts := config.MCPGenerateOptions{
			ProjectID:           projectID,
			WorkspaceID: s.workspaceID,
			InboxDir:            filepath.Join(workDir, ".team", "inboxes"),
			SessionToken:        s.mcpToken(),
			CodexSandboxMode:    out.sandboxMode,
			CodexApprovalPolicy: out.approvalPolicy,
		}
		if mcpArgs, err := s.mcpWriter.GenerateCodexConfigArgs(mcpOpts); err != nil {
			slog.Warn("codex app-server: build codex mcp config args failed",
				"workspaceID", s.workspaceID, "err", err)
		} else {
			out.configArgs = append(out.configArgs, mcpArgs...)
		}
		if err := s.mcpWriter.GenerateCodexConfigToml(workDir, mcpOpts); err != nil {
			slog.Warn("codex app-server: write .codex/config.toml failed",
				"workspaceID", s.workspaceID, "err", err)
		}
	}

	worktrees, wtErr := s.q.ListSessionSessionWorktrees(ctx, s.workspaceID)
	if wtErr != nil {
		slog.Warn("codex app-server: failed to list worktrees", "workspaceID", s.workspaceID, "err", wtErr)
	} else {
		for _, wt := range worktrees {
			out.runtimeRoots = codexAppendRuntimeRoot(out.runtimeRoots, wt.WorktreePath)
			repo, repoErr := s.q.GetRepository(ctx, wt.RepositoryID)
			if repoErr != nil {
				slog.Warn("codex app-server: failed to resolve repository path",
					"workspaceID", s.workspaceID, "repositoryID", wt.RepositoryID, "err", repoErr)
				continue
			}
			out.runtimeRoots = codexAppendRuntimeRoot(out.runtimeRoots, repo.Path)
		}
	}
	return out, nil
}

// isCodexThreadLockConflict reports whether err is codex refusing to open a
// thread because its persistence writer lock is taken: "thread-store conflict:
// thread already has an active writer", or the EEXIST variant "failed to
// create thread writer lock directory ... (os error 17)". The lock is
// existence-based and OUTLIVES its holder — a SIGKILLed app-server leaves it
// on disk and codex has no takeover, so on this server the lock is almost
// always stale.
func isCodexThreadLockConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "active writer") ||
		strings.Contains(msg, "thread writer lock") ||
		strings.Contains(msg, "thread-store conflict")
}

// codexHomeFromEnv extracts CODEX_HOME from the child env slice, falling back
// to the default ~/.codex codex uses when the var is unset.
func codexHomeFromEnv(env []string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok && v != "" {
			return v
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// removeStaleCodexThreadLock deletes the writer lock codex leaves behind when
// an app-server dies without cleaning up. Removing a LIVE writer's lock would
// invite a second writer onto the same thread, so this is only called right
// after the lock blocked a fresh spawn whose predecessor is known dead.
func removeStaleCodexThreadLock(env []string, threadID string) {
	if threadID == "" {
		return
	}
	home := codexHomeFromEnv(env)
	if home == "" {
		return
	}
	lockPath := filepath.Join(home, "thread-writer-locks", threadID+".lock")
	if err := os.Remove(lockPath); err == nil {
		slog.Warn("codex app-server: removed stale thread-writer lock",
			"path", lockPath, "threadID", threadID)
	}
}

func codexAppendRuntimeRoot(roots []string, path string) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return roots
	}
	for _, existing := range roots {
		if existing == path {
			return roots
		}
	}
	return append(roots, path)
}

func codexAppServerSandboxPolicy(mode string, roots []string) map[string]any {
	if roots == nil {
		roots = []string{}
	}
	switch mode {
	case "read-only":
		return map[string]any{"type": "readOnly", "networkAccess": true}
	case "workspace-write":
		return map[string]any{
			"type":          "workspaceWrite",
			"networkAccess": true,
			"writableRoots": roots,
		}
	case "danger-full-access", "":
		return map[string]any{"type": "dangerFullAccess"}
	default:
		return nil
	}
}
