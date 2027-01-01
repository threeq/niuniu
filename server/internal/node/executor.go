package node

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Placeholders substituted by the node runtime when materializing snapshot
// files. The control plane renders files without knowing the node's own
// reachable control-plane URL or binary layout.
const (
	PlaceholderAPIBase = "__NIUNIU_API_BASE__"
	PlaceholderMCPBin  = "__NIUNIU_MCP_BIN__"
	PlaceholderWSDir   = "__NIUNIU_WORKSPACE_DIR__"
)

// FrameSender sends a signed frame (or command reply) back to the control
// plane. The node Client wires this to its live connection.
type FrameSender func(typ string, payload any) error

// Executor runs dispatched jobs on a node using a local, execution-only store
// and the existing agentproxy runtime. The control plane remains the single
// source of truth: durable messages, status transitions and outcomes are
// forwarded over the node WebSocket. Provider credentials arrive as ephemeral
// in-memory env (payload.Env) and are never written to the node database or
// workspace files.
type Executor struct {
	dataDir       string
	serverURL     string
	send          FrameSender
	version       string
	workspaceRoot string

	db    *sql.DB
	q     *store.Queries
	proxy *agentproxy.AgentProxy
	bus   *event.Bus

	mu        sync.Mutex
	jobs      map[string]*execJob
	bySession map[int64]*execJob
	mcpCfg    map[int64]mcpWorkspaceConfig
	terms     map[string]*execTerminal
	closed    bool

	mcpBinOnce sync.Once
	mcpBinPath string
}

type execJob struct {
	jobID        string
	sessionID    int64
	workspaceDir string
	hubSubID     string

	mu      sync.Mutex
	seenIDs map[string]bool // idempotency keys for job_message
	cancels []context.CancelFunc
}

// ExecutorOptions configures NewExecutor.
type ExecutorOptions struct {
	DataDir   string
	ServerURL string
	Send      FrameSender
	Version   string
}

// NewExecutor opens the node-local execution store (a small SQLite database
// under <dataDir>/node/runtime, NOT a copy of the control-plane database) and
// wires the local agentproxy runtime with persistence/status/outcome
// forwarding.
func NewExecutor(opts ExecutorOptions) (*Executor, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("node executor: data dir is required")
	}
	runtimeDir := filepath.Join(NodeDir(opts.DataDir), "runtime")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return nil, fmt.Errorf("node executor: create runtime dir: %w", err)
	}
	workspaceRoot := filepath.Join(NodeDir(opts.DataDir), "workspaces")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		return nil, fmt.Errorf("node executor: create workspace root: %w", err)
	}
	cfg := &config.Config{
		DataDir: opts.DataDir,
		Server:  config.ServerConfig{Host: "127.0.0.1"},
		Storage: config.StorageConfig{
			Driver: "sqlite",
			SQLite: config.SQLiteConfig{
				Path:         filepath.Join(runtimeDir, "runtime.db"),
				MaxOpenConns: 4,
				MmapSize:     32 << 20,
			},
		},
		Workspace: config.WorkspaceConfig{BaseDir: workspaceRoot},
		Agent:     defaultNodeAgentConfig(),
	}
	db, err := store.Open(cfg)
	if err != nil {
		return nil, fmt.Errorf("node executor: open runtime store: %w", err)
	}
	e := &Executor{
		dataDir:       opts.DataDir,
		serverURL:     strings.TrimRight(strings.TrimSpace(opts.ServerURL), "/"),
		send:          opts.Send,
		version:       opts.Version,
		workspaceRoot: workspaceRoot,
		db:            db,
		q:             store.NewQueries(db),
		bus:           event.NewBus(),
		jobs:          map[string]*execJob{},
		bySession:     map[int64]*execJob{},
		mcpCfg:        map[int64]mcpWorkspaceConfig{},
		terms:         map[string]*execTerminal{},
	}
	proxy := agentproxy.NewAgentProxy(e.q, cfg)
	proxy.SetEventBus(e.bus)
	proxy.SetPersistenceSink(executorPersistenceSink{e: e})
	proxy.SetStatusHook(executorStatusHook{e: e})
	proxy.SetMCPWriter(&nodeMCPWriter{e: e})
	e.proxy = proxy
	go e.outcomeLoop()
	return e, nil
}

