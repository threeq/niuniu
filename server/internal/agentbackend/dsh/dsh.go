package dsh

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
)

// DefaultCommand is DSH's CLI binary. The ACP runtime is selected with
// `dsh --profile acp` (design §3).
const DefaultCommand = "dsh"

// DefaultProfile is the ACP profile DSH is launched with.
const DefaultProfile = "acp"

// DefaultHandshakeTimeout bounds the initialize/authenticate/session round-trips
// after spawn.
const DefaultHandshakeTimeout = 30 * time.Second

// defaultCloseTimeout bounds the best-effort `session/close` request before the
// process is killed anyway.
const defaultCloseTimeout = 2 * time.Second

// Options configures the Backend.
type Options struct {
	// Command is the DSH CLI executable (default "dsh").
	Command string
	// Profile is the DSH profile (default "acp"); it is passed as
	// `--profile <Profile>`.
	Profile string
	// Args are extra CLI args appended after the profile flags.
	Args []string
	// WorkDir is the workspace directory the process runs in and the ACP session
	// is rooted at. DSH only supports one main workspace (design §3.3).
	WorkDir string
	// Env are additional KEY=VALUE variables for the child (DSH_HOME,
	// NIUNIU_DSH_KEY_P<id>, NIUNIU_DSH_STATE, ...).
	Env []string

	// DSHHome, when set, is injected as DSH_HOME=... unless Env already carries
	// a DSH_HOME entry. Hosts may instead pass the full slice from
	// HomePaths.Env(keys) through Env; both forms are supported.
	DSHHome string

	// SessionID, when set, resumes an existing ACP session instead of creating
	// a new one. The cwd must match the original session.
	SessionID string

	// ResumeSessionID is an alias for SessionID, kept so host integration code
	// can name the intent explicitly. SessionID wins when both are set.
	ResumeSessionID string

	// McpServers are MCP servers DSH consumes as a client, handed over at
	// session/new (or session/resume).
	McpServers []McpServer

	// PermissionMode is niuniu's permission mode; it feeds the sandbox/approval
	// policy in permission.go. Empty behaves like "default".
	PermissionMode string

	// ResolvePermission bridges session/request_permission to the host UI. When
	// nil, requests are rejected (fail closed).
	ResolvePermission func(ctx context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error)

	// HandshakeTimeout bounds Start's handshake. Defaults to
	// DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
}

// McpServer is an MCP server definition in the ACP `mcpServers` shape.
type McpServer struct {
	Name    string
	Command string
	Args    []string
	Env     map[string]string
}

// Backend is the agentbackend.Backend implementation for DSH over ACP. Create
// with [New]; safe for one in-flight Prompt at a time.
type Backend struct {
	opts Options

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	started bool
	closed  bool
	closing bool
	exited  bool
	session string

	// configOptions is DSH's raw `session/new` model/config option list.
	configOptions json.RawMessage
	// contextUsed/contextSize are the latest usage_update values (context
	// pressure, not billable tokens).
	contextUsed int64
	contextSize int64

	// pending maps outbound request ids to the channel receiving their response.
	pending map[int64]chan rpcResponse

	// active is the current turn's event channel.
	active     chan agentbackend.Event
	activeDone chan struct{}

	// openToolCalls tracks tool calls opened by `tool_call` so a later
	// `tool_call_update` can be emitted as a tool_result carrying the right name.
	openToolCalls map[string]string

	seq atomic.Int64
}

// Compile-time contract checks.
var (
	_ agentbackend.Backend     = (*Backend)(nil)
	_ agentbackend.DeadChecker = (*Backend)(nil)
)

// New creates a Backend from options.
func New(opts Options) *Backend {
	if opts.Command == "" {
		opts.Command = DefaultCommand
	}
	if opts.Profile == "" {
		opts.Profile = DefaultProfile
	}
	if opts.SessionID == "" {
		opts.SessionID = opts.ResumeSessionID
	}
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = DefaultHandshakeTimeout
	}
	return &Backend{
		opts:          opts,
		pending:       make(map[int64]chan rpcResponse),
		openToolCalls: make(map[string]string),
	}
}

