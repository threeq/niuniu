package agentproxy

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/niuniu-dev/niuniu/internal/agentbackend/goose"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// markAgentRunning flips the workspace agent_status badge to "running" at
// backend-turn entry. Backend engines (omp/goose/cursor/niuniu-agent) own
// processes that live across turns, so the per-turn running→idle contract
// claude gets from its one-shot process spawn/exit monitor never fires for
// them — drive it explicitly. The turn-done signals (signalGooseTurnDone /
// signalOMPTurnDone) and Stop flip it back to idle.
func (s *WorkspaceSession) markAgentRunning(ctx context.Context) {
	s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{},
		AgentStatus: sql.NullString{String: "running", Valid: true},
		ID:          s.workspaceID,
	})
}

// markAgentIdle is the turn-end counterpart of markAgentRunning.
func (s *WorkspaceSession) markAgentIdle(ctx context.Context) {
	s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{},
		AgentStatus: sql.NullString{String: "idle", Valid: true},
		ID:          s.workspaceID,
	})
}

// runGooseBackendTurn drives one goose workspace turn through the reusable
// agentbackend.goose.Backend (ACP over `goose acp`), mapping its neutral events
// onto niuniu's proxy-chat model (messages / cost / SSE) and bridging
// session/request_permission frames to the permission gate. It is the "frame →
// proxy chat" adaptation edge for the goose integration.
func (s *WorkspaceSession) runGooseBackendTurn(ctx context.Context, workDir, content, msgId string) error {
	s.markAgentRunning(ctx)
	s.recordActiveProvider(ctx)
	be, err := s.getOrStartGooseBackend(ctx, workDir)
	if err != nil {
		slog.Error("goose: backend start failed", "workspaceID", s.workspaceID, "workDir", workDir, "err", err)
		errEv := NewOutputEvent(EventError, "Failed to start goose agent: "+err.Error(), msgId, "assistant", s.workspaceID)
		s.hub.Broadcast(s.workspaceID, errEv)
		s.signalGooseTurnDone(ctx, msgId, true, err.Error())
		return err
	}

	// Bound a silently-wedged goose process the same way the Claude path does.
	window := s.turnInactivityTimeout
	if window <= 0 {
		window = defaultTurnInactivityTimeout
	}
	// INACTIVITY watchdog (not a hard turn timeout): a hard 15-min cap killed
	// legitimate long turns (a 30-min build never finishes). Same contract as
	// every other engine: cancel only when the backend has produced no output
	// for the window AND no tool has been in flight past its grace ceiling.
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchBackendTurnInactivity(s, cancel, turnCtx.Done(), window)

	ch, err := be.Prompt(turnCtx, agentbackend.PromptRequest{Message: content})
	if err != nil {
		slog.Error("goose: prompt failed", "workspaceID", s.workspaceID, "err", err)
		s.signalGooseTurnDone(ctx, msgId, true, err.Error())
		return err
	}

	var lastErr string
	var reply strings.Builder
	for ev := range ch {
		s.mu.Lock()
		s.lastActivityAt = time.Now() // steady output resets the watchdog clock
		s.mu.Unlock()
		if ev.Type == agentbackend.EventText {
			reply.WriteString(ev.Text)
		}
		s.handleGooseEvent(ctx, ev, msgId)
		if ev.Type == agentbackend.EventError {
			lastErr = ev.Error
		}
	}
	result := strings.TrimSpace(reply.String())
	if lastErr != "" {
		result = lastErr
	}
	s.signalGooseTurnDone(ctx, msgId, lastErr != "", result)
	return nil
}