func defaultNodeAgentConfig() config.AgentConfig {
	return config.AgentConfig{
		ClaudeCode:     config.ClaudeCodeConfig{Command: "claude"},
		CodexCli:       config.CodexCliConfig{Command: "codex"},
		QwenCli:        config.QwenCliConfig{Command: "qwen"},
		OmpCli:         config.OmpCliConfig{Command: "omp"},
		GooseCli:       config.GooseCliConfig{Command: "goose"},
		CursorCli:      config.CursorCliConfig{Command: "agent"},
		NiuniuAgentCli: config.NiuniuAgentCliConfig{Command: "niuniu-agent"},
		DshCli:         config.DshCliConfig{Command: "dsh", Args: []string{"--profile", "acp"}},
	}
}

// Proxy exposes the local agent proxy for tests.
func (e *Executor) Proxy() *agentproxy.AgentProxy { return e.proxy }

// Close stops local agent processes without deleting any workspace files
// (node removal / shutdown never wipes local files), closes the runtime store
// and stops forwarding.
func (e *Executor) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	sessions := make([]int64, 0, len(e.bySession))
	for sid := range e.bySession {
		sessions = append(sessions, sid)
	}
	jobList := make([]*execJob, 0, len(e.jobs))
	for _, j := range e.jobs {
		jobList = append(jobList, j)
	}
	e.mu.Unlock()

	for _, sid := range sessions {
		if sess := e.proxy.GetSession(sid); sess != nil {
			_ = sess.Stop(context.Background())
		}
		e.proxy.ClearEphemeralEnv(sid)
	}
	for _, j := range jobList {
		e.proxy.GetHub().Unsubscribe(j.sessionID, j.hubSubID)
	}
	e.closeTerminals()
	e.proxy.Stop()
	e.bus.Close()
	_ = e.db.Close()
}

func (e *Executor) outcomeLoop() {
	ch := e.bus.Subscribe()
	defer e.bus.Unsubscribe(ch)
	for ev := range ch {
		if ev.Type != event.EventAgentDone && ev.Type != event.EventAgentFailed {
			continue
		}
		job := e.jobForSession(ev.WorkspaceId)
		if job == nil {
			continue
		}
		payload := JobOutcomePayload{
			JobID:               job.jobID,
			SessionID:           ev.WorkspaceId,
			Type:                ev.Type,
			Content:             ev.Content,
			SystemTurn:          ev.SystemTurn,
			TurnUserMsgID:       ev.TurnUserMsgId,
			CostUsd:             ev.CostUsd,
			InputTokens:         ev.InputTokens,
			OutputTokens:        ev.OutputTokens,
			CacheCreationTokens: ev.CacheCreationTokens,
			CacheReadTokens:     ev.CacheReadTokens,
		}
		if err := e.sendFrame(FrameJobOutcome, payload); err != nil {
			slog.Warn("node executor: forward outcome failed", "session_id", ev.WorkspaceId, "error", err)
		}
		// Task-scoped env credentials are cleared when a turn finishes; the
		// next job_start/job_message refreshes them from the control plane.
		e.proxy.ClearEphemeralEnv(ev.WorkspaceId)
	}
}

func (e *Executor) sendFrame(typ string, payload any) error {
	if e.send == nil {
		return nil
	}
	return e.send(typ, payload)
}

func (e *Executor) jobForSession(sessionID int64) *execJob {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bySession[sessionID]
}

