package agentproxy

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/niuniu-dev/niuniu/internal/agentproxy/adapter"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/notify"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// StatusTransitioner is called when an agent completes or errors, allowing
// the workspace status to be updated. Implemented by service.AgentManager.
type StatusTransitioner interface {
	OnAgentEvent(ctx context.Context, workspaceID int64, eventType string)
}

// MCPConfigWriter generates .mcp.json and the per-workspace
// .claude/settings.json (WorktreeCreate / WorktreeRemove hooks) files.
// GenerateClaudeSettings is idempotent — safe to call on every spawn so
// pre-existing workspaces backfill the hooks transparently.
// MCPGenerateResult mirrors service.GenerateResult so this package can
// stay import-light (no `service` dependency, which would form a cycle:
// service already imports agentproxy). The concrete
// service.MCPConfigGenerator returns *service.GenerateResult; the
// SetMCPWriter wiring in server/server.go wraps it via
// service.NewAgentProxyMCPWriter so the named-type mismatch is
// translated at the adapter boundary, never inside this package.
type MCPGenerateResult struct {
	WrittenServers []string `json:"written_servers"`
	Unavailable    []string `json:"unavailable"`
}

type MCPConfigWriter interface {
	Generate(wsPath string, opts config.MCPGenerateOptions, extras []string, configDir string) (*MCPGenerateResult, error)
	GenerateClaudeSettings(wsPath string) error
	GenerateCodexConfigToml(wsPath string, opts config.MCPGenerateOptions) error
	GenerateCodexConfigArgs(opts config.MCPGenerateOptions) ([]string, error)
	// NiuniuMcpServer resolves the niuniu-mcp server entry (command/args/env) for
	// a workspace so an MCP-client agent (goose) can consume niuniu tools.
	NiuniuMcpServer(opts config.MCPGenerateOptions) (config.McpServerEntry, error)
	// WriteJSONMCPServer merges the niuniu server into a {"mcpServers": …}
	// JSON settings file (Qwen Code settings.local.json, OMP mcp.json).
	WriteJSONMCPServer(path string, opts config.MCPGenerateOptions) error
	// SetWorkspaceKBReadonly write-denies the given KB dataset roots in
	// <wsPath>/.claude/settings.json (KB base4: directories exposed read-only).
	// An empty roots slice clears the managed entries.
	SetWorkspaceKBReadonly(wsPath string, roots []string) error
}

// MemoryFileWriter generates .learnings.generated.md for workspaces and runs the
// automatic memory-evolution pass that keeps that file in sync with the project.
type MemoryFileWriter interface {
	GenerateMemoryFile(ctx context.Context, projectID int64, dir string) string
	// EvolveProjectMemory auto-evolves the project's memory (supersede stale
	// entries, archive unused ones) and returns the number of memories changed.
	EvolveProjectMemory(ctx context.Context, projectID int64) (int, error)
}

// NativeMemorySyncer imports niuniu-agent workspace markdown memory into the
// unified project store before the session starts. Optional: when unwired the
// native layer stays workspace-local.
type NativeMemorySyncer interface {
	SyncNativeMemory(ctx context.Context, projectID int64, workDir string) error
}

// MCPSessionManager issues and revokes per-workspace MCP tokens.
// Implemented by service.MCPSessionService.
type MCPSessionManager interface {
	Create(ctx context.Context, workspaceID int64, ttl time.Duration) (string, error)
	Validate(ctx context.Context, raw string) (int64, error)
	Revoke(ctx context.Context, workspaceID int64) error
}

// WorkspaceAlertResolver resolves the set of user IDs that should receive
// toast notifications for a workspace event. Implemented by
// service.SessionService. Defined as an interface here to avoid a
// circular import (service already imports agentproxy).
type WorkspaceAlertResolver interface {
	AlertableUserIDs(ctx context.Context, workspaceID int64) ([]int64, error)
}

// ServerSettingsReader is the minimal interface agentproxy depends on for
// reading admin-tunable global K/V settings. Implemented by
// *service.ServerSettingsService — defined here to avoid an agentproxy→service
// import cycle (service already imports agentproxy).
type ServerSettingsReader interface {
	GetInt(ctx context.Context, key string, def int) int
}

// limitedBuffer is a thread-safe buffer that keeps only the last maxSize bytes.
// Used to capture stderr without unbounded memory growth.
type limitedBuffer struct {
	mu      sync.Mutex
	buf     []byte
	maxSize int
}

func newLimitedBuffer(maxSize int) *limitedBuffer {
	return &limitedBuffer{maxSize: maxSize}
}

func (lb *limitedBuffer) Write(p []byte) (n int, err error) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	lb.buf = append(lb.buf, p...)
	if len(lb.buf) > lb.maxSize {
		lb.buf = lb.buf[len(lb.buf)-lb.maxSize:]
	}
	return len(p), nil
}

func (lb *limitedBuffer) String() string {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return string(lb.buf)
}

// AgentProxy is the top-level manager — one per backend instance.
// ClaudeUsageRecorder is an injection seam so agentproxy can report observed
// rate_limit_event payloads to ClaudeUsageService without importing it
// (which would create a service→agentproxy→service cycle).
type ClaudeUsageRecorder interface {
	RecordRateLimit(accountID int64, rateLimitType string, resetsAtUnix int64, status string)
}

// RateLimitScheduler is the injection seam that lets agentproxy auto-create a
// one-shot schedule when a turn is rejected by the upstream rate limiter, so
// the workspace resumes (dequeues + sends) on its own once the window resets.
// Implemented by scheduler.Scheduler; wired via SetRateLimitScheduler. Same
// one-way import direction as ClaudeUsageRecorder (scheduler imports
// agentproxy, never the reverse).
type RateLimitScheduler interface {
	// OnRateLimited is called when a rate_limit_event with status "rejected"
	// arrives carrying a future resetsAt. Implementations should be idempotent
	// per (workspace, resetsAt) so repeated rejects in the same window don't
	// pile up duplicate schedules.
	OnRateLimited(ctx context.Context, workspaceID int64, resetsAtUnix int64)

	// OnAutohostWait is called by the autohost watchdog when it stops continuing
	// to WAIT for in-flight background work: it creates a one-shot resume schedule
	// at runAtUnix that sends `message` (the continue prompt) so the agent
	// re-checks. Idempotent: at most one unfired autohost-wait schedule per
	// workspace at a time. Returns true when a resume is pending (created now or
	// already pending); false when scheduling failed — the caller must then fall
	// back to a normal stop so the workspace is not left running with no resume.
	OnAutohostWait(ctx context.Context, workspaceID int64, runAtUnix int64, message string) bool

	// CancelAutoResume deletes the workspace's UNFIRED auto-resume one-shot
	// schedules (rate-limit + autohost-wait). Called when a user takes over a
	// workspace that only LOOKS idle but is holding the Enqueue gate closed
	// behind a scheduled resume: the user is driving now, so a later auto-resume
	// must not double-fire a continue prompt against a queue the user already
	// drained. Best-effort; idempotent (no pending schedule → no-op).
	CancelAutoResume(ctx context.Context, workspaceID int64)

	// HasArmedAutoResume reports whether the autohost bg-wait promise is
	// actually backed by a live resume (an autohost-wait one-shot schedule
	// that is unfired, enabled, and still in the future). The GC consults it
	// to detect a dead autohostScheduledWait promise — one whose timer was
	// consumed or lost — before it strands the workspace "running" forever.
	HasArmedAutoResume(ctx context.Context, workspaceID int64) bool
}

// SessionStateRecorder snapshots workspace git state when a session goes
// idle and reports drift on the next resume. Same injection-seam pattern
// as ClaudeUsageRecorder — keeps service→agentproxy import direction.
type SessionStateRecorder interface {
	CaptureSnapshot(ctx context.Context, workspaceID int64, sessionID, lastUserMsg string) error
	DriftMessage(ctx context.Context, workspaceID int64, sessionID string) (string, error)
}

// GitIdentityResolver is the minimal interface agentproxy depends on for
// per-user git author attribution. Implemented by service.GitIdentityService.
// Returns ("","",nil) when the user has no identity to inject (zero / unknown
// userID); caller treats that as "skip injection" so git falls back to OS
// config — preserving personal-edition behavior.
// Spec: docs/superpowers/specs/2026-05-19-per-user-git-identity-design.md §3.1
type GitIdentityResolver interface {
	ResolveConfiguredNameEmail(ctx context.Context, userID int64) (name, email string, err error)
	// SyncWorktreeIdentities pins each of the workspace's worktrees to its
	// effective per-(user, repository) signature via that worktree's local git
	// config, and reports whether any repo resolved to something other than the
	// user's global identity.
	//
	// When it reports true the caller must spawn WITHOUT GIT_AUTHOR_*: those
	// env vars are per-process and outrank local config, so injecting them
	// would collapse a multi-repo workspace onto a single signature and discard
	// the per-repo overrides just written.
	SyncWorktreeIdentities(ctx context.Context, q *store.Queries, workspaceID, userID int64) (bool, error)
}

// PermissionGate bridges codex `approval/request` notifications to niuniu's
// PermissionService so codex workspaces share the same approval UI / SSE
// cards / persistence as Claude's MCP-tool path. Implemented by
// service.PermissionService.
//
// approvedBehavior result: "allow" -> codex receives approved; anything else
// (including "deny", "timeout", "cancelled") -> codex receives denied.
// Returning err != nil bubbles up to the codex turn and triggers turn-fail
// handling (treated as denial for safety).
type PermissionGate interface {
	Request(
		ctx context.Context,
		workspaceID int64, ownerType string, ownerID int64,
		sessionID, toolName string, toolInput map[string]any,
	) (behavior string, err error)
}

// WorkspaceProvenanceRecorder records server-observed trigger provenance for a
// workspace. AgentProxy exposes it so manual sends can clear/refresh external
// taint without importing the service package.
type WorkspaceProvenanceRecorder interface {
	RecordWorkspaceProvenance(ctx context.Context, workspaceID int64, sourceType, sourceRef string) error
}

type AgentProxy struct {
	sessions           map[int64]*WorkspaceSession
	hub                *SessionHub
	q                  *store.Queries
	cfg                *config.Config
	mu                 sync.RWMutex
	stopOnce           sync.Once
	statusHook         StatusTransitioner
	eventBus           *event.Bus
	notifyHub          *notify.NotificationHub
	debouncer          *notify.Debouncer
	mcpWriter          MCPConfigWriter
	kbResolver         KBDatasetResolver           // optional; nil = no KB direct-read exposure
	capResolver        CapabilityResolver          // optional; nil = no capability-description injection
	provenanceRecorder WorkspaceProvenanceRecorder // optional; nil = no provenance tracking
	botContextResolver BotContextResolver          // optional; nil = no Bot runtime context injection
	memoryFileWriter   MemoryFileWriter
	nativeMemSyncer    NativeMemorySyncer // optional; imports native agent markdown memory
	mcpSessions        MCPSessionManager
	bgDebouncer        *notify.BgTaskDebouncer
	usageRecorder      ClaudeUsageRecorder  // optional; nil = no-op
	rateLimitSched     RateLimitScheduler   // optional; nil = no auto-resume schedule
	sessionStateSvc    SessionStateRecorder // optional; nil = no-op
	workspaceAlertSvc  WorkspaceAlertResolver
	stopCh             chan struct{}        // closed by Stop() to terminate gcInflightLoop
	serverSettings     ServerSettingsReader // optional; admin-tunable K/V reader
	gitIdentity        GitIdentityResolver  // optional; nil = no GIT_AUTHOR_* injection
	permissionGate     PermissionGate       // optional; nil = codex approval bridge auto-denies (safe default)
	budgetChecker      ModelBudgetChecker   // optional; nil = no token budget enforcement

	ephemeralEnvMu sync.RWMutex
	ephemeralEnv   map[int64]map[string]string // workspace_id -> in-memory task env overlay

	persistSink PersistenceSink // optional; forwards durable message writes to a remote control plane

	remoteExecution RemoteExecution // optional; routes remote-node workspaces to their execution node
}

// SetPersistenceSink wires the optional remote persistence forwarder used by
// remote node runtimes. Safe to call any time.
func (p *AgentProxy) SetPersistenceSink(s PersistenceSink) {
	p.mu.Lock()
	p.persistSink = s
	p.mu.Unlock()
}

// SetModelBudgetChecker registers the monthly token budget enforcer. nil means
// budgets are not configured and every request is allowed.
func (p *AgentProxy) SetModelBudgetChecker(c ModelBudgetChecker) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.budgetChecker = c
	for _, s := range p.sessions {
		s.budgetChecker = c
	}
}

// SetPermissionGate wires the codex approval-bridge so approval/request
// notifications route through niuniu's PermissionService SSE flow. nil is
// safe: codex_exec will auto-deny any approval prompt instead of crashing.
func (p *AgentProxy) SetPermissionGate(g PermissionGate) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.permissionGate = g
	for _, s := range p.sessions {
		s.permissionGate = g
	}
}

// SetGitIdentityResolver wires the per-user git author resolver. Optional;
// when nil the agent inherits OS-global git config (preserving personal-
// edition behavior). Newly-spawned sessions pick up the resolver via the
// shared AgentProxy reference; we don't propagate to live sessions because
// the agent is already running.
func (p *AgentProxy) SetGitIdentityResolver(r GitIdentityResolver) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gitIdentity = r
	for _, s := range p.sessions {
		s.gitIdentity = r
	}
}

// SetUsageRecorder registers the claude-usage recorder. Called from server.New
// after both services are constructed.
func (p *AgentProxy) SetUsageRecorder(r ClaudeUsageRecorder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.usageRecorder = r
}

// SetRateLimitScheduler registers the auto-resume scheduler. Called from
// server.New after the scheduler is constructed. nil disables auto-resume.
func (p *AgentProxy) SetRateLimitScheduler(s RateLimitScheduler) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rateLimitSched = s
}

// SetSessionStateRecorder registers the session-state snapshot recorder.
// Called from server.New after the service is constructed; back-fills any
// already-live sessions for parity with SetWorkspaceAlertResolver.
func (p *AgentProxy) SetSessionStateRecorder(r SessionStateRecorder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sessionStateSvc = r
	for _, s := range p.sessions {
		s.sessionStateSvc = r
	}
}

// streamPersistThrottle bounds how often a streaming text/thinking block flushes
// its accumulated content to the DB mid-stream. Every delta is still broadcast
// live to the UI; only the persisted snapshot is throttled. The full content is
// always flushed at content_block_stop / turn finalization, so throttling never
// loses data — it just collapses the per-delta UPDATE storm that otherwise
// saturates SQLite's single writer (acute with many concurrent agents, e.g. an
// Epic wave).
const streamPersistThrottle = 300 * time.Millisecond

// WorkspaceSession manages a long-lived Claude Code process for a workspace.
// The process stays alive across multiple messages (Mode C).
// If the process dies or the server restarts, it auto-recovers with --resume.
// GitRemoteEnvFunc, when set by the server, yields extra environment entries for
// the agent CLI process so in-session `git push/pull/fetch` authenticate with the
// active user's stored remote credentials (HTTPS token via credential.helper,
// SSH key via GIT_SSH_COMMAND). Returns nil when the user has none, which keeps
// public remotes unchanged.
var GitRemoteEnvFunc func(ctx context.Context, workspaceID int64) []string

// SetGitRemoteEnvFunc wires GitRemoteEnvFunc once at boot.
func SetGitRemoteEnvFunc(fn func(ctx context.Context, workspaceID int64) []string) {
	GitRemoteEnvFunc = fn
}

// appendGitRemoteEnv appends the git credential environment for this session's
// workspace user to a child-process env. Shared by every chat engine spawn
// (Claude, Codex app-server + one-shot, Qwen, niuniu-agent) so in-session
// `git push/pull/fetch` authenticates even when the host has no global git
// credential config. Appended last on purpose: exec dedupes duplicate keys
// keeping the last value, so these win over inherited os.Environ() entries.
func (s *WorkspaceSession) appendGitRemoteEnv(ctx context.Context, env []string) []string {
	if GitRemoteEnvFunc == nil {
		return env
	}
	return append(env, GitRemoteEnvFunc(ctx, s.workspaceID)...)
}

type WorkspaceSession struct {
	workspaceID        int64
	issueID            int64  // workspaces.issue_id, 0 if unlinked; cached at session start
	projectID          int64  // issue -> column -> project, 0 when unlinked; cached at session start
	sessionId          string // Claude Code session ID (from init event or DB)
	workDir            string // workspace directory
	cliType            string // "claude" or "codex"; controls spawn and JSON parser
	cliAdapter         adapter.Adapter
	status             SessionStatus
	hub                *SessionHub
	q                  *store.Queries
	cfg                *config.Config
	statusHook         StatusTransitioner
	eventBus           *event.Bus
	notifyHub          *notify.NotificationHub
	debouncer          *notify.Debouncer
	isTemporary        bool               // true for temporary workspaces (legacy: task analysis removed)
	mcpWriter          MCPConfigWriter    // generates .mcp.json for this workspace
	kbResolver         KBDatasetResolver  // resolves bound KB read-only dataset dirs (KB base4)
	capResolver        CapabilityResolver // resolves bound integration capability sections (#738)
	botContextResolver BotContextResolver // resolves assembled Bot runtime context at spawn
	// lastBotContextDigest is the runtime-context digest last injected into this
	// session; a mismatch on RefreshBotContext triggers a live update notice.
	// pendingBotContextNotice is held for an idle live session and prepended to
	// its next turn. queuedBotContextNoticeID/Digest track the single
	// bot-context-update row this session has queued while busy so repeated
	// refreshes update it in place instead of stacking duplicate notices. All
	// guarded by mu; botContextNotifyMu serializes the notify decision itself.
	lastBotContextDigest         string
	pendingBotContextNotice      string
	queuedBotContextNoticeID     int64
	queuedBotContextNoticeDigest string
	botContextNotifyMu           sync.Mutex
	memoryFileWriter             MemoryFileWriter   // generates .learnings.generated.md
	nativeMemSyncer              NativeMemorySyncer // imports native agent markdown memory at spawn
	sessionToken                 string             // raw MCP session token written into .mcp.json env
	// tokenMu guards sessionToken: ensureMCPToken may rotate it at a loop start
	// while backend spawns read it.
	tokenMu sync.Mutex

	mu      sync.Mutex
	running bool   // true while a message is being processed
	loopGen uint64 // generation of the current/most recent SendLoop; deferred cleanup only applies to its own loop
	// loopLifecycleMu serializes SendLoop startup ownership with the terminal
	// finalize publication (status hook + agent_done event + notify broadcasts)
	// so a new loop cannot start until the dying loop finished announcing its end.
	loopLifecycleMu sync.Mutex
	// queueGateMu serializes Enqueue's busy-check+insert with the loop's terminal
	// ownership release, so a message can never be queued into a loop that has
	// already passed its last dequeue and is exiting.
	queueGateMu    sync.Mutex
	turnUserMsgId  string             // ID of the current turn's persisted user message
	lastTurnError  bool               // true if last turn ended with error (attention state)
	lastTurnResult string             // result text from the most recent turn completion event
	lastTurnSystem bool               // true if the last turn was a server-synthesized system turn (autohost / bot-context-update)
	cancel         context.CancelFunc // cancel the process context

	// Long-lived process state
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	reader    *bufio.Reader
	stderrBuf *limitedBuffer // captures stderr for diagnostics
	procMu    sync.Mutex     // guards process start/stop
	alive     bool           // true when process is running

	// Codex app-server process state. Kept separate from cmd/stdin/scanner so
	// Claude's stream-json path remains unchanged while Codex uses thread/turn
	// JSON-RPC.
	codexApp      *codexAppServerClient
	codexThreadID string
	// codexSpawnMu serializes ensureCodexAppServer's spawn. The alive check and
	// the store of the new client are far apart (spawn does JSON-RPC initialize
	// + thread resume, none of it under procMu), so two concurrent entries can
	// both pass the check and start TWO app-servers — the second's thread
	// resume then collides with the first's writer lock. Held across the whole
	// check→spawn→store span.
	codexSpawnMu sync.Mutex

	// ompBackend is the reusable agentbackend.Backend driving omp workspaces
	// (RPC over `omp --mode rpc`). Lazily created on the first omp turn; owned
	// by the session. Guarded by s.mu.
	ompBackend agentbackend.Backend
	// ompSpawnMu serializes getOrStartOMPBackend (cached-check → Start → store)
	// so concurrent entries cannot start two processes or write two session ids.
	ompSpawnMu sync.Mutex

	// gooseBackend is the reusable agentbackend.Backend driving goose workspaces
	// (ACP over `goose acp`). Lazily created on the first goose turn; owned by
	// the session. Guarded by s.mu.
	gooseBackend agentbackend.Backend
	// gooseSpawnMu serializes getOrStartGooseBackend.
	gooseSpawnMu sync.Mutex

	// cursorBackend is the reusable agentbackend.Backend driving cursor
	// workspaces (ACP over `agent acp`). Lazily created on the first cursor turn;
	// owned by the session. Guarded by s.mu.
	cursorBackend agentbackend.Backend

	// dshBackend is the reusable agentbackend.Backend driving DSH workspaces
	// (ACP over `dsh --profile acp`). Lazily created on the first DSH turn and
	// replaced when its provider/fallback configuration changes or the process
	// dies; owned by the session. Guarded by s.mu.
	dshBackend agentbackend.Backend
	// dshBackendKey fingerprints the provider snapshot (protocol, providers,
	// fallback order, resolved keys) and permission profile the cached backend
	// was started with. A mismatch on the next turn means the fallback chain or
	// sandbox preset changed, so the process must restart to pick it up.
	// Guarded by s.mu.
	dshBackendKey string
	// dshStartedMode is the niuniu permission mode used at spawn time. DSH's
	// sandbox preset is launch-time configuration, so a mode change that alters
	// the resolved profile requires a restart. Guarded by s.mu.
	dshStartedMode string
	// dshProviderIDs maps a DSH route name to the env provider id behind it.
	// niuniu-p<id> routes are self-describing, but the native DeepSeek route
	// ("deepseek-official", and its "deepseek-account" fallback) is not, so
	// usage attribution and cooldown need this map. Guarded by s.mu.
	dshProviderIDs map[string]int64
	// dshSpawnMu serializes getOrStartDSHBackend. The cached-check and the
	// spawn are far apart (Start performs the ACP handshake), so without it two
	// concurrent entries could start two DSH processes for one workspace.
	dshSpawnMu sync.Mutex

	// dshTurnHook is a TEST-ONLY seam: when set, runDSHBackendTurn returns it
	// directly instead of spawning a real DSH process.
	dshTurnHook func(ctx context.Context, workDir, content, msgId string) error
	// dshBackendFactory is a TEST-ONLY seam replacing the real
	// construct+Start sequence inside getOrStartDSHBackend.
	dshBackendFactory func(ctx context.Context, workDir string) (agentbackend.Backend, error)
	// dshSignatureFn is a TEST-ONLY seam replacing the provider snapshot
	// fingerprint used to decide whether the cached backend is stale.
	dshSignatureFn func(ctx context.Context) (string, error)

	// niuniuAgentBackend is the reusable agentbackend.Backend driving
	// niuniu's own agent (ACP over `niuniu-agent acp`). Lazily created on the
	// first niuniu turn; owned by the session. Guarded by s.mu.
	niuniuAgentBackend agentbackend.Backend
	// niuniuAgentSpawnMu serializes getOrStartNiuniuAgentBackend.
	niuniuAgentSpawnMu sync.Mutex
	// niuniuAgg accumulates chunk-level text/thinking deltas for aggregated
	// persistence (broadcasts stay per-delta for live streaming). Shared by
	// the niuniu and cursor engines (both emit ACP chunk deltas). Touched
	// only by the turn event loop goroutine — no lock needed.
	niuniuAgg niuniuStreamAgg

	// Per-turn state (reset each Send)
	turnDone  chan struct{} // signaled when result event arrives
	turnMsgId string        // current message correlation ID

	// lastActivityAt is bumped by readLoop on every line received from the
	// long-lived process. Send()'s inactivity watchdog reads it to tell a
	// genuinely long turn (steady stream output) apart from a wedged/lost
	// process (no output at all): only the latter is killed. Guarded by s.mu.
	lastActivityAt time.Time
	// toolInProgressAt is the moment the agent's most recent tool_use started
	// (zero when no tool is executing). A long-running tool (build, test
	// suite) is legitimately SILENT for far longer than the turn-inactivity
	// window, so the watchdog extends its judgment while a tool is in flight —
	// see turnInactivityExceeded. Set by handleEvent (claude/codex/qwen) and
	// handleGooseEvent (omp/goose/cursor); cleared on tool_result. Guarded by
	// s.mu.
	toolInProgressAt time.Time
	// turnInactivityTimeout overrides defaultTurnInactivityTimeout when > 0
	// (tests set a tiny value; production leaves it zero). Read once per wait.
	turnInactivityTimeout time.Duration

	// stopRequested is set by Stop() and checked by SendLoop every iteration so
	// a user-initiated stop actually TERMINATES the loop. Without it, killing
	// the process merely unblocks the in-flight Send via turnDone and SendLoop —
	// seeing a non-error turn — would autohost-continue and restart the process,
	// making Stop look like a no-op. Reset to false on SendLoop entry. s.mu.
	stopRequested bool

	// intentionalStop marks kills that niuniu itself decided on — user Stop()
	// and the 30min idle reaper — as opposed to a real crash. The process
	// monitor checks it before surfacing "Agent process exited (code N):
	// <stderr>" to the chat: a deliberate kill is not an error, and broadcasting
	// the stderr remnants (e.g. the CLI's shutdown diagnostics) as an error
	// event made every intentional stop look like a system bug. The exit is
	// still slog.Warn-logged server-side, so nothing is lost for diagnosis.
	// Reset to false on spawn. s.mu.
	intentionalStop bool

	// schedulerDriven marks a SendLoop whose initial message came from the cron
	// scheduler (DeliverFromScheduler). A scheduled turn is one-shot by
	// semantics: when the loop ends cleanly, the long-lived process is reaped
	// instead of waiting for the 30min idle reaper — a schedule cadence faster
	// than idleTimeout (e.g. every 15min) resets the reaper on every turn, so
	// the process (and its --resume session) would otherwise live forever and
	// grow monotonically (memory-death on small hosts; self.niu6ai.com
	// 2026-08-23). Cleared when the loop ends so a later interactive send is
	// not misclassified. s.mu.
	schedulerDriven bool

	// Per-turn accumulators (reset each Send)
	assistantTextBlocks []string // separate text blocks split by tool calls
	lastBlockWasTool    bool     // tracks whether to start a new text block
	thinkingContent     string
	toolUseNames        map[string]string // toolUseId → toolName
	toolUseIds          map[int]string    // blockIndex → toolUseId
	toolInputBufs       map[int]string    // blockIndex → accumulated input JSON
	textBlockBufs       map[int]string    // blockIndex → accumulated text content (for inline persistence)
	textBlockMessageIDs map[int]string    // blockIndex → persisted markdown message row id
	textBlockPersisted  map[int]bool      // blockIndex set when text deltas have already been persisted
	textBlockLastFlush  map[int]time.Time // blockIndex → last mid-stream DB UPDATE time (throttle)
	textBlockSeq        int               // sequence counter for text block IDs
	hasStreamEvents     bool
	thinkingPersisted   bool
	thinkingLastFlush   time.Time // last mid-stream thinking DB UPDATE time (throttle)
	thinkingMsgID       string    // stable row id for the turn's single thinking block

	// Idle timeout
	idleTimer *time.Timer

	// Pipeline integration
	activeRunID       int64  // tracks active harness run for cost attribution
	lastPhaseComplete string // detected phase marker from text events

	// Autohost watchdog state (see autohost.go).
	//   - autohostConsec: consecutive auto-continue turns since the last
	//     externally-sourced message. Reset by SendLoop on real user input.
	//   - autohostErrorConsec: consecutive auto-recovery attempts since the
	//     last clean (non-error) turn. Reset by SendLoop when a turn ends
	//     without lastTurnError.
	autohostConsec      int
	autohostErrorConsec int
	autohostGoalHint    string
	// autohostChainTokens accumulates token usage across the current autohost
	// chain (reset with the other counters on externally-sourced input). The
	// effective completion policy's TokenBudget is compared against it on each
	// watchdog decision; the budget bounds one task, not one process. Guarded by
	// s.mu.
	autohostChainTokens int64
	// autohostAttention carries the structured question when the watchdog
	// deliberately stops into attention (rounds/token budget exhausted, a human
	// decision requested). SendLoop peeks it and finalizeSendLoopTurn clears it.
	// Guarded by s.mu.
	autohostAttention string
	// autohostScheduledWait is set true by autohostMaybeContinue when, instead of
	// stopping, it scheduled a paced resume to WAIT for pending background work.
	// SendLoop reads it to keep the workspace "running" (not needs_review) at the
	// terminal finalize. Reset at the top of each autohostMaybeContinue and by
	// autohostReset. Guarded by s.mu.
	autohostScheduledWait bool

	// Task tracking state — survives across turns, reset only on new session init.
	// All maps are written from the single line-reader goroutine (handleStreamEvent
	// / handleAssistantFallback paths), so no s.mu is needed here. Concurrent
	// callers would need to add locking.
	taskIdMap          map[string]string // claudeTaskId → agent_task_id. Populated by TaskCreate result lines and by TodoWrite when todo.id is explicit.
	taskBatchId        string            // session batch ID, generated on init
	pendingTaskCreates map[string]bool   // toolUseId set for pending TaskCreate results

	// Usage tracking — updated from stream events and result events
	lastOutputTokens int                  // from message_delta or result
	lastRateLimit    *event.RateLimitData // from rate_limit_event
	modelName        string               // from NIUNIU_MODEL env or CLI

	// Loop-scoped usage accumulators (reset at SendLoop start). Surfaced on the
	// terminal agent_done/agent_failed bus event so downstream consumers such as
	// bot automation runs can record real token usage and cost. Guarded by s.mu.
	loopCostUsd             float64
	loopInputTokens         int
	loopOutputTokens        int
	loopCacheCreationTokens int
	loopCacheReadTokens     int

	// activeProviderID is the env_providers row this session's process was
	// spawned with (the bound provider, or a same-group fallback picked by
	// sceneenv.ActiveProvider when the bound one is in cooldown). Set at spawn;
	// the 429 rate-limit detector marks THIS provider, never the fallback.
	// 0 = no bound provider (scene-only env), so nothing to mark.
	activeProviderID int64

	// restartForProviderFallback is set by the 429 detector when it kills the
	// process because a healthy same-group fallback provider is available.
	// SendLoop reads+clears it after the turn: when set, the SAME message is
	// re-run on the restarted process (which now uses the fallback env) instead
	// of failing the turn. Guarded by s.mu.
	restartForProviderFallback bool
	// providerFallbackRestarting is set alongside restartForProviderFallback to
	// tell the OLD readLoop (still draining its buffered output after the kill)
	// to stop processing lines: those lines belong to the abandoned turn, and
	// attributing them to the NEW process's provider would wrongly mark a
	// healthy fallback provider as rate-limited (e.g. marking 火山 when only
	// 百炼 was limited). Cleared when the new process spawns. Guarded by s.mu.
	providerFallbackRestarting bool
	// providerFallbackRetries counts consecutive re-runs for one message so a
	// pathological 429 loop cannot spin forever. Reset on each real user message.
	// Guarded by s.mu.
	providerFallbackRetries int

	// Auto-compaction state (see auto_compact.go). lastContextTokens is the live
	// context-window occupancy (uncached input + cache read + cache creation)
	// taken from each message_start event (one API request's prompt size) — the
	// signal the threshold heuristic reads. The result event is deliberately NOT
	// used: its usage is the turn-cumulative sum across every tool round-trip.
	// autoCompactSuppressed is set once an auto /compact has been injected
	// for the current high-water episode and re-armed only when occupancy falls
	// back below the threshold, so a no-op /compact can never loop. compactTurnActive
	// marks that the turn currently in flight is an auto-injected /compact, so the
	// autohost watchdog does not mistake the compaction summary for task completion.
	lastContextTokens     int
	autoCompactSuppressed bool
	compactTurnActive     bool
	// turnRequestCount counts message_start events (one per API request) seen
	// during the CURRENT turn. message_start still fires per request even when
	// the gateway omits usage (火山方舟 glm), so this is the divisor that
	// amortizes the result event's turn-cumulative usage into a per-request
	// occupancy estimate. Reset with the other per-turn state in Send.
	// Guarded by s.mu.
	turnRequestCount int

	// transientRetries counts automatic re-runs of the same message after
	// transient stream failures (see isTransientStreamError) within the CURRENT
	// SendLoop. Bounded by maxTransientStreamRetries so a gateway that stalls on
	// every attempt cannot loop forever; reset on every real (non-injected)
	// message and after a clean turn. Guarded by s.mu.
	transientRetries int
	// turnResultOverride is a test-only hook (nil in production): when non-nil,
	// Send short-circuits and reports the scripted (result, isError) pair.
	// Guarded by s.mu.
	turnResultOverride func() (string, bool)

	// db is the wrapped pool behind s.q, injected via AgentProxy.SetDB. Nil in
	// some test setups — batch persistence degrades to the plain s.q path.
	db *store.DB

	// topLevelAgentID 是本会话对应的 workspace_agent.id（coordinator）。
	// 0 表示未绑定。Task 8 在 session init 时填充。用于 agent_message 归属。
	topLevelAgentID int64

	// workspaceAlertSvc resolves which user IDs should receive toast
	// notifications for workspace events (agent_done). Nil disables enrichment.
	workspaceAlertSvc WorkspaceAlertResolver

	// sessionStateSvc snapshots workspace state on idle and reports drift on
	// resume. Nil = feature disabled (e.g., in tests or pre-migration servers).
	sessionStateSvc SessionStateRecorder

	// driftChecked is set true after the first Send within a (re-)resumed
	// session has consulted SessionStateRecorder for external changes. Reset
	// when the CLI emits a system/init carrying a different session_id (i.e.,
	// a fresh session began). Guarded by s.mu.
	driftChecked bool

	// lastUserMsgContent caches the most recent user-typed content so the next
	// session-end snapshot can record what the agent was last asked to do.
	// Surfaces in the resume banner ("you last asked: …"). Guarded by s.mu.
	lastUserMsgContent string

	// botContextQuery is the retrieval query for the current turn's Bot context
	// refresh (the user message, or the last user message for autohost turns).
	// Guarded by s.mu.
	botContextQuery string

	// inflight tracks in-flight background tasks for sidebar bg_tasks display.
	inflight *InflightTracker
	// parent is the owning AgentProxy; used to access the bg-task debouncer
	// without per-session pointer fanout (architect review C2).
	parent *AgentProxy

	// userID is the niuniu user that started this session (the value
	// passed to GetOrStartSession). Used by ResolveForWorkspace to derive
	// the visibility caller for spawned Claude CLI processes. The "current
	// message sender" in multi-user org workspaces may differ — this field
	// intentionally locks to *session start* identity.
	userID int64

	// permissionGate bridges codex `approval/request` notifications to niuniu
	// PermissionService. nil = auto-deny (safe default; PTY/managed niuniu
	// deployments always wire this from server.New).
	permissionGate PermissionGate

	// gitIdentity resolves the niuniu user's (name, email) for injecting
	// GIT_AUTHOR_*/GIT_COMMITTER_* into the Claude CLI subprocess env.
	// Optional; nil = inherit OS-global git config.
	gitIdentity GitIdentityResolver

	// serverSettings is the ServerSettingsReader injected from AgentProxy. The
	// autohost LLM judge that consumed it was removed; the seam is kept wired
	// (SetServerSettings) for future admin-tunable autohost settings. Nil in
	// tests/legacy construction.
	serverSettings ServerSettingsReader

	// rand is a per-session RNG seeded at construction (not shared with the
	// global rand, to avoid contention across concurrent sessions). Previously
	// drove the LLM-judge gray-rollout sampling; retained for any future
	// per-session sampling need.
	rand *rand.Rand

	// autohostChainID is allocated at the top of each SendLoop and reset on
	// defer, scoping autohost decisions to one user-initiated turn. ownerType/
	// ownerID cache the workspace's owner (used by the codex approval bridge).
	autohostChainID string
	ownerType       string
	ownerID         int64

	// budgetChecker gates each new turn on the owner's monthly token budget.
	// nil = budgets not configured; every turn is allowed.
	budgetChecker ModelBudgetChecker
}