// Start spawns `dsh --profile acp`, completes initialize → authenticate →
// session/new (or session/resume), and is idempotent.
func (b *Backend) Start(ctx context.Context) error {
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return nil
	}
	if b.closed {
		b.mu.Unlock()
		return errors.New("dsh backend already closed")
	}
	b.mu.Unlock()

	args := []string{"--profile", b.opts.Profile}
	args = append(args, b.opts.Args...)

	cmd := exec.CommandContext(ctx, b.opts.Command, args...)
	cmd.Dir = b.opts.WorkDir
	cmd.Env = b.buildEnv()
	// stdout carries the protocol; DSH logs go to stderr.
	cmd.Stderr = nil

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("dsh stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("dsh stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("dsh start: %w", err)
	}

	b.mu.Lock()
	b.cmd = cmd
	b.stdin = stdin
	b.started = true
	b.mu.Unlock()

	go b.readLoop(stdout)

	if err := b.initialize(ctx); err != nil {
		_ = b.Close(context.Background())
		return err
	}
	if err := b.authenticate(ctx); err != nil {
		_ = b.Close(context.Background())
		return err
	}
	if b.opts.SessionID != "" {
		if err := b.resumeSession(ctx); err != nil {
			_ = b.Close(context.Background())
			return err
		}
	} else if err := b.createSession(ctx); err != nil {
		_ = b.Close(context.Background())
		return err
	}
	return nil
}

// buildEnv composes the child environment. A non-nil cmd.Env REPLACES the
// child's whole environment, so seed from os.Environ() or DSH loses PATH/HOME.
func (b *Backend) buildEnv() []string {
	env := append(os.Environ(), b.opts.Env...)
	if b.opts.DSHHome != "" && !hasEnvKey(env, "DSH_HOME") {
		env = append(env, "DSH_HOME="+b.opts.DSHHome)
	}
	return env
}

// hasEnvKey reports whether env already contains a KEY=... entry.
func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

func (b *Backend) initialize(ctx context.Context) error {
	params := initializeParams{
		ProtocolVersion: 1,
		ClientCapabilities: clientCaps{
			FS:       fsCaps{ReadTextFile: false, WriteTextFile: false},
			Terminal: false,
		},
		ClientInfo: clientInfo{Name: "niuniu", Version: "1.0"},
	}
	_, err := b.request(ctx, "initialize", params, b.opts.HandshakeTimeout)
	return err
}

// authenticate is a no-op in DSH. Failure is tolerated: an already-authenticated
// runtime may reject a redundant call, and a genuinely broken one fails at
// session/new with a clearer message.
func (b *Backend) authenticate(ctx context.Context) error {
	if _, err := b.request(ctx, "authenticate", authenticateParams{MethodID: "dsh"}, b.opts.HandshakeTimeout); err != nil {
		slog.Info("dsh acp: authenticate declined; continuing", "workDir", b.opts.WorkDir, "err", err)
	}
	return nil
}

func (b *Backend) createSession(ctx context.Context) error {
	params := newSessionParams{
		Cwd:        b.opts.WorkDir,
		McpServers: mcpServersParam(b.opts.McpServers),
	}
	resp, err := b.request(ctx, "session/new", params, b.opts.HandshakeTimeout)
	if err != nil {
		return err
	}
	var result newSessionResult
	if err := json.Unmarshal(resp, &result); err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	if result.SessionID == "" {
		return errors.New("session/new returned empty sessionId")
	}
	b.mu.Lock()
	b.session = result.SessionID
	b.configOptions = result.ConfigOptions
	b.mu.Unlock()
	return nil
}