// HandleCommand executes one control-plane command frame. It is safe to call
// from a connection read loop; start/message/cancel/clear may block on git or
// process setup, so callers that must stay responsive should invoke it in a
// goroutine.
func (e *Executor) HandleCommand(ctx context.Context, typ string, raw json.RawMessage) {
	switch typ {
	case FrameJobStart:
		var p JobStartPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			e.sendAck(JobAckPayload{Action: "start", OK: false, Error: "invalid job_start payload"})
			return
		}
		if err := e.startJob(ctx, &p); err != nil {
			e.sendAck(JobAckPayload{JobID: p.JobID, SessionID: p.SessionID, Action: "start", OK: false, Error: err.Error()})
			return
		}
		e.sendAck(JobAckPayload{JobID: p.JobID, SessionID: p.SessionID, Action: "start", OK: true})
	case FrameJobMessage:
		var p JobMessagePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			e.sendAck(JobAckPayload{Action: "message", OK: false, Error: "invalid job_message payload"})
			return
		}
		queued, queueID, err := e.deliverMessage(ctx, &p)
		ack := JobAckPayload{JobID: p.JobID, SessionID: p.SessionID, Action: "message", OK: err == nil, Queued: queued, QueueID: queueID}
		if err != nil {
			ack.Error = err.Error()
		}
		e.sendAck(ack)
	case FrameJobCancel:
		var p JobCancelPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			e.sendAck(JobAckPayload{Action: "cancel", OK: false, Error: "invalid job_cancel payload"})
			return
		}
		e.cancelJob(ctx, &p)
		e.sendAck(JobAckPayload{JobID: p.JobID, SessionID: p.SessionID, Action: "cancel", OK: true})
	case FrameJobClear:
		var p JobClearPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			e.sendAck(JobAckPayload{Action: "clear", OK: false, Error: "invalid job_clear payload"})
			return
		}
		if sess := e.proxy.GetSession(p.SessionID); sess != nil {
			sess.ClearSession(ctx)
		}
		e.sendAck(JobAckPayload{JobID: p.JobID, SessionID: p.SessionID, Action: "clear", OK: true})
	case FrameJobReconcile:
		e.sendState()
	case FrameTermOpen:
		var p TermOpenPayload
		if json.Unmarshal(raw, &p) == nil {
			go e.handleTermOpen(&p)
		}
	case FrameTermInput:
		var p TermInputPayload
		if json.Unmarshal(raw, &p) == nil {
			e.handleTermInput(&p)
		}
	case FrameTermResize:
		var p TermResizePayload
		if json.Unmarshal(raw, &p) == nil {
			e.handleTermResize(&p)
		}
	case FrameTermClose:
		var p TermClosePayload
		if json.Unmarshal(raw, &p) == nil {
			e.handleTermClose(&p)
		}
	default:
		slog.Warn("node executor: unknown command frame", "type", typ)
	}
}

func (e *Executor) sendAck(p JobAckPayload) {
	if err := e.sendFrame(FrameJobAck, p); err != nil {
		slog.Warn("node executor: send ack failed", "job_id", p.JobID, "action", p.Action, "error", err)
	}
}

func (e *Executor) sendState() {
	e.mu.Lock()
	states := make([]JobState, 0, len(e.jobs))
	for _, j := range e.jobs {
		st := "idle"
		if sess := e.proxy.GetSession(j.sessionID); sess != nil {
			st = string(sess.Status())
		}
		states = append(states, JobState{
			JobID:        j.jobID,
			SessionID:    j.sessionID,
			Active:       true,
			Status:       st,
			WorkspaceDir: j.workspaceDir,
		})
	}
	e.mu.Unlock()
	if err := e.sendFrame(FrameJobState, JobStatePayload{Jobs: states}); err != nil {
		slog.Warn("node executor: send state failed", "error", err)
	}
}