const idleTimeout = 30 * time.Minute

// maxTransientStreamRetries bounds how many times ONE message is automatically
// re-run after a transient stream failure (stalled mid-stream, connection
// refused, watchdog kill) within a single SendLoop. These errors are network/
// gateway hiccups the CLI reports as a fatal turn error without retrying itself
// — before this, a batch_create_issues request whose large tool_use JSON made
// the gateway stall 180s landed the loop in attention and the user had to
// re-send the batch by hand, every time. Two retries ride out a flapping
// gateway; a persistent failure still reaches attention quickly.
const maxTransientStreamRetries = 2

// isTransientStreamError reports whether a failed turn's result text describes
// a retryable transport-level failure, as opposed to a genuine model/business
// error. Kept conservative: only patterns we have seen from real gateways and
// the watchdog. Rate-limit rejections (429) are deliberately excluded — they
// carry reset times and already have the provider-fallback path.
func isBotContextUpdateNotice(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), "<!-- niuniu:bot-context-update -->")
}

func isTransientStreamError(result string) bool {
	if result == "" {
		return false
	}
	for _, marker := range []string{
		"Response stalled mid-stream", // gateway stopped mid-generation; CLI gives up after ~180s
		"Unable to connect to API",    // connection refused / network down at turn start
		"agent unresponsive",          // our own inactivity-watchdog kill
		"Overloaded",                  // 529-style gateway overload
	} {
		if strings.Contains(result, marker) {
			return true
		}
	}
	return false
}

// phaseCompleteRe matches structured phase completion markers in Claude output.
var phaseCompleteRe = regexp.MustCompile(`<!--\s*PHASE:([\w-]+):COMPLETE\s*-->`)

var taskCreateResultRe = regexp.MustCompile(`Task #(\d+)`)

func NewAgentProxy(q *store.Queries, cfg *config.Config) *AgentProxy {
	p := &AgentProxy{
		sessions: make(map[int64]*WorkspaceSession),
		hub:      NewSessionHub(),
		q:        q,
		cfg:      cfg,
		stopCh:   make(chan struct{}),
	}
	go p.gcInflightLoop()
	return p
}

func (p *AgentProxy) GetOrStartSession(ctx context.Context, workspaceID int64, userID int64) (*WorkspaceSession, error) {
	if task, err := p.q.GetSession(ctx, workspaceID); err == nil && task.Kind == "terminal" {
		return nil, ErrTerminalTaskAgentDisabled
	}
	p.mu.RLock()
	existing := p.sessions[workspaceID]
	p.mu.RUnlock()
	if existing != nil {
		return existing, nil
	}

	ws, err := p.q.GetSession(ctx, workspaceID)
	if err != nil {
		return nil, err
	}

	// Resolve the owning project once per session (workspace -> issue ->
	// column -> project is 1:1) so per-turn usage rows can attribute to it
	// without a lookup each turn. An unlinked workspace resolves to 0, which
	// the aggregation reads as "no project".
	projectID := sessionProjectID(ctx, p.q, workspaceID)

	// Budget enforcement: a new session may not start once the owner has used
	// up the month's token allowance. Check() is fail-open — an internal lookup
	// failure returns Allowed=true rather than blocking work.
	p.mu.RLock()
	checker := p.budgetChecker
	p.mu.RUnlock()
	if checker != nil {
		dec, cerr := checker.Check(ctx, ws.OwnerType, ws.OwnerID, projectID)
		if cerr != nil {
			slog.Warn("agentproxy: model budget check failed (fail-open)",
				"workspaceID", workspaceID, "error", cerr)
		} else if !dec.Allowed {
			return nil, fmt.Errorf("%w: 本月已用 %d / %d tokens", ErrModelBudgetExceeded, dec.UsedTokens, dec.LimitTokens)
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.sessions[workspaceID]; s != nil {
		return s, nil
	}

	var sessionId string
	if ws.AgentSessionID.Valid {
		sessionId = ws.AgentSessionID.String
	}

	s := &WorkspaceSession{
		workspaceID:        workspaceID,
		projectID:          projectID,
		sessionId:          sessionId,
		workDir:            ws.Path,
		cliType:            normalizedCliType(ws.CliType),
		cliAdapter:         adapter.For(adapter.Type(normalizedCliType(ws.CliType))),
		status:             StatusIdle,
		hub:                p.hub,
		q:                  p.q,
		cfg:                p.cfg,
		statusHook:         p.statusHook,
		eventBus:           p.eventBus,
		notifyHub:          p.notifyHub,
		debouncer:          p.debouncer,
		isTemporary:        ws.IsTemporary == 1,
		mcpWriter:          p.mcpWriter,
		kbResolver:         p.kbResolver,
		capResolver:        p.capResolver,
		botContextResolver: p.botContextResolver,
		memoryFileWriter:   p.memoryFileWriter,
		nativeMemSyncer:    p.nativeMemSyncer,
		workspaceAlertSvc:  p.workspaceAlertSvc,
		sessionStateSvc:    p.sessionStateSvc,
		inflight:           NewInflightTracker(),
		parent:             p,
		userID:             userID,
		permissionGate:     p.permissionGate,
		serverSettings:     p.serverSettings,
		gitIdentity:        p.gitIdentity,
		rand:               rand.New(rand.NewSource(time.Now().UnixNano() ^ workspaceID)),
		ownerType:          ws.OwnerType,
		ownerID:            ws.OwnerID,
		budgetChecker:      p.budgetChecker,
		autohostChainID:    "", // allocated per SendLoop run (T1.8)
	}
	p.sessions[workspaceID] = s
	// Bind to the top-level workspace_agents row up front so that even messages
	// sent before the first system/init event are attributed correctly. If
	// sessionId is empty (fresh session), this falls back to the first
	// non-subagent row in the workspace; init will rebind once the CLI emits it.
	s.rebindTopLevelAgent(ctx)

	// Set session user identity (only when a real user initiated the session).
	// userID is 0 when the session is started by an autonomous caller — e.g.
	// scheduler.go and the gate/floor-gate paths pass 0.
	if userID > 0 {
		if err := p.q.UpdateSessionSessionUser(ctx, store.UpdateSessionSessionUserParams{
			CurrentSessionUserID: sql.NullInt64{Int64: userID, Valid: true},
			ID:                   workspaceID,
		}); err != nil {
			slog.Warn("set current_session_user_id for proxy session", "error", err, "workspaceID", workspaceID)
		}
	}
	// Always issue an MCP session token when the session manager is wired,
	// regardless of userID. Harness- and scheduler-started agents need a
	// token to call back into /mcp/* (those endpoints are gated by Bearer
	// auth — without the token every blackboard / phase / inbox call comes
	// back 401 and the run is functionally broken). Token validation only
	// resolves to a workspaceID; userID is read separately by MCPTokenAuth
	// from current_session_user_id and stays 0 for autonomous starts (the
	// /mcp/* routes don't enforce per-user authorization in personal mode).
	if p.mcpSessions != nil {
		if rawToken, err := p.mcpSessions.Create(ctx, workspaceID, 24*time.Hour); err != nil {
			slog.Warn("create MCP session token for proxy session", "error", err, "workspaceID", workspaceID)
		} else {
			s.setMCPToken(rawToken)
		}
	}

	return s, nil
}

// mcpToken returns the current raw MCP session token. Guarded because
// ensureMCPToken can rotate it while a backend spawn reads it.
func (s *WorkspaceSession) mcpToken() string {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	return s.sessionToken
}

func (s *WorkspaceSession) setMCPToken(raw string) {
	s.tokenMu.Lock()
	s.sessionToken = raw
	s.tokenMu.Unlock()
}

// ensureMCPToken validates the session token and issues a fresh one when it was
// revoked or expired (the agent's config still carries the dead token until the
// next spawn rewrites it). Returns true when it rotated — the caller must
// recycle any already-running long-lived backend so it re-reads the config.
func (s *WorkspaceSession) ensureMCPToken(ctx context.Context) bool {
	p := s.parent
	if p == nil {
		return false
	}
	mgr := p.mcpSessions
	if mgr == nil {
		return false
	}
	if current := s.mcpToken(); current != "" {
		if wsID, err := mgr.Validate(ctx, current); err == nil && wsID == s.workspaceID {
			return false
		}
		slog.Warn("agentproxy: MCP session token invalid; issuing a fresh one",
			"workspaceID", s.workspaceID)
	}
	raw, err := mgr.Create(ctx, s.workspaceID, 24*time.Hour)
	if err != nil {
		slog.Warn("agentproxy: rotate MCP session token failed",
			"workspaceID", s.workspaceID, "error", err)
		return false
	}
	s.setMCPToken(raw)
	return true
}

func (p *AgentProxy) GetSession(workspaceID int64) *WorkspaceSession {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sessions[workspaceID]
}

// LiveWorkspaceIDs returns the workspace IDs with a live proxy session. A proxy
// session persists across per-turn subprocess spawns (agent_status flips to
// "idle" between turns while the session stays alive), so this in-memory map —
// not the DB status — is the correct liveness signal for the server's MCP-token
// heartbeat, which keeps live workspaces' session tokens from expiring during
// idle 停留 gaps.
func (p *AgentProxy) LiveWorkspaceIDs() []int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]int64, 0, len(p.sessions))
	for wsID := range p.sessions {
		out = append(out, wsID)
	}
	return out
}

// effectiveGitUserID resolves the niuniu user whose git identity should author
// commits for the CURRENT turn. It must NOT use the session's frozen s.userID
// alone: the interactive chat path reaches the proxy via Deliver(userID=0), so
// s.userID is 0 (injection silently dropped), and on a shared workspace it locks
// to whoever *started* the session — so every member's commits got misattributed
// to the starter ("团队版 git 作者署名串了"). The real sender of each turn is
// written to workspaces.current_session_user_id by SetSessionUser before every
// Deliver, so that column is the authoritative per-turn author. Resolution order:
//  1. current_session_user_id — the user who sent this turn
//  2. s.userID — an explicit non-zero start (PTY / GetOrStartSession)
//  3. workspace owner when owner_type=user — stable per-workspace fallback
//
// Returns 0 when none apply (autonomous run on an org-owned workspace with no
// recorded sender) → the caller skips injection and git uses OS-global config.
func (s *WorkspaceSession) effectiveGitUserID(ctx context.Context) int64 {
	if ws, err := s.q.GetSession(ctx, s.workspaceID); err == nil {
		if ws.CurrentSessionUserID.Valid && ws.CurrentSessionUserID.Int64 > 0 {
			return ws.CurrentSessionUserID.Int64
		}
	}
	if s.userID > 0 {
		return s.userID
	}
	if s.ownerType == "user" && s.ownerID > 0 {
		return s.ownerID
	}
	return 0
}

// resolveGitAuthorEnv returns the GIT_AUTHOR name/email to inject into a spawn,
// after first pinning per-repository signatures into each worktree's local git
// config.
//
// Returns ("", "") in two distinct cases, both meaning "inject nothing":
//   - no identity to apply (no acting user / resolver unwired / lookup failed)
//   - a per-repository override IS in play, and was written to local config;
//     injecting env vars now would override those pins, since env beats local
//     config and one process-wide pair cannot vary per repo
func (s *WorkspaceSession) resolveGitAuthorEnv(ctx context.Context) (name, email string) {
	gitUID := s.effectiveGitUserID(ctx)
	if s.gitIdentity == nil || gitUID <= 0 {
		return "", ""
	}
	pinned, err := s.gitIdentity.SyncWorktreeIdentities(ctx, s.q, s.workspaceID, gitUID)
	if err != nil {
		slog.Warn("agentproxy: sync worktree git identities failed",
			"workspaceID", s.workspaceID, "userID", gitUID, "err", err)
	}
	if pinned {
		// Per-repo config is authoritative for this workspace; stay out of its way.
		return "", ""
	}
	n, e, err := s.gitIdentity.ResolveConfiguredNameEmail(ctx, gitUID)
	if err != nil {
		slog.Warn("agentproxy: resolve git identity failed; spawn without GIT_AUTHOR_*",
			"workspaceID", s.workspaceID, "userID", gitUID, "err", err)
		return "", ""
	}
	if n == "" || e == "" {
		return "", ""
	}
	return n, e
}

// SetSessionUser records the authenticated, interacting user as the workspace's
// current session user. Interactive chat sends reach the proxy through
// Deliver(userID=0) (and GetOrStartSession early-returns an existing session
// without touching the identity), so without this an interactively-started
// session keeps current_session_user_id = NULL. MCPTokenAuth then can't resolve
// auth_user_id on org-owned workspaces whose created_by is also unset, and every
// credential-scoped MCP tool (/mcp/external-*, /mcp/data-proxy, /mcp/dashboards)
// 401s — exactly the "team-edition external data source 401" failure.
//
// Mirrors the PTY path (service/agent.go), which already sets this at start.
// No-op for userID <= 0 so autonomous callers (scheduler / autohost / gate)
// never overwrite a real identity with 0.
func (p *AgentProxy) SetSessionUser(ctx context.Context, workspaceID, userID int64) {
	if userID <= 0 {
		return
	}
	if err := p.q.UpdateSessionSessionUser(ctx, store.UpdateSessionSessionUserParams{
		CurrentSessionUserID: sql.NullInt64{Int64: userID, Valid: true},
		ID:                   workspaceID,
	}); err != nil {
		slog.Warn("set current_session_user_id for interactive send", "error", err, "workspaceID", workspaceID)
	}
}

// Deliver sends content to the workspace agent. If the session is currently
// running, the message is queued via workspace_queue and (true, queueID, nil)
// is returned. If the session is idle a SendLoop is started and (false, 0, nil)
// is returned. Callers that need neither value may ignore the returns.
func (p *AgentProxy) Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (queued bool, queueID int64, err error) {
	if workDir == "" || content == "" {
		return
	}
	if r := p.remoteExec(); r != nil && r.HandlesWorkspace(ctx, workspaceID) {
		return r.Deliver(ctx, workspaceID, workDir, content, attachments)
	}
	sess, err := p.GetOrStartSession(ctx, workspaceID, 0)
	if err != nil || sess == nil {
		err = fmt.Errorf("agent session unavailable: %w", err)
		slog.Warn("deliver: agent session unavailable", "workspaceID", workspaceID, "error", err)
		return
	}
	queued, queueID, err = sess.Enqueue(ctx, content, attachments)
	if err != nil {
		slog.Warn("deliver: enqueue failed", "workspaceID", workspaceID, "error", err)
		return
	}
	if queued {
		slog.Info("deliver: message queued (session running)", "workspaceID", workspaceID)
		return
	}
	go sess.SendLoop(context.Background(), workDir, content, attachments)
	slog.Info("deliver: started send loop", "workspaceID", workspaceID)
	return
}

// DeliverFromScheduler is Deliver for scheduler-triggered messages: identical
// queueing semantics, but a loop it starts is one-shot — when the turn ends
// cleanly (queue empty, no autohost continue, no resume pending) the long-lived
// process is reaped instead of lingering for the 30min idle reaper. A schedule
// cadence faster than idleTimeout resets that reaper on every turn, so without
// this the scheduled agent's process (and its --resume session) lives forever
// and grows monotonically — the self.niu6ai.com swap-death incident.
// If the session is BUSY (an interactive loop is running), the message queues
// behind it exactly like Deliver — the flag is not set, the user's loop keeps
// its keep-warm semantics.
func (p *AgentProxy) DeliverFromScheduler(ctx context.Context, workspaceID int64, workDir, content, attachments string) (queued bool, queueID int64, err error) {
	if workDir == "" || content == "" {
		return
	}
	if r := p.remoteExec(); r != nil && r.HandlesWorkspace(ctx, workspaceID) {
		return r.Deliver(ctx, workspaceID, workDir, content, attachments)
	}
	sess, err := p.GetOrStartSession(ctx, workspaceID, 0)
	if err != nil || sess == nil {
		err = fmt.Errorf("agent session unavailable: %w", err)
		slog.Warn("deliver(scheduler): agent session unavailable", "workspaceID", workspaceID, "error", err)
		return
	}
	queued, queueID, err = sess.Enqueue(ctx, content, attachments)
	if err != nil {
		slog.Warn("deliver(scheduler): enqueue failed", "workspaceID", workspaceID, "error", err)
		return
	}
	if queued {
		slog.Info("deliver(scheduler): message queued (session running)", "workspaceID", workspaceID)
		return
	}
	// Idle — this loop belongs to the scheduler. Mark BEFORE starting the loop
	// so finalizeSendLoopTurn (its terminal path) reliably sees the flag.
	sess.mu.Lock()
	sess.schedulerDriven = true
	sess.mu.Unlock()
	go sess.SendLoop(context.Background(), workDir, content, attachments)
	slog.Info("deliver(scheduler): started one-shot send loop (process reaped at clean end)", "workspaceID", workspaceID)
	return
}

// PrepareUserSend opens the Enqueue gate for a genuine manual user send when the
// workspace only LOOKS idle but a scheduled autohost resume / pending wakeup is
// still holding the queue closed. Call it from the manual send path BEFORE
// Deliver so the message starts a fresh loop immediately instead of silently
// queueing until the scheduled resume fires. Must NOT be called from the
// scheduler resume / dispatch paths (those legitimately queue behind a wait).
// No-op when no session exists or a live loop is running.
// See WorkspaceSession.userTakeoverClearWait.
func (p *AgentProxy) PrepareUserSend(ctx context.Context, workspaceID int64) {
	sess := p.GetSession(workspaceID)
	if sess == nil {
		return
	}
	sess.userTakeoverClearWait(ctx)
}

// RemoveSession stops and removes the session for a workspace, freeing all
// associated resources (process, replay buffer, SSE subscribers).
// Safe to call even if no session exists.
func (p *AgentProxy) RemoveSession(ctx context.Context, workspaceID int64) {
	p.mu.Lock()
	session := p.sessions[workspaceID]
	delete(p.sessions, workspaceID)
	p.mu.Unlock()

	if session != nil {
		session.killProcess()
		// Clean up generated .mcp.json to avoid stale configs
		if session.workDir != "" {
			os.Remove(filepath.Join(session.workDir, ".mcp.json"))
		}
		if session.inflight != nil {
			session.inflight.Clear()
		}
	}

	// Clear session user identity and revoke MCP token
	if err := p.q.UpdateSessionSessionUser(ctx, store.UpdateSessionSessionUserParams{
		CurrentSessionUserID: sql.NullInt64{Valid: false},
		ID:                   workspaceID,
	}); err != nil {
		slog.Warn("clear current_session_user_id on remove session", "error", err, "workspaceID", workspaceID)
	}
	if p.mcpSessions != nil {
		if err := p.mcpSessions.Revoke(ctx, workspaceID); err != nil {
			slog.Warn("revoke MCP session on remove session", "error", err, "workspaceID", workspaceID)
		}
	}

	p.hub.RemoveWorkspace(workspaceID)
}

func (p *AgentProxy) GetHub() *SessionHub                          { return p.hub }
func (p *AgentProxy) Q() *store.Queries                            { return p.q }
func (p *AgentProxy) SetStatusHook(h StatusTransitioner)           { p.statusHook = h }
func (p *AgentProxy) SetEventBus(bus *event.Bus)                   { p.eventBus = bus }
func (p *AgentProxy) SetMCPWriter(w MCPConfigWriter)               { p.mcpWriter = w }
func (p *AgentProxy) SetKBResolver(r KBDatasetResolver)            { p.kbResolver = r }
func (p *AgentProxy) SetCapabilityResolver(r CapabilityResolver)   { p.capResolver = r }
func (p *AgentProxy) SetBotContextResolver(r BotContextResolver)   { p.botContextResolver = r }
func (p *AgentProxy) SetMemoryFileWriter(svc MemoryFileWriter)     { p.memoryFileWriter = svc }
func (p *AgentProxy) SetNativeMemorySyncer(svc NativeMemorySyncer) { p.nativeMemSyncer = svc }
func (p *AgentProxy) SetWorkspaceProvenanceRecorder(r WorkspaceProvenanceRecorder) {
	p.mu.Lock()
	p.provenanceRecorder = r
	p.mu.Unlock()
}
func (p *AgentProxy) RecordWorkspaceProvenance(ctx context.Context, workspaceID int64, sourceType, sourceRef string) error {
	p.mu.RLock()
	r := p.provenanceRecorder
	p.mu.RUnlock()
	if r == nil {
		return nil
	}
	return r.RecordWorkspaceProvenance(ctx, workspaceID, sourceType, sourceRef)
}
func (p *AgentProxy) SetNotifyHub(hub *notify.NotificationHub) {
	p.notifyHub = hub
	p.debouncer = notify.NewDebouncer(hub, 500*time.Millisecond)
	p.bgDebouncer = notify.NewBgTaskDebouncer(200*time.Millisecond, hub.Broadcast)
}

// SetMCPSessionService wires the MCP session service for token lifecycle management.
func (p *AgentProxy) SetMCPSessionService(svc MCPSessionManager) {
	p.mcpSessions = svc
}

// SetServerSettings wires the admin-tunable K/V settings reader. Safe to call
// any time; back-fills already-live sessions. Sessions may read
// s.serverSettings without holding p.mu, so back-fill under each session's own
// mutex to avoid a data race.
func (p *AgentProxy) SetServerSettings(r ServerSettingsReader) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.serverSettings = r
	for _, s := range p.sessions {
		s.mu.Lock()
		s.serverSettings = r
		s.mu.Unlock()
	}
}