// getOrStartGooseBackend lazily creates and starts the session's goose backend.
func (s *WorkspaceSession) getOrStartGooseBackend(ctx context.Context, workDir string) (agentbackend.Backend, error) {
	s.gooseSpawnMu.Lock()
	defer s.gooseSpawnMu.Unlock()

	s.mu.Lock()
	if s.gooseBackend != nil {
		be := s.gooseBackend
		s.mu.Unlock()
		return be, nil
	}
	resumeSessionID := s.sessionId
	s.mu.Unlock()

	// Resolve workspace env vars (provider API keys, model, NIUNIU_* controls)
	// and pass them to the goose backend so it inherits the user's configured
	// provider / account credentials. Best-effort: a resolve failure leaves
	// the backend running with its own config defaults.
	//
	// goose does NOT read generic OPENAI_BASE_URL/OPENAI_API_KEY for custom
	// OpenAI-compatible endpoints — it needs the GOOSE_PROVIDER__* triad
	// (TYPE/HOST/API_KEY). We translate the provider expansion's OPENAI_* vars
	// into goose's native vars here. See:
	//   https://goose-docs.ai/docs/guides/environment-variables
	var envSlice []string
	var model string
	hasCustomEndpoint := false
	envVars, envErr := sceneenv.Resolve(ctx, s.q, s.workspaceID)
	if envErr != nil {
		slog.Warn("goose: resolve workspace env failed", "workspaceID", s.workspaceID, "err", envErr)
	} else {
		// Mirror the claude path in ensureProcess: record the provider this
		// spawn resolved, so non-claude workspaces get the same pill/state
		// tracking.
		s.recordActiveProvider(ctx)
	}
	for _, e := range envVars {
		// NIUNIU_* are niuniu-internal control keys — never leak them to the
		// agent process (consistent with injectCLIEnv in adapter/spawn.go).
		if strings.HasPrefix(e.Key, "NIUNIU_") {
			if e.Key == "NIUNIU_MODEL" && e.Value != "" {
				model = e.Value
			}
			continue
		}
		switch e.Key {
		case "OPENAI_BASE_URL":
			// goose >= 1.x reads the standard OPENAI_* env vars for the openai
			// provider (OPENAI_BASE_URL / OPENAI_API_KEY); keep the legacy
			// GOOSE_PROVIDER__* triad for older builds.
			envSlice = append(envSlice, "GOOSE_PROVIDER__TYPE=openai")
			envSlice = append(envSlice, "GOOSE_PROVIDER__HOST="+e.Value)
			envSlice = append(envSlice, "OPENAI_BASE_URL="+e.Value)
			hasCustomEndpoint = true
		case "OPENAI_API_KEY":
			envSlice = append(envSlice, "GOOSE_PROVIDER__API_KEY="+e.Value)
			envSlice = append(envSlice, "OPENAI_API_KEY="+e.Value)
		case "OPENAI_MODEL":
			if model == "" {
				model = e.Value
			}
			// goose reads GOOSE_MODEL, set below via opts.Model → buildEnv
		default:
			envSlice = append(envSlice, e.Key+"="+e.Value)
		}
	}
	if hasCustomEndpoint {
		envSlice = append(envSlice, "GOOSE_PROVIDER=openai")
	}

	opts := goose.Options{
		Command: s.cfg.Agent.GooseCli.Command, // default "goose"
		Args:    s.cfg.Agent.GooseCli.Args,
		WorkDir: workDir,
		Env:     envSlice,
		Model:   model,
		// SessionID resumes the persisted ACP session via session/load when the
		// agent advertises loadSession; otherwise Start falls back to session/new
		// and the notice below tells the user the prior context was not restored.
		SessionID: resumeSessionID,
		// Provider/Model are workspace-level; goose falls back to its own config
		// (OpenRouter/Ollama/compatible endpoints for domestic models).
		ResolvePermission: s.gooseResolvePermission,
	}
	// MCP collaboration: goose consumes niuniu-mcp (boards / data / memory /
	// documents) as an MCP client. Best-effort — a missing niuniu-mcp binary
	// leaves the agent running without the niuniu MCP surface.
	if s.mcpWriter != nil {
		projectID := sessionProjectID(ctx, s.q, s.workspaceID)
		entry, err := s.mcpWriter.NiuniuMcpServer(config.MCPGenerateOptions{
			ProjectID:    projectID,
			WorkspaceID: s.workspaceID,
			InboxDir:     filepath.Join(workDir, ".team", "inboxes"),
			SessionToken: s.mcpToken(),
		})
		if err != nil {
			slog.Warn("goose: niuniu-mcp server resolution failed (running without niuniu MCP)",
				"workspaceID", s.workspaceID, "err", err)
		} else {
			opts.McpServers = []goose.McpServer{{
				Name:    entry.Name,
				Command: entry.Command,
				Args:    entry.Args,
				Env:     entry.Env,
			}}
		}
	}
	impl := goose.New(opts)
	var be agentbackend.Backend = impl
	if err := be.Start(ctx); err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.gooseBackend != nil {
		existing := s.gooseBackend
		s.mu.Unlock()
		_ = be.Close(context.Background())
		return existing, nil
	}
	s.gooseBackend = be
	s.mu.Unlock()

	// A requested resume that could not be honoured (agent does not advertise
	// loadSession, session missing, runtime error) leaves a fresh session: tell
	// the user the prior context was not restored.
	if resumeSessionID != "" && !impl.Resumed() {
		s.persistAndBroadcast(ctx,
			NewOutputEvent(EventSystemInfo, goose.ResumeFallbackBanner(impl.ResumeError()), s.turnMsgID(), "system", s.workspaceID),
			0)
	}

	// Surface the ACP session id through the normal session-capture path so the
	// SPA and DB agree a session is live and the next turn/restart can resume it.
	if sid := impl.SessionID(); sid != "" {
		s.handleEvent(ctx, ParsedEvent{Type: "system", Subtype: "init", SessionID: sid}, s.turnMsgID())
	}
	return be, nil
}