func (e *Executor) startJob(ctx context.Context, p *JobStartPayload) error {
	if p == nil || p.SessionID <= 0 {
		return errors.New("job_start: session_id is required")
	}
	if strings.TrimSpace(p.JobID) == "" {
		p.JobID = fmt.Sprintf("job-%d", p.SessionID)
	}
	if existing := e.jobForSession(p.SessionID); existing != nil {
		// Re-dispatch on the same node (reconnect/reconcile): reuse the local
		// workspace + agent session and deliver any new prompt as a message.
		e.proxy.SetEphemeralEnv(p.SessionID, p.Env)
		e.mu.Lock()
		e.mcpCfg[p.SessionID] = mcpWorkspaceConfig{
			token:         p.MCPSessionToken,
			disableGroups: append([]string(nil), p.MCPDisableToolGroups...),
			enableGroups:  append([]string(nil), p.MCPEnableToolGroups...),
			extras:        p.MCPExtraServers,
		}
		e.mu.Unlock()
		if strings.TrimSpace(p.Prompt) != "" {
			_, _, err := e.proxy.Deliver(ctx, p.SessionID, existing.workspaceDir, p.Prompt, p.Attachments)
			return err
		}
		return nil
	}

	wsDir, err := e.resolveWorkspaceDir(p)
	if err != nil {
		return err
	}
	if err := e.materializeWorkspace(ctx, wsDir, p); err != nil {
		return err
	}
	if err := e.ensureLocalSession(ctx, p, wsDir); err != nil {
		return err
	}

	job := &execJob{
		jobID:        p.JobID,
		sessionID:    p.SessionID,
		workspaceDir: wsDir,
		hubSubID:     "node-exec-" + p.JobID,
		seenIDs:      map[string]bool{},
	}
	e.mu.Lock()
	e.jobs[job.jobID] = job
	e.bySession[p.SessionID] = job
	e.mcpCfg[p.SessionID] = mcpWorkspaceConfig{
		token:         p.MCPSessionToken,
		disableGroups: append([]string(nil), p.MCPDisableToolGroups...),
		enableGroups:  append([]string(nil), p.MCPEnableToolGroups...),
		extras:        p.MCPExtraServers,
	}
	e.mu.Unlock()

	e.proxy.SetEphemeralEnv(p.SessionID, p.Env)

	// Forward live streaming events from the local hub to the control plane.
	ch := e.proxy.GetHub().Subscribe(p.SessionID, job.hubSubID)
	go func(j *execJob, events chan event.OutputEvent) {
		for ev := range events {
			if err := e.sendFrame(FrameJobBroadcast, JobBroadcastPayload{
				JobID:     j.jobID,
				SessionID: j.sessionID,
				Event:     ev,
			}); err != nil {
				slog.Warn("node executor: forward broadcast failed", "session_id", j.sessionID, "error", err)
			}
		}
	}(job, ch)

	if strings.TrimSpace(p.Prompt) != "" {
		if _, _, err := e.proxy.Deliver(ctx, p.SessionID, wsDir, p.Prompt, p.Attachments); err != nil {
			return fmt.Errorf("deliver initial prompt: %w", err)
		}
	}
	return nil
}