// SetWorkspaceAlertResolver wires the service that computes should_alert_user_ids
// for workspace toast events (agent_done). Called by server.New after both
// AgentProxy and SessionService are constructed.
//
// CONCURRENCY CONTRACT: this setter must be called during boot, before any
// agent sessions start. Reads of WorkspaceSession.workspaceAlertSvc occur
// from the line-reader goroutine without holding p.mu — safe only because
// the field is set exactly once at startup and never mutated again. If a
// future caller wants to swap the resolver post-boot, wrap session-side
// reads in s.mu first.
func (p *AgentProxy) SetWorkspaceAlertResolver(svc WorkspaceAlertResolver) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workspaceAlertSvc = svc
	for _, s := range p.sessions {
		s.workspaceAlertSvc = svc
	}
}

// emitBgTask routes a workspace bg-task change through the debouncer. Called
// by WorkspaceSession after tracker mutations. The resolveOwner closure is
// invoked at fire time, so SQL lookups are bounded by the 200ms debounce.
func (p *AgentProxy) emitBgTask(workspaceID int64, resolveOwner func() (string, int64, bool)) {
	if p.bgDebouncer == nil {
		return
	}
	p.bgDebouncer.Notify(workspaceID, resolveOwner)
}

func (s *WorkspaceSession) Status() SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *WorkspaceSession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionId
}

func (s *WorkspaceSession) WorkDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workDir
}

// resolveAgentID returns the workspace_agent_id that should own the resulting
// agent_message row — the session's top-level agent.
func (s *WorkspaceSession) resolveAgentID(parentToolUseId string) int64 {
	return s.topLevelAgentID
}

// rebindTopLevelAgent is retained as a no-op after the workspace_agents table
// was decommissioned (team_dispatch / multi-agent orchestration removed). There
// is no longer a per-agent row to bind to, so s.topLevelAgentID stays 0 and
// messages are attributed at the workspace grain. Kept as a method so the call
// sites in the session lifecycle remain stable.
func (s *WorkspaceSession) rebindTopLevelAgent(ctx context.Context) {
	_ = ctx
}

// ClaudeStatus holds computed usage data for the /claude-status API.
// Mirrors the JSON schema from Claude Code's statusline API.
type ClaudeStatus struct {
	Model         *ClaudeStatusModel      `json:"model,omitempty"`
	ContextWindow *ClaudeStatusCtx        `json:"context_window,omitempty"`
	Cost          *ClaudeStatusCost       `json:"cost,omitempty"`
	RateLimits    *ClaudeStatusRateLimits `json:"rate_limits,omitempty"`
}

type ClaudeStatusModel struct {
	DisplayName string `json:"display_name"`
}

type ClaudeStatusCtx struct {
	UsedPercentage float64 `json:"used_percentage"`
	InputTokens    int     `json:"input_tokens"`
	MaxTokens      int     `json:"max_tokens"`
	// CompactionMode is "auto" when this engine compacts itself (native
	// /compact injected by the proxy), "manual" otherwise.
	CompactionMode string `json:"compaction_mode,omitempty"`
	// WarningLevel is "" | "warning" (>=70%) | "critical" (>=85%) and is only
	// set for manual engines — automatic ones already act on the pressure.
	WarningLevel string `json:"warning_level,omitempty"`
}

type ClaudeStatusCost struct {
	TotalCostUSD float64 `json:"total_cost_usd"`
}

type ClaudeStatusRateLimits struct {
	FiveHour *ClaudeStatusRateWindow `json:"five_hour,omitempty"`
}

type ClaudeStatusRateWindow struct {
	Status   string `json:"status"`              // "allowed", "allowed_warning", "rejected"
	ResetsAt int64  `json:"resets_at,omitempty"` // unix timestamp (seconds)
	Overage  string `json:"overage_status,omitempty"`
}

// contextWindowSize returns the max context tokens for a given model name, 0
// when unknown. Substring matching (not exact) so vendor suffixes / snapshot
// dates still hit. Order matters: check vendor-specific patterns before the
// generic Claude family, and check [1m]-style long-window markers first within
// a vendor. Curated from each platform's docs / LiteLLM's
// model_prices_and_context_window.json — extend as new models ship.
func contextWindowSize(model string) int {
	m := strings.ToLower(model)
	switch {
	// Explicit long-window marker wins (e.g. deepseek-v4-pro[1m], glm-5.1[1m]).
	case strings.Contains(m, "[1m]"), strings.HasSuffix(m, "-1m"):
		return 1_000_000
	// Claude family: 200K base (extended-window models carry the 1M marker above).
	case strings.Contains(m, "haiku"), strings.Contains(m, "sonnet"), strings.Contains(m, "opus"),
		strings.Contains(m, "claude"):
		return 200_000
	// DeepSeek: 128K base (V3.x/R1).
	case strings.Contains(m, "deepseek"):
		return 128_000
	// Qwen / 通义: 262K (4x of 65,536).
	case strings.Contains(m, "qwen"), strings.Contains(m, "qwq"):
		return 262_144
	// Kimi / Moonshot: 262K.
	case strings.Contains(m, "kimi"), strings.Contains(m, "moonshot"):
		return 262_144
	// GLM / 智谱: GLM-5.x ships a 1M window (user-verified on 火山方舟
	// glm-5.2); GLM-4.x stays 200K.
	case strings.Contains(m, "glm-5"), strings.Contains(m, "glm5"):
		return 1_000_000
	case strings.Contains(m, "glm"), strings.Contains(m, "chatglm"):
		return 200_000
	// MiniMax M-series: 1M.
	case strings.Contains(m, "minimax"):
		return 1_000_000
	// GPT / OpenAI: GPT-5 family 400K, GPT-4.x 128K.
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "gpt5"):
		return 400_000
	case strings.Contains(m, "gpt-4"), strings.Contains(m, "gpt4"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 128_000
	// Gemma / Gemini: 1M / 2M — default to 1M.
	case strings.Contains(m, "gemini"), strings.Contains(m, "gemma"):
		return 1_000_000
	default:
		return 0
	}
}

// GetClaudeStatus returns usage data computed from in-memory stream events + DB costs.
func (s *WorkspaceSession) GetClaudeStatus(ctx context.Context) *ClaudeStatus {
	s.mu.Lock()
	occupancy := s.lastContextTokens
	rl := s.lastRateLimit
	model := s.modelName
	s.mu.Unlock()

	status := &ClaudeStatus{}

	// Model
	if model != "" {
		status.Model = &ClaudeStatusModel{DisplayName: model}
	}

	// Context window: the displayed percentage reflects the live occupancy
	// (uncached input + cache read + cache creation), the SAME signal that drives
	// auto-compaction (see lastContextTokens). Using input_tokens alone under-reports
	// drastically for cached conversations — the replayed history sits in cache_read,
	// so the pill would read a few percent while compaction fired at 70%.
	//
	// The denominator is the workspace-configured budget (autoCompactBudget, env
	// NIUNIU_AUTO_COMPACT_BUDGET), NOT the model's physical window — so the pill and
	// the auto-compaction trigger measure occupancy against the exact same budget.
	// If a user sets the budget to 1000k, the pill reads 70% precisely when
	// compaction fires at 70%. With no override, autoCompactBudget returns its
	// own default (autoCompactDefaultBudget, 1M).
	maxTokens := s.autoCompactBudget(ctx)
	mode := s.compactionMode(ctx)
	if occupancy > 0 {
		pct := float64(occupancy) / float64(maxTokens) * 100
		if pct > 100 {
			pct = 100
		}
		warning := ""
		if mode == "manual" {
			warning = compactionWarningLevel(pct)
		}
		status.ContextWindow = &ClaudeStatusCtx{
			UsedPercentage: pct,
			InputTokens:    occupancy,
			MaxTokens:      maxTokens,
			CompactionMode: mode,
			WarningLevel:   warning,
		}
	} else {
		// Always return context window info with max_tokens so frontend knows the limit
		status.ContextWindow = &ClaudeStatusCtx{
			MaxTokens:      maxTokens,
			CompactionMode: mode,
		}
	}

	// Cumulative cost from DB
	costs, err := s.q.ListSessionCosts(ctx, s.workspaceID)
	if err == nil {
		var total float64
		for _, c := range costs {
			total += c.CostUsd
		}
		if total > 0 {
			status.Cost = &ClaudeStatusCost{TotalCostUSD: total}
		}
	}

	// Rate limits from rate_limit_event. Dropped when the window has already
	// elapsed (see rateWindowOrNilIfStale) so we never surface a stale, past
	// reset time that no longer matches the live CLI.
	if w := rateWindowOrNilIfStale(rl, time.Now()); w != nil {
		status.RateLimits = &ClaudeStatusRateLimits{FiveHour: w}
	}

	return status
}

// rateWindowOrNilIfStale converts the last observed rate_limit_event into the
// status DTO, returning nil when it should not be surfaced. We only refresh
// s.lastRateLimit when a new event streams in, so a captured reset can outlive
// its window; once `now` passes ResetsAt the limit no longer applies and the
// stale time would mislead the pill. Mirrors the staleness filter in
// claude_usage.go (rateLimitFor). A zero ResetsAt means the event carried no
// reset — we keep the status (can't judge staleness, and an in-progress warning
// without a time is still meaningful).
func rateWindowOrNilIfStale(rl *event.RateLimitData, now time.Time) *ClaudeStatusRateWindow {
	if rl == nil || rl.Status == "" {
		return nil
	}
	if rl.ResetsAt > 0 && time.Unix(rl.ResetsAt, 0).Before(now) {
		return nil
	}
	return &ClaudeStatusRateWindow{
		Status:   rl.Status,
		ResetsAt: rl.ResetsAt,
		Overage:  rl.Overage,
	}
}

// Enqueue adds a message to the DB queue if the session is busy.
// Returns (true, queueID, nil) if queued, (false, 0, nil) if session is idle.
func (s *WorkspaceSession) Enqueue(ctx context.Context, content, attachmentsJSON string) (bool, int64, error) {
	// The busy gate mirrors finalizeSendLoopTurn's "keep the workspace running"
	// decision, NOT just the live SendLoop. A workspace can have no live loop
	// (s.running=false) yet still be "running" from the user's POV (persisted
	// agent_status='running', the badge the UI shows) because a resume is already
	// scheduled to re-drive it: an autohost paced bg-wait (autohostScheduledWait)
	// or a pending future agent wakeup. In both cases the scheduled resume
	// re-enters SendLoop via proxy.Deliver (scheduler.trigger -> Deliver), which
	// drains the queue, so queuing here is safe (the message is never stranded).
	//
	// Without this, a message landing in that window — a drag-into-instruct
	// dispatch (DispatchInstructColumn -> sendKickoff -> Deliver) OR a manual send
	// (SendMessage -> Deliver), both of which funnel through here — bypasses the
	// queue and spawns a SECOND SendLoop that races the scheduled resume (the
	// double-loop guard then drops one, losing either the message or the resume).
	// Hold queueGateMu across the busy-check and insert: the loop's terminal
	// transition also takes this mutex, so once it clears running (and sees an
	// empty queue) no in-flight Enqueue can still insert behind its back.
	s.queueGateMu.Lock()
	defer s.queueGateMu.Unlock()
	s.mu.Lock()
	busy := s.running || s.autohostScheduledWait
	wsID := s.workspaceID
	s.mu.Unlock()
	if !busy && !s.hasPendingFutureWakeup() {
		return false, 0, nil
	}
	// DB calls outside s.mu — queueGateMu holds the busy gate closed.
	maxPos, err := s.q.GetMaxSessionQueuePosition(ctx, wsID)
	if err != nil {
		return false, 0, fmt.Errorf("get max queue position: %w", err)
	}
	item, err := s.q.CreateSessionSessionQueueItem(ctx, store.CreateSessionSessionQueueItemParams{
		SessionID:   wsID,
		Content:     content,
		Position:    maxPos + 1000,
		Source:      "user",
		Attachments: sql.NullString{String: attachmentsJSON, Valid: attachmentsJSON != ""},
	})
	if err != nil {
		return false, 0, fmt.Errorf("create queue item: %w", err)
	}
	slog.Info("agent enqueue: message queued to DB", "workspaceID", wsID, "queueId", item.ID)
	s.hub.Broadcast(wsID, NewOutputEvent(event.EventQueueUpdate, "", "", "system", wsID))
	return true, item.ID, nil
}

// SetActiveRunID sets the active run ID for tracking purposes.
func (s *WorkspaceSession) SetActiveRunID(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeRunID = id
}

// ActiveRunID returns the active run ID.
func (s *WorkspaceSession) ActiveRunID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRunID
}

// BgTasks returns a snapshot of in-flight background tasks for this session.
// Safe to call concurrently. Returns empty slice when nothing is in flight.
func (s *WorkspaceSession) BgTasks() []BgTask {
	if s.inflight == nil {
		return nil
	}
	return s.inflight.Snapshot()
}

// cliProcessPid returns the OS PID of the live CLI process (claude/codex), or
// 0 if the process is not running. Read under procMu since cmd is mutated by
// start/kill paths in that lock's scope. Used by the bg-task GC probe — a
// non-positive return tells the probe to skip cleanly.
func (s *WorkspaceSession) cliProcessPid() int32 {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	if !s.alive || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	pid := s.cmd.Process.Pid
	if pid <= 0 {
		return 0
	}
	return int32(pid)
}

// hasPendingFutureWakeup returns true iff inflight contains at least one
// ScheduleWakeup whose ScheduledFor is in the future. Used by
// finalizeSendLoopTurn to defer the needs_review transition when the agent
// is about to be auto-resumed by a wakeup. Bash[bg] and Subagent kinds do
// not auto-resume the main agent loop, so they are intentionally ignored.
func (s *WorkspaceSession) hasPendingFutureWakeup() bool {
	if s.inflight == nil {
		return false
	}
	now := time.Now()
	for _, t := range s.inflight.Snapshot() {
		if t.Kind == BgTaskWakeup && t.ScheduledFor.After(now) {
			return true
		}
	}
	return false
}

// clearPendingWakeups drops every pending future ScheduleWakeup from the inflight
// tracker. Called on a user-initiated Stop: an explicit interrupt is a full stop,
// so the agent's "check back later" timer must not keep holding the Enqueue gate
// closed (Enqueue queues while hasPendingFutureWakeup()). Without this, a manual
// send right after Stop would re-queue behind the stale wakeup and sit idle until
// that wakeup fires — exactly the "message only queues, can't interrupt" trap.
// The user is taking over now, so the planned self-wakeup is moot.
func (s *WorkspaceSession) clearPendingWakeups() {
	if s.inflight == nil {
		return
	}
	now := time.Now()
	for _, t := range s.inflight.Snapshot() {
		if t.Kind == BgTaskWakeup && t.ScheduledFor.After(now) {
			s.inflight.Remove(t.ToolUseID)
		}
	}
}

// userTakeoverClearWait opens the Enqueue gate for a genuine manual user send on
// a workspace that only LOOKS idle. After an autohost paced bg-wait
// (autohostScheduledWait) or an agent ScheduleWakeup, the live SendLoop returns
// and the session broadcasts EventIdle (so the chat input unlocks and the badge
// reads "idle"), yet the gate stays closed — autohostScheduledWait / a pending
// future wakeup keeps Enqueue queueing — and a one-shot resume schedule is queued
// to re-drive the loop later. The result the user sees: "workspace is idle but my
// message just queues and won't run now." A user actively sending is an explicit
// "take over" (same semantics as Stop): clear the gate-holding state, drop the
// pending wakeup, and cancel the queued auto-resume so this send starts a fresh
// SendLoop immediately instead of stranding behind the scheduled resume.
//
// Returns false (no-op) when a live loop is running — queueing behind it is
// correct — or when the gate was already open (truly idle). Mirrors Stop's
// clearPendingWakeups, additionally covering the autohostScheduledWait branch
// that Stop does NOT clear.
func (s *WorkspaceSession) userTakeoverClearWait(ctx context.Context) bool {
	s.mu.Lock()
	if s.running {
		// A SendLoop is live: the message must queue behind it. Do not touch the
		// wait flags — clearing autohostScheduledWait here would let finalize flip
		// the workspace out of "running" mid-chain.
		s.mu.Unlock()
		return false
	}
	hadWait := s.autohostScheduledWait
	s.autohostScheduledWait = false
	s.mu.Unlock()

	hadWakeup := s.hasPendingFutureWakeup()
	s.clearPendingWakeups()
	if !hadWait && !hadWakeup {
		// Gate was already open — a normal idle send. Nothing was holding it.
		return false
	}
	// Cancel the one-shot resume so it can't double-drive the loop after the
	// user's own send starts. nil scheduler (tests / legacy) = nothing to cancel.
	if s.parent != nil {
		s.parent.mu.RLock()
		sched := s.parent.rateLimitSched
		s.parent.mu.RUnlock()
		if sched != nil {
			sched.CancelAutoResume(ctx, s.workspaceID)
		}
	}
	slog.Info("user takeover: cleared scheduled wait/wakeup + cancelled auto-resume so manual send runs now",
		"workspaceID", s.workspaceID, "hadWait", hadWait, "hadWakeup", hadWakeup)
	return true
}

// hasPendingBgWork reports whether the workspace has any live background task in
// flight: a Bash[bg] shell, a Subagent (Task), or a future ScheduleWakeup. This
// is the "task is not really done" signal for autohost: while bg work is
// pending, the watchdog must not let the continue-budget force a stop (it would
// abandon an in-progress build/subagent), and finalizeSendLoopTurn must not flip
// the workspace out of "running". Liveness is kept honest elsewhere: the
// gcInflightLoop process-tree probe clears dead Bash shells, and GCStale sweeps
// expired wakeups / zombie subagents — so a stuck entry self-clears within
// bounds and the normal budget gate resumes.
func (s *WorkspaceSession) hasPendingBgWork() bool {
	if s.inflight == nil {
		return false
	}
	now := time.Now()
	for _, t := range s.inflight.Snapshot() {
		switch t.Kind {
		case BgTaskBash, BgTaskSubagent:
			return true
		case BgTaskWakeup:
			if t.ScheduledFor.After(now) {
				return true
			}
		}
	}
	return false
}

// soonestFutureWakeupTime returns the earliest ScheduledFor among future
// wakeups, so the autohost bg-wait resume can be paced to the cadence the agent
// itself chose. ok=false when there is no future wakeup.
func (s *WorkspaceSession) soonestFutureWakeupTime() (time.Time, bool) {
	if s.inflight == nil {
		return time.Time{}, false
	}
	now := time.Now()
	var soonest time.Time
	found := false
	for _, t := range s.inflight.Snapshot() {
		if t.Kind == BgTaskWakeup && t.ScheduledFor.After(now) {
			if !found || t.ScheduledFor.Before(soonest) {
				soonest = t.ScheduledFor
				found = true
			}
		}
	}
	return soonest, found
}

// scheduleBgWaitResume asks the auto-resume scheduler to re-enter this workspace
// later (sending the autohost continue prompt) so the watchdog can keep waiting
// for in-flight background work WITHOUT busy-continuing. Resume time = the
// agent's soonest future wakeup, else now + autohostBgPollInterval. Returns false
// when no scheduler is wired (tests / legacy) — the caller then falls back to the
// normal budget stop so the loop stays bounded. On success it sets
// autohostScheduledWait so finalizeSendLoopTurn keeps the workspace "running".
func (s *WorkspaceSession) scheduleBgWaitResume(ctx context.Context) bool {
	if s.parent == nil || s.isTemporary {
		return false
	}
	s.parent.mu.RLock()
	sched := s.parent.rateLimitSched
	s.parent.mu.RUnlock()
	if sched == nil {
		return false
	}
	runAt, ok := s.soonestFutureWakeupTime()
	if !ok {
		runAt = time.Now().Add(autohostBgPollInterval)
	}
	// Floor the resume far enough out that THIS SendLoop has unwound to idle
	// before it fires — otherwise the scheduler's trigger() sees StatusRunning,
	// skips the one-shot resume, and (since finalize keeps us running) the
	// workspace would be stranded. The agent's own near-term wakeup cadence is
	// clamped up to this floor.
	if min := time.Now().Add(autohostMinResumeDelay); runAt.Before(min) {
		runAt = min
	}
	if !sched.OnAutohostWait(ctx, s.workspaceID, runAt.Unix(), s.readAutohostContinuePrompt(ctx)) {
		// Scheduling failed — don't keep the workspace running with no resume.
		// Let the caller fall back to the normal bounded stop.
		return false
	}
	s.mu.Lock()
	s.autohostScheduledWait = true
	s.mu.Unlock()
	s.emitAutohostSystemInfo(ctx, autohostBgWaitMsg)
	slog.Info("autohost: bg work pending at budget — scheduled paced resume instead of stopping",
		"workspace_id", s.workspaceID, "resume_at", runAt)
	return true
}

// recordBgTaskUse adds an in-flight entry when a Bash[bg]/Task/ScheduleWakeup
// tool_use completes (input is fully buffered). KillBash takes the inverse
// path: it does not add an entry, it removes the bash entry whose BashID
// matches the kill target. Called from handleStreamEvent.
func (s *WorkspaceSession) recordBgTaskUse(toolName, toolUseID, input string) {
	if s.inflight == nil || toolUseID == "" {
		return
	}
	now := time.Now()
	switch toolName {
	case "Bash":
		_, title, ok := parseBashBackground(input)
		if !ok {
			return
		}
		s.inflight.Add(BgTaskBash, toolUseID, title, now)
		s.emitBgTaskNotify()
	case "Task":
		desc, ok := parseSubagentDescription(input)
		if !ok {
			return
		}
		s.inflight.Add(BgTaskSubagent, toolUseID, desc, now)
		s.emitBgTaskNotify()
	case "ScheduleWakeup":
		delay, reason, ok := parseScheduleWakeup(input)
		if !ok {
			return
		}
		s.inflight.AddWakeup(toolUseID, reason, now, delay)
		s.emitBgTaskNotify()
	case "KillBash":
		// Inverse op: KillBash does NOT add an entry. It removes the bash
		// entry whose BashID matches the kill target (looked up via the
		// shell_id captured into the entry by recordBgTaskResult when the
		// spawn ack arrived).
		shellID, ok := parseKillBashInput(input)
		if !ok {
			return
		}
		if s.inflight.RemoveByBashID(shellID) {
			s.emitBgTaskNotify()
		}
	}
}

// recordBgTaskResult reacts to a tool_result whose tool_use_id matches a
// tracked entry. Removal is kind-aware because tool_result has different
// semantics per kind:
//
//   - Subagent (Task): the tool_result is the subagent's final output. The
//     task is genuinely done — remove the entry.
//   - Bash (run_in_background:true): the tool_result is the spawn ack
//     ("Command running in background with ID: <bash_id>"); the command
//     itself is still running. Removing here would zero out bash_count
//     within milliseconds of the start, hiding active bg work from the
//     sidebar. Instead we capture the shell_id into the entry so a later
//     KillBash[shell_id] can remove it, and let GCStale (1h) sweep the
//     rest as zombies.
//   - Wakeup: the tool_result is the schedule ack; the wakeup hasn't fired.
//     Leave the entry; GCStale clears it once ScheduledFor passes.
//
// isError=true short-circuits the "leave it for GC" path: a bash whose spawn
// was denied (permission prompt) or whose input failed validation never
// produces a real bg shell, and a wakeup whose schedule was rejected won't
// fire. Treat those tool_results as definitive removals so the sidebar
// doesn't show 1h-long zombies for non-existent work.
//
// Get→Set/Remove is intentionally non-atomic across the tracker mutex (Get
// takes RLock, Set/Remove take Lock). A concurrent GCStale interleaving is
// the only realistic race; if it deletes the entry first, the sequel
// SetBashID/Remove no-ops, which is the correct outcome.
//
// No-op for unknown ids.
func (s *WorkspaceSession) recordBgTaskResult(toolUseID, content string, isError bool) {
	if s.inflight == nil || toolUseID == "" {
		return
	}
	task, ok := s.inflight.Get(toolUseID)
	if !ok {
		return
	}
	switch task.Kind {
	case BgTaskSubagent:
		if s.inflight.Remove(toolUseID) {
			s.emitBgTaskNotify()
		}
	case BgTaskBash:
		if isError {
			if s.inflight.Remove(toolUseID) {
				s.emitBgTaskNotify()
			}
			return
		}
		if task.BashID != "" {
			return
		}
		if bashID, ok := parseBashSpawnResult(content); ok {
			s.inflight.SetBashID(toolUseID, bashID)
		}
	case BgTaskWakeup:
		if isError {
			if s.inflight.Remove(toolUseID) {
				s.emitBgTaskNotify()
			}
			return
		}
		// no-op; GCStale handles cleanup at ScheduledFor
	}
}

// emitBgTaskNotify routes the change through the parent AgentProxy's debouncer.
// Owner is resolved at fire time (not at call time) so the 200ms debounce
// caps GetSession SQL rate to ≤5/s/workspace. v3 + I-1 fix.
func (s *WorkspaceSession) emitBgTaskNotify() {
	if s.parent == nil {
		return
	}
	wsID := s.workspaceID
	q := s.q
	s.parent.emitBgTask(wsID, func() (string, int64, bool) {
		w, err := q.GetSession(context.Background(), wsID)
		if err != nil {
			slog.Warn("emitBgTaskNotify: GetSession failed",
				"workspace_id", wsID, "err", err)
			return "", 0, false
		}
		if w.OwnerType == "" {
			slog.Warn("emitBgTaskNotify: skipping — empty owner_type",
				"workspace_id", wsID)
			return "", 0, false
		}
		return w.OwnerType, w.OwnerID, true
	})
}

// LastPhaseComplete returns and clears the detected phase completion marker.
func (s *WorkspaceSession) LastPhaseComplete() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	phase := s.lastPhaseComplete
	s.lastPhaseComplete = ""
	return phase
}

// TurnUserMsgId returns the DB ID of the current turn's user message.
func (s *WorkspaceSession) TurnUserMsgId() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnUserMsgId
}

// appendTextContent appends text to the current text block, or starts a new one
// if the previous event was a tool call. Must be called with s.mu held.
func (s *WorkspaceSession) appendTextContent(text string) {
	if s.lastBlockWasTool || len(s.assistantTextBlocks) == 0 {
		s.assistantTextBlocks = append(s.assistantTextBlocks, text)
		s.lastBlockWasTool = false
	} else {
		s.assistantTextBlocks[len(s.assistantTextBlocks)-1] += text
	}
}

// joinedAssistantContent returns all text blocks joined. Must be called with s.mu held.
func (s *WorkspaceSession) joinedAssistantContent() string {
	result := ""
	for _, b := range s.assistantTextBlocks {
		result += b
	}
	return result
}

// GetAccumulatedOutput returns the assistant output accumulated in the current turn.
func (s *WorkspaceSession) GetAccumulatedOutput() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.joinedAssistantContent()
}

func (s *WorkspaceSession) PendingCount(ctx context.Context) int {
	count, err := s.q.CountSessionSessionSessionQueueItems(ctx, s.workspaceID)
	if err != nil {
		return 0
	}
	return int(count)
}

func (s *WorkspaceSession) dequeue(ctx context.Context) (string, string) {
	wsID := s.workspaceID
	// DB call outside mutex — atomic SQL provides safety
	item, err := s.q.SessionDequeueMessage(ctx, wsID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("agent dequeue: DB error", "workspaceID", wsID, "err", err)
		}
		return "", ""
	}
	slog.Info("agent dequeue: got message from DB queue", "workspaceID", wsID, "queueId", item.ID)
	s.hub.Broadcast(wsID, NewOutputEvent(event.EventQueueUpdate, "", "", "system", wsID))
	return item.Content, item.Attachments.String
}