// gooseResolvePermission bridges ACP session/request_permission frames to
// niuniu's permission gate (the same SPA approval card / SSE flow codex uses).
// Nil gate → fail closed (deny). Only the confirm/allow behavior is mapped;
// value-based methods surface as confirm until a richer host bridge lands.
func (s *WorkspaceSession) gooseResolvePermission(ctx context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
	if s.permissionGate == nil {
		return agentbackend.PermissionDecision{Cancelled: true}, nil
	}
	input := map[string]any{
		"method":  req.Method,
		"title":   req.Title,
		"message": req.Message,
		"options": req.Options,
	}
	behavior, err := s.permissionGate.Request(
		ctx, s.workspaceID, s.ownerType, s.ownerID, s.sessionId,
		"goose:acp_permission", input,
	)
	if err != nil {
		return agentbackend.PermissionDecision{Cancelled: true}, err
	}
	if behavior == "allow" {
		return agentbackend.PermissionDecision{Confirmed: true}, nil
	}
	return agentbackend.PermissionDecision{Cancelled: true}, nil
}

// handleGooseEvent maps one neutral agentbackend.Event onto niuniu's OutputEvent
// model and persists + broadcasts it.
func (s *WorkspaceSession) handleGooseEvent(ctx context.Context, ev agentbackend.Event, msgId string) {
	switch ev.Type {
	case agentbackend.EventText:
		s.persistAndBroadcast(ctx, NewOutputEvent(EventText, ev.Text, msgId, "assistant", s.workspaceID), 0)
	case agentbackend.EventThinking:
		s.persistAndBroadcast(ctx, NewOutputEvent(EventThinking, ev.Thinking, msgId, "assistant", s.workspaceID), 0)
	case agentbackend.EventToolUse:
		s.mu.Lock()
		s.toolInProgressAt = time.Now() // watchdog grace: the tool is now executing
		s.mu.Unlock()
		out := NewOutputEvent(EventToolUse, "", msgId, "assistant", s.workspaceID)
		out.ToolName = ev.ToolName
		out.ToolInput = ev.ToolInput
		out.ToolUseId = ev.ToolUseID
		s.persistAndBroadcast(ctx, out, 0)
	case agentbackend.EventToolResult:
		s.mu.Lock()
		s.toolInProgressAt = time.Time{} // output resumed — plain inactivity clock re-armed
		s.mu.Unlock()
		out := NewOutputEvent(EventToolResult, ev.Text, msgId, "user", s.workspaceID)
		out.ToolUseId = ev.ToolUseID
		out.IsError = ev.IsError
		s.persistAndBroadcast(ctx, out, 0)
	case agentbackend.EventDone:
		done := NewOutputEvent(EventDone, "", msgId, "assistant", s.workspaceID)
		done.CostUsd = ev.CostUSD
		done.NumTurns = ev.NumTurns
		done.DurationMs = ev.DurationMs
		done.InputTokens = ev.InputTokens
		done.OutputTokens = ev.OutputTokens
		// Feed the context-window occupancy (drives the usage pill + any future
		// compaction heuristic) the same way the Claude path does.
		if ev.InputTokens+ev.CacheReadTokens > 0 {
			s.mu.Lock()
			s.lastContextTokens = ev.InputTokens + ev.CacheReadTokens
			s.mu.Unlock()
		}
		s.persistAndBroadcast(ctx, done, 0)
		s.recordGooseCost(ctx, ev)
	case agentbackend.EventError:
		s.persistAndBroadcast(ctx, NewOutputEvent(EventError, ev.Error, msgId, "assistant", s.workspaceID), 0)
	case agentbackend.EventNotice:
		// Non-fatal banner (e.g. DSH running without MCP). Rendered as a system
		// message and persisted so it survives a reconnect.
		s.persistAndBroadcast(ctx, NewOutputEvent(EventSystemInfo, ev.Text, msgId, "system", s.workspaceID), 0)
	}
}