// resumeSession reopens a persisted session, enforcing DSH's cwd-match rule.
func (b *Backend) resumeSession(ctx context.Context) error {
	sessions, err := b.listSessions(ctx)
	if err != nil {
		// Older/limited builds may not expose session/list. The runtime still
		// enforces cwd equality on resume, so let it decide in that case.
		slog.Warn("dsh acp: session/list unavailable; resuming without cwd check", "err", err)
	} else {
		found := false
		for _, s := range sessions {
			if s.SessionID != b.opts.SessionID {
				continue
			}
			found = true
			if !samePath(s.Cwd, b.opts.WorkDir) {
				return fmt.Errorf("dsh session/resume: session %s belongs to cwd %q, not %q",
					b.opts.SessionID, s.Cwd, b.opts.WorkDir)
			}
		}
		if !found {
			return fmt.Errorf("dsh session/resume: session %s is not resumable at %q",
				b.opts.SessionID, b.opts.WorkDir)
		}
	}

	resp, err := b.request(ctx, "session/resume", resumeSessionParams{
		SessionID:  b.opts.SessionID,
		Cwd:        b.opts.WorkDir,
		McpServers: mcpServersParam(b.opts.McpServers),
	}, b.opts.HandshakeTimeout)
	if err != nil {
		return err
	}
	var result newSessionResult
	if err := json.Unmarshal(resp, &result); err != nil {
		return fmt.Errorf("session/resume: %w", err)
	}
	if result.SessionID == "" {
		result.SessionID = b.opts.SessionID
	}
	b.mu.Lock()
	b.session = result.SessionID
	b.configOptions = result.ConfigOptions
	b.mu.Unlock()
	return nil
}

func (b *Backend) listSessions(ctx context.Context) ([]sessionInfo, error) {
	resp, err := b.request(ctx, "session/list", listSessionsParams{Cwd: b.opts.WorkDir}, b.opts.HandshakeTimeout)
	if err != nil {
		return nil, err
	}
	var result listSessionsResult
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, fmt.Errorf("session/list: %w", err)
	}
	return result.Sessions, nil
}

// samePath compares two cwd values with platform-appropriate case sensitivity.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return filepath.Clean(p)
	}
	a, b = clean(a), clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// SessionID exposes the ACP session id so the host can persist it for resume.
func (b *Backend) SessionID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.session
}

// ConfigOptions returns the raw `session/new` config option list (model mapping
// is consumed elsewhere).
func (b *Backend) ConfigOptions() json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append(json.RawMessage(nil), b.configOptions...)
}

// SetModel switches the session's active model to the exact
// (providerID, modelID) pairing offered by DSH. It sends
// `session/set_config_option` on the EXISTING process — DSH applies the change
// in place, so the backend and its conversation are never rebuilt (design
// §3.2 / §5.5).
//
// A pairing that the session did not offer is an explicit error: this method
// never guesses a "close enough" option. A request timeout or a JSON-RPC error
// is returned to the caller and never swallowed into a silent fallback.
func (b *Backend) SetModel(ctx context.Context, providerID int64, modelID string) error {
	if providerID <= 0 {
		return fmt.Errorf("dsh: invalid provider id %d", providerID)
	}
	if modelID == "" {
		return errors.New("dsh: model id is empty")
	}

	b.mu.Lock()
	if !b.started || b.closed || b.exited {
		b.mu.Unlock()
		return errors.New("dsh backend not started")
	}
	sessionID := b.session
	raw := append(json.RawMessage(nil), b.configOptions...)
	b.mu.Unlock()

	if sessionID == "" {
		return errors.New("dsh: session not created")
	}
	options, err := parseConfigOptions(raw)
	if err != nil {
		return err
	}
	value, ok := SelectModelOption(options, providerID, modelID)
	if !ok {
		return fmt.Errorf("dsh: no model config option matches provider %d (%s) / model %q; offered: %s",
			providerID, ProviderTag(providerID), modelID, describeModelOptions(options))
	}

	resp, err := b.request(ctx, "session/set_config_option", setConfigOptionParams{
		SessionID: sessionID,
		ConfigID:  ModelConfigID,
		Value:     value,
	}, b.opts.HandshakeTimeout)
	if err != nil {
		return fmt.Errorf("dsh: switch model to %s / %s: %w", ProviderTag(providerID), modelID, err)
	}

	var result setConfigOptionResult
	if err := json.Unmarshal(resp, &result); err == nil {
		b.applyConfigOptions(result.ConfigOptions)
	}
	return nil
}

// applyConfigOptions replaces the cached option list when DSH reports a
// refreshed one (set_config_option response or config_option_update).
func (b *Backend) applyConfigOptions(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	if _, err := parseConfigOptions(raw); err != nil {
		slog.Warn("dsh acp: ignoring malformed configOptions update", "err", err)
		return
	}
	b.mu.Lock()
	b.configOptions = append(json.RawMessage(nil), raw...)
	b.mu.Unlock()
}

// Usage reports the latest DSH context pressure (used/size). It is NOT billable
// token accounting (design §3.3).
func (b *Backend) Usage() (used, size int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.contextUsed, b.contextSize
}