// SendLoop sends one message and then processes any queued messages.
// Stops on error (attention state) per spec: "停止 SendLoop，等待定时任务或手动触发".
//
// When autohost mode is enabled (NIUNIU_PERMISSION_MODE=autohost):
//   - An empty queue at turn-end triggers the continue watchdog
//     (autohostMaybeContinue), bounded by NIUNIU_AUTOHOST_BUDGET.
//   - A turn ending with lastTurnError triggers the recovery watchdog
//     (autohostMaybeRecover), bounded by NIUNIU_AUTOHOST_ERROR_BUDGET.
//
// Each watchdog firing emits a system-info event so the chat log shows
// what the watchdog did and how much budget remains.
func (s *WorkspaceSession) SendLoop(ctx context.Context, workDir, content, attachmentsJSON string) {
	var loopGen uint64
	// Panic boundary FIRST: a panic on this goroutine (e.g. a Stop racing the
	// turn teardown) would otherwise crash the whole server. Recover + log the
	// stack, then reset the loop state so the workspace doesn't get stuck
	// "running".
	defer func() {
		if r := recover(); r != nil {
			slog.Error("agentproxy: recovered panic in SendLoop (contained; would have crashed the server)",
				"workspaceID", s.workspaceID, "panic", r, "stack", string(debug.Stack()))
			s.mu.Lock()
			if loopGen != 0 && s.loopGen == loopGen {
				s.running = false
				s.status = StatusIdle
			}
			s.mu.Unlock()
			s.emitBgTaskNotify()
		}
	}()
	// running/status is LOOP-scoped: it represents "a SendLoop is alive for this
	// session" and stays true across every turn AND the autohost watchdog decision
	// that runs between turns. This is the single gate the dispatcher (Enqueue) and
	// the scheduler (Status) consult to decide busy-vs-idle. Previously running was
	// toggled per-turn (set in Send, cleared on the result event), which left a
	// gap between turns where an incoming message saw the session "idle" and
	// the dispatcher spawned a SECOND SendLoop on the same session — two loops
	// racing the same stdin/turnDone/process, an unrecoverable corruption that
	// only a server restart cleared. Owning the flag for the whole loop closes
	// that gap. Send() and the turn-completion handlers no longer touch
	// running/status (only turnDone + lastTurnResult per turn).
	//
	// loopLifecycleMu serializes startup with a previous loop's finalize
	// publication: finalize releases running BEFORE publishing agent_done, so a
	// message arriving from an agent_done consumer immediately starts a fresh
	// loop — but that fresh loop waits here until the old loop finished its
	// notify/status publication.
	s.loopLifecycleMu.Lock()
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		s.loopLifecycleMu.Unlock()
		slog.Warn("agent SendLoop: a loop is already active for this session; dropping concurrent start",
			"workspaceID", s.workspaceID)
		// A concurrent sender already claimed the loop between its Enqueue check
		// and this start (e.g. two messages landed in the finalize window) — queue
		// its content so the active loop drains it instead of losing it.
		if content != "" {
			if queued, queueID, qerr := s.Enqueue(ctx, content, attachmentsJSON); qerr != nil {
				slog.Warn("agent SendLoop: requeue dropped concurrent message failed",
					"workspaceID", s.workspaceID, "error", qerr)
			} else if queued {
				slog.Info("agent SendLoop: requeued message behind active loop",
					"workspaceID", s.workspaceID, "queueId", queueID)
			}
		}
		return
	}
	s.loopGen++
	loopGen = s.loopGen
	s.running = true
	s.status = StatusRunning
	s.stopRequested = false // fresh loop; clear any stop left by a prior loop
	s.loopCostUsd = 0
	s.loopInputTokens = 0
	s.loopOutputTokens = 0
	s.loopCacheCreationTokens = 0
	s.loopCacheReadTokens = 0
	s.lastTurnSystem = false
	s.mu.Unlock()
	s.loopLifecycleMu.Unlock()
	// A pending Bot context notice is consumed inside Send (after the user
	// message is persisted) so the stored user turn keeps the original text.
	// A revoked/expired MCP session token would 401 every /mcp call this loop
	// makes, and the backend reads the token from its config at spawn. Rotate it
	// BEFORE this turn's spawn and recycle any reused long-lived backend (codex
	// app-server etc.) so it re-reads the freshly written token.
	if s.ensureMCPToken(ctx) {
		s.killProcess()
	}
	s.emitBgTaskNotify()
	defer func() {
		s.mu.Lock()
		// Only clean up if this loop still owns the session: finalize clears
		// running before publishing agent_done, and a message received from that
		// event may already have started a newer loop (new generation). Never
		// clobber the newer loop's running/status or broadcast a stale EventIdle.
		owns := loopGen != 0 && s.loopGen == loopGen
		if owns {
			s.running = false
			s.status = StatusIdle
		}
		s.mu.Unlock()
		s.emitBgTaskNotify()
		if !owns {
			return
		}
		// Authoritative loop-end signal. running is loop-scoped (true across the
		// whole autohost chain), but the per-turn `result`→done/error SSE events
		// fire on EVERY turn — so the frontend must NOT infer idle from them or it
		// unlocks the input mid-chain while the backend still queues (the two gates
		// drift). EventIdle here is the single edge that flips the SPA's session
		// gate to idle, and the defer guarantees it on EVERY exit path (clean /
		// error / watchdog kill / stop / paced-wait), so the input can never stay
		// wedged "running" after the loop has actually ended.
		s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventIdle, "", "", "system", s.workspaceID))
	}()

	// Initial content is externally sourced — reset autohost counters.
	s.autohostReset()
	s.autohostResetErrors()
	s.resetProviderFallbackRetries()
	s.mu.Lock()
	s.autohostGoalHint = content
	s.mu.Unlock()

	// Allocate a fresh autohost chain_id for the duration of this SendLoop, so
	// autohost decisions made across this turn's consecutive continues share one
	// chain identity. Reset on defer so an idle session does not retain a stale
	// UUID.
	s.mu.Lock()
	s.autohostChainID = uuid.NewString()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.autohostChainID = ""
		s.mu.Unlock()
	}()
	// injected = the current content is an auto-injected autohost continue/recover
	// prompt (Send renders it as a system message, not a "You" bubble), rather than
	// a real user / queue / scheduler message. Initial content is a real dispatch.
	injected := false
	for {
		// A user-initiated Stop sets stopRequested and kills the process; bail
		// out before starting (or continuing into) another turn so the loop
		// actually terminates instead of autohost-continuing the killed process.
		s.mu.Lock()
		stopReq := s.stopRequested
		s.mu.Unlock()
		if stopReq {
			slog.Info("agent sendLoop: stop requested — terminating loop", "workspaceID", s.workspaceID)
			return
		}

		// Budget gate: every new turn re-checks the owner's monthly token cap so
		// a long-running loop cannot keep spending after the cap is crossed.
		// Fail-open on lookup errors (Check returns Allowed=true itself).
		if s.budgetChecker != nil {
			dec, berr := s.budgetChecker.Check(ctx, s.ownerType, s.ownerID, s.projectID)
			if berr != nil {
				slog.Warn("agent sendLoop: model budget check failed (fail-open)",
					"workspaceID", s.workspaceID, "error", berr)
			} else if !dec.Allowed {
				reason := fmt.Sprintf("本月模型 token 已用 %d / %d，请调整预算或等待下月", dec.UsedTokens, dec.LimitTokens)
				slog.Warn("agent sendLoop: model budget exceeded — refusing turn",
					"workspaceID", s.workspaceID, "used", dec.UsedTokens, "limit", dec.LimitTokens)
				s.emitAutohostSystemInfo(ctx, reason)
				// This is a deliberate stop, not a failed turn: route it through
				// the attention path so the queue rollback (which would re-queue
				// the user message and immediately retry it) does not fire.
				s.mu.Lock()
				s.autohostAttention = reason
				s.mu.Unlock()
				s.finalizeSendLoopTurnForLoop(ctx, loopGen, false, reason, true)
				return
			}
		}

		if err := s.Send(ctx, workDir, content, attachmentsJSON, injected); err != nil {
			slog.Error("agent sendLoop: send error", "workspaceID", s.workspaceID, "err", err)
			s.finalizeSendLoopTurnForLoop(ctx, loopGen, true, err.Error(), false)
			return
		}

		// Stop may have fired while Send was blocked; killProcess unblocks Send
		// via turnDone, so re-check before treating the turn as a real result.
		s.mu.Lock()
		stopReq = s.stopRequested
		s.mu.Unlock()
		if stopReq {
			slog.Info("agent sendLoop: stop requested after turn — terminating loop", "workspaceID", s.workspaceID)
			return
		}

		s.mu.Lock()
		wasError := s.lastTurnError
		lastResult := s.lastTurnResult
		restartFB := s.restartForProviderFallback
		s.restartForProviderFallback = false
		s.mu.Unlock()
		// Provider-fallback restart: a 429 marked the active provider and a
		// healthy same-group member was available, so the process was killed and
		// must be respawned with the fallback env. Re-run the SAME message on the
		// restarted process instead of failing the turn — this is what makes "one
		// provider rate-limited → the task continues on the next one" work in
		// interactive sessions too (not just autohost recovery).
		//
		// The re-run only fires when a USABLE provider actually resolves at this
		// moment: if every member of the group is rate-limited or disabled (or
		// the detected fallback became unavailable between the 429 and now),
		// there is nothing to re-run on — fall through to normal error handling
		// instead of spinning. Bounded additionally to avoid a pathological loop.
		if restartFB {
			s.mu.Lock()
			active := s.activeProviderID
			s.mu.Unlock()
			fb, ok := sceneenv.ActiveProvider(ctx, s.q, s.workspaceID)
			if ok && fb.ID != active && !sceneenv.ProviderInCooldown(fb, time.Now()) {
				s.mu.Lock()
				s.providerFallbackRetries++
				retries := s.providerFallbackRetries
				s.mu.Unlock()
				if retries <= maxProviderFallbackRestarts {
					s.emitAutohostSystemInfo(ctx, "♻️ 当前订阅平台 Provider 触发限流（429），已自动切换到组内备援 provider，正在重新执行任务…")
					slog.Info("agent sendLoop: re-running message with group fallback provider",
						"workspaceID", s.workspaceID, "retry", retries, "fallback_provider", fb.ID)
					// Re-run the same content as a system-rendered turn (not a new
					// "You" bubble); ensureProcess respawns with the fallback env.
					injected = true
					continue
				}
				slog.Warn("agent sendLoop: provider fallback restart budget exhausted",
					"workspaceID", s.workspaceID, "retries", retries)
			} else {
				slog.Info("agent sendLoop: no usable group provider — not re-running after 429",
					"workspaceID", s.workspaceID, "active_provider", active, "fallback_ok", ok)
			}
		}
		if wasError {
			// Transient stream failure (stalled mid-stream / connection refused /
			// watchdog kill): the CLI does not retry these itself, and stopping
			// into attention makes the user hand-resend every batch. Re-run the
			// SAME message (system-rendered, like the 429 fallback) while budget
			// remains. The budget resets on the next real message / clean turn.
			s.mu.Lock()
			retry := s.transientRetries
			if isTransientStreamError(lastResult) && retry < maxTransientStreamRetries {
				s.transientRetries = retry + 1
				retry++
			} else {
				retry = 0 // over budget or not transient — fall through to attention
			}
			s.mu.Unlock()
			if retry > 0 {
				s.emitAutohostSystemInfo(ctx, "♻️ 上一轮因网络/网关瞬断中断，正在自动重试同一消息…")
				slog.Info("agent sendLoop: auto-retrying after transient stream error",
					"workspaceID", s.workspaceID, "retry", retry, "max", maxTransientStreamRetries)
				injected = true
				continue
			}
			// Auto-recover when autohost is on and error budget remains;
			// otherwise drop into attention.
			if ok, prompt := s.autohostMaybeRecover(ctx); ok {
				s.emitAutohostSystemInfo(ctx, "autohost: 上一轮错误，自动恢复重试")
				content = prompt
				attachmentsJSON = ""
				injected = true
				continue
			}
			slog.Info("agent sendLoop: stopping — last turn was error (attention)", "workspaceID", s.workspaceID)
			s.finalizeSendLoopTurnForLoop(ctx, loopGen, true, lastResult, false)
			return
		}
		// Clean turn — reset error streak + transient-retry budget.
		s.autohostResetErrors()
		s.mu.Lock()
		s.transientRetries = 0
		s.mu.Unlock()

		// Auto-compaction: when the live context window has crossed the configured
		// budget threshold, inject a one-shot /compact turn before anything else so
		// the freed context benefits the queued/next user turn (and any autohost
		// continue). Claude-only; the suppressed flag prevents re-triggering until
		// the context shrinks back under the threshold, so a no-op /compact can
		// never loop. Injected as a system turn (not a "You" bubble); the transient
		// ping explains it was automatic.
		if ok, prompt := s.maybeAutoCompact(ctx); ok {
			s.emitAutohostSystemInfo(ctx, autoCompactNoticeMsg)
			content = prompt
			attachmentsJSON = ""
			injected = true
			continue
		}

		next, nextAttach := s.dequeue(ctx)
		if next != "" {
			slog.Info("agent sendLoop: processing queued message", "workspaceID", s.workspaceID, "remaining", s.PendingCount(ctx))
			content = next
			attachmentsJSON = nextAttach
			injected = false
			// Real user/external input — reset auto-continue + fallback counters.
			s.autohostReset()
			s.resetProviderFallbackRetries()
			s.mu.Lock()
			s.transientRetries = 0
			s.mu.Unlock()
			continue
		}

		// Queue is empty. If autohost mode is on and budget remains,
		// auto-inject a continue prompt instead of going idle. Send renders the
		// injected prompt as a system message — so no extra ping here.
		if ok, prompt := s.autohostMaybeContinue(ctx); ok {
			content = prompt
			attachmentsJSON = ""
			injected = true
			continue
		}

		// The watchdog may have declined because a queued item landed
		// concurrently (e.g. an error-rollback 'retry') after the dequeue
		// above — autohostMaybeContinue yields to the queue in that case. Try
		// one more dequeue before going idle so the late-arriving item runs
		// now instead of sitting stranded until the next external trigger.
		if next, nextAttach = s.dequeue(ctx); next != "" {
			slog.Info("agent sendLoop: draining late-arrived queued message", "workspaceID", s.workspaceID, "remaining", s.PendingCount(ctx))
			content = next
			attachmentsJSON = nextAttach
			injected = false
			s.autohostReset()
			s.resetProviderFallbackRetries()
			continue
		}

		// The watchdog may have stopped into attention rather than completing:
		// rounds/token budget exhausted, or the worker asked for a human
		// decision. Surface the structured question and finalize as attention
		// WITHOUT the error/rollback path (a budget stop is not a failed turn,
		// so re-queueing the user message would wrongly restart the work).
		if attention := s.peekAutohostAttention(); attention != "" {
			slog.Info("autohost: terminal stop into attention", "workspaceID", s.workspaceID)
			s.emitAutohostSystemInfo(ctx, attention)
			s.finalizeSendLoopTurnForLoop(ctx, loopGen, false, attention, true)
			return
		}

		// Reaching here on a clean turn means the autohost watchdog declined to
		// continue (or autohost is off). When autohost is active and the watchdog
		// genuinely STOPPED (LLM met / sentinel / budget with no bg work), this is
		// a terminal stop — finalize must transition even if a stale wakeup lingers.
		// But if the watchdog instead scheduled a paced resume to WAIT for pending
		// background work (autohostScheduledWait), the workspace must stay running.
		s.mu.Lock()
		scheduledWait := s.autohostScheduledWait
		s.mu.Unlock()
		autohostTerminalStop := !scheduledWait && s.readPermissionMode(ctx) == AutohostMode
		if continued, next, attach := s.finalizeSendLoopTurnForLoop(ctx, loopGen, false, lastResult, autohostTerminalStop); continued {
			// A message raced into the queue as the loop was ending; finalize's
			// atomic drain handed it back so this loop processes it immediately
			// instead of stranding it behind a dying loop.
			slog.Info("agent sendLoop: drained message that raced into finalize", "workspaceID", s.workspaceID)
			content = next
			attachmentsJSON = attach
			injected = false
			s.autohostReset()
			s.resetProviderFallbackRetries()
			s.mu.Lock()
			s.transientRetries = 0
			s.mu.Unlock()
			continue
		}
		// EventIdle is broadcast by the SendLoop defer on return (single source of
		// truth for the loop-end gate), so no explicit broadcast is needed here.
		return
	}
}

func (s *WorkspaceSession) finalizeSendLoopTurn(ctx context.Context, isError bool, result string, autohostTerminalStop bool) {
	_, _, _ = s.finalizeSendLoopTurnForLoop(ctx, 0, isError, result, autohostTerminalStop)
}

// finalizeSendLoopTurnForLoop finalizes one turn/loop. loopGen == 0 is the
// legacy "finalize outside a SendLoop" entry (wakeup GC / unit tests): it never
// takes or clears loop ownership. For loopGen != 0 it atomically releases loop
// ownership (running=false) BEFORE publishing status/agent_done events,
// serialized against Enqueue via queueGateMu:
//   - a clean terminal path drains a message that raced into the queue before
//     ownership was released and returns continueTurn=true so SendLoop keeps
//     processing it instead of stranding it behind a dying loop;
//   - once ownership is released, a message arriving from an agent_done
//     consumer observes idle and starts a fresh SendLoop (whose startup waits
//     on loopLifecycleMu until this finalize finished publishing).
func (s *WorkspaceSession) finalizeSendLoopTurnForLoop(ctx context.Context, loopGen uint64, isError bool, result string, autohostTerminalStop bool) (continueTurn bool, nextContent, nextAttach string) {
	s.loopLifecycleMu.Lock()
	defer s.loopLifecycleMu.Unlock()
	// 保持 running 不流转的两种情况 (仅对 clean 结束生效; isError 必须立刻置
	// attention 触发用户介入):
	//   1. autohostScheduledWait —— autohost 在 budget 耗尽且仍有后台任务时, 没有
	//      停机, 而是安排了一条定时 resume 稍后重判 (见 scheduleBgWaitResume)。
	//      到点 resume 会重新 SendLoop -> finalize, 那时后台任务做完了才真正流转。
	//   2. hasPendingFutureWakeup —— 非 autohost 路径的历史行为: agent 排了未到期
	//      wakeup, 先别翻 needs_review, 等下一轮 finalize。
	// 注意只挡这两种, 不挡「裸 Bash[bg]/Subagent 且非 autohost」—— 那条没有 resume
	// 机制, 挡了会把非 autohost 工作空间一直卡在 running 直到 1h GC (回归)。
	//
	// 例外: autohostTerminalStop (SendLoop 用 !scheduledWait && mode==autohost 算出)
	// —— autohost 判定真正完成 (met / sentinel) 后立即流转, 残留 stale wakeup 不挡。
	// A deliberate attention stop (rounds/token budget exhausted or a human
	// decision requested) is not a failed turn: status must become attention,
	// but the error rollback (which re-queues the user message and restarts
	// the work) must not fire.
	s.mu.Lock()
	attention := s.autohostAttention
	s.autohostAttention = ""
	s.mu.Unlock()
	attentionStop := isError || attention != ""

	s.mu.Lock()
	scheduledWait := s.autohostScheduledWait
	schedulerDriven := s.schedulerDriven
	s.mu.Unlock()
	deferDone := !attentionStop && !autohostTerminalStop && (scheduledWait || s.hasPendingFutureWakeup())

	if loopGen != 0 {
		// Atomically close the enqueue gate: hold queueGateMu while draining any
		// message Enqueue inserted (it saw running=true before we release) and
		// while clearing running. No Enqueue can insert after the clear because
		// it observes idle; none can slip in before it because we hold the gate.
		s.queueGateMu.Lock()
		s.mu.Lock()
		owns := s.loopGen == loopGen && s.running
		s.mu.Unlock()
		if !owns {
			s.queueGateMu.Unlock()
			slog.Warn("agent finalizeSendLoopTurn: loop ownership already released; skipping stale finalize",
				"workspaceID", s.workspaceID, "loopGen", loopGen)
			return false, "", ""
		}
		if !attentionStop {
			if next, attach := s.dequeue(ctx); next != "" {
				s.queueGateMu.Unlock()
				return true, next, attach
			}
		}
		s.mu.Lock()
		if s.loopGen == loopGen {
			s.running = false
			s.status = StatusIdle
		}
		s.mu.Unlock()
		s.queueGateMu.Unlock()
	}

	if deferDone {
		slog.Info("agent finalizeSendLoopTurn: deferring done — paced autohost wait / pending wakeup",
			"workspaceID", s.workspaceID, "scheduledWait", scheduledWait)
		return false, "", ""
	}
	// A scheduler-driven loop is one-shot: the turn is done, nothing queued, no
	// resume pending — reap the long-lived process now instead of leaving it to
	// the 30min idle reaper, which a sub-idleTimeout schedule cadence (e.g.
	// every 15min) would keep resetting forever. Applies to both clean and
	// error ends: an erroring scheduled agent must not squat on memory either.
	// Clear the flag FIRST so the kill (which unblocks turnDone) cannot race a
	// concurrent reader into seeing a stale one-shot marker.
	if schedulerDriven {
		s.mu.Lock()
		s.schedulerDriven = false
		s.mu.Unlock()
		s.killProcess()
		slog.Info("agent finalizeSendLoopTurn: reaped scheduler-driven process", "workspaceID", s.workspaceID)
	}
	// The loop is genuinely ending (idle/attention) — clear the compact-turn
	// marker so a stale flag can't make a later autohost session spuriously
	// "continue after compact". In autohost mode the flag is normally consumed by
	// autohostMaybeContinue before reaching here; this just covers the non-autohost
	// path that never reads it.
	s.mu.Lock()
	s.compactTurnActive = false
	s.mu.Unlock()
	// Snapshot loop-scoped usage before releasing the lifecycle lock: a new
	// SendLoop may start as soon as finalize publishes agent_done and resets the
	// accumulators for its own loop.
	s.mu.Lock()
	costUsd := s.loopCostUsd
	inputTokens := s.loopInputTokens
	outputTokens := s.loopOutputTokens
	cacheCreationTokens := s.loopCacheCreationTokens
	cacheReadTokens := s.loopCacheReadTokens
	turnUserMsgID := s.turnUserMsgId
	turnSystem := s.lastTurnSystem
	s.mu.Unlock()
	// Notify workspace status hook (done vs error) only after SendLoop has made
	// its final autohost/queue decision. A clean turn may still be followed by
	// an automatic continue prompt, in which case the workspace must stay running.
	if s.statusHook != nil && !s.isTemporary {
		switch {
		case isError:
			s.statusHook.OnAgentEvent(ctx, s.workspaceID, "error")
		case attention != "":
			s.statusHook.OnAgentEvent(ctx, s.workspaceID, "attention")
		default:
			s.statusHook.OnAgentEvent(ctx, s.workspaceID, "done")
		}
	}

	// Publish to event bus for desktop SSE subscribers.
	// Skipped for temporary workspaces to avoid spurious agent_done events.
	if s.eventBus != nil && !s.isTemporary {
		if isError || attention != "" {
			s.eventBus.Publish(event.OutputEvent{
				Type: event.EventAgentFailed, Content: result,
				WorkspaceId: s.workspaceID, Ts: time.Now().UnixMilli(),
				TurnUserMsgId: turnUserMsgID, SystemTurn: turnSystem,
				CostUsd:       costUsd, InputTokens: inputTokens, OutputTokens: outputTokens,
				CacheCreationTokens: cacheCreationTokens, CacheReadTokens: cacheReadTokens,
			})
		} else {
			// Carry the agent's actual final reply so IM / other bus consumers can
			// forward the real answer (not a fixed "done" template). result is the
			// turn's last assistant text (s.lastTurnResult); fall back to a sentinel
			// only when the turn produced no visible text.
			doneContent := strings.TrimSpace(result)
			if doneContent == "" {
				doneContent = "completed"
			}
			s.eventBus.Publish(event.OutputEvent{
				Type: event.EventAgentDone, Content: doneContent,
				WorkspaceId: s.workspaceID, Ts: time.Now().UnixMilli(),
				TurnUserMsgId: turnUserMsgID, SystemTurn: turnSystem,
				CostUsd:       costUsd, InputTokens: inputTokens, OutputTokens: outputTokens,
				CacheCreationTokens: cacheCreationTokens, CacheReadTokens: cacheReadTokens,
			})
		}
	}

	// Broadcast via NotificationHub for WebSocket push.
	// Include the resulting workspace status so the frontend can show
	// the correct toast + sound (needs_review for done, attention for error).
	// Skipped for temporary workspaces to avoid noisy sidebar notifications.
	if s.notifyHub != nil && !s.isTemporary {
		finalStatus := "needs_review"
		if attentionStop {
			finalStatus = "attention"
		}

		// Fetch workspace owner metadata once; needed by the hub for per-org
		// fanout filtering. A missing row is non-fatal — broadcast proceeds
		// with a zero owner (hub treats it as "all connections") rather than
		// silently dropping the event.
		ws, wsErr := s.q.GetSession(ctx, s.workspaceID)
		if wsErr != nil {
			slog.Warn("agent_done: GetSession failed; broadcasting with zero owner",
				"workspace_id", s.workspaceID, "error", wsErr)
		}

		// Compute alertable user IDs for the agent_done toast.
		var alertIDs []int64
		if s.workspaceAlertSvc != nil {
			ids, aErr := s.workspaceAlertSvc.AlertableUserIDs(ctx, s.workspaceID)
			if aErr != nil {
				slog.Warn("agent_done: AlertableUserIDs failed; muting alerts under alertScope='mine'",
					"workspace_id", s.workspaceID, "error", aErr)
				alertIDs = []int64{}
			} else {
				alertIDs = ids
			}
		} else {
			alertIDs = []int64{}
		}

		s.notifyHub.Broadcast(notify.Notification{
			Topic:     notify.TopicWorkspace,
			Action:    "agent_done",
			ID:        s.workspaceID,
			OwnerType: ws.OwnerType,
			OwnerID:   ws.OwnerID,
			Extra: map[string]any{
				"status":                finalStatus,
				"should_alert_user_ids": alertIDs,
			},
		})
		s.notifyHub.Broadcast(notify.Notification{
			Topic:     notify.TopicDiff,
			Action:    "changed",
			ID:        s.workspaceID,
			OwnerType: ws.OwnerType,
			OwnerID:   ws.OwnerID,
		})
		s.notifyHub.Broadcast(notify.Notification{
			Topic:     notify.TopicGitStatus,
			Action:    "changed",
			ID:        s.workspaceID,
			OwnerType: ws.OwnerType,
			OwnerID:   ws.OwnerID,
		})
	}
	return false, "", ""
}

// emitAutohostSystemInfo broadcasts a non-persisted system-info event so the
// chat UI can surface what the watchdog did. Not persisted: these are
// observational signals, not part of the dialogue history.
func (s *WorkspaceSession) emitAutohostSystemInfo(_ context.Context, text string) {
	if s.hub == nil {
		return
	}
	s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventSystemInfo, text, "", "system", s.workspaceID))
}