// recordGooseCost persists the turn's cost + token usage (mirrors the Claude
// result path's accounting for goose's usage telemetry).
func (s *WorkspaceSession) recordGooseCost(ctx context.Context, ev agentbackend.Event) {
	if s.isTemporary {
		return
	}
	activeRunID := s.ActiveRunID()
	s.q.CreateSessionCost(ctx, store.CreateSessionCostParams{
		SessionID: s.workspaceID,
		AgentSessionID: sql.NullString{String: s.sessionId, Valid: s.sessionId != ""},
		MessageID:    sql.NullString{String: s.turnMsgId, Valid: true},
		CostUsd:      ev.CostUSD,
		NumTurns:     int64(ev.NumTurns),
		DurationMs:   ev.DurationMs,
		HarnessRunID: sql.NullInt64{Int64: activeRunID, Valid: activeRunID != 0},
	})
	if err := s.q.UpsertSessionStatsAI(ctx, store.UpsertSessionStatsAIParams{
		SessionID:     s.workspaceID,
		OwnerType:       s.ownerType,
		OwnerID:         s.ownerID,
		TotalTurns:      int64(ev.NumTurns),
		TotalDurationMs: ev.DurationMs,
		InputTokens:     int64(ev.InputTokens),
		OutputTokens:    int64(ev.OutputTokens),
	}); err != nil {
		slog.Warn("goose: UpsertSessionStatsAI failed", "workspaceID", s.workspaceID, "error", err)
	}
	// DSH's ACP `session/prompt` response never carries billable tokens; the
	// niuniu-dsh-bridge projects them into usage.jsonl and ingestDSHTurn
	// attributes them after the prompt. Recording the zero-token done event
	// here as well would create a duplicate estimated row and double-count the
	// interaction. The cost/stats above stay (they describe the turn), but all
	// token accounting for DSH comes from the bridge.
	if s.cliType == "dsh" {
		return
	}
	// Hourly history, per workspace and per subscription platform. goose's usage
	// telemetry has no cache breakdown, so the cache columns stay 0 rather than
	// being guessed.
	if err := s.q.UpsertSessionSessionTokenHourly(ctx, store.UpsertSessionSessionTokenHourlyParams{
		SessionID:  s.workspaceID,
		BucketHour:   time.Now().UTC().Truncate(time.Hour),
		InputTokens:  int64(ev.InputTokens),
		OutputTokens: int64(ev.OutputTokens),
	}); err != nil {
		slog.Warn("goose: UpsertSessionSessionTokenHourly failed", "workspaceID", s.workspaceID, "error", err)
	}
	s.mu.Lock()
	usageProviderID := s.activeProviderID
	s.mu.Unlock()
	// CacheReadTokens rides through when the engine reports a prompt-cache
	// breakdown (niuniu-agent does via ACP; goose's telemetry does not, so
	// for goose this stays 0).
	recordProviderTokens(ctx, s.q, usageProviderID, s.ownerType, s.ownerID,
		time.Now(), ev.InputTokens, ev.OutputTokens, 0, ev.CacheReadTokens)
	s.recordTurnModelUsage(ctx, usageProviderID,
		ev.InputTokens, ev.OutputTokens, 0, ev.CacheReadTokens, ev.NumTurns)
}

// signalGooseTurnDone marks the turn complete: updates the session columns to
// idle, sets per-turn error state, and signals SendLoop's turnDone so the
// workspace can transition to idle / attention.
func (s *WorkspaceSession) signalGooseTurnDone(ctx context.Context, msgId string, isErr bool, result string) {
	s.markAgentIdle(ctx)
	s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
		AgentSessionID:     sql.NullString{String: s.sessionId, Valid: s.sessionId != ""},
		AgentRuntimeStatus: sql.NullString{String: string(StatusIdle), Valid: true},
		ID:            s.workspaceID,
	})
	s.mu.Lock()
	s.lastTurnError = isErr
	s.lastTurnResult = result
	ch := s.turnDone
	s.mu.Unlock()
	s.emitBgTaskNotify()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