var unsafePathSegment = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeSegment(s string) string {
	s = strings.TrimSpace(s)
	s = unsafePathSegment.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-.")
	if s == "" {
		return "x"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func (e *Executor) resolveWorkspaceDir(p *JobStartPayload) (string, error) {
	rel := strings.TrimSpace(p.WorkspaceDir)
	if rel == "" {
		owner := fmt.Sprintf("%s-%d", safeSegment(p.OwnerType), p.OwnerID)
		rel = filepath.Join(owner, fmt.Sprintf("session-%d", p.SessionID))
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("job_start: unsafe workspace_dir %q", p.WorkspaceDir)
	}
	dir := filepath.Join(e.workspaceRoot, clean)
	if !strings.HasPrefix(dir, filepath.Clean(e.workspaceRoot)+string(os.PathSeparator)) {
		return "", fmt.Errorf("job_start: workspace_dir escapes root")
	}
	return dir, nil
}

// materializeWorkspace creates the local workspace directory, clones project
// repositories and writes the projected snapshot files. Provider secrets are
// never part of p.Files (they travel only in p.Env).
func (e *Executor) materializeWorkspace(ctx context.Context, wsDir string, p *JobStartPayload) error {
	for _, sub := range []string{wsDir, filepath.Join(wsDir, ".worktrees"), filepath.Join(wsDir, ".team", "inboxes")} {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return fmt.Errorf("create workspace dir: %w", err)
		}
	}
	for _, repo := range p.Repos {
		if err := e.materializeRepo(ctx, wsDir, repo); err != nil {
			return err
		}
	}
	mcpBin := e.resolveMCPBin()
	for _, f := range p.Files {
		if err := e.writeSnapshotFile(wsDir, f, mcpBin); err != nil {
			return err
		}
	}
	return nil
}

func (e *Executor) materializeRepo(ctx context.Context, wsDir string, repo JobRepoSpec) error {
	remote := strings.TrimSpace(repo.RemoteURL)
	if remote == "" {
		return fmt.Errorf("repository %q has no reachable remote URL for node execution", repo.Name)
	}
	branch := strings.TrimSpace(repo.Branch)
	if branch == "" {
		branch = "main"
	}
	base := strings.TrimSpace(repo.BaseBranch)
	if base == "" {
		base = branch
	}
	name := safeSegment(repo.Name)
	if name == "x" {
		name = fmt.Sprintf("repo-%d", repo.RepositoryID)
	}
	worktreeDir := filepath.Join(wsDir, ".worktrees", name+"-"+safeSegment(branch))
	if info, err := os.Stat(filepath.Join(worktreeDir, ".git")); err == nil && info != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(worktreeDir), 0o755); err != nil {
		return err
	}
	if out, err := runGit(ctx, "", "clone", "--quiet", remote, worktreeDir); err != nil {
		_ = os.RemoveAll(worktreeDir)
		return fmt.Errorf("clone repository %q: %w: %s", repo.Name, err, strings.TrimSpace(out))
	}
	if out, err := runGit(ctx, worktreeDir, "checkout", "--quiet", "-B", branch, "origin/"+base); err != nil {
		// Fall back to the remote default HEAD when origin/<base> does not exist.
		if out2, err2 := runGit(ctx, worktreeDir, "checkout", "--quiet", "-B", branch); err2 != nil {
			return fmt.Errorf("checkout branch %q: %w: %s %s", branch, err, strings.TrimSpace(out), strings.TrimSpace(out2))
		}
	}
	return nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e *Executor) writeSnapshotFile(wsDir string, f JobFileSpec, mcpBin string) error {
	rel := strings.TrimSpace(f.Path)
	if rel == "" {
		return nil
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return fmt.Errorf("snapshot file: unsafe path %q", f.Path)
	}
	target := filepath.Join(wsDir, clean)
	if !strings.HasPrefix(target, filepath.Clean(wsDir)+string(os.PathSeparator)) {
		return fmt.Errorf("snapshot file: path escapes workspace")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	content := f.Content
	content = strings.ReplaceAll(content, PlaceholderAPIBase, e.serverURL)
	content = strings.ReplaceAll(content, PlaceholderMCPBin, mcpBin)
	content = strings.ReplaceAll(content, PlaceholderWSDir, wsDir)
	mode := os.FileMode(0o644)
	if f.Mode == "0600" {
		mode = 0o600
	}
	return os.WriteFile(target, []byte(content), mode)
}

func (e *Executor) resolveMCPBin() string {
	e.mcpBinOnce.Do(func() {
		if p, err := exec.LookPath("niuniu-mcp"); err == nil {
			e.mcpBinPath = p
			return
		}
		if exe, err := os.Executable(); err == nil {
			cand := filepath.Join(filepath.Dir(exe), "niuniu-mcp")
			if _, err := os.Stat(cand); err == nil {
				e.mcpBinPath = cand
				return
			}
		}
		e.mcpBinPath = "niuniu-mcp"
	})
	return e.mcpBinPath
}

func (e *Executor) ensureLocalSession(ctx context.Context, p *JobStartPayload, wsDir string) error {
	ownerType := p.OwnerType
	if ownerType != "user" && ownerType != "org" {
		ownerType = "user"
	}
	botID := p.BotID
	if botID <= 0 {
		botID = 1
	}
	projectID := p.ProjectID

	now := time.Now().UTC()
	if _, err := e.db.ExecContext(ctx,
		`INSERT INTO bots (id, owner_type, owner_id, name, status, settings, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'active', '{}', ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		botID, ownerType, p.OwnerID, fmt.Sprintf("node-bot-%d", botID), now, now); err != nil {
		return fmt.Errorf("ensure local bot row: %w", err)
	}
	if projectID > 0 {
		if _, err := e.db.ExecContext(ctx,
			`INSERT INTO projects (id, name, status, owner_type, owner_id, created_at, updated_at)
			 VALUES (?, ?, 'active', ?, ?, ?, ?)
			 ON CONFLICT(id) DO NOTHING`,
			projectID, fmt.Sprintf("node-project-%d", projectID), ownerType, p.OwnerID, now, now); err != nil {
			return fmt.Errorf("ensure local project row: %w", err)
		}
	}

	kind := p.Kind
	if kind != "main" && kind != "agent" {
		kind = "agent"
	}
	var projectArg any
	var botArg any
	if kind == "main" {
		botArg = botID
		projectArg = nil
	} else {
		botArg = botID
		if projectID > 0 {
			projectArg = projectID
		} else {
			projectArg = nil
		}
	}
	cliType := strings.ToLower(strings.TrimSpace(p.CliType))
	switch cliType {
	case "claude", "codex", "qwen", "omp", "goose", "cursor", "niuniu", "dsh":
	default:
		cliType = "claude"
	}
	metadata := "{}"
	if strings.TrimSpace(p.SceneSelection) != "" {
		metadata = p.SceneSelection
	}
	_, err := e.db.ExecContext(ctx,
		`INSERT INTO sessions (id, owner_type, owner_id, kind, project_id, bot_id, title, status, source, path, cli_type, language, metadata, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'queued', 'bot', ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   owner_type = excluded.owner_type,
		   owner_id = excluded.owner_id,
		   kind = excluded.kind,
		   project_id = excluded.project_id,
		   bot_id = excluded.bot_id,
		   title = excluded.title,
		   path = excluded.path,
		   cli_type = excluded.cli_type,
		   language = excluded.language,
		   metadata = excluded.metadata,
		   updated_at = excluded.updated_at`,
		p.SessionID, ownerType, p.OwnerID, kind, projectArg, botArg, p.Title, wsDir, cliType, p.Language, metadata, now, now)
	if err != nil {
		return fmt.Errorf("ensure local session row: %w", err)
	}
	return nil
}

func (e *Executor) deliverMessage(ctx context.Context, p *JobMessagePayload) (bool, int64, error) {
	if p == nil || p.SessionID <= 0 {
		return false, 0, errors.New("job_message: session_id is required")
	}
	if strings.TrimSpace(p.Content) == "" {
		return false, 0, errors.New("job_message: content is required")
	}
	job := e.jobForSession(p.SessionID)
	wsDir := ""
	if job != nil {
		job.mu.Lock()
		if p.IdempotencyKey != "" && job.seenIDs[p.IdempotencyKey] {
			job.mu.Unlock()
			return false, 0, nil
		}
		if p.IdempotencyKey != "" {
			job.seenIDs[p.IdempotencyKey] = true
		}
		wsDir = job.workspaceDir
		job.mu.Unlock()
	}
	if wsDir == "" {
		return false, 0, errors.New("job_message: no active job for session")
	}
	if len(p.Env) > 0 {
		e.proxy.SetEphemeralEnv(p.SessionID, p.Env)
	}
	return e.proxy.Deliver(ctx, p.SessionID, wsDir, p.Content, p.Attachments)
}

func (e *Executor) cancelJob(ctx context.Context, p *JobCancelPayload) {
	sessionID := p.SessionID
	e.mu.Lock()
	var job *execJob
	if sessionID > 0 {
		job = e.bySession[sessionID]
	} else if p.JobID != "" {
		job = e.jobs[p.JobID]
	}
	if job != nil {
		delete(e.bySession, job.sessionID)
		delete(e.jobs, job.jobID)
	}
	e.mu.Unlock()
	if job == nil {
		return
	}
	if sess := e.proxy.GetSession(job.sessionID); sess != nil {
		_ = sess.Stop(ctx)
	}
	e.proxy.GetHub().Unsubscribe(job.sessionID, job.hubSubID)
	e.proxy.ClearEphemeralEnv(job.sessionID)
	e.mu.Lock()
	delete(e.mcpCfg, job.sessionID)
	e.mu.Unlock()
	if p.Reason == "node_removed" {
		// Cancel/removed: terminate the local process but keep workspace files.
		if sess := e.proxy.GetSession(job.sessionID); sess != nil {
			_ = sess.Stop(ctx)
		}
	}
}

// ---- forwarding hooks ---------------------------------------------------

type executorPersistenceSink struct{ e *Executor }

func (s executorPersistenceSink) CreateSessionMessage(ctx context.Context, sessionID int64, params store.CreateSessionMessageParams) error {
	job := s.e.jobForSession(sessionID)
	if job == nil {
		return nil
	}
	row := &JobMessageRow{
		ID:          params.ID,
		SessionID:   sessionID,
		Role:        params.Role,
		Content:     params.Content,
		MessageID:   params.MessageID,
		EventType:   params.EventType,
		ToolName:    params.ToolName.String,
		ToolInput:   params.ToolInput.String,
		ToolUseID:   params.ToolUseID.String,
		IsError:     params.IsError != 0,
		Attachments: params.Attachments.String,
		AgentID:     params.AgentID.Int64,
	}
	if params.CostUsd.Valid {
		v := params.CostUsd.Float64
		row.CostUsd = &v
	}
	if params.NumTurns.Valid {
		v := params.NumTurns.Int64
		row.NumTurns = &v
	}
	if params.DurationMs.Valid {
		v := params.DurationMs.Int64
		row.DurationMs = &v
	}
	if params.InputTokens.Valid {
		v := params.InputTokens.Int64
		row.InputTokens = &v
	}
	if params.OutputTokens.Valid {
		v := params.OutputTokens.Int64
		row.OutputTokens = &v
	}
	return s.e.sendFrame(FrameJobEvent, JobEventPayload{
		JobID:     job.jobID,
		SessionID: sessionID,
		Action:    "create",
		Row:       row,
	})
}

func (s executorPersistenceSink) UpdateSessionMessageContent(ctx context.Context, sessionID int64, params store.UpdateSessionMessageContentParams) error {
	job := s.e.jobForSession(sessionID)
	if job == nil {
		return nil
	}
	return s.e.sendFrame(FrameJobEvent, JobEventPayload{
		JobID:     job.jobID,
		SessionID: sessionID,
		Action:    "update_content",
		UpdateID:  params.ID,
		Content:   params.Content,
	})
}

type executorStatusHook struct{ e *Executor }

func (h executorStatusHook) OnAgentEvent(ctx context.Context, workspaceID int64, eventType string) {
	job := h.e.jobForSession(workspaceID)
	if job == nil {
		return
	}
	if err := h.e.sendFrame(FrameJobSessionStatus, JobSessionStatusPayload{
		JobID:     job.jobID,
		SessionID: workspaceID,
		Status:    eventType,
	}); err != nil {
		slog.Warn("node executor: forward session status failed", "session_id", workspaceID, "error", err)
	}
}