// ensureProcess starts the long-lived Claude Code process if it's not already running.
// Uses --resume if we have a prior session ID (recovery after restart).
func (s *WorkspaceSession) ensureProcess(ctx context.Context, workDir string) error {
	s.procMu.Lock()
	defer s.procMu.Unlock()

	if s.alive && s.cmd != nil && s.cmd.Process != nil {
		return nil // already running
	}

	// Validate workspace directory exists before attempting to start
	if info, err := os.Stat(workDir); err != nil {
		slog.Error("agent: workspace directory does not exist",
			"workspaceID", s.workspaceID, "workDir", workDir, "err", err)
		return fmt.Errorf("workspace directory not found: %w", err)
	} else if !info.IsDir() {
		slog.Error("agent: workspace path is not a directory",
			"workspaceID", s.workspaceID, "workDir", workDir)
		return fmt.Errorf("workspace path is not a directory: %s", workDir)
	}

	// CWD = workspace root directory (contains .worktrees/ with all repo worktrees)
	// Each worktree is added via --add-dir so Claude can access all repos
	slog.Info("agent: starting long-lived process", "workspaceID", s.workspaceID, "workDir", workDir)

	// Add each worktree directory so Claude can access all repos
	var worktreeDirs []string
	worktrees, wtErr := s.q.ListSessionSessionWorktrees(ctx, s.workspaceID)
	if wtErr != nil {
		slog.Warn("agent: failed to list worktrees", "workspaceID", s.workspaceID, "err", wtErr)
	} else {
		slog.Info("agent: found worktrees", "workspaceID", s.workspaceID, "count", len(worktrees))
		for _, wt := range worktrees {
			if _, err := os.Stat(wt.WorktreePath); err != nil {
				slog.Warn("agent: worktree path does not exist",
					"workspaceID", s.workspaceID, "path", wt.WorktreePath, "err", err)
			}
			worktreeDirs = append(worktreeDirs, wt.WorktreePath)
		}
	}

	s.mu.Lock()
	sessionId := s.sessionId
	s.mu.Unlock()

	// Auto-compact: restore the persisted context occupancy for this resumed
	// session, so the first boundary check after a restart sees the real
	// usage of a long --resume conversation instead of 0.
	s.seedLastContextTokens(ctx)

	// Read workspace env vars for CLI flag overrides
	agentCommand := s.cfg.Agent.ClaudeCode.Command
	agentExtraArgs := s.cfg.Agent.ClaudeCode.Args
	var customMCPConfig string
	var permissionMode string
	var userAllowedRaw string
	var model string

	wsEnvVars, envErr := s.resolveWorkspaceEnv(ctx)
	if envErr == nil {
		for _, e := range wsEnvVars {
			switch e.Key {
			case "NIUNIU_AGENT_COMMAND":
				if e.Value != "" {
					agentCommand = e.Value
				}
			case "NIUNIU_AGENT_ARGS":
				if e.Value != "" {
					agentExtraArgs = strings.Fields(e.Value)
				}
			case "NIUNIU_PERMISSION_MODE":
				permissionMode = e.Value
			case "NIUNIU_MODEL":
				if e.Value != "" {
					model = e.Value
					s.mu.Lock()
					s.modelName = e.Value
					s.mu.Unlock()
				}
			case "NIUNIU_ALLOWED_TOOLS":
				userAllowedRaw = e.Value
			case "NIUNIU_MCP_CONFIG":
				if e.Value != "" {
					customMCPConfig = e.Value
				}
			}
		}
		// Resolve the active provider, persist its name on the workspace row
		// (per-workspace state, spec 2026-09-21), and broadcast the change.
		// Runs on every spawn — including the 429 fallback restart — so the
		// record and the UI follow the member actually in use.
		s.recordActiveProvider(ctx)
	}

	adapterExtraArgs := []string{}
	// Generate MCP config for this workspace so Claude can access niuniu tools.
	// Priority: NIUNIU_MCP_CONFIG env var > auto-generated.
	mcpConfigAttached := false
	if customMCPConfig != "" {
		adapterExtraArgs = append(adapterExtraArgs, "--mcp-config", customMCPConfig)
		mcpConfigAttached = true
	} else if s.mcpWriter != nil {
		projectID := sessionProjectID(ctx, s.q, s.workspaceID)
		mcpPath := filepath.Join(workDir, ".mcp.json")
		opts := config.MCPGenerateOptions{
			ProjectID:    projectID,
			WorkspaceID: s.workspaceID,
			InboxDir:     filepath.Join(workDir, ".team", "inboxes"),
			SessionToken: s.mcpToken(),
		}
		if err := s.mcpWriter.GenerateClaudeSettings(workDir); err != nil {
			slog.Warn("agent: failed to backfill .claude/settings.json",
				"workspaceID", s.workspaceID, "error", err)
		}
		if _, err := s.mcpWriter.Generate(workDir, opts, nil, ""); err != nil {
			slog.Warn("agent: failed to generate MCP config for workspace",
				"workspaceID", s.workspaceID, "error", err)
			if s.notifyHub != nil {
				// Fetch workspace owner metadata for hub fanout filtering.
				// A missing row is non-fatal — broadcast proceeds with a zero owner
				// (hub treats it as "all connections") rather than silently dropping.
				ws, wsErr := s.q.GetSession(ctx, s.workspaceID)
				if wsErr != nil {
					slog.Warn("mcp_error: GetSession failed; broadcasting with zero owner",
						"workspace_id", s.workspaceID, "error", wsErr)
				}
				s.notifyHub.Broadcast(notify.Notification{
					Topic:     notify.TopicWorkspace,
					Action:    "mcp_error",
					ID:        s.workspaceID,
					OwnerType: ws.OwnerType,
					OwnerID:   ws.OwnerID,
					Extra: map[string]string{
						"message": "MCP 配置生成失败，工作空间工具不可用。请运行 make build 构建。",
					},
				})
			}
		}
		// Only add --mcp-config if the file actually exists on disk.
		// Generate returns nil without writing when no MCP binary is found.
		if _, err := os.Stat(mcpPath); err == nil {
			adapterExtraArgs = append(adapterExtraArgs, "--mcp-config", mcpPath)
			mcpConfigAttached = true
		} else {
			slog.Warn("agent: .mcp.json not found after generation, starting without MCP tools",
				"workspaceID", s.workspaceID, "mcpPath", mcpPath)
		}
	}

	// Per-workspace strict MCP: when enabled, the agent ignores global ~/.claude
	// MCP config + plugins and uses ONLY the projected .mcp.json. Default off
	// (column default 0) preserves the global∪workspace union behavior.
	if mcpConfigAttached {
		if ws, err := s.q.GetSession(ctx, s.workspaceID); err == nil && ws.StrictMcpConfig == 1 {
			adapterExtraArgs = append(adapterExtraArgs, "--strict-mcp-config")
		}
	}

	// KB base4 (the "C" ability): expose the workspace's bound knowledge-base
	// dataset directories to the agent for direct Read/Grep/Glob. Read access is
	// granted via permissions.additionalDirectories and write access is denied —
	// both written into .claude/settings.json by SetWorkspaceKBReadonly. We use
	// additionalDirectories rather than --add-dir on purpose: --add-dir would load
	// a dataset's .claude skills/agents/plugins (KB content is arbitrary, so that
	// is unsafe), whereas additionalDirectories grants file access only. The
	// instruction file is refreshed so the agent is told where the KBs are. All
	// best-effort: any failure logs and the spawn proceeds without KB exposure.
	if s.kbResolver != nil {
		kbDirs, kbErr := s.kbResolver.WorkspaceDatasetDirs(ctx, s.workspaceID)
		if kbErr != nil {
			slog.Warn("agent: resolve KB dataset dirs failed",
				"workspaceID", s.workspaceID, "error", kbErr)
		}
		kbRoots := kbDatasetRoots(kbDirs)
		if s.mcpWriter != nil {
			if err := s.mcpWriter.SetWorkspaceKBReadonly(workDir, kbRoots); err != nil {
				slog.Warn("agent: set KB read-only access failed",
					"workspaceID", s.workspaceID, "error", err)
			}
		}
		if err := writeKBInstructionBlock(workDir, s.cliType, kbDirs); err != nil {
			slog.Warn("agent: write KB instruction block failed",
				"workspaceID", s.workspaceID, "error", err)
		}
		if len(kbRoots) > 0 {
			slog.Info("agent: exposing KB dataset dirs (read-only)",
				"workspaceID", s.workspaceID, "count", len(kbRoots))
		}
	}

	// Operable capability descriptions (Epic #726 / #738): tell the agent which
	// external systems are bound to this workspace's project and how to drive
	// them (operations/scope, limits, examples), so it can construct its first
	// call without reading any docs. Written as a DATA-fenced section of the
	// instruction file; deterministic so the cached prompt prefix stays stable.
	// Best-effort: any failure logs and the spawn proceeds.
	if s.capResolver != nil {
		caps, capErr := s.capResolver.WorkspaceCapabilities(ctx, s.workspaceID)
		if capErr != nil {
			slog.Warn("agent: resolve workspace capabilities failed",
				"workspaceID", s.workspaceID, "error", capErr)
		}
		if err := writeCapabilityInstructionBlock(workDir, s.cliType, caps); err != nil {
			slog.Warn("agent: write capability instruction block failed",
				"workspaceID", s.workspaceID, "error", err)
		} else if len(caps) > 0 {
			slog.Info("agent: injected capability descriptions",
				"workspaceID", s.workspaceID, "count", len(caps))
		}
	}

	// Bot runtime context: SOUL-core -> SOUL-learned -> relevant memories ->
	// task description -> working policy -> allowed tools/connectors, assembled
	// per spawn (and refreshed per turn in Send) for Bot-owned workspaces. The
	// stored per-turn query keeps the spawn-time write consistent with the
	// query-aware refresh. Best-effort: failures log and the spawn proceeds.
	if s.botContextResolver != nil {
		botCtx, botErr := s.resolveBotContextForQuery(ctx, s.currentBotContextQuery())
		if botErr != nil {
			slog.Warn("agent: resolve bot context failed",
				"workspaceID", s.workspaceID, "error", botErr)
		}
		if err := writeBotContextInstructionBlock(workDir, s.cliType, botCtx); err != nil {
			slog.Warn("agent: write bot context instruction block failed",
				"workspaceID", s.workspaceID, "error", err)
		} else if botCtx != nil && (strings.TrimSpace(botCtx.Prompt) != "" || strings.TrimSpace(botCtx.TurnContext) != "") {
			s.markBotContextNotified(botContextDigest(botCtx))
			slog.Info("agent: injected bot runtime context", "workspaceID", s.workspaceID)
		}
	}

	// Compute permission-related CLI flags now that the MCP-config decision is
	// done. Centralized here so there's exactly one place that emits
	// --permission-mode / --permission-prompt-tool / --allowedTools.
	//
	// mcpAvailable must reflect whether a --mcp-config was actually attached,
	// not just whether s.mcpWriter is non-nil. Otherwise, when Generate fails
	// (e.g. niuniu-mcp binary not found), we'd still pass
	// --permission-prompt-tool mcp__niuniu__niuniu_permission_prompt to Claude
	// CLI without a matching MCP server, which exits with
	// "MCP tool ... not found. Available MCP tools: none".
	mcpAvailable := mcpConfigAttached
	if (permissionMode == "" || permissionMode == "default" || permissionMode == "acceptEdits") && !mcpAvailable {
		slog.Warn("agent: permission-prompt-tool skipped, niuniu MCP unavailable",
			"workspaceID", s.workspaceID)
	}
	driverAdapter := s.cliAdapter
	if driverAdapter == nil {
		driverAdapter = adapter.ClaudeAdapter{}
	}
	adapterExtraArgs = append(adapterExtraArgs, driverAdapter.PermissionArgs(adapter.PermissionOptions{
		Mode:           permissionMode,
		UserAllowedCSV: userAllowedRaw,
		MCPAvailable:   mcpAvailable,
	})...)

	// Auto-evolve then regenerate .learnings.generated.md for this workspace. The
	// evolution pass (supersede contradicted memories, archive stale ones) runs
	// silently at session start so the file the agent reads is already corrected —
	// memory keeps pace with the project with zero user action.
	if s.memoryFileWriter != nil {
		projectID := sessionProjectID(ctx, s.q, s.workspaceID)
		if projectID > 0 {
			// Import niuniu-agent's native project-layer markdown memory into
			// the unified project store first so the evolved/regenerated file
			// below contains it and Bot main chat can retrieve it by scope.
			if s.nativeMemSyncer != nil {
				if err := s.nativeMemSyncer.SyncNativeMemory(ctx, projectID, workDir); err != nil {
					slog.Warn("agent: native memory sync failed", "workspaceID", s.workspaceID, "error", err)
				}
			}
			if changed, err := s.memoryFileWriter.EvolveProjectMemory(ctx, projectID); err != nil {
				slog.Warn("agent: memory evolution failed", "workspaceID", s.workspaceID, "error", err)
			} else if changed > 0 {
				slog.Info("agent: memory evolved", "workspaceID", s.workspaceID, "changed", changed)
			}
			// Staleness/correction against the project's current code now runs as a
			// scheduled agent task (see service.MemoryService maintenance
			// orchestrator), not inline at session start.
			path := s.memoryFileWriter.GenerateMemoryFile(ctx, projectID, workDir)
			if path != "" {
				slog.Info("agent: learnings file generated", "workspaceID", s.workspaceID, "path", path)
			}
		}
	}

	adapterExtraArgs = append(adapterExtraArgs, agentExtraArgs...)
	agentCommand, args := driverAdapter.BuildSpawn(adapter.SpawnOptions{
		Command:      agentCommand,
		ExtraArgs:    adapterExtraArgs,
		WorkDir:      workDir,
		SessionID:    sessionId,
		Model:        model,
		WorktreeDirs: worktreeDirs,
	})

	// Store resolved working dir for API queries
	s.mu.Lock()
	s.workDir = workDir
	s.mu.Unlock()

	slog.Info("agent: launching",
		"workspaceID", s.workspaceID,
		"workDir", workDir,
		"command", agentCommand,
		"args", args,
		"resume", sessionId != "")

	cmdCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel

	cmd := exec.CommandContext(cmdCtx, agentCommand, args...)
	cmd.Dir = workDir
	// Spawn as a new process group (Unix) so killProcess can tear down the whole
	// tree — claude + every child it forks (Bash tools, niuniu-mcp, MCP servers).
	// On Windows this is nil; taskkill /T walks the tree instead.
	cmd.SysProcAttr = newProcessGroupAttr()

	workspaceEnv := make([]adapter.EnvVar, 0, len(wsEnvVars))
	if envErr == nil {
		for _, e := range wsEnvVars {
			workspaceEnv = append(workspaceEnv, adapter.EnvVar{Key: e.Key, Value: e.Value})
		}
	}

	// Inject CLAUDE_CONFIG_DIR for the resolved Claude account.
	// User-set value in env preset wins (adapterEnvHasKey skip);
	// see spec §"Edge cases" / §"Spawn-time integration".
	// Resolve internally degrades to default row on any failure (spec §解析链),
	// so a hard error here only happens for catastrophic DB issues — log + skip
	// injection rather than crash spawn.
	// Claude uses the host's global ~/.claude/ (per-account switching removed).
	var accountConfigDir string

	// Inject per-user GIT_AUTHOR_*/GIT_COMMITTER_* so commits Claude makes
	// in the chat session are attributed to the niuniu user that started it.
	// Empty when a per-repository override applies — that case is handled by
	// local git config instead; see resolveGitAuthorEnv.
	gitName, gitEmail := s.resolveGitAuthorEnv(cmdCtx)
	cmdEnv := driverAdapter.InjectEnv(os.Environ(), adapter.EnvOptions{
		WorkspaceEnv:     workspaceEnv,
		AccountConfigDir: accountConfigDir,
		GitAuthorName:    gitName,
		GitAuthorEmail:   gitEmail,
	})
	cmd.Env = s.appendGitRemoteEnv(cmdCtx, cmdEnv)

	// Claude Code prints a "[claude-code:unrecognized_model]" stderr diagnostic
	// for every non-catalog model ID (third-party provider names like
	// "deepseek-v4-flash[1m]"). The request still works, but our stderr ring is
	// only surfaced on process exit, so an idle-reaper kill or manual Stop made
	// a healthy session end with a scary X Error in the chat. Map this spawn's
	// model names into modelOverrides — the CLI's own silencing path — so the
	// diagnostic is never produced in the first place. Best-effort.
	if driverAdapter.Type() == adapter.TypeClaude {
		if err := EnsureClaudeModelOverrides(workDir, model, cmdEnv); err != nil {
			slog.Warn("agent: merge claude modelOverrides failed",
				"workspaceID", s.workspaceID, "error", err)
		}
	}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return fmt.Errorf("stdin pipe: %w", err)
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return fmt.Errorf("stdout pipe: %w", err)
	}

	// Capture stderr for diagnostics — keeps last 8KB
	stderrBuf := newLimitedBuffer(8192)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		cancel()
		slog.Error("agent: failed to start process",
			"workspaceID", s.workspaceID,
			"workDir", workDir,
			"command", agentCommand,
			"args", args,
			"err", err)
		return fmt.Errorf("start process: %w", err)
	}

	slog.Info("agent: process started", "workspaceID", s.workspaceID, "pid", cmd.Process.Pid)

	pid := int64(cmd.Process.Pid)
	s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{Int64: pid, Valid: true},
		AgentStatus: sql.NullString{String: "running", Valid: true},
		ID:          s.workspaceID,
	})

	s.cmd = cmd
	s.stdin = stdinPipe
	// bufio.Reader (not Scanner): a tool_result line carrying a base64 image
	// (e.g. read_image vision payload) easily exceeds any fixed Scanner token
	// cap — the old 256KB cap made the readLoop die with "token too long",
	// stranding the turn (tool spins forever). ReadString('\n') grows per line
	// without a ceiling. 256KB is just the read-chunk size; lines accumulate
	// across refills.
	s.reader = bufio.NewReaderSize(stdoutPipe, 256*1024)
	s.stderrBuf = stderrBuf
	s.alive = true
	// A fresh process gets a clean slate: a previous Stop/idle-reaper kill must
	// not suppress the exit broadcast of THIS process if it genuinely crashes.
	s.intentionalStop = false
	s.workDir = workDir

	// Start background read loop. Capture the provider THIS process was spawned
	// with: every output line is attributed to it, so a stale 429 from a killed
	// process can never be marked against a different (fallback) provider.
	// Also clear the fallback-restarting gate so the new process's output is
	// processed normally.
	s.mu.Lock()
	spawnProviderID := s.activeProviderID
	s.providerFallbackRestarting = false
	s.mu.Unlock()
	go s.readLoop(ctx, spawnProviderID)

	// Start process monitor — detects unexpected exit
	go func() {
		defer recoverSessionGoroutine("processMonitor", s.workspaceID)
		waitErr := cmd.Wait()
		s.procMu.Lock()
		// Whether THIS process is still the session's current one. After a
		// provider-fallback restart (or any kill followed by an immediate
		// respawn), s.cmd points to a NEWER process. A replaced process's
		// monitor must be a complete no-op: it must not clobber s.alive (the new
		// process set it true), must not broadcast a spurious exit error, must
		// not mark the turn as errored, and must not signal the new turn's
		// turnDone (that would prematurely unblock it).
		isCurrent := s.cmd == cmd
		if isCurrent {
			s.alive = false
		}
		s.procMu.Unlock()
		if !isCurrent {
			return
		}

		// Log exit details including exit code and stderr
		exitCode := -1
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			}
		} else {
			exitCode = 0
		}
		stderr := strings.TrimSpace(stderrBuf.String())
		slog.Warn("agent: process exited",
			"workspaceID", s.workspaceID,
			"exitCode", exitCode,
			"stderr", stderr,
			"err", waitErr)

		// Broadcast error to frontend if process died unexpectedly. A kill
		// niuniu itself decided on (user Stop / idle reaper) is not an error:
		// the exit above is already Warn-logged, so only genuine crashes reach
		// the chat as an error event.
		s.mu.Lock()
		intentional := s.intentionalStop
		msgId := s.turnMsgId
		s.mu.Unlock()
		if exitCode != 0 && stderr != "" && !intentional {
			errMsg := fmt.Sprintf("Agent process exited (code %d): %s", exitCode, stderr)
			if len(errMsg) > 500 {
				errMsg = errMsg[:500] + "..."
			}
			errEv := NewOutputEvent(EventError, errMsg, msgId, "assistant", s.workspaceID)
			s.hub.Broadcast(s.workspaceID, errEv)
		}

		// A long-lived process never exits between turns in normal operation: a
		// clean turn ends with a `result` event and the process stays alive. So a
		// non-zero exit (crash) while a SendLoop is running means the in-flight
		// turn failed — mark it an error so SendLoop recovers (bounded retry) or
		// drops into attention, rather than reading the previous turn's clean
		// result and silently autohost-continuing a crash loop. Intentional kills
		// (Stop / idle reaper) set stopRequested / leave no live loop, so this
		// does not interfere with them. exitCode 0 (graceful) is left untouched.
		if exitCode != 0 {
			s.mu.Lock()
			if s.running && !s.stopRequested {
				s.lastTurnError = true
				s.lastTurnResult = fmt.Sprintf("agent process exited unexpectedly (exit code %d)", exitCode)
			}
			s.mu.Unlock()
		}

		s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
			AgentPid:    sql.NullInt64{Valid: false},
			AgentStatus: sql.NullString{String: "idle", Valid: true},
			ID:          s.workspaceID,
		})

		// Signal done so Send() unblocks. running/status is loop-scoped (owned by
		// SendLoop), so it is intentionally NOT cleared here.
		s.emitBgTaskNotify()
		s.mu.Lock()
		ch := s.turnDone
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}()

	return nil
}

// readLoop continuously reads stdout NDJSON and dispatches events.
// Runs in a background goroutine for the lifetime of the process.
// readLoop continuously reads stdout NDJSON and dispatches events. providerID
// is the env_providers row this process was spawned with (0 = none); it
// attributes every line so a 429 from a killed process is never marked against
// a different provider.
func (s *WorkspaceSession) readLoop(ctx context.Context, providerID int64) {
	defer recoverSessionGoroutine("readLoop", s.workspaceID)
	slog.Info("agent readLoop: started", "workspaceID", s.workspaceID)
	for {
		// ReadString returns the data read so far together with the error, so a
		// final newline-less line (EOF) is still processed before we break.
		line, readErr := s.reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			s.processLine(ctx, line, providerID)
		}
		if readErr != nil {
			if readErr != io.EOF {
				slog.Warn("agent readLoop: read error", "workspaceID", s.workspaceID, "err", readErr)
			}
			break
		}
	}
	slog.Info("agent readLoop: exited", "workspaceID", s.workspaceID)
}

// processLine parses one NDJSON stdout line and dispatches its event. providerID
// is the provider the emitting process was spawned with (for 429 attribution).
func (s *WorkspaceSession) processLine(ctx context.Context, line string, providerID int64) {
	// Third-party 429 quota detection runs on the RAW line before parsing: the
	// error text ("Request rejected (429) · ... will reset at ...") reaches us
	// either as a structured `system` error event or as raw stderr, and only the
	// raw line carries it in both cases. See maybeMarkRateLimitedProvider.
	s.maybeMarkRateLimitedProvider(ctx, line, providerID)

	cliAdapter := s.cliAdapter
	if cliAdapter == nil {
		cliAdapter = adapter.For(adapter.Type(s.cliType))
	}
	events, parseErr := cliAdapter.ParseLine(line)
	if parseErr != nil {
		slog.Warn("agent readLoop: parse error", "workspaceID", s.workspaceID, "err", parseErr)
		return
	}
	if len(events) == 0 {
		return
	}
	ev := events[0]
	// Log all stream_event types at Info to verify which events Claude CLI actually forwards
	if ev.Type == "stream_event" && (ev.StreamEventType == "message_start" || ev.StreamEventType == "message_delta" || ev.StreamEventType == "message_stop") {
		slog.Info("agent readLoop: message-level stream_event", "streamType", ev.StreamEventType, "inputTokens", ev.InputTokens, "outputTokens", ev.OutputTokens, "workspaceID", s.workspaceID)
	}
	if ev.Type == "rate_limit_event" {
		slog.Info("agent readLoop: rate_limit_event", "status", ev.RateLimitStatus, "rawJSON", ev.RateLimitRawJSON, "workspaceID", s.workspaceID)
	}
	if ev.Type == "result" {
		slog.Info("agent readLoop: result", "inputTokens", ev.InputTokens, "outputTokens", ev.OutputTokens, "cost", ev.TotalCostUSD, "workspaceID", s.workspaceID)
	}

	s.mu.Lock()
	msgId := s.turnMsgId
	s.lastActivityAt = time.Now() // feed the Send() inactivity watchdog
	s.mu.Unlock()

	s.handleEvent(ctx, ev, msgId)
}

// maxProviderFallbackRestarts bounds how many times a single message is
// re-run after consecutive 429 rate-limit provider-fallback restarts. The
// natural loop already terminates when every group member is marked
// rate-limited (ActiveProvider returns no usable member), so this is a
// defensive ceiling for pathological cases (e.g. a gateway re-reporting a
// later reset time).
const maxProviderFallbackRestarts = 4

// resetProviderFallbackRetries zeroes the per-message fallback re-run counter.
// Called whenever a REAL user/external message begins (loop start / dequeue),
// so the budget applies to one message, not a whole session.
func (s *WorkspaceSession) resetProviderFallbackRetries() {
	s.mu.Lock()
	s.providerFallbackRetries = 0
	s.mu.Unlock()
}

// recordActiveProvider resolves the workspace's active provider at spawn time,
// keeps the in-memory 429-attribution id in sync, persists the provider NAME
// on the workspace row (per-workspace record of what is actually running),
// and notifies listeners. Safe to call when no provider resolves (records ”).
func (s *WorkspaceSession) recordActiveProvider(ctx context.Context) {
	activeName := ""
	if p, ok := sceneenv.ActiveProvider(ctx, s.q, s.workspaceID); ok {
		activeName = p.Name
		s.mu.Lock()
		s.activeProviderID = p.ID
		s.mu.Unlock()
		// Being selected is the honest "back in service" signal — see the
		// historical comment this block was extracted from.
		if !sceneenv.ProviderInCooldown(p, time.Now()) {
			closeProviderRateLimitEvents(ctx, s.q, p.ID, time.Now(), false)
		}
	}
	if err := s.q.SetSessionActiveEnvProvider(ctx, store.SetSessionActiveEnvProviderParams{
		ActiveEnvProviderName: activeName,
		ID:                    s.workspaceID,
	}); err != nil {
		slog.Warn("agent: persist active provider failed", "workspaceID", s.workspaceID, "error", err)
	}
	s.broadcastActiveProvider(ctx, activeName)
}

// broadcastActiveProvider pushes the provider_changed workspace notification
// so an open chat view refreshes its provider pill without a reload. Best
// effort: hub-less sessions (tests, temporary) and owner lookup failures
// degrade to a zero-owner broadcast or a log line.
func (s *WorkspaceSession) broadcastActiveProvider(ctx context.Context, name string) {
	if s.notifyHub == nil || s.isTemporary {
		return
	}
	ownerType, ownerID := "", int64(0)
	if ws, err := s.q.GetSession(ctx, s.workspaceID); err == nil {
		ownerType, ownerID = ws.OwnerType, ws.OwnerID
	} else {
		slog.Warn("provider_changed: GetSession failed; broadcasting with zero owner",
			"workspace_id", s.workspaceID, "error", err)
	}
	s.notifyHub.Broadcast(notify.Notification{
		Topic:     notify.TopicWorkspace,
		Action:    "provider_changed",
		ID:        s.workspaceID,
		Extra:     map[string]string{"providerName": name},
		OwnerType: ownerType,
		OwnerID:   ownerID,
	})
}

// maybeMarkRateLimitedProvider scans each raw output line for a third-party
// subscription-platform 429 quota rejection (智谱 / 阿里百炼 / ...). When one is
// found, the provider the emitting process was spawned with (providerID) is
// marked rate-limited until the parsed reset time
// (sceneenv.MarkProviderCooldown), so the next spawn falls back to a healthy
// member of its group. Best-effort and idempotent: any failure logs and the
// session continues; a provider already marked for a later/equal reset is not
// touched.
//
// providerID is the provider id captured when THIS process spawned — NOT the
// live activeProviderID. After a 429 triggers a fallback restart, the old
// process's buffered output is still drained by its readLoop; those stale lines
// must be attributed to the OLD provider (or ignored), never to the newly
// respawned fallback provider — otherwise a healthy provider (e.g. 火山) gets
// wrongly marked when only 百炼 was limited.
func (s *WorkspaceSession) maybeMarkRateLimitedProvider(ctx context.Context, line string, providerID int64) {
	// Stale-line guard: this line is only actionable if it belongs to the
	// CURRENT process's provider. A line whose provider differs is leftover
	// output from a killed/replaced process — ignore it entirely.
	s.mu.Lock()
	current := s.activeProviderID
	restarting := s.providerFallbackRestarting
	msgId := s.turnMsgId
	s.mu.Unlock()
	if providerID <= 0 || providerID != current || restarting {
		return
	}

	until, ok := sceneenv.ParseRateLimitReset(line)
	if !ok {
		return
	}
	pid := providerID

	// Idempotency: skip when this provider is already marked for a reset at or
	// after the parsed time (the CLI can emit many 429 lines in one burst).
	name := fmt.Sprintf("ID %d", pid)
	if p, err := s.q.GetEnvProvider(ctx, pid); err == nil {
		if p.Name != "" {
			name = p.Name
		}
		if sceneenv.ProviderInCooldown(p, time.Now()) && !until.After(p.CooldownUntil.Time) {
			return
		}
	}

	if err := sceneenv.MarkProviderCooldown(ctx, s.q, pid, until); err != nil {
		slog.Warn("agent: mark provider cooldown failed",
			"workspaceID", s.workspaceID, "provider_id", pid, "err", err)
		return
	}
	slog.Info("agent: provider marked rate-limited from 429 text",
		"workspaceID", s.workspaceID, "provider_id", pid, "resets_at", until.Format(time.RFC3339))

	// Open (or extend) this platform's rate-limit episode. cooldown_until on the
	// provider row is a single mutable cell the next 429 overwrites; this log is
	// what makes "how often does 百炼 throttle us, and for how long" answerable.
	// The episode is closed when the provider is actually spawned with again —
	// see recordProviderResume.
	openProviderRateLimitEvent(ctx, s.q, pid, s.workspaceID, s.ownerType, s.ownerID,
		time.Now(), until, line)

	// The running process still carries the limited provider's credentials, so
	// "continue working with the group fallback" requires a restart. When a
	// HEALTHY same-group member now resolves (and it is not just the equally-
	// limited bound provider), end this failed turn by killing the process
	// (mirroring the inactivity-watchdog pattern): the process monitor marks the
	// turn as an error and unblocks the Send. SendLoop sees
	// restartForProviderFallback and re-runs the SAME message on the respawned
	// process (which now uses the fallback env — ensureProcess resolves
	// ActiveProvider again). Without a healthy fallback there is nothing to
	// switch to — leave the process alone.
	if fb, ok := sceneenv.ActiveProvider(ctx, s.q, s.workspaceID); ok &&
		fb.ID != pid && !sceneenv.ProviderInCooldown(fb, time.Now()) {
		s.mu.Lock()
		s.lastTurnError = true
		s.lastTurnResult = fmt.Sprintf("provider %s rate-limited (429); restarting with group fallback %s",
			name, fb.Name)
		s.restartForProviderFallback = true
		// Gate the OLD readLoop: its remaining buffered lines belong to the
		// abandoned turn and must not be processed (in particular, another 429
		// line must not re-mark/re-restart against the new fallback provider).
		s.providerFallbackRestarting = true
		s.mu.Unlock()
		slog.Info("agent: provider fallback available, restarting process",
			"workspaceID", s.workspaceID, "from_provider", pid, "to_provider", fb.ID)
		s.killProcess()
	}

	// Surface to the UI so the user understands the fallback happened. The
	// message is intentionally short — the detail lives in the provider list.
	sysEv := NewOutputEvent(EventSystemInfo,
		fmt.Sprintf("⚠️ Provider「%s」已触发订阅平台限流（429），恢复时间 %s。未恢复前将自动使用组内其他 provider。",
			name, until.Local().Format("2006-01-02 15:04:05")),
		msgId, "system", s.workspaceID)
	s.persistAndBroadcast(ctx, sysEv, s.resolveAgentID(""))
}