func (b *Backend) readLoop(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		b.dispatch([]byte(line))
	}
	b.markExited()
	// Process exited / stdout closed → fail pending requests and the in-flight
	// turn so no caller hangs forever.
	b.finishTurn(agentbackend.Event{Type: agentbackend.EventError, Error: "dsh process exited"})
}

// markExited flags the process as gone and unblocks every pending request.
func (b *Backend) markExited() {
	b.mu.Lock()
	b.exited = true
	pending := b.pending
	b.pending = make(map[int64]chan rpcResponse)
	b.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// dispatch routes one stdout frame:
//
//	{id, result|error}  → a response to one of our requests
//	{id, method}         → an agent→client REQUEST we must answer (permissions)
//	{method}             → a notification (session/update, ...)
func (b *Backend) dispatch(raw []byte) {
	var probe struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return
	}
	switch {
	case probe.ID != nil && probe.Method == "":
		b.handleResponse(raw, *probe.ID)
	case probe.ID != nil && probe.Method != "":
		b.handleAgentRequest(raw, probe.Method, *probe.ID)
	case probe.Method != "":
		b.handleNotification(raw, probe.Method)
	}
}

func (b *Backend) handleResponse(raw []byte, id int64) {
	b.mu.Lock()
	ch := b.pending[id]
	delete(b.pending, id)
	b.mu.Unlock()
	if ch == nil {
		return
	}
	var resp rpcResponse
	if err := json.Unmarshal(raw, &resp); err == nil {
		ch <- resp
	}
	close(ch)
}

// handleAgentRequest answers an agent→client request. Permission requests are
// resolved on a goroutine so readLoop keeps draining stdout while the user
// decides (blocking here would deadlock the stream).
func (b *Backend) handleAgentRequest(raw []byte, method string, id int64) {
	switch method {
	case "session/request_permission":
		var top struct {
			Params requestPermissionParams `json:"params"`
		}
		if err := json.Unmarshal(raw, &top); err != nil {
			b.respondError(id, "malformed request_permission params")
			return
		}
		go b.answerPermission(id, top.Params)
	default:
		// Unknown blocking request: answer rather than hang the turn.
		b.respondError(id, "unsupported method "+method)
	}
}

func (b *Backend) handleNotification(raw []byte, method string) {
	switch method {
	case "session/update":
		b.handleSessionUpdate(raw)
	case "config_option_update":
		var top struct {
			Params configOptionUpdateNotification `json:"params"`
		}
		if err := json.Unmarshal(raw, &top); err == nil {
			b.applyConfigOptions(top.Params.ConfigOptions)
		}
	case "$/progress":
		// Progress is informational; no neutral event exists.
	}
}