// handleEvent processes a single parsed event from the long-lived process.
func (s *WorkspaceSession) handleEvent(ctx context.Context, ev ParsedEvent, msgId string) {
	// agentID attributes events from this turn to the session's top-level
	// workspace_agents row.
	agentID := s.resolveAgentID(ev.ParentToolUseId)
	// Agent-produced images (codex imagegen / image-view items) materialize
	// into workspace files and go out as assistant attachment messages.
	if len(ev.Images) > 0 {
		s.emitAgentImages(ctx, ev, msgId, agentID)
		return
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" && ev.SessionID != "" {
			s.mu.Lock()
			isNewSession := s.sessionId != ev.SessionID
			s.sessionId = ev.SessionID
			if isNewSession {
				// Different session_id means the CLI started a fresh session
				// (not a resume); the prior drift-checked flag no longer applies.
				s.driftChecked = false
			}
			s.mu.Unlock()
			s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
				AgentSessionID:     sql.NullString{String: ev.SessionID, Valid: true},
				AgentRuntimeStatus: sql.NullString{String: string(StatusRunning), Valid: true},
				ID:            s.workspaceID,
			})
			// Bind this session to its top-level workspace_agents row so subsequent
			// messages get correct agent attribution (Task 8).
			s.rebindTopLevelAgent(ctx)
			initEv := NewOutputEvent(EventSystemInfo, "session started", msgId, "system", s.workspaceID)
			cliAdapter := s.cliAdapter
			if cliAdapter == nil {
				cliAdapter = adapter.For(adapter.Type(s.cliType))
			}
			initEv.CliType = cliAdapter.DisplayName("")
			s.hub.Broadcast(s.workspaceID, initEv)
			// Reset task tracking state for new session
			s.taskIdMap = make(map[string]string)
			s.pendingTaskCreates = make(map[string]bool)
			s.taskBatchId = uuid.NewString()
			// Interrupt any stale in_progress tasks from previous session
			s.q.SessionInterruptInProgressTasks(ctx, s.workspaceID)
		} else if ev.Subtype == "api_retry" {
			sysEv := NewOutputEvent(EventSystemInfo, fmt.Sprintf("API retry #%d: %s", ev.RetryAttempt, ev.RetryError), msgId, "system", s.workspaceID)
			s.hub.Broadcast(s.workspaceID, sysEv)
		} else if ev.Subtype == "image_generation_failed" {
			s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventSystemInfo, ev.Result, msgId, "system", s.workspaceID))
		}

	case "stream_event":
		s.mu.Lock()
		s.hasStreamEvents = true
		s.mu.Unlock()
		s.handleStreamEvent(ctx, ev, msgId)

	case "assistant":
		// Assistant lines carry one request's usage even when the gateway omits
		// stream usage (火山方舟/百炼). Same per-request authority as
		// message_start — see handleStreamEvent for why the cumulative result
		// event is NOT allowed to write this field.
		if ctxTokens := ev.InputTokens + ev.CacheReadTokens + ev.CacheCreationTokens; ctxTokens > 0 {
			s.mu.Lock()
			s.lastContextTokens = ctxTokens
			s.mu.Unlock()
		}
		s.mu.Lock()
		has := s.hasStreamEvents
		s.mu.Unlock()
		if !has {
			s.handleAssistantFallback(ctx, ev, msgId)
		}

	case "user":
		if len(ev.ToolResults) > 0 {
			// A tool_result ends the tool's in-flight window: output resumed
			// (and the plain inactivity clock is re-armed by this very event).
			s.mu.Lock()
			s.toolInProgressAt = time.Time{}
			s.mu.Unlock()
		}
		for _, tr := range ev.ToolResults {
			if s.pendingTaskCreates != nil && s.pendingTaskCreates[tr.ToolUseId] {
				if matches := taskCreateResultRe.FindStringSubmatch(tr.Content); len(matches) > 1 {
					s.taskIdMap[matches[1]] = tr.ToolUseId
				}
				delete(s.pendingTaskCreates, tr.ToolUseId)
			}
			out := NewOutputEvent(EventToolResult, tr.Content, msgId, "user", s.workspaceID)
			out.ToolUseId = tr.ToolUseId
			s.mu.Lock()
			out.ToolName = s.toolUseNames[tr.ToolUseId]
			s.mu.Unlock()
			out.IsError = tr.IsError
			s.persistAndBroadcast(ctx, out, agentID)
			if s.debouncer != nil {
				s.debouncer.Notify(s.workspaceID)
			}
			s.recordBgTaskResult(tr.ToolUseId, tr.Content, tr.IsError)
		}

	case "result":
		// Autohost token budget: accumulate every turn's usage (success or
		// error) into the current chain. The watchdog compares it to the
		// effective policy's TokenBudget on its next decision — never mid-turn.
		if total := int64(ev.InputTokens + ev.OutputTokens + ev.CacheCreationTokens + ev.CacheReadTokens); total > 0 {
			s.mu.Lock()
			s.autohostChainTokens += total
			s.mu.Unlock()
		}
		s.mu.Lock()
		s.loopCostUsd += ev.TotalCostUSD
		s.loopInputTokens += ev.InputTokens
		s.loopOutputTokens += ev.OutputTokens
		s.loopCacheCreationTokens += ev.CacheCreationTokens
		s.loopCacheReadTokens += ev.CacheReadTokens
		s.mu.Unlock()
		if ev.IsError {
			s.persistAndBroadcast(ctx, NewOutputEvent(EventError, ev.Result, msgId, "assistant", s.workspaceID), agentID)
			if staleTasks, err := s.q.SessionListInProgressTasks(ctx, s.workspaceID); err == nil && len(staleTasks) > 0 {
				s.q.SessionInterruptInProgressTasks(ctx, s.workspaceID)
				for _, t := range staleTasks {
					t.Status = "interrupted"
					taskEv := NewOutputEvent(EventTaskUpdate, "", msgId, "system", s.workspaceID)
					taskEv.TaskData = taskToEventData(t)
					s.hub.Broadcast(s.workspaceID, taskEv)
				}
			}
		} else {
			s.mu.Lock()
			ac := s.joinedAssistantContent()
			s.mu.Unlock()
			if ev.Result != "" && ac == "" {
				s.mu.Lock()
				s.assistantTextBlocks = []string{ev.Result}
				s.mu.Unlock()
				s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventText, ev.Result, msgId, "assistant", s.workspaceID))
			}
			done := NewOutputEvent(EventDone, "", msgId, "assistant", s.workspaceID)
			done.CostUsd = ev.TotalCostUSD
			done.NumTurns = ev.NumTurns
			done.DurationMs = ev.DurationMs
			done.InputTokens = ev.InputTokens
			done.OutputTokens = ev.OutputTokens
			done.CacheCreationTokens = ev.CacheCreationTokens
			done.CacheReadTokens = ev.CacheReadTokens
			// NOTE: context-window occupancy (s.lastContextTokens, drives
			// auto-compaction) is taken from message_start (a single request's
			// prompt size, see handleStreamEvent). The result event's usage is
			// the turn-CUMULATIVE total (it shares the object with num_turns /
			// total_cost_usd), so its cache_read sums every request in an agentic
			// tool loop and overstates the live context. EXCEPT when the endpoint
			// never emitted a usable message_start (some Anthropic-compatible
			// providers — 火山方舟/百炼 gateways — omit stream usage): then the
			// result sum is the ONLY signal available. It must be AMORTIZED by
			// the turn's request count (turnRequestCount, maintained in
			// handleStreamEvent): every request re-reads the whole cached
			// prefix, so cumulative ÷ requests ≈ one request's prompt size.
			// Writing the raw sum made a 329-request turn read as 42.8M tokens
			// against a 1M window and tripped compaction on a 21%-full context.
			// Use input+cache_read only (skip cache_creation, the
			// double-counted part). num_turns (when > count) is a coarser floor
			// for the divisor — belt-and-braces for gateways that also swallow
			// message_start events entirely.
			if ev.InputTokens+ev.CacheReadTokens > 0 {
				s.mu.Lock()
				if s.lastContextTokens == 0 {
					divisor := s.turnRequestCount
					if ev.NumTurns > divisor {
						divisor = ev.NumTurns
					}
					if divisor < 1 {
						divisor = 1
					}
					s.lastContextTokens = (ev.InputTokens + ev.CacheReadTokens) / divisor
				}
				s.mu.Unlock()
			}
			if ev.OutputTokens > 0 {
				s.mu.Lock()
				s.lastOutputTokens = ev.OutputTokens
				s.mu.Unlock()
			}
			s.persistAndBroadcast(ctx, done, agentID)

			if !s.isTemporary {
				activeRunID := s.ActiveRunID()
				s.q.CreateSessionCost(ctx, store.CreateSessionCostParams{
					SessionID: s.workspaceID,
					AgentSessionID: sql.NullString{String: s.sessionId, Valid: s.sessionId != ""},
					MessageID:    sql.NullString{String: msgId, Valid: true},
					CostUsd:      ev.TotalCostUSD,
					NumTurns:     int64(ev.NumTurns),
					DurationMs:   ev.DurationMs,
					HarnessRunID: sql.NullInt64{Int64: activeRunID, Valid: activeRunID != 0},
				})
				// Token usage accounting (cost in $ is no longer surfaced; we
				// track tokens by type). Lifetime totals + hourly history.
				// Errors are logged but never block the SSE stream (matches
				// CreateSessionCost above); a silent failure here would make a
				// PG overflow / constraint issue undiagnosable.
				if err := s.q.UpsertSessionStatsAI(ctx, store.UpsertSessionStatsAIParams{
					SessionID:         s.workspaceID,
					OwnerType:           s.ownerType,
					OwnerID:             s.ownerID,
					TotalTurns:          int64(ev.NumTurns),
					TotalDurationMs:     ev.DurationMs,
					InputTokens:         int64(ev.InputTokens),
					OutputTokens:        int64(ev.OutputTokens),
					CacheCreationTokens: int64(ev.CacheCreationTokens),
					CacheReadTokens:     int64(ev.CacheReadTokens),
				}); err != nil {
					slog.Warn("UpsertSessionStatsAI failed", "workspaceID", s.workspaceID, "error", err)
				}
				if err := s.q.UpsertSessionSessionTokenHourly(ctx, store.UpsertSessionSessionTokenHourlyParams{
					SessionID:         s.workspaceID,
					BucketHour:          time.Now().UTC().Truncate(time.Hour),
					InputTokens:         int64(ev.InputTokens),
					OutputTokens:        int64(ev.OutputTokens),
					CacheCreationTokens: int64(ev.CacheCreationTokens),
					CacheReadTokens:     int64(ev.CacheReadTokens),
				}); err != nil {
					slog.Warn("UpsertSessionSessionTokenHourly failed", "workspaceID", s.workspaceID, "error", err)
				}
				// Same hourly totals, keyed by the SUBSCRIPTION PLATFORM this
				// turn actually ran on, so consumption can be compared across
				// providers (and against a plan's quota) rather than only per
				// workspace. Skipped when no provider is bound (host login).
				s.mu.Lock()
				usageProviderID := s.activeProviderID
				s.mu.Unlock()
				recordProviderTokens(ctx, s.q, usageProviderID, s.ownerType, s.ownerID,
					time.Now(), ev.InputTokens, ev.OutputTokens, ev.CacheCreationTokens, ev.CacheReadTokens)
				// Same turn, attributed by model/project/CLI for the model
				// usage dashboard and the owner budget.
				s.recordTurnModelUsage(ctx, usageProviderID,
					ev.InputTokens, ev.OutputTokens, ev.CacheCreationTokens, ev.CacheReadTokens,
					ev.NumTurns)
			}
		}

		// Persist accumulated content.
		// When stream events are available, text blocks are already persisted
		// inline during content_block_stop to preserve correct ordering with
		// tool events. Only persist here as fallback for non-streaming mode.
		s.mu.Lock()
		hasStream := s.hasStreamEvents
		blocks := make([]string, len(s.assistantTextBlocks))
		copy(blocks, s.assistantTextBlocks)
		tc := s.thinkingContent
		thinkingPersisted := s.thinkingPersisted
		thinkMsgID := s.thinkingMsgID
		s.mu.Unlock()
		if !hasStream {
			for idx, block := range blocks {
				if block != "" {
					ev := NewOutputEvent(EventText, block, msgId, "assistant", s.workspaceID)
					s.persistEventWithID(ctx, fmt.Sprintf("%s-text-%03d", msgId, idx), ev, agentID)
				}
			}
		}
		if tc != "" && !thinkingPersisted {
			s.persistEvent(ctx, NewOutputEvent(EventThinking, tc, msgId, "assistant", s.workspaceID), agentID)
		} else if tc != "" && thinkMsgID != "" {
			// Authoritative final flush of streamed thinking — per-delta UPDATEs
			// are throttled, so the tail may not yet be persisted.
			upd := store.UpdateSessionMessageContentParams{ID: thinkMsgID, Content: tc}
			if err := s.writeQ().UpdateSessionMessageContent(ctx, upd); err != nil {
				slog.Warn("agent thinking stream: final flush failed",
					"workspaceID", s.workspaceID, "messageID", thinkMsgID, "err", err)
			}
			s.forwardMessageContentUpdated(ctx, upd)
		}

		s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
			AgentSessionID:     sql.NullString{String: s.sessionId, Valid: s.sessionId != ""},
			AgentRuntimeStatus: sql.NullString{String: string(StatusIdle), Valid: true},
			ID:            s.workspaceID,
		})

		// Capture workspace state for the next --resume drift detection.
		// Best-effort: failures only log; never block turn completion.
		// Skipped for temporary workspaces (no resume narrative needed).
		if s.sessionStateSvc != nil && s.sessionId != "" && !s.isTemporary {
			s.mu.Lock()
			lastMsg := s.lastUserMsgContent
			s.mu.Unlock()
			wsID := s.workspaceID
			sid := s.sessionId
			recorder := s.sessionStateSvc
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := recorder.CaptureSnapshot(bgCtx, wsID, sid, lastMsg); err != nil {
					slog.Warn("session state snapshot failed", "workspaceID", wsID, "err", err)
				}
			}()
		}

		// Signal Send() that this turn is complete. running/status is loop-scoped
		// (owned by SendLoop) and intentionally NOT cleared here — only the
		// per-turn result state + turnDone are updated.
		s.mu.Lock()
		s.lastTurnError = ev.IsError
		turnResult := ev.Result
		if !ev.IsError && strings.TrimSpace(turnResult) == "" {
			// Some adapters (codex app-server turn/completed) end the turn with an
			// empty result while the assistant text arrived in earlier item events;
			// keep downstream consumers (IM reply / Bot auto-memory) on the real text.
			turnResult = s.joinedAssistantContent()
		}
		s.lastTurnResult = turnResult
		ch := s.turnDone
		s.mu.Unlock()
		s.onTurnResult(ctx, ev.IsError)
		s.emitBgTaskNotify()
		if ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}

	case "rate_limit_event":
		slog.Debug("rate_limit_event", "status", ev.RateLimitStatus, "type", ev.RateLimitType, "resetsAt", ev.RateLimitResetsAt, "workspaceID", s.workspaceID)
		s.mu.Lock()
		s.lastRateLimit = &event.RateLimitData{
			Status:   ev.RateLimitStatus,
			Type:     ev.RateLimitType,
			ResetsAt: ev.RateLimitResetsAt,
			Overage:  ev.RateLimitOverage,
		}
		s.mu.Unlock()
		// Nudge any open client to refetch /claude-status immediately so the
		// usage pill's reset time updates live instead of waiting for the 60s
		// poll. Non-persisted: it's a refresh signal, not dialogue history.
		if s.hub != nil {
			s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventClaudeStatusChanged, "", msgId, "system", s.workspaceID))
		}
		// Forward the observation to the claude-usage panel so it can show the
		// authoritative reset time (the only data source that has it — Anthropic
		// doesn't expose a queryable endpoint we can reach).
		if ev.RateLimitStatus == "rejected" || ev.RateLimitStatus == "allowed_warning" {
			sysEv := NewOutputEvent(EventSystemInfo, "Rate limit: "+ev.RateLimitStatus, msgId, "system", s.workspaceID)
			s.persistAndBroadcast(ctx, sysEv, agentID)
		}
		// Auto-resume: when the turn is outright rejected and we know when the
		// window resets, schedule a one-shot task at reset time that dequeues
		// and sends pending messages so the workspace continues on its own.
		// Skipped for temporary workspaces (no durable queue / schedule).
		if ev.RateLimitStatus == "rejected" && ev.RateLimitResetsAt > 0 && !s.isTemporary && s.parent != nil {
			s.parent.mu.RLock()
			sched := s.parent.rateLimitSched
			s.parent.mu.RUnlock()
			if sched != nil {
				sched.OnRateLimited(ctx, s.workspaceID, ev.RateLimitResetsAt)
			}
		}
	}
}

// handleStreamEvent processes streaming delta events.
func (s *WorkspaceSession) handleStreamEvent(ctx context.Context, ev ParsedEvent, msgId string) {
	slog.Debug("stream_event", "type", ev.StreamEventType, "inputTokens", ev.InputTokens, "outputTokens", ev.OutputTokens, "workspaceID", s.workspaceID)

	switch ev.StreamEventType {
	case "message_start":
		// Live context-window occupancy = this single request's full prompt
		// (uncached input + cache read + cache creation). message_start fires
		// once PER API request, so the value is one prompt's true size. The
		// result event is NOT usable here: its usage SUMS every request in the
		// turn, and an agentic turn re-reads the cached prefix on each tool
		// round-trip, so cache_read piles up N-fold. Driving occupancy off the
		// result sum made one multi-tool question look like hundreds of K of
		// context and tripped auto-compaction after a single message.
		//
		// The event is ALSO counted regardless of usage: when the gateway omits
		// usage entirely (火山方舟 glm) these zero-usage message_starts are still
		// the per-request heartbeat the result fallback divides by (see the
		// "result" case in handleEvent).
		s.mu.Lock()
		s.turnRequestCount++
		s.mu.Unlock()
		if ctxTokens := ev.InputTokens + ev.CacheReadTokens + ev.CacheCreationTokens; ctxTokens > 0 {
			s.mu.Lock()
			s.lastContextTokens = ctxTokens
			s.mu.Unlock()
		}

	case "message_delta":
		if ev.OutputTokens > 0 {
			s.mu.Lock()
			s.lastOutputTokens = ev.OutputTokens
			s.mu.Unlock()
		}

	case "content_block_start":
		switch ev.BlockType {
		case "text":
			s.mu.Lock()
			s.textBlockBufs[ev.BlockIndex] = ""
			s.mu.Unlock()
		case "tool_use":
			s.mu.Lock()
			s.toolUseNames[ev.ToolUseId] = ev.ToolUseName
			s.toolUseIds[ev.BlockIndex] = ev.ToolUseId
			s.lastBlockWasTool = true
			s.toolInProgressAt = time.Now() // watchdog grace: the tool is now executing
			s.mu.Unlock()
			out := NewOutputEvent(EventToolUse, "", msgId, "assistant", s.workspaceID)
			out.ToolName = ev.ToolUseName
			out.ToolUseId = ev.ToolUseId
			s.persistAndBroadcast(ctx, out, s.resolveAgentID(ev.ParentToolUseId))
		case "thinking":
			// Broadcast-only — don't persist an empty row. The first
			// thinking_delta below INSERTs the single stable row for
			// this turn (thinkingMsgID), and subsequent deltas UPDATE
			// the same row. This matches text_delta's pattern where
			// content_block_start is also a UI-only marker.
			s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventThinking, "", msgId, "assistant", s.workspaceID))
		}

	case "content_block_delta":
		switch ev.DeltaType {
		case "text_delta":
			if ev.DeltaText != "" {
				s.mu.Lock()
				// Codex 的 textDeltaEvents 把所有文本增量都用 BlockIndex=0,
				// 不重置会把工具后的文本合并到工具前同一行 (timestamp 是早期的),
				// 导致 chat 历史按 created_at 排序时全部文本挤在前面、工具堆在末尾。
				// Claude 每个块由 SDK 分配唯一 BlockIndex, 这里是 no-op。
				if s.lastBlockWasTool {
					delete(s.textBlockBufs, ev.BlockIndex)
					delete(s.textBlockMessageIDs, ev.BlockIndex)
					delete(s.textBlockPersisted, ev.BlockIndex)
				}
				s.appendTextContent(ev.DeltaText)
				s.textBlockBufs[ev.BlockIndex] += ev.DeltaText
				allContent := s.joinedAssistantContent()
				if matches := phaseCompleteRe.FindAllStringSubmatch(allContent, -1); len(matches) > 0 {
					s.lastPhaseComplete = matches[len(matches)-1][1]
				}
				blockContent := s.textBlockBufs[ev.BlockIndex]
				textMsgID := s.textBlockMessageIDs[ev.BlockIndex]
				if textMsgID == "" {
					textMsgID = fmt.Sprintf("%s-text-%03d", msgId, s.textBlockSeq)
					s.textBlockSeq++
					s.textBlockMessageIDs[ev.BlockIndex] = textMsgID
				}
				firstPersist := !s.textBlockPersisted[ev.BlockIndex]
				s.textBlockPersisted[ev.BlockIndex] = true
				// Throttle mid-stream UPDATEs: flush at most once per
				// streamPersistThrottle per block. content_block_stop always flushes
				// the full block, so a skipped intermediate UPDATE only delays the
				// snapshot, never loses data.
				if s.textBlockLastFlush == nil {
					s.textBlockLastFlush = make(map[int]time.Time)
				}
				flushUpdate := false
				if firstPersist {
					s.textBlockLastFlush[ev.BlockIndex] = time.Now()
				} else if now := time.Now(); now.Sub(s.textBlockLastFlush[ev.BlockIndex]) >= streamPersistThrottle {
					s.textBlockLastFlush[ev.BlockIndex] = now
					flushUpdate = true
				}
				s.mu.Unlock()
				agentID := s.resolveAgentID(ev.ParentToolUseId)
				if firstPersist {
					s.persistEventWithID(ctx, textMsgID, NewOutputEvent(EventText, blockContent, msgId, "assistant", s.workspaceID), agentID)
				} else if flushUpdate {
					upd := store.UpdateSessionMessageContentParams{ID: textMsgID, Content: blockContent}
					if err := s.writeQ().UpdateSessionMessageContent(ctx, upd); err != nil {
						slog.Warn("agent text stream: update persisted markdown failed",
							"workspaceID", s.workspaceID, "messageID", textMsgID, "err", err)
					}
					s.forwardMessageContentUpdated(ctx, upd)
				}
				s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventText, ev.DeltaText, msgId, "assistant", s.workspaceID))
			}
		case "input_json_delta":
			s.mu.Lock()
			prevLen := len(s.toolInputBufs[ev.BlockIndex])
			s.toolInputBufs[ev.BlockIndex] += ev.DeltaText
			newLen := len(s.toolInputBufs[ev.BlockIndex])
			if newLen/200 > prevLen/200 {
				if tuId, ok := s.toolUseIds[ev.BlockIndex]; ok {
					out := NewOutputEvent(EventToolUse, "", msgId, "assistant", s.workspaceID)
					out.ToolUseId = tuId
					out.ToolName = s.toolUseNames[tuId]
					out.ToolInput = truncate(s.toolInputBufs[ev.BlockIndex], 500)
					s.mu.Unlock()
					s.persistAndBroadcast(ctx, out, s.resolveAgentID(ev.ParentToolUseId))
					return
				}
			}
			s.mu.Unlock()
		case "thinking_delta":
			if ev.DeltaText != "" {
				agentID := s.resolveAgentID(ev.ParentToolUseId)
				s.mu.Lock()
				s.thinkingContent += ev.DeltaText
				thinkMsgID := s.thinkingMsgID
				if thinkMsgID == "" {
					thinkMsgID = fmt.Sprintf("%s-thinking", msgId)
					s.thinkingMsgID = thinkMsgID
				}
				firstPersist := !s.thinkingPersisted
				s.thinkingPersisted = true
				full := s.thinkingContent
				// Throttle mid-stream UPDATEs (see streamPersistThrottle). The full
				// thinking content is flushed at turn finalization, so a skipped
				// intermediate UPDATE never loses data.
				flushUpdate := false
				if firstPersist {
					s.thinkingLastFlush = time.Now()
				} else if now := time.Now(); now.Sub(s.thinkingLastFlush) >= streamPersistThrottle {
					s.thinkingLastFlush = now
					flushUpdate = true
				}
				s.mu.Unlock()
				if firstPersist {
					s.persistEventWithID(ctx, thinkMsgID, NewOutputEvent(EventThinking, full, msgId, "assistant", s.workspaceID), agentID)
				} else if flushUpdate {
					upd := store.UpdateSessionMessageContentParams{ID: thinkMsgID, Content: full}
					if err := s.writeQ().UpdateSessionMessageContent(ctx, upd); err != nil {
						slog.Warn("agent thinking stream: update persisted thinking failed",
							"workspaceID", s.workspaceID, "messageID", thinkMsgID, "err", err)
					}
					s.forwardMessageContentUpdated(ctx, upd)
				}
				// Broadcast only the delta — frontend appends it to the live
				// streaming block. Do NOT persist here (that's what creates
				// one DB row per word when DeepSeek sends tiny deltas).
				s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventThinking, ev.DeltaText, msgId, "assistant", s.workspaceID))
			}
		}

	case "content_block_stop":
		s.mu.Lock()
		if input, ok := s.toolInputBufs[ev.BlockIndex]; ok {
			toolUseId := s.toolUseIds[ev.BlockIndex]
			toolName := s.toolUseNames[toolUseId]

			slog.Debug("tool completed", "toolName", toolName, "toolUseId", toolUseId, "workspaceID", s.workspaceID)

			var fullTaskInput string
			if isTaskTool(toolName) {
				fullTaskInput = input
			}

			out := NewOutputEvent(EventToolUse, "", msgId, "assistant", s.workspaceID)
			out.ToolUseId = toolUseId
			out.ToolName = toolName
			out.ToolInput = input
			delete(s.toolInputBufs, ev.BlockIndex)
			delete(s.toolUseIds, ev.BlockIndex)
			s.mu.Unlock()

			// Resolve caller's agentID BEFORE any dispatch insert so the
			// tool_use(Agent) row is attributed to the calling agent, not the
			// new subagent.
			agentID := s.resolveAgentID(ev.ParentToolUseId)
			s.persistEvent(ctx, out, agentID)
			broadcastOut := out
			broadcastOut.ToolInput = truncate(input, 500)
			s.hub.Broadcast(s.workspaceID, broadcastOut)

			// Track in-flight background tasks for the sidebar bg_tasks display.
			s.recordBgTaskUse(toolName, toolUseId, input)

			if fullTaskInput != "" {
				s.parseAndPersistTask(ctx, toolName, toolUseId, fullTaskInput, msgId)
			}
			return
		}
		if text, ok := s.textBlockBufs[ev.BlockIndex]; ok {
			alreadyPersisted := s.textBlockPersisted[ev.BlockIndex]
			textMsgID := s.textBlockMessageIDs[ev.BlockIndex]
			delete(s.textBlockBufs, ev.BlockIndex)
			delete(s.textBlockPersisted, ev.BlockIndex)
			delete(s.textBlockMessageIDs, ev.BlockIndex)
			delete(s.textBlockLastFlush, ev.BlockIndex)
			if text != "" {
				seq := s.textBlockSeq
				s.textBlockSeq++
				s.mu.Unlock()
				if alreadyPersisted {
					// Authoritative final flush of the full block — the per-delta
					// UPDATEs are throttled, so the last chunk may not yet be persisted.
					upd := store.UpdateSessionMessageContentParams{ID: textMsgID, Content: text}
					if err := s.writeQ().UpdateSessionMessageContent(ctx, upd); err != nil {
						slog.Warn("agent text stream: final flush failed",
							"workspaceID", s.workspaceID, "messageID", textMsgID, "err", err)
					}
					s.forwardMessageContentUpdated(ctx, upd)
					return
				}
				out := NewOutputEvent(EventText, text, msgId, "assistant", s.workspaceID)
				s.persistEventWithID(ctx, fmt.Sprintf("%s-text-%03d", msgId, seq), out, s.resolveAgentID(ev.ParentToolUseId))
				return
			}
		}
		s.mu.Unlock()
	}
}

// handleAssistantFallback processes complete assistant messages (no stream_events).
func (s *WorkspaceSession) handleAssistantFallback(ctx context.Context, ev ParsedEvent, msgId string) {
	// Resolve caller's agentID once (the session's top-level agent).
	agentID := s.resolveAgentID(ev.ParentToolUseId)
	for _, tb := range ev.ThinkingBlocks {
		s.mu.Lock()
		s.thinkingContent += tb.Thinking
		s.mu.Unlock()
		s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventThinking, tb.Thinking, msgId, "assistant", s.workspaceID))
	}
	for _, tu := range ev.ToolUseBlocks {
		if isTaskTool(tu.Name) {
			s.parseAndPersistTask(ctx, tu.Name, tu.Id, tu.Input, msgId)
		}
		s.mu.Lock()
		s.lastBlockWasTool = true
		s.mu.Unlock()
		out := NewOutputEvent(EventToolUse, "", msgId, "assistant", s.workspaceID)
		out.ToolName = tu.Name
		out.ToolUseId = tu.Id
		out.ToolInput = tu.Input
		s.persistAndBroadcast(ctx, out, agentID)
	}
	for _, tb := range ev.TextBlocks {
		if tb.Text != "" {
			s.mu.Lock()
			s.appendTextContent(tb.Text)
			s.mu.Unlock()
			s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventText, tb.Text, msgId, "assistant", s.workspaceID))
		}
	}
}

// pinPreviewMaxLen bounds the auto-pin preview snippet, mirroring the frontend
// pin preview (chat-panel previewOf: collapse whitespace then slice(0, 200)).
const pinPreviewMaxLen = 200

// pinPreview collapses runs of whitespace into single spaces and truncates the
// result to pinPreviewMaxLen runes (rune-safe so a multi-byte char is never
// split, keeping the stored value valid UTF-8).
func pinPreview(content string) string {
	collapsed := strings.Join(strings.Fields(content), " ")
	r := []rune(collapsed)
	if len(r) > pinPreviewMaxLen {
		collapsed = string(r[:pinPreviewMaxLen])
	}
	return collapsed
}

// autoPinUserMessage adds a just-dispatched user message to the workspace's
// pinned messages by default (issue: "已经发给 agent 的用户发送的消息默认加到
// pin 消息中"). The pin is keyed by the user message's server messageId so it
// lines up with the chat row's DOM id (msg-<messageId>) and the manual
// pin/unpin path's per-block key. Idempotent via the CreateSessionPinnedMessage upsert.
//
// Best-effort: a pin failure only logs — it must never break the send. Callers
// gate on "real user message" (not autohost-injected, not temporary) before
// invoking, matching the user-message stats increment.
func (s *WorkspaceSession) autoPinUserMessage(ctx context.Context, messageID, content string) {
	if s.q == nil {
		return
	}
	if _, err := s.q.CreateSessionPinnedMessage(ctx, store.CreateSessionPinnedMessageParams{
		SessionID: s.workspaceID,
		MessageID:   messageID,
		Role:        "user",
		Preview:     pinPreview(content),
	}); err != nil {
		slog.Warn("autoPinUserMessage failed", "workspaceID", s.workspaceID, "err", err)
		return
	}
	// Tell open pin panels to refetch. Owner comes from the cached session
	// fields (same source the stats increment uses) so the hub can fan out
	// per-org without an extra GetSession.
	if s.notifyHub != nil {
		s.notifyHub.Broadcast(notify.Notification{
			Topic:     notify.TopicPinned,
			Action:    "changed",
			ID:        s.workspaceID,
			OwnerType: s.ownerType,
			OwnerID:   s.ownerID,
		})
	}
}

// Send writes a message to the long-lived process stdin.
// It blocks until the result event is received (one turn complete).
// Auto-starts/recovers the process if needed.
func (s *WorkspaceSession) Send(ctx context.Context, workDir, content, attachmentsJSON string, autohostInjected bool) error {
	// running/status is owned by SendLoop (loop-scoped); Send only manages the
	// per-turn state below. No busy guard here: Send is called solely by SendLoop,
	// which already holds running for the whole loop.
	//
	// Oversized user input (>largeInputRuneLimit chars) is spilled to a
	// workspace file and replaced by a short pointer prompt BEFORE anything
	// downstream runs — the rewrite must also land in the persisted message,
	// because chat history is replayed into the context on every --resume.
	content = rewriteLargeInput(s.workspaceID, workDir, content, time.Now())
	//
	// autohostInjected: this turn's content is an auto-injected autohost
	// continue/recover prompt, not a real user message. It is still delivered to
	// the agent as a user turn (stdin role "user"), but persisted + echoed to the
	// chat as a "system" message so the UI renders it as an autohost notice rather
	// than a "You" bubble; it also doesn't count as a user message (stats) or
	// update "last user message".
	// A Bot context update notice is a server-generated turn pushed into the
	// queue by RefreshBotContext while the loop was busy; it must be persisted as
	// a system turn so it never masquerades as user input (history, pin,
	// user-message stats, last-user-message analysis / auto-memory).
	systemTurn := autohostInjected || isBotContextUpdateNotice(content)
	msgRole := "user"
	if systemTurn {
		msgRole = "system"
	}
	s.mu.Lock()
	s.lastTurnSystem = systemTurn
	// turnResultOverride is a TEST-ONLY hook: when set, Send skips the real
	// process I/O entirely and reports the scripted (result, isError) pair —
	// letting SendLoop tests drive transient-error retry budgets without a CLI.
	if s.turnResultOverride != nil {
		result, isErr := s.turnResultOverride()
		s.lastTurnError = isErr
		s.lastTurnResult = result
		s.mu.Unlock()
		return nil
	}
	s.lastTurnError = false
	// Reset per-turn state
	s.assistantTextBlocks = nil
	s.lastBlockWasTool = false
	s.thinkingContent = ""
	s.toolUseNames = make(map[string]string)
	s.toolUseIds = make(map[int]string)
	s.toolInputBufs = make(map[int]string)
	s.textBlockBufs = make(map[int]string)
	s.textBlockMessageIDs = make(map[int]string)
	s.textBlockPersisted = make(map[int]bool)
	s.textBlockLastFlush = make(map[int]time.Time)
	s.textBlockSeq = 0
	s.hasStreamEvents = false
	s.turnRequestCount = 0
	s.thinkingPersisted = false
	s.thinkingLastFlush = time.Time{}
	s.thinkingMsgID = ""
	s.lastPhaseComplete = ""
	// Per-turn completion channel, allocated for EVERY engine before dispatch.
	// The codex app-server runner blocks in waitForTurnComplete, and it returns
	// from Send before the long-running-claude branch below is ever reached —
	// when only that branch allocated the channel (7beb223), codex got nil and
	// its turn/completed result event could never unblock the turn: the
	// workspace stayed "running" until the inactivity watchdog killed the
	// app-server. The claude branch re-allocates AFTER ensureProcess (see
	// below) so a replaced process's stale exit signal lands on a discarded
	// channel; the monitor's isCurrent guard suppresses that signal at the
	// source, so this earlier allocation never resurrects the old race.
	s.turnDone = make(chan struct{}, 1)
	msgId := uuid.NewString()
	userMsgId := uuid.NewString()
	s.turnMsgId = msgId
	s.mu.Unlock()
	s.emitBgTaskNotify()

	slog.Info("agent send: starting", "workspaceID", s.workspaceID)

	// Reset idle timer
	s.resetIdleTimer()

	// Persist user message
	userRowId := uuid.NewString()
	userMsgParams := store.CreateSessionMessageParams{
		ID:               userRowId,
		SessionID:      s.workspaceID,
		AgentID:          sql.NullInt64{},
		Role:             msgRole,
		Content:          content,
		MessageID:        userMsgId,
		EventType:        EventText,
		Attachments:      sql.NullString{String: attachmentsJSON, Valid: attachmentsJSON != ""},
	}
	s.q.CreateSessionMessage(ctx, userMsgParams)
	s.forwardMessageCreated(ctx, userMsgParams)
	s.mu.Lock()
	s.turnUserMsgId = userRowId
	s.mu.Unlock()

	// Count user messages per workspace (survives /clear). All REAL user sends —
	// fresh, queue-dequeued, scheduler, harness — funnel through here; auto-injected
	// autohost prompts are not user messages and are excluded.
	if !s.isTemporary && !systemTurn {
		if err := s.q.IncrSessionStatsUserMessage(ctx, store.IncrSessionStatsUserMessageParams{
			SessionID: s.workspaceID,
			OwnerType:   s.ownerType,
			OwnerID:     s.ownerID,
		}); err != nil {
			slog.Warn("IncrSessionStatsUserMessage failed", "workspaceID", s.workspaceID, "error", err)
		}
		// Auto-pin the user message by default so the pin panel doubles as an
		// index of everything the user has asked the agent. Same "real user
		// send" gate as the stats increment above; keyed by userMsgId to match
		// the chat row's DOM id / manual pin key.
		s.autoPinUserMessage(ctx, userMsgId, content)
	}

	// Echo the user message via SSE so the chat UI renders the bubble for
	// queue-dequeued / scheduler / harness sends. For fresh user sends the
	// SPA reconciles its optimistic insert against this event by content.
	// Attachments piggyback on the echo so queue-dequeued sends (which have
	// no optimistic bubble to reconcile against) can still render previews.
	echoEv := NewOutputEvent(EventText, content, userMsgId, msgRole, s.workspaceID)
	echoEv.Attachments = attachmentsJSON
	s.hub.Broadcast(s.workspaceID, echoEv)

	// Activate workspace on first interaction
	ws, wsErr := s.q.GetSession(ctx, s.workspaceID)
	if wsErr == nil && ws.Status == "queued" {
		s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
			Status: "running",
			ID:     s.workspaceID,
		})
	}

	// Update workspace status to "running"
	if s.statusHook != nil {
		s.statusHook.OnAgentEvent(ctx, s.workspaceID, "running")
	}

	// On the FIRST Send within a resumed session, detect external changes
	// to the workspace files (manual edits, sibling git ops, pulls). Runs
	// synchronously so the drift summary lands in this turn's prompt rather
	// than the next one. Best-effort: errors only log. The persisted
	// user_message row keeps `content` (original), only `contentToSend`
	// (what stdin sees) is mutated.
	s.mu.Lock()
	checked := s.driftChecked
	sid := s.sessionId
	recorder := s.sessionStateSvc
	if !systemTurn {
		s.lastUserMsgContent = content
	}
	s.mu.Unlock()
	contentToSend := content
	// A Bot asset change that landed while this session was idle is held on the
	// session; prepend it to the outgoing turn so the model observes the new
	// context even when the long-lived process is resumed without re-reading
	// CLAUDE.md. It must not be persisted as part of the user message row.
	if notice := s.takePendingBotContextNotice(); notice != "" {
		if strings.TrimSpace(contentToSend) != "" {
			contentToSend = notice + "\n\n" + contentToSend
		} else {
			contentToSend = notice
		}
	}
	if !checked && recorder != nil && sid != "" && !s.isTemporary {
		driftCtx, driftCancel := context.WithTimeout(ctx, 5*time.Second)
		drift, derr := recorder.DriftMessage(driftCtx, s.workspaceID, sid)
		driftCancel()
		s.mu.Lock()
		s.driftChecked = true
		s.mu.Unlock()
		if derr != nil {
			slog.Warn("session drift detection failed", "workspaceID", s.workspaceID, "err", derr)
		} else if drift != "" {
			contentToSend = drift + "\n" + contentToSend
			driftEv := NewOutputEvent(EventSystemInfo, drift, msgId, "system", s.workspaceID)
			s.hub.Broadcast(s.workspaceID, driftEv)
		}
	}

	// Bot runtime context refresh: re-assemble with the current user message as
	// the retrieval query on every turn (not only at spawn), update the managed
	// instruction block, and prepend the query-matched memory block to the
	// outgoing message so long-running sessions see new memories immediately.
	botContextQuery := content
	if autohostInjected {
		s.mu.Lock()
		if s.lastUserMsgContent != "" {
			botContextQuery = s.lastUserMsgContent
		}
		s.mu.Unlock()
	}
	s.setBotContextQuery(botContextQuery)
	if turnBlock := s.refreshBotContextForTurn(ctx, workDir, botContextQuery); turnBlock != "" {
		contentToSend = turnBlock + "\n" + contentToSend
	}

	cliAdapter := s.cliAdapter
	if cliAdapter == nil {
		cliAdapter = adapter.For(adapter.Type(s.cliType))
	}
	if cliAdapter.Type() == adapter.TypeCodex {
		return s.runCodexAppServerTurn(ctx, workDir, contentToSend, msgId)
	}
	if cliAdapter.Type() == adapter.TypeOmp {
		return s.runOMPBackendTurn(ctx, workDir, contentToSend, msgId)
	}
	if cliAdapter.Type() == adapter.TypeGoose {
		return s.runGooseBackendTurn(ctx, workDir, contentToSend, msgId)
	}
	if cliAdapter.Type() == adapter.TypeCursor {
		return s.runCursorBackendTurn(ctx, workDir, contentToSend, msgId)
	}
	if cliAdapter.Type() == adapter.TypeDSH {
		return s.runDSHBackendTurn(ctx, workDir, contentToSend, msgId)
	}
	if cliAdapter.Type() == adapter.TypeNiuniuAgent {
		return s.runNiuniuAgentBackendTurn(ctx, workDir, contentToSend, msgId)
	}
	switch cliAdapter.ProcessMode() {
	case adapter.ProcessOneShot:
		return s.runOneShotTurn(ctx, workDir, contentToSend, msgId)
	case adapter.ProcessLongRunning:
		// Continue below.
	default:
		return fmt.Errorf("unsupported CLI process mode %q", cliAdapter.ProcessMode())
	}

	// Ensure a long-running CLI process is active (auto-start or recover).
	if err := s.ensureProcess(ctx, workDir); err != nil {
		slog.Error("agent: ensureProcess failed",
			"workspaceID", s.workspaceID, "workDir", workDir, "err", err)
		// running/status cleared by SendLoop's defer when the loop exits on this error.
		errEv := NewOutputEvent(EventError, "Failed to start agent: "+err.Error(), msgId, "assistant", s.workspaceID)
		s.hub.Broadcast(s.workspaceID, errEv)
		return err
	}

	// Re-allocate the per-turn completion channel (first allocated in Send's
	// per-turn reset block, before engine dispatch) AFTER ensureProcess has
	// (re)spawned the process. A provider-fallback restart kills the old process
	// and immediately respawns; the old process's monitor goroutine fires a
	// stale turnDone signal shortly after its cmd.Wait() returns. If this turn's
	// channel already existed at that point (created before ensureProcess), the
	// stale signal would prematurely unblock the NEW turn. Re-creating it here —
	// after the respawn, with s.cmd already reassigned — plus the
	// "still current process" guard in the monitor (see processMonitor) closes
	// that race: any signal arriving before this point hits the PREVIOUS turn's
	// dead channel.
	s.mu.Lock()
	s.turnDone = make(chan struct{}, 1)
	s.mu.Unlock()

	// Write message to stdin as JSON
	inputMsg := map[string]interface{}{
		"type": "user",
		"message": map[string]interface{}{
			"role":    "user",
			"content": contentToSend,
		},
	}
	data, err := json.Marshal(inputMsg)
	if err != nil {
		// running/status cleared by SendLoop's defer when the loop exits on this error.
		return fmt.Errorf("marshal input: %w", err)
	}

	slog.Info("agent send: writing to stdin", "workspaceID", s.workspaceID, "contentLen", len(content))

	s.procMu.Lock()
	stdinWriter := s.stdin
	s.procMu.Unlock()

	if _, err := stdinWriter.Write(append(data, '\n')); err != nil {
		slog.Error("agent send: stdin write failed", "workspaceID", s.workspaceID, "err", err)
		// Process likely died — close stdin so it gets EOF, mark as dead, next call will recover
		stdinWriter.Close()
		s.procMu.Lock()
		s.alive = false
		s.procMu.Unlock()
		// running/status cleared by SendLoop's defer when the loop exits on this error.
		return fmt.Errorf("stdin write: %w", err)
	}

	// Wait for the result event (turn complete), context cancellation, or the
	// inactivity watchdog. The watchdog is what guarantees the workspace can
	// never wedge: turnDone is only ever signaled by a `result` event or by
	// process exit, so a process that is alive-but-silent (hung tool/MCP/network
	// call, CLI deadlock, or a lost process that never emits anything) would
	// otherwise block here forever — ctx is context.Background() and never
	// cancels. We poll lastActivityAt (bumped by readLoop on every line) and, if
	// the process has produced NO output for the whole window, kill it and fail
	// the turn so SendLoop drops into recover/attention instead of blocking.
	s.mu.Lock()
	s.lastActivityAt = time.Now() // baseline: writing stdin counts as activity
	s.mu.Unlock()
	return s.waitForTurnComplete(ctx, "agent send")
}

// waitForTurnComplete blocks until the current turn finishes (turnDone fires),
// the context is cancelled, or the inactivity watchdog reaps a wedged process.
//
// This is the guarantee that a workspace can never wedge: turnDone is only ever
// signaled by a `result` event or by process exit, so a process that is alive
// but silent (hung on a tool/MCP/network call, a CLI deadlock, or a lost
// process that emits nothing) would otherwise block here forever — the turn ctx
// is context.Background() and never cancels. The SHARED watchdog
// (watchdogTurnInactivity, see watchdog.go — one definition and implementation
// for every engine) polls lastActivityAt (bumped on every line/event the
// process produces) and fires only after NO output for the whole window. A
// legitimately long turn streams output continuously and keeps resetting the
// clock, so it is never killed. Unlike the cancel-style engines this waiter
// must return the failure to SendLoop, so its watchdog action marks the turn
// failed, kills the process, and surfaces the error. Callers must have set
// s.turnDone and seeded s.lastActivityAt for the turn before calling.
func (s *WorkspaceSession) waitForTurnComplete(ctx context.Context, label string) error {
	s.mu.Lock()
	ch := s.turnDone
	window := s.turnInactivityTimeout
	s.mu.Unlock()
	if window <= 0 {
		window = defaultTurnInactivityTimeout
	}

	// done closes when THIS wait is over so the watchdog goroutine exits without
	// leaking after a clean completion, cancellation, or watchdog fire.
	//
	// Nothing else may receive from `ch`: the select below is its ONLY consumer.
	// An earlier version spawned a helper goroutine that also received from `ch`
	// (solely to close done). Both receivers raced for the single buffered token,
	// so whenever the helper won: the select never woke — the workspace stayed
	// "running" forever with the agent idle (the "无故等待" hang) — AND done was
	// already closed, so the inactivity watchdog had been told to exit without
	// firing, defeating both safety nets. Every successful turn also leaked one
	// helper + one watchdog goroutine; the orphans later fired on unrelated
	// quiet periods, logging bogus "turn inactivity watchdog" errors and calling
	// killProcess. The defer below covers every return path instead.
	done := make(chan struct{})
	defer close(done)
	fired := make(chan time.Duration, 1)
	go watchdogTurnInactivity(s, done, window, label, func(idle time.Duration) { fired <- idle })

	select {
	case <-ch:
		slog.Info(label+": turn complete", "workspaceID", s.workspaceID)
		return nil
	case <-ctx.Done():
		slog.Warn(label+": context cancelled", "workspaceID", s.workspaceID)
		return ctx.Err()
	case idle := <-fired:
		// Mark the turn as an error BEFORE killing so SendLoop treats this as
		// a failed turn (recover with budget / attention), not a clean turn
		// to silently autohost-continue. killProcess then restarts a fresh
		// process on the next turn (--resume preserves session context).
		s.mu.Lock()
		s.lastTurnError = true
		s.lastTurnResult = "agent unresponsive: produced no output within the watchdog window; the process was killed and will restart"
		s.mu.Unlock()
		s.killProcess()
		return fmt.Errorf("turn watchdog: agent produced no output for %s", idle)
	}
}

// resetIdleTimer resets the idle timeout. If no messages arrive within the timeout,
// the process is killed to free resources.
func (s *WorkspaceSession) resetIdleTimer() {
	s.procMu.Lock()
	defer s.procMu.Unlock()

	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.idleTimer = time.AfterFunc(idleTimeout, func() {
		// Don't kill a process that's still doing work. running is loop-scoped:
		// true for the whole SendLoop including a long turn or the autohost LLM
		// judge between turns. The idle timer only resets on Send entry, so a
		// single >idleTimeout turn (or a slow judge) would otherwise be killed
		// mid-flight. Re-arm and re-check later; only a genuinely idle session
		// (no SendLoop) is reaped.
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if running {
			s.resetIdleTimer()
			return
		}
		slog.Info("agent: idle timeout, killing process", "workspaceID", s.workspaceID)
		s.mu.Lock()
		s.intentionalStop = true
		s.mu.Unlock()
		s.killProcess()
	})
}

// recoverSessionGoroutine is a defer-able panic boundary for the per-session
// background goroutines (SendLoop, readLoop, process monitor). A panic in any of
// these used to be UNRECOVERED and crash the entire multi-tenant server process
// (gin's recovery middleware only covers request handlers, not these detached
// goroutines). This logs the full stack (so the root cause is captured instead
// of lost in a fatal crash) and contains the blast radius to the one workspace.
// It is a safety net + instrumentation, NOT a substitute for fixing the
// underlying panic the stack reveals.
func recoverSessionGoroutine(where string, workspaceID int64) {
	if r := recover(); r != nil {
		slog.Error("agentproxy: recovered panic in session goroutine (contained; would have crashed the server)",
			"where", where, "workspaceID", workspaceID, "panic", r, "stack", string(debug.Stack()))
	}
}

// killProcess terminates the long-lived process.
func (s *WorkspaceSession) killProcess() {
	s.procMu.Lock()
	codexApp := s.codexApp
	if codexApp != nil {
		s.codexApp = nil
		s.codexThreadID = ""
		s.cmd = nil
		s.stdin = nil
		s.reader = nil
		s.stderrBuf = nil
		s.alive = false
	}
	s.procMu.Unlock()
	if codexApp != nil {
		// Flag the death as deliberate BEFORE closing: the app-server's event
		// loop reads this on process exit to keep an intentional kill from
		// surfacing as "exited unexpectedly" in the chat.
		codexApp.killRequested.Store(true)
		_ = codexApp.Close()
		slog.Info("agent: codex app-server killed", "workspaceID", s.workspaceID)
	}

	// Tear down the omp backend process (RPC over stdio) if one was started.
	s.mu.Lock()
	ompBackend := s.ompBackend
	s.ompBackend = nil
	s.mu.Unlock()
	if ompBackend != nil {
		_ = ompBackend.Close(context.Background())
		slog.Info("agent: omp backend killed", "workspaceID", s.workspaceID)
	}

	// Tear down the goose backend process (ACP over stdio) if one was started.
	s.mu.Lock()
	gooseBackend := s.gooseBackend
	s.gooseBackend = nil
	s.mu.Unlock()
	if gooseBackend != nil {
		_ = gooseBackend.Close(context.Background())
		slog.Info("agent: goose backend killed", "workspaceID", s.workspaceID)
	}

	// Tear down the niuniu-agent backend process (ACP over stdio) if one was
	// started.
	s.mu.Lock()
	niuniuAgentBackend := s.niuniuAgentBackend
	s.niuniuAgentBackend = nil
	s.mu.Unlock()
	if niuniuAgentBackend != nil {
		_ = niuniuAgentBackend.Close(context.Background())
		slog.Info("agent: niuniu-agent backend killed", "workspaceID", s.workspaceID)
	}

	// Tear down the cursor backend process (ACP over stdio) if one was started.
	s.mu.Lock()
	cursorBackend := s.cursorBackend
	s.cursorBackend = nil
	s.mu.Unlock()
	if cursorBackend != nil {
		_ = cursorBackend.Close(context.Background())
		slog.Info("agent: cursor backend killed", "workspaceID", s.workspaceID)
	}

	// Tear down the DSH backend process (ACP over stdio) if one was started.
	s.mu.Lock()
	dshBackend := s.dshBackend
	s.dshBackend = nil
	s.dshBackendKey = ""
	s.dshStartedMode = ""
	s.mu.Unlock()
	if dshBackend != nil {
		_ = dshBackend.Close(context.Background())
		slog.Info("agent: dsh backend killed", "workspaceID", s.workspaceID)
	}

	s.procMu.Lock()
	defer s.procMu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil && s.alive {
		s.stdin.Close()
		pid := s.cmd.Process.Pid
		// Kill the WHOLE process tree, not just the claude PID — otherwise child
		// tools / MCP servers orphan and keep running. (Req: "真实杀死 claude 进程".)
		if err := killPIDTree(pid); err != nil {
			slog.Warn("agent: tree-kill failed; falling back to single-process kill",
				"workspaceID", s.workspaceID, "pid", pid, "err", err)
			_ = s.cmd.Process.Kill()
		}
		// Cancel cmdCtx so CommandContext releases its wait goroutine/resources.
		if s.cancel != nil {
			s.cancel()
		}
		s.alive = false
		slog.Info("agent: process tree killed", "workspaceID", s.workspaceID, "pid", pid)
	}
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}

	// Unblock any Send() waiting on turnDone right now, instead of relying solely
	// on the process-monitor goroutine to observe the exit (it may lag, or — if
	// alive was already false — never fire for this turn). Lock order is
	// procMu → s.mu, matching ensureProcess. Buffered cap-1, non-blocking.
	s.mu.Lock()
	ch := s.turnDone
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// persistEventWithID saves an OutputEvent with a caller-specified ID.
// agentID attributes the message to a workspace_agent (0 = unknown, stored as NULL).
// writeQ returns the Queries hot-path event writes should use: the open
// batch-transaction Queries while a persist batch is active, else s.q.
// writeQ returns the session's query handle. Historically this routed into a
// batch transaction window (beginPersistBatch); that window deadlocked
// SQLite's single connection (see flushCodexBatch's NOTE) and was removed —
// kept as a seam so a future INSIDE-persistEvent batching has one place to
// hook.
func (s *WorkspaceSession) writeQ() *store.Queries {
	return s.q
}

func (s *WorkspaceSession) persistEventWithID(ctx context.Context, id string, ev OutputEvent, agentID int64) {
	isErr := int64(0)
	if ev.IsError {
		isErr = 1
	}
	params := store.CreateSessionMessageParams{
		ID:               id,
		SessionID:      s.workspaceID,
		AgentID:          sql.NullInt64{Int64: agentID, Valid: agentID != 0},
		Role:             ev.Role,
		Content:          ev.Content,
		MessageID:        ev.MessageId,
		EventType:        ev.Type,
		ToolName:         sql.NullString{String: ev.ToolName, Valid: ev.ToolName != ""},
		ToolInput:        sql.NullString{String: ev.ToolInput, Valid: ev.ToolInput != ""},
		ToolUseID:        sql.NullString{String: ev.ToolUseId, Valid: ev.ToolUseId != ""},
		IsError:          isErr,
		CostUsd:          sql.NullFloat64{Float64: ev.CostUsd, Valid: ev.CostUsd != 0},
		NumTurns:         sql.NullInt64{Int64: int64(ev.NumTurns), Valid: ev.NumTurns != 0},
		DurationMs:       sql.NullInt64{Int64: ev.DurationMs, Valid: ev.DurationMs != 0},
		InputTokens:      sql.NullInt64{Int64: int64(ev.InputTokens), Valid: ev.InputTokens != 0},
		OutputTokens:     sql.NullInt64{Int64: int64(ev.OutputTokens), Valid: ev.OutputTokens != 0},
		Attachments:      sql.NullString{},
	}
	s.writeQ().CreateSessionMessage(ctx, params)
	s.forwardMessageCreated(ctx, params)
	s.emitActivity(agentID, ev)
}

// persistEvent saves an OutputEvent to the database without broadcasting.
// agentID attributes the message to a workspace_agent (0 = unknown, stored as NULL).
func (s *WorkspaceSession) persistEvent(ctx context.Context, ev OutputEvent, agentID int64) {
	isErr := int64(0)
	if ev.IsError {
		isErr = 1
	}
	params := store.CreateSessionMessageParams{
		ID:               uuid.NewString(),
		SessionID:      s.workspaceID,
		AgentID:          sql.NullInt64{Int64: agentID, Valid: agentID != 0},
		Role:             ev.Role,
		Content:          ev.Content,
		MessageID:        ev.MessageId,
		EventType:        ev.Type,
		ToolName:         sql.NullString{String: ev.ToolName, Valid: ev.ToolName != ""},
		ToolInput:        sql.NullString{String: ev.ToolInput, Valid: ev.ToolInput != ""},
		ToolUseID:        sql.NullString{String: ev.ToolUseId, Valid: ev.ToolUseId != ""},
		IsError:          isErr,
		CostUsd:          sql.NullFloat64{Float64: ev.CostUsd, Valid: ev.CostUsd != 0},
		NumTurns:         sql.NullInt64{Int64: int64(ev.NumTurns), Valid: ev.NumTurns != 0},
		DurationMs:       sql.NullInt64{Int64: ev.DurationMs, Valid: ev.DurationMs != 0},
		InputTokens:      sql.NullInt64{Int64: int64(ev.InputTokens), Valid: ev.InputTokens != 0},
		OutputTokens:     sql.NullInt64{Int64: int64(ev.OutputTokens), Valid: ev.OutputTokens != 0},
		Attachments:      sql.NullString{},
	}
	s.writeQ().CreateSessionMessage(ctx, params)
	s.forwardMessageCreated(ctx, params)
	s.emitActivity(agentID, ev)
}