// handleSessionUpdate maps one standard ACP update onto a neutral event.
func (b *Backend) handleSessionUpdate(raw []byte) {
	var top struct {
		Params sessionUpdateNotification `json:"params"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return
	}
	upd := top.Params.Update

	switch upd.SessionUpdate {
	case "agent_message_chunk":
		if upd.Content != nil && upd.Content.Text != "" {
			b.emit(agentbackend.Event{Type: agentbackend.EventText, Text: upd.Content.Text})
		}
	case "agent_thought_chunk":
		if upd.Content != nil && upd.Content.Text != "" {
			b.emit(agentbackend.Event{Type: agentbackend.EventThinking, Thinking: upd.Content.Text})
		}
	case "tool_call":
		name := firstNonEmpty(upd.Title, upd.Kind, "Tool")
		if upd.ToolCallID != "" {
			b.mu.Lock()
			b.openToolCalls[upd.ToolCallID] = name
			b.mu.Unlock()
		}
		b.emit(agentbackend.Event{
			Type:      agentbackend.EventToolUse,
			ToolName:  name,
			ToolUseID: upd.ToolCallID,
			ToolInput: string(compactJSON(upd.RawInput)),
		})
	case "tool_call_update":
		// Only a terminal status closes the call; in-progress updates must not
		// paint a premature result in the SPA.
		if !isTerminalToolStatus(upd.Status) {
			return
		}
		b.mu.Lock()
		name := b.openToolCalls[upd.ToolCallID]
		delete(b.openToolCalls, upd.ToolCallID)
		b.mu.Unlock()
		b.emit(agentbackend.Event{
			Type:      agentbackend.EventToolResult,
			ToolName:  name,
			ToolUseID: upd.ToolCallID,
			Text:      string(compactJSON(upd.RawOutput)),
			IsError:   upd.Status == "failed" || upd.Status == "error",
		})
	case "usage_update":
		// Context pressure only; deliberately not billable token accounting.
		b.mu.Lock()
		b.contextUsed = upd.Used
		b.contextSize = upd.Size
		b.mu.Unlock()
	case "config_option_update":
		// Keep the cached option list current so a later SetModel matches
		// against what DSH currently offers (design §3.2).
		b.applyConfigOptions(upd.ConfigOptions)
	case "user_message_chunk", "available_commands_update", "current_mode_update", "plan":
		// No neutral event for these.
	}
}

// isTerminalToolStatus reports whether a tool_call_update status ends the call.
func isTerminalToolStatus(status string) bool {
	switch status {
	case "completed", "failed", "error", "cancelled":
		return true
	}
	return false
}

// answerPermission bridges a permission request to the host policy/bridge and
// responds with an option id. Every non-allow outcome fails closed to
// reject-once (permission.go invariants).
func (b *Backend) answerPermission(id int64, params requestPermissionParams) {
	req := agentbackend.PermissionRequest{
		Method:  "confirm",
		Title:   "DSH 请求权限",
		Message: "DSH 需要批准一次工具调用",
	}
	if params.ToolCall != nil {
		req.ID = params.ToolCall.ToolCallID
		if params.ToolCall.Title != "" {
			req.Title = params.ToolCall.Title
		}
		req.Message = summarizeToolCall(params.ToolCall)
		req.ToolInput = decodeRawInput(params.ToolCall.RawInput)
	}
	for _, o := range params.Options {
		req.Options = append(req.Options, o.Name)
	}

	decision := agentbackend.PermissionDecision{Cancelled: true} // fail closed
	if b.opts.ResolvePermission != nil {
		if d, err := b.opts.ResolvePermission(context.Background(), req); err != nil {
			slog.Warn("dsh acp: resolve permission failed; rejecting", "tool", req.Title, "err", err)
		} else {
			decision = d
		}
	} else {
		slog.Warn("dsh acp: no permission bridge wired; rejecting", "tool", req.Title)
	}

	allowed := decision.Confirmed && !decision.Cancelled && !decision.TimedOut
	// Under a "never" approval policy a request must not turn into an allow.
	if PermissionProfile(b.opts.PermissionMode).Approval == ApprovalNever {
		allowed = false
	}

	optionID := chooseOption(params.Options, allowed)
	if optionID == "" {
		b.respondResult(id, permissionResult{Outcome: permissionOutcome{Outcome: "cancelled"}})
		return
	}
	b.respondResult(id, permissionResult{Outcome: permissionOutcome{
		Outcome:  "selected",
		OptionID: optionID,
	}})
}

// chooseOption picks the option id matching the decision. It prefers DSH's two
// documented ids, then the spec's `kind` classifier, then a prefix match — so a
// renamed id degrades to a best-effort match rather than hanging the turn.
func chooseOption(options []permissionOption, allow bool) string {
	wantID, wantKind, wantPrefix := OptionRejectOnce, "reject_once", "reject"
	if allow {
		wantID, wantKind, wantPrefix = OptionAllowOnce, "allow_once", "allow"
	}
	for _, o := range options {
		if o.OptionID == wantID {
			return o.OptionID
		}
	}
	for _, o := range options {
		if o.Kind == wantKind {
			return o.OptionID
		}
	}
	for _, o := range options {
		if strings.HasPrefix(o.OptionID, wantPrefix) || strings.HasPrefix(o.Kind, wantPrefix) {
			return o.OptionID
		}
	}
	return ""
}

// Prompt sends one user turn and returns its event stream. The terminal signal
// is the `session/prompt` RESPONSE (stopReason), so the request is awaited on a
// goroutine and its stopReason closes the turn.
func (b *Backend) Prompt(ctx context.Context, req agentbackend.PromptRequest) (<-chan agentbackend.Event, error) {
	b.mu.Lock()
	if !b.started || b.closed || b.exited {
		b.mu.Unlock()
		return nil, errors.New("dsh backend not started")
	}
	if b.active != nil {
		b.mu.Unlock()
		return nil, errors.New("dsh backend already has an in-flight turn")
	}
	active := make(chan agentbackend.Event, 256)
	turnDone := make(chan struct{})
	b.active = active
	b.activeDone = turnDone
	sessionID := b.session
	b.mu.Unlock()

	blocks := promptBlocks(req)
	go func() {
		// No timeout: a turn legitimately runs for many minutes. Cancellation
		// arrives via ctx (below) or Abort.
		resp, err := b.request(ctx, "session/prompt", promptParams{
			SessionID: sessionID,
			Prompt:    blocks,
		}, 0)
		if err != nil {
			b.finishTurn(agentbackend.Event{Type: agentbackend.EventError, Error: err.Error()})
			return
		}
		var result promptResult
		_ = json.Unmarshal(resp, &result)
		switch result.StopReason {
		case "", "end_turn", "max_tokens", "max_turn_requests", "cancelled":
			b.finishTurn(agentbackend.Event{Type: agentbackend.EventDone})
		case "refusal":
			b.finishTurn(agentbackend.Event{Type: agentbackend.EventError, Error: "model refused the request"})
		default:
			b.finishTurn(agentbackend.Event{Type: agentbackend.EventDone})
		}
	}()

	go func() {
		select {
		case <-ctx.Done():
			_ = b.Abort(context.Background())
		case <-turnDone:
		}
	}()
	return active, nil
}

// Abort cancels the in-flight turn via `session/cancel` (a notification).
func (b *Backend) Abort(ctx context.Context) error {
	b.mu.Lock()
	sessionID := b.session
	inFlight := b.active != nil
	b.mu.Unlock()
	if !inFlight || sessionID == "" {
		return nil
	}
	return b.notify("session/cancel", cancelParams{SessionID: sessionID})
}

// ResolvePermission satisfies agentbackend.Backend. The bridge is supplied via
// Options.ResolvePermission and invoked from the readLoop; this direct entry
// point delegates (or fails closed when unwired).
func (b *Backend) ResolvePermission(ctx context.Context, req agentbackend.PermissionRequest) (agentbackend.PermissionDecision, error) {
	if b.opts.ResolvePermission == nil {
		return agentbackend.PermissionDecision{Cancelled: true}, nil
	}
	return b.opts.ResolvePermission(ctx, req)
}

// Dead reports whether the process has exited or the backend was closed.
func (b *Backend) Dead() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed || b.exited
}

// Close sends `session/close` (best effort), then closes stdin and reclaims the
// process. Safe to call more than once and concurrently.
func (b *Backend) Close(ctx context.Context) error {
	b.mu.Lock()
	if b.closed || b.closing {
		b.mu.Unlock()
		return nil
	}
	b.closing = true
	sessionID := b.session
	b.mu.Unlock()

	if sessionID != "" {
		closeCtx, cancel := context.WithTimeout(ctx, defaultCloseTimeout)
		if _, err := b.request(closeCtx, "session/close", closeSessionParams{SessionID: sessionID}, defaultCloseTimeout); err != nil {
			slog.Info("dsh acp: session/close failed; killing process", "err", err)
		}
		cancel()
	}

	b.mu.Lock()
	b.closed = true
	b.closing = false
	cmd, stdin := b.cmd, b.stdin
	b.cmd, b.stdin = nil, nil
	b.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	b.finishTurn(agentbackend.Event{Type: agentbackend.EventError, Error: "dsh backend closed"})
	return nil
}

// --- JSON-RPC plumbing ---

// request sends a JSON-RPC request and waits for its response. timeout<=0 waits
// until ctx is done.
func (b *Backend) request(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	id := b.seq.Add(1)
	ch := make(chan rpcResponse, 1)

	b.mu.Lock()
	if b.stdin == nil || b.exited {
		b.mu.Unlock()
		return nil, errors.New("dsh backend not running")
	}
	b.pending[id] = ch
	b.mu.Unlock()

	if err := b.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, err
	}

	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%s: connection closed", method)
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("%s: %w", method, resp.Error)
		}
		return resp.Result, nil
	case <-timer:
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, fmt.Errorf("%s: timed out after %s", method, timeout)
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, ctx.Err()
	}
}

// notify sends a JSON-RPC notification (no id, no response expected).
func (b *Backend) notify(method string, params any) error {
	return b.write(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (b *Backend) respondResult(id int64, result any) {
	if err := b.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
		slog.Warn("dsh acp: write response failed", "id", id, "err", err)
	}
}

func (b *Backend) respondError(id int64, message string) {
	if err := b.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": -32601, "message": message},
	}); err != nil {
		slog.Warn("dsh acp: write error response failed", "id", id, "err", err)
	}
}

func (b *Backend) write(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stdin == nil {
		return errors.New("dsh backend stdin closed")
	}
	_, err = b.stdin.Write(payload)
	return err
}

// emit delivers an event to the in-flight turn, dropping it when no turn is
// active (late frames after a turn settled).
func (b *Backend) emit(ev agentbackend.Event) {
	b.mu.Lock()
	ch := b.active
	b.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ev:
	default:
		slog.Warn("dsh acp: event channel full; dropping", "type", ev.Type)
	}
}

// finishTurn settles the in-flight turn with a terminal event and closes its
// channel exactly once.
func (b *Backend) finishTurn(ev agentbackend.Event) {
	b.mu.Lock()
	ch := b.active
	done := b.activeDone
	b.active = nil
	b.activeDone = nil
	b.openToolCalls = make(map[string]string)
	b.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ev:
	default:
	}
	close(ch)
	if done != nil {
		close(done)
	}
}

// --- helpers ---

// promptBlocks renders a prompt as ACP content blocks (text + optional images).
func promptBlocks(req agentbackend.PromptRequest) []any {
	blocks := []any{map[string]any{"type": "text", "text": req.Message}}
	for _, img := range req.Images {
		if img.Data == "" {
			continue
		}
		blocks = append(blocks, imageBlock(img.Data))
	}
	return blocks
}

// imageBlock builds an ACP image block, decoding a data URI into data+mimeType.
func imageBlock(data string) map[string]any {
	if strings.HasPrefix(data, "data:") {
		if comma := strings.IndexByte(data, ','); comma > 5 {
			meta := data[len("data:"):comma]
			payload := data[comma+1:]
			block := map[string]any{"type": "image", "data": payload}
			if semi := strings.IndexByte(meta, ';'); semi > 0 {
				block["mimeType"] = meta[:semi]
			}
			return block
		}
	}
	return map[string]any{"type": "image", "data": data}
}

// mcpServersParam renders MCP servers in the ACP `mcpServers` shape.
func mcpServersParam(servers []McpServer) []any {
	out := make([]any, 0, len(servers))
	for _, s := range servers {
		entry := map[string]any{
			"name":    s.Name,
			"command": s.Command,
		}
		if len(s.Args) > 0 {
			entry["args"] = s.Args
		}
		if len(s.Env) > 0 {
			// ACP expresses env as a name/value array, not an object.
			envArr := make([]any, 0, len(s.Env))
			for k, v := range s.Env {
				envArr = append(envArr, map[string]any{"name": k, "value": v})
			}
			entry["env"] = envArr
		}
		out = append(out, entry)
	}
	return out
}

// compactJSON returns raw when valid JSON, else "{}" — so tool input/output is
// always a parseable JSON string for the SPA.
func compactJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 || !json.Valid(raw) {
		return []byte("{}")
	}
	return raw
}

// decodeRawInput turns a tool call's rawInput into a map for the host's
// allowlist matching. Nil when it is absent/invalid.
func decodeRawInput(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || !json.Valid(raw) {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// summarizeToolCall renders a short human-readable description of the tool call
// awaiting approval.
func summarizeToolCall(tc *permissionToolCall) string {
	var b strings.Builder
	if tc.Kind != "" {
		b.WriteString(tc.Kind)
	}
	if tc.Title != "" {
		if b.Len() > 0 {
			b.WriteString(": ")
		}
		b.WriteString(tc.Title)
	}
	if len(tc.RawInput) > 0 && json.Valid(tc.RawInput) {
		s := string(tc.RawInput)
		if len(s) > 300 {
			s = s[:300] + "…"
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	if b.Len() == 0 {
		return "DSH 需要批准一次工具调用"
	}
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