// emitActivity broadcasts a team:agent_activity event for envelope-level kinds
// (tool_use / tool_result / thinking). Non-envelope kinds and agentID==0 are
// silently skipped.
// Activity events are derived signals — they are NOT persisted to agent_messages.
func (s *WorkspaceSession) emitActivity(agentID int64, ev OutputEvent) {
	if agentID == 0 || s.hub == nil {
		return
	}
	var kind string
	switch ev.Type {
	case EventToolUse:
		kind = "tool_use"
	case EventToolResult:
		kind = "tool_result"
	case EventThinking:
		kind = "thinking"
	default:
		return
	}
	now := time.Now().UnixMilli()
	s.hub.Broadcast(s.workspaceID, OutputEvent{
		Type:        EventTeamAgentActivity,
		Ts:          now,
		WorkspaceId: s.workspaceID,
		AgentActivity: &AgentActivityData{
			WorkspaceAgentID: agentID,
			Activity: &ActivityEntry{
				Kind:       kind,
				ToolName:   ev.ToolName,
				OccurredAt: now,
			},
		},
	})
}

// persistAndBroadcast saves an OutputEvent to the database and broadcasts it.
// chatAttachment mirrors the SPA's ChatAttachment (web/src/types/api.ts) so
// agent messages can carry image attachments rendered by AttachmentPreview.
type chatAttachment struct {
	Path     string `json:"path"`
	Type     string `json:"type"` // "upload" | "ref"
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// agentImageDir is where agent-produced images land inside the workspace
// (workspace-root-relative, matching ChatAttachment.path semantics). The
// workspace root is a plain niuniu-managed directory — not a git repo — so a
// dotdir keeps the images out of the way while staying fetchable through the
// workspace file endpoint.
const agentImageDir = ".niuniu-images"

// emitAgentImages materializes agent-produced images (codex imagegen /
// image-view items) into workspace files and surfaces them as ONE assistant
// message with image attachments — rendered inline by AttachmentPreview.
func (s *WorkspaceSession) emitAgentImages(ctx context.Context, ev ParsedEvent, msgId string, agentID int64) {
	s.mu.Lock()
	workDir := s.workDir
	s.mu.Unlock()

	atts := make([]chatAttachment, 0, len(ev.Images))
	captions := make([]string, 0, len(ev.Images))
	for i, img := range ev.Images {
		att, cap, err := s.materializeAgentImage(workDir, img, i)
		if err != nil {
			slog.Warn("agent image: materialize failed", "workspaceID", s.workspaceID, "err", err)
			continue
		}
		if att == nil {
			continue
		}
		atts = append(atts, *att)
		if cap != "" {
			captions = append(captions, cap)
		}
	}
	if len(atts) == 0 {
		return
	}
	attJSON, err := json.Marshal(atts)
	if err != nil {
		slog.Warn("agent image: marshal attachments", "workspaceID", s.workspaceID, "err", err)
		return
	}
	content := strings.Join(captions, "\n\n")
	if content == "" {
		content = "Generated image"
	}
	out := NewOutputEvent(EventText, content, msgId, "assistant", s.workspaceID)
	out.Attachments = string(attJSON)
	textMsgID := fmt.Sprintf("%s-img-%d", msgId, time.Now().UnixNano())
	s.persistEventWithID(ctx, textMsgID, out, agentID)
	s.hub.Broadcast(s.workspaceID, out)
}

// materializeAgentImage turns one ImageBlock into a chat attachment: inline
// base64 is decoded and written under agentImageDir; path references are
// re-based onto the workspace root (absolute paths outside it are rejected).
func (s *WorkspaceSession) materializeAgentImage(workDir string, img adapter.ImageBlock, idx int) (*chatAttachment, string, error) {
	if img.Path != "" {
		rel := workspaceRelativePath(workDir, img.Path)
		if rel == "" {
			return nil, "", fmt.Errorf("image path outside workspace: %s", img.Path)
		}
		return &chatAttachment{
			Path: rel,
			Type: "ref",
			Name: filepath.Base(rel),
		}, img.Caption, nil
	}
	if img.Data == "" {
		return nil, "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil {
		return nil, "", fmt.Errorf("decode image: %w", err)
	}
	dir := filepath.Join(workDir, agentImageDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	name := fmt.Sprintf("codex-%d-%d%s", time.Now().UnixMilli(), idx, imageExtFor(img.MimeType))
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, raw, 0o600); err != nil {
		return nil, "", err
	}
	rel := filepath.ToSlash(filepath.Join(agentImageDir, name))
	return &chatAttachment{
		Path:     rel,
		Type:     "upload",
		Name:     name,
		MimeType: img.MimeType,
		Size:     int64(len(raw)),
	}, img.Caption, nil
}

// workspaceRelativePath converts an agent-reported image path into a
// workspace-root-relative slash path; "" when the path is absolute outside
// workDir (not renderable through the workspace file endpoint).
func workspaceRelativePath(workDir, p string) string {
	p = strings.TrimPrefix(p, "file://")
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		return filepath.ToSlash(filepath.Clean(p))
	}
	if workDir == "" {
		return ""
	}
	rel, err := filepath.Rel(workDir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func imageExtFor(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

// agentID attributes the message to a workspace_agent (0 = unknown, stored as NULL).
func (s *WorkspaceSession) persistAndBroadcast(ctx context.Context, ev OutputEvent, agentID int64) {
	s.persistEvent(ctx, ev, agentID)
	s.hub.Broadcast(s.workspaceID, ev)
}

// Stop cancels the running process and updates DB status immediately.
// The session ID is preserved so the next message resumes with --resume.
func (s *WorkspaceSession) Stop(ctx context.Context) error {
	// Signal the (possibly blocked) SendLoop to terminate BEFORE killing the
	// process. killProcess unblocks an in-flight Send via turnDone; SendLoop
	// then sees stopRequested and exits instead of autohost-continuing.
	s.mu.Lock()
	s.stopRequested = true
	s.intentionalStop = true
	s.mu.Unlock()
	s.killProcess()
	s.mu.Lock()
	s.running = false
	s.status = StatusIdle
	s.mu.Unlock()
	// A user interrupt is a full stop: drop any pending future wakeup so the
	// Enqueue gate opens and a manual send right after Stop runs immediately,
	// instead of re-queueing behind the agent's stale "check back later" timer.
	s.clearPendingWakeups()
	s.emitBgTaskNotify()
	s.q.UpdateSessionAgentStatus(ctx, store.UpdateSessionAgentStatusParams{
		AgentPid:    sql.NullInt64{Valid: false},
		AgentStatus: sql.NullString{String: "idle", Valid: true},
		ID:          s.workspaceID,
	})
	if s.statusHook != nil {
		s.statusHook.OnAgentEvent(ctx, s.workspaceID, "done")
	}
	// Immediately notify the frontend so it exits the running state.
	// SendLoop will also broadcast EventIdle when the process exits, but
	// that may take time. Broadcasting here ensures a fast UI response.
	s.hub.Broadcast(s.workspaceID, NewOutputEvent(EventIdle, "", "", "system", s.workspaceID))
	// Mirror the SendLoop turn-completion broadcast so the React Query
	// `['workspace', id]` cache gets invalidated by the notification
	// dispatcher (INVALIDATION_MAP['workspace']). Without this, the chat
	// input badge stays "running" even though DB was updated to "idle"
	// — until a manual page refresh. SendLoop's own broadcast (line ~1545)
	// only fires when the agent process emits a result event; killing the
	// process bypasses that path entirely.
	if s.notifyHub != nil && !s.isTemporary {
		ws, wsErr := s.q.GetSession(ctx, s.workspaceID)
		var ownerType string
		var ownerID int64
		if wsErr != nil {
			slog.Warn("agent_done: GetSession failed in Stop; broadcasting with zero owner",
				"workspace_id", s.workspaceID, "error", wsErr)
		} else {
			ownerType = ws.OwnerType
			ownerID = ws.OwnerID
		}
		// Manual stop is "needs_review" semantics — same as natural completion.
		s.notifyHub.Broadcast(notify.Notification{
			Topic:     notify.TopicWorkspace,
			Action:    "agent_done",
			ID:        s.workspaceID,
			OwnerType: ownerType,
			OwnerID:   ownerID,
			Extra: map[string]any{
				"status":                "needs_review",
				"should_alert_user_ids": []int64{}, // user-initiated stop — no toast spam
			},
		})
	}
	return nil
}

// ClearSession resets the session ID and kills the process.
// The next message starts a fresh conversation.
func (s *WorkspaceSession) ClearSession(ctx context.Context) {
	s.killProcess()

	s.mu.Lock()
	s.sessionId = ""
	s.mu.Unlock()

	s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
		AgentSessionID:     sql.NullString{Valid: false},
		AgentRuntimeStatus: sql.NullString{String: string(StatusIdle), Valid: true},
		ID:            s.workspaceID,
	})
}

func normalizedCliType(cliType string) string {
	switch cliType {
	case "codex":
		return "codex"
	case "qwen":
		return "qwen"
	case "omp":
		return "omp"
	case "goose":
		return "goose"
	case "cursor":
		return "cursor"
	case "niuniu":
		return "niuniu"
	case "dsh":
		return "dsh"
	}
	return "claude"
}

// taskToEventData converts a store.SessionAgentTask to an event.TaskData pointer.
func taskToEventData(t store.SessionAgentTask) *event.TaskData {
	td := &event.TaskData{
		ID:          t.ID,
		AgentTaskId: t.AgentTaskID,
		Subject:     t.Subject,
		Description: t.Description,
		ActiveForm:  t.ActiveForm,
		Status:      t.Status,
		Phase:       t.Phase,
		MessageId:   t.MessageID,
		BatchId:     t.BatchID,
	}
	if t.StartedAt.Valid {
		ms := t.StartedAt.Time.UnixMilli()
		td.StartedAt = &ms
	}
	if t.CompletedAt.Valid {
		ms := t.CompletedAt.Time.UnixMilli()
		td.CompletedAt = &ms
	}
	return td
}

// isTaskTool returns true if the tool name is a task-tracking tool.
func isTaskTool(name string) bool {
	switch name {
	case "TaskCreate", "TaskUpdate", "TodoWrite":
		return true
	}
	return false
}

// parseAndPersistTask dispatches to handleTaskCreate or handleTaskUpdate based on tool name.
func (s *WorkspaceSession) parseAndPersistTask(ctx context.Context, toolName, toolUseId, fullInput, msgId string) {
	if s.taskBatchId == "" {
		s.taskBatchId = uuid.NewString()
	}

	switch toolName {
	case "TaskCreate":
		s.handleTaskCreate(ctx, toolUseId, fullInput, msgId)
	case "TaskUpdate":
		s.handleTaskUpdate(ctx, fullInput, msgId)
	case "TodoWrite":
		s.handleTodoWrite(ctx, toolUseId, fullInput, msgId)
	}
}

func (s *WorkspaceSession) handleTaskCreate(ctx context.Context, toolUseId, fullInput, msgId string) {
	var input struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
		ActiveForm  string `json:"activeForm"`
		Metadata    struct {
			Phase string `json:"phase"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(fullInput), &input); err != nil {
		slog.Warn("task create: parse failed", "workspaceID", s.workspaceID, "err", err)
		return
	}

	phase := input.Metadata.Phase
	if phase == "" {
		phase = "tasks"
	}

	taskRunID := s.ActiveRunID()
	task, err := s.q.UpsertSessionTask(ctx, store.UpsertSessionTaskParams{
		SessionID:  s.workspaceID,
		AgentTaskID:  toolUseId,
		Subject:      input.Subject,
		Description:  input.Description,
		ActiveForm:   input.ActiveForm,
		Status:       "pending",
		Phase:        phase,
		MessageID:    msgId,
		BatchID:      s.taskBatchId,
		HarnessRunID: sql.NullInt64{Int64: taskRunID, Valid: taskRunID != 0},
	})
	if err != nil {
		slog.Warn("task create: db upsert failed", "workspaceID", s.workspaceID, "err", err)
		return
	}

	if s.pendingTaskCreates == nil {
		s.pendingTaskCreates = make(map[string]bool)
	}
	s.pendingTaskCreates[toolUseId] = true

	ev := NewOutputEvent(EventTaskUpdate, "", msgId, "system", s.workspaceID)
	ev.TaskData = taskToEventData(task)
	s.hub.Broadcast(s.workspaceID, ev)
}

func (s *WorkspaceSession) handleTaskUpdate(ctx context.Context, fullInput, msgId string) {
	var input struct {
		TaskId     string `json:"taskId"`
		Status     string `json:"status"`
		Subject    string `json:"subject"`
		ActiveForm string `json:"activeForm"`
	}
	if err := json.Unmarshal([]byte(fullInput), &input); err != nil {
		slog.Warn("task update: parse failed", "workspaceID", s.workspaceID, "err", err)
		return
	}

	if s.taskIdMap == nil {
		slog.Debug("task update: taskIdMap not initialized", "workspaceID", s.workspaceID)
		return
	}

	agentTaskId, ok := s.taskIdMap[input.TaskId]
	if !ok {
		slog.Debug("task update: taskId not found in map", "taskId", input.TaskId, "workspaceID", s.workspaceID)
		return
	}

	updated, err := s.q.UpdateSessionTaskByAgent(ctx, store.UpdateSessionTaskByAgentParams{
		SessionID:   s.workspaceID,
		AgentTaskID:   agentTaskId,
		NewSubject:    input.Subject,
		NewActiveForm: input.ActiveForm,
		NewStatus:     input.Status,
	})
	if err != nil {
		slog.Warn("task update: db update failed", "workspaceID", s.workspaceID, "err", err)
		return
	}

	ev := NewOutputEvent(EventTaskUpdate, "", msgId, "system", s.workspaceID)
	ev.TaskData = taskToEventData(updated)
	s.hub.Broadcast(s.workspaceID, ev)
}

// handleTodoWrite handles the TodoWrite tool which can act as both create and update.
// It supports two input formats:
//   - Single task format (same as TaskCreate): {"subject": "...", ...}
//   - Todos array format: {"todos": [{"id": "...", "content": "...", "status": "..."}]}
//
// For the array format, each TodoWrite call carries the FULL desired state of
// the todo list. We reconcile it against existing tasks for this batch:
//   - agent_task_id is derived from todo.ID (if Claude provides one) or from a
//     hash of todo.content, so identical todos collapse to the same row across
//     calls via UPSERT.
//   - Same-content duplicates within a single array are disambiguated by
//     appending an occurrence suffix.
//   - Tasks present in earlier calls but absent from this one are marked
//     'deleted' so they disappear from the UI.
func (s *WorkspaceSession) handleTodoWrite(ctx context.Context, toolUseId, fullInput, msgId string) {
	// Try TaskCreate-style format first (single task with subject field).
	var singleInput struct {
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal([]byte(fullInput), &singleInput); err == nil && singleInput.Subject != "" {
		s.handleTaskCreate(ctx, toolUseId, fullInput, msgId)
		return
	}

	// Try todos array format.
	var arrayInput struct {
		Todos []struct {
			ID         string `json:"id"`
			Content    string `json:"content"`
			Status     string `json:"status"`
			ActiveForm string `json:"activeForm"`
		} `json:"todos"`
	}
	// Note: an empty todos array would skip SessionMarkBatchTasksDeletedExcept; the
	// generated SQLite binding rewrites an empty IN-slice to `NOT IN (NULL)`,
	// which evaluates to UNKNOWN and deletes nothing. Treat empty as
	// "unrecognized" so a future "clear all" caller doesn't silently no-op.
	if err := json.Unmarshal([]byte(fullInput), &arrayInput); err == nil && len(arrayInput.Todos) > 0 {
		seen := make(map[string]bool, len(arrayInput.Todos))
		keepIds := make([]string, 0, len(arrayInput.Todos))
		taskRunID := s.ActiveRunID()

		for _, todo := range arrayInput.Todos {
			status := normalizeTodoStatus(todo.Status)

			// Stable agent_task_id derivation:
			//   1. Explicit todo.id from the caller (preferred — survives renames).
			//   2. Otherwise hash(content) — same content keeps the same row.
			//   3. Same-content duplicates within one array get a suffix.
			var agentTaskId string
			if todo.ID != "" {
				agentTaskId = "todo-id-" + todo.ID
				if s.taskIdMap == nil {
					s.taskIdMap = make(map[string]string)
				}
				s.taskIdMap[todo.ID] = agentTaskId
			} else {
				base := contentHashTaskID(todo.Content)
				agentTaskId = base
				for n := 1; seen[agentTaskId]; n++ {
					agentTaskId = fmt.Sprintf("%s#%d", base, n)
				}
			}
			seen[agentTaskId] = true
			keepIds = append(keepIds, agentTaskId)

			task, err := s.q.UpsertSessionTask(ctx, store.UpsertSessionTaskParams{
				SessionID:  s.workspaceID,
				AgentTaskID:  agentTaskId,
				Subject:      todo.Content,
				Description:  "",
				ActiveForm:   todo.ActiveForm,
				Status:       "pending",
				Phase:        "tasks",
				MessageID:    msgId,
				BatchID:      s.taskBatchId,
				HarnessRunID: sql.NullInt64{Int64: taskRunID, Valid: taskRunID != 0},
			})
			if err != nil {
				slog.Warn("todoWrite: upsert failed", "workspaceID", s.workspaceID, "agentTaskId", agentTaskId, "err", err)
				continue
			}

			// Funnel non-pending status through UpdateSessionTaskByAgent so
			// started_at / completed_at get auto-stamped on transition.
			if status != "pending" {
				if updated, err := s.q.UpdateSessionTaskByAgent(ctx, store.UpdateSessionTaskByAgentParams{
					SessionID:   s.workspaceID,
					AgentTaskID:   agentTaskId,
					NewSubject:    todo.Content,
					NewActiveForm: todo.ActiveForm,
					NewStatus:     status,
				}); err == nil {
					task = updated
				} else {
					slog.Warn("todoWrite: status update failed", "workspaceID", s.workspaceID, "agentTaskId", agentTaskId, "err", err)
				}
			}

			ev := NewOutputEvent(EventTaskUpdate, "", msgId, "system", s.workspaceID)
			ev.TaskData = taskToEventData(task)
			s.hub.Broadcast(s.workspaceID, ev)
		}

		if err := s.q.SessionMarkBatchTasksDeletedExcept(ctx, store.SessionMarkBatchTasksDeletedExceptParams{
			SessionID: s.workspaceID,
			BatchID:     s.taskBatchId,
			KeepIds:     keepIds,
		}); err != nil {
			slog.Warn("todoWrite: reconcile-delete failed", "workspaceID", s.workspaceID, "err", err)
		}
		return
	}

	slog.Debug("todoWrite: unrecognized format", "workspaceID", s.workspaceID, "input", fullInput[:min(200, len(fullInput))])
}

// contentHashTaskID derives a stable agent_task_id from a todo's content.
// Same content always yields the same id, so repeated TodoWrite calls
// collapse identical todos onto the same row via UPSERT instead of inserting
// fresh rows each time.
// normalizeTodoStatus maps a TodoWrite status onto the workspace_tasks CHECK
// allow-list ('pending','in_progress','completed','deleted','interrupted').
// Agents (notably codex plan updates) emit vendor-specific or newer status
// values that would otherwise violate the constraint and silently drop the
// whole task update (SQLSTATE 23514). Empty/unknown → pending (a just-added
// todo hasn't started).
func normalizeTodoStatus(status string) string {
	switch status {
	case "in_progress", "completed", "deleted", "interrupted":
		return status
	case "":
		return "pending"
	default:
		// Unknown vendor value: keep the row alive as pending rather than
		// violating the CHECK. in-progress synonyms still map correctly.
		switch status {
		case "in-progress", "running", "active", "started":
			return "in_progress"
		case "done", "success", "finished":
			return "completed"
		case "cancelled", "canceled", "aborted":
			return "deleted"
		}
		return "pending"
	}
}

func contentHashTaskID(content string) string {
	h := sha256.Sum256([]byte(content))
	return "todo-c-" + hex.EncodeToString(h[:8])
}

// gcInflightLoop runs every 10 seconds, sweeps stale entries from each
// session's InflightTracker, and emits a bg_task notify for any workspace
// whose tracker actually changed. Exits when Stop() closes p.stopCh.
//
// 10s is matched to "wakeup ScheduledFor expiry" — when a wakeup's scheduled
// time passes, GCStale removes the entry on the next tick so the sidebar
// bg-task count decreases within ~10s of the wakeup firing. Bash[bg] /
// subagent zombie thresholds (1h / 30m) still gate their own removal, so the
// faster tick is overhead-cheap for those: their stale check returns false
// immediately. Per-workspace bg_task notify is debounced 200ms downstream.
func (p *AgentProxy) gcInflightLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
		}
		now := time.Now()
		p.mu.Lock()
		sessions := make([]*WorkspaceSession, 0, len(p.sessions))
		for _, s := range p.sessions {
			sessions = append(sessions, s)
		}
		p.mu.Unlock()
		for _, s := range sessions {
			if s.inflight == nil {
				continue
			}
			p.gcSessionInflight(s, now)
		}
	}
}

// gcSessionInflight runs one GC pass for a single session: sweeps stale
// in-flight entries (expired wakeups / zombie subagents / dead bg shells) and
// — the part that makes expired WAKEUPS safe to collect — resumes the
// workspace when the collected wakeup was its only reason to stay "running".
//
// An agent's ScheduleWakeup defers finalize (finalizeSendLoopTurn keeps
// agent_status 'running' while a future wakeup is pending) and Enqueue queues
// messages behind it, both promising the wakeup's resume will re-enter
// SendLoop and drain. Before this resume existed, an expired wakeup was
// silently deleted: the queue drained NEVER and the workspace sat "running"
// forever (team edition: every message stuck in 排队).
func (p *AgentProxy) gcSessionInflight(s *WorkspaceSession, now time.Time) {
	ctx := context.Background()
	removed := s.inflight.GCStale(now)

	// Process-tree probe to keep the displayed Bash[bg] count in sync
	// with the OS truth.
	//
	// Claude CLI never exposes a Bash[bg] shell's OS PID — bash_id is
	// an opaque internal handle. So we can't identify WHICH specific
	// shells died; we can only ask the OS "how many shell descendants
	// does the CLI process have right now?" and reconcile counts:
	//
	//   alive == 0 and bashCount > 0  → clear all (confirmed zombies)
	//   0 < alive < bashCount         → trim down to alive (partial die)
	//   alive >= bashCount            → leave alone (counts match, or
	//                                    extras are subagent shells we
	//                                    don't track)
	//
	// Trim victims are picked deterministically (no-BashID first, then
	// oldest StartedAt) so the count is honest even if identities
	// aren't precise — sidebar shows what the user actually has running.
	// Probe returns -1 on OS error — skip on the safe side rather than
	// risk wrongly clearing live shells.
	bashCount := s.inflight.CountByKind(BgTaskBash)
	if bashCount > 0 {
		cliPid := s.cliProcessPid()
		if cliPid > 0 {
			alive := countAliveShellDescendantsFn(cliPid)
			switch {
			case alive == 0:
				cleared := s.inflight.ClearBash()
				if len(cleared) > 0 {
					slog.Info("agentproxy: cleared bash entries — no shell descendants",
						"workspace_id", s.workspaceID, "cleared", len(cleared))
					removed = append(removed, cleared...)
				}
			case alive > 0 && alive < bashCount:
				trimmed := s.inflight.TrimBashTo(alive)
				if len(trimmed) > 0 {
					slog.Info("agentproxy: trimmed bash entries to match shell count",
						"workspace_id", s.workspaceID,
						"before", bashCount, "after", alive, "trimmed", len(trimmed))
					removed = append(removed, trimmed...)
				}
			}
		}
	}

	expiredWakeup := false
	if len(removed) > 0 {
		for _, r := range removed {
			if r.Kind == BgTaskWakeup {
				expiredWakeup = true
				continue
			}
			slog.Warn("agentproxy: stale bg task GC'd",
				"workspace_id", s.workspaceID,
				"kind", r.Kind,
				"tool_use_id", r.ToolUseID,
				"started_at", r.StartedAt)
		}
		s.emitBgTaskNotify()
	}

	// Reconcile the deferred-finalize promises. Two things can hold this
	// workspace "running" with the loop gone: an expired wakeup that was just
	// swept (its resume promise is GC-backed — handled below), and the autohost
	// bg-wait flag (autohostScheduledWait), which holds BOTH finalize
	// (finalizeSendLoopTurn) and the Enqueue gate closed on the promise that a
	// scheduler resume will re-enter SendLoop. That promise can die — its
	// one-shot timer is consumed by a busy-skip, lost to a restart, or never
	// registered — and nothing else ever re-checked it, stranding the
	// workspace "running" with every message stuck queued forever. Verify the
	// promise; when dead, clear the flag and honor the deferred finalize.
	s.mu.Lock()
	live := s.running
	waiting := s.autohostScheduledWait
	s.mu.Unlock()
	if !expiredWakeup && !waiting {
		return
	}
	if live {
		return
	}
	if waiting {
		armed := false
		if s.parent != nil {
			s.parent.mu.RLock()
			sched := s.parent.rateLimitSched
			s.parent.mu.RUnlock()
			if sched != nil && sched.HasArmedAutoResume(ctx, s.workspaceID) {
				armed = true
			}
		}
		if armed {
			// A live resume owns re-entry; keep waiting.
			return
		}
		s.mu.Lock()
		s.autohostScheduledWait = false
		s.mu.Unlock()
		waiting = false
		slog.Warn("agentproxy: dead autohost wait promise — cleared flag, reconciling stuck workspace",
			"workspace_id", s.workspaceID)
	}
	if s.PendingCount(ctx) > 0 {
		// Queued messages exist: pop the first and hand it to a fresh SendLoop
		// (NOT Deliver — Deliver would Enqueue the same content back). The new
		// loop starts on this message and its own dequeue drains the rest.
		content, attach := s.dequeue(ctx)
		if content != "" {
			slog.Info("agentproxy: expired wakeup / dead wait — resuming loop to drain queue",
				"workspace_id", s.workspaceID, "remaining", s.PendingCount(ctx))
			go s.SendLoop(ctx, s.workDir, content, attach)
			return
		}
		// Dequeue failed — fall through: finalizing beats stranding on a
		// silent no-op (the queued item stays for the next loop to drain).
	}
	// Queue empty: nothing will ever re-enter, so run the finalize tail the
	// deferred finalize skipped — flip agent_status / kanban out of "running".
	if s.hasPendingFutureWakeup() {
		return
	}
	// Re-check liveness: between the check above and here, the armed resume
	// (or a concurrent dispatcher) may have started a loop — it now owns the
	// lifecycle and its own finalize.
	s.mu.Lock()
	live = s.running
	s.mu.Unlock()
	if live {
		return
	}
	slog.Info("agentproxy: expired wakeup — finalizing stale 'running' workspace",
		"workspace_id", s.workspaceID)
	s.finalizeSendLoopTurn(ctx, false, "", false)
}

// Stop shuts down the AgentProxy's background goroutine (gcInflightLoop) and
// the underlying SessionHub ping loop. Safe to call multiple times (idempotent
// via sync.Once). Called at server shutdown and in tests via t.Cleanup.
func (p *AgentProxy) Stop() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
		p.hub.Stop()
	})
}

// defaultSafeToolsLocal mirrors service.DefaultSafeTools. Duplicated here
// because service already imports agentproxy (team_dispatch.go,
// workspace.go), so an agentproxy → service import would form a cycle. Keep
// in sync with service/permission_matcher.go's DefaultSafeTools.
var defaultSafeToolsLocal = []string{"Read", "Glob", "Grep", "LS", "NotebookRead", "TodoRead"}

// AutohostMode is kept in agentproxy for existing call sites; the CLI mapping
// lives in adapter.BuildClaudePermissionArgs.
const AutohostMode = adapter.AutohostMode

// buildPermissionArgs returns the CLI flags governing Claude permissions:
// --permission-mode, optional --permission-prompt-tool (gated on MCP
// availability for default/acceptEdits modes), and --allowedTools merged
// from defaults + user-supplied CSV. Pure function for testability.
func buildPermissionArgs(mode string, userAllowedCSV string, mcpAvailable bool) []string {
	return adapter.BuildClaudePermissionArgs(mode, userAllowedCSV, mcpAvailable)
}

func adapterEnvHasKey(env []adapter.EnvVar, key string) bool {
	for _, e := range env {
		if e.Key == key {
			return true
		}
	}
	return false
}
