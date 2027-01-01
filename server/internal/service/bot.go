package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotStatusActive   = "active"
	BotStatusPaused   = "paused"
	BotStatusArchived = "archived"

	BotTaskTypeAgent    = "agent"
	BotTaskTypeTerminal = "terminal"

	BotTaskStatusQueued       = "queued"
	BotTaskStatusRunning      = "running"
	BotTaskStatusWaitingHuman = "waiting_human"
	BotTaskStatusBlocked      = "blocked"
	BotTaskStatusDone         = "done"
	BotTaskStatusFailed       = "failed"
	BotTaskStatusCancelled    = "cancelled"
	BotTaskStatusArchived     = "archived"

	BotTaskSourceUser       = "user"
	BotTaskSourceBot        = "bot"
	BotTaskSourceAutomation = "automation"
	BotTaskSourceIM         = "im"

	BotTaskWorkspaceCleanupDeleted = "deleted"
	BotTaskWorkspaceCleanupSkipped = "skipped"
	BotTaskWorkspaceCleanupFailed  = "failed"

	BotRunStatusQueued       = "queued"
	BotRunStatusRunning      = "running"
	BotRunStatusWaitingHuman = "waiting_human"
	BotRunStatusDone         = "done"
	BotRunStatusFailed       = "failed"
	BotRunStatusCancelled    = "cancelled"

	BotTriggerManual     = "manual"
	BotTriggerMessage    = "message"
	BotTriggerBot        = "bot"
	BotTriggerAutomation = "automation"
	BotTriggerIM         = "im"
	BotTriggerWebhook    = "webhook"

	ProjectResolutionExplicit      = "explicit"
	ProjectResolutionBinding       = "binding_default"
	ProjectResolutionBotDefault    = "bot_default"
	ProjectResolutionClarification = "clarification"
)

var (
	ErrBotNotFound          = errors.New("bot not found")
	ErrBotNameRequired      = errors.New("bot name is required")
	ErrBotInvalidOwner      = errors.New("invalid owner")
	ErrBotOwnerMismatch     = errors.New("owner mismatch")
	ErrBotInvalidStatus     = errors.New("invalid bot status")
	ErrBotInvalidSettings   = errors.New("invalid bot settings")
	ErrBotSensitiveSetting  = errors.New("bot settings must not contain secrets")
	ErrBotInvalidProject    = errors.New("invalid project")
	ErrBotProjectNotFound   = errors.New("bot project association not found")
	ErrBotInvalidWorkspace  = errors.New("invalid workspace")
	ErrBotWorkspaceInUse    = errors.New("workspace is already linked to another task")
	ErrBotMainWorkspaceUsed = errors.New("workspace is not available for tasks")
	ErrBotInvalidTaskType   = errors.New("invalid task type")
	ErrBotTaskTitleRequired = errors.New("task title is required")
	ErrBotInvalidTaskStatus = errors.New("invalid task status")
	ErrBotInvalidSource     = errors.New("invalid task source")
	ErrBotInvalidMetadata   = errors.New("invalid task metadata")
	ErrBotTaskNotFound      = errors.New("bot task not found")
	ErrBotInvalidTrigger    = errors.New("invalid run trigger type")
	ErrBotInvalidRunStatus  = errors.New("invalid run status")
	ErrBotRunNotFound       = errors.New("bot run not found")

	ErrBotWorkspacePathNotAllowed  = errors.New("task workspace path is outside the allowed bot workspace root")
	ErrBotWorkspaceProjectMismatch = errors.New("workspace does not belong to the task project")
	ErrBotTerminalAgentDisabled    = errors.New("terminal task does not start an agent session")

	ErrBotMainWorkspaceUnavailable = errors.New("bot main workspace provisioning is unavailable")
	ErrBotMainWorkspaceManaged     = errors.New("bot main workspace is managed automatically")
	ErrBotTaskMainChatOnly         = errors.New("bot task creation is only available in the bot main conversation")
	ErrBotTaskAlreadyRunning       = errors.New("bot task is already running")
	ErrBotTaskArchived             = errors.New("bot task is archived")
	ErrBotTaskStartUnavailable     = errors.New("bot task agent runner is unavailable")
	ErrBotTaskNotContinuable       = errors.New("only done, failed or cancelled tasks can be continued")
	ErrBotTaskInstructionRequired  = errors.New("continue instruction is required")
)

// ProjectResolution is the outcome of applying the Bot project resolution
// order: explicit -> automation/IM binding default -> Bot default ->
// clarification. An executable Run is only created when ProjectID is set.
type ProjectResolution struct {
	ProjectID           *int64  `json:"project_id,omitempty"`
	Source              string  `json:"source"`
	NeedsClarification  bool    `json:"needs_clarification"`
	CandidateProjectIDs []int64 `json:"candidate_project_ids,omitempty"`
}

// ProjectClarificationError is returned when a project-bound operation cannot
// resolve a target project and must ask the user before creating anything.
type ProjectClarificationError struct {
	Resolution ProjectResolution
}

func (e *ProjectClarificationError) Error() string {
	return "project resolution required"
}

// ResolveProjectInput carries the explicit and binding-level defaults that
// participate in the Bot project resolution order.
type ResolveProjectInput struct {
	ExplicitProjectID     *int64
	BoundDefaultProjectID *int64
}

// BotTaskNotifier receives Bot task lifecycle updates so IM chat bindings can
// push task progress/result notifications. *IMBotService satisfies it; when nil
// (unit tests, headless runtimes) notifications are simply skipped.
type BotTaskNotifier interface {
	NotifyBotTaskProgress(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session, event string)
}

// BotProcessingReactionClearer is an optional capability of the task notifier:
// when a task is stopped/deleted without an agent_done/agent_failed event, the
// service still clears the "processing" markers recorded for its workspace.
type BotProcessingReactionClearer interface {
	ClearProcessingReactions(ctx context.Context, workspaceID int64)
}

// BotService owns Bot CRUD, project association, project resolution and the
// base task/run API reused by later task and automation phases.
type BotService struct {
	q              *store.Queries
	db             *store.DB
	authz          *Authz
	workspaces     *SessionService
	dataDir        string
	notifier       BotTaskNotifier
	deliverer      MessageDeliverer
	sessionStopper WorkspaceSessionStopper
	memoryAuto     *BotMemoryAutoCapture
	usageHook      func(ctx context.Context, taskID int64)
	refresher      BotContextRefresher

	sceneLayers           *SceneLayerService
	sceneSemanticSelector TaskSceneSemanticSelector
	nodeExec              *NodeExecutionService

	taskStartMu  sync.Mutex
	taskAutoOnce sync.Once

	taskMaxConcurrentPerBot   int
	taskMaxConcurrentPerOwner int

	taskMsgMu   sync.Mutex
	taskMsgHits map[string][]time.Time
	taskMsgNow  func() time.Time

	taskMetaMu sync.Mutex
}

// SetContextRefresher wires the workspace context refresher so Bot creation,
// settings updates and task workspace provisioning immediately materialize the
// generated SOUL.md / MEMORY.md files and managed instruction block.
func (s *BotService) SetContextRefresher(r BotContextRefresher) {
	s.refresher = r
}

func (s *BotService) refreshBotContext(ctx context.Context, bot store.Bot) {
	if s.refresher == nil {
		return
	}
	refreshBotOwnedWorkspaces(ctx, s.q, s.refresher, bot)
}

func (s *BotService) refreshWorkspaceContext(ctx context.Context, workspaceID int64) {
	if s.refresher == nil || workspaceID <= 0 {
		return
	}
	if err := s.refresher.RefreshBotContext(ctx, workspaceID); err != nil {
		slog.Warn("bot: refresh workspace context failed", "workspace_id", workspaceID, "error", err)
	}
}

// SetTaskNotifier wires the optional IM/task progress notifier.
func (s *BotService) SetTaskNotifier(n BotTaskNotifier) { s.notifier = n }

// clearProcessingReactionsForWorkspace best-effort clears any IM "processing"
// marker recorded for wsID when its task is stopped/deleted (no agent event).
func (s *BotService) clearProcessingReactionsForWorkspace(ctx context.Context, wsID int64) {
	if s == nil || s.notifier == nil || wsID <= 0 {
		return
	}
	if c, ok := s.notifier.(BotProcessingReactionClearer); ok {
		c.ClearProcessingReactions(ctx, wsID)
	}
}

// SetMessageDeliverer wires the agent delivery path used to start Agent tasks.
func (s *BotService) SetMessageDeliverer(d MessageDeliverer) { s.deliverer = d }

// WorkspaceSessionStopper stops the live agent/terminal session running in a
// workspace. Wired to agentproxy from server.go so this package does not
// depend on a concrete session runtime at construction time.
type WorkspaceSessionStopper func(ctx context.Context, workspaceID int64) error

// SetWorkspaceSessionStopper wires the callback used to stop a task
// workspace's running session when a task is stopped or deleted.
func (s *BotService) SetWorkspaceSessionStopper(fn WorkspaceSessionStopper) {
	s.sessionStopper = fn
}

// SetMemoryAuto wires the Bot automatic memory extraction pipeline so task and
// run terminal outcomes feed bot_memories without a manual API call.
func (s *BotService) SetMemoryAuto(m *BotMemoryAutoCapture) { s.memoryAuto = m }

// SetTaskUsageHook wires a callback invoked whenever a task-linked bot run is
// updated, so automation runs can settle real token/cost usage.
func (s *BotService) SetTaskUsageHook(fn func(ctx context.Context, taskID int64)) {
	s.usageHook = fn
}

func (s *BotService) notifyTaskUsage(ctx context.Context, taskID int64) {
	if s.usageHook == nil || taskID <= 0 {
		return
	}
	s.usageHook(ctx, taskID)
}

func NewBotService(q *store.Queries, db *sql.DB, authz *Authz) *BotService {
	return &BotService{q: q, db: store.Wrap(db), authz: authz, taskMsgNow: time.Now}
}

// SetWorkspaceService wires the workspace service used for Bot main
// workspaces and for provisioning task workspaces (project worktrees for
// agent/project-bound terminal tasks, and owner-isolated sandbox directories
// for unbound terminal tasks).
func (s *BotService) SetWorkspaceService(ws *SessionService) {
	s.workspaces = ws
}

// SetDataDir sets the owner data root used to validate that task workspaces
// stay inside the owner-controlled workspace directory.
func (s *BotService) SetDataDir(dir string) {
	s.dataDir = dir
}

// IsTerminalTaskWorkspace reports whether the workspace is linked to a
// terminal bot task, which must never start an agent session.
func (s *BotService) IsTerminalTaskWorkspace(ctx context.Context, workspaceID int64) (bool, error) {
	task, err := s.q.GetSession(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return task.Kind == BotTaskTypeTerminal, nil
}

// EnsureAgentAllowedOnWorkspace rejects agent/session starts on terminal task
// workspaces. Non-bot workspaces and agent task workspaces are allowed.
func (s *BotService) EnsureAgentAllowedOnWorkspace(ctx context.Context, workspaceID int64) error {
	terminal, err := s.IsTerminalTaskWorkspace(ctx, workspaceID)
	if err != nil {
		return err
	}
	if terminal {
		return ErrBotTerminalAgentDisabled
	}
	return nil
}

// ValidateTerminalWorkspace keeps terminal sessions confined to the owner's
// controlled workspace directory. Workspaces without a linked bot task are
// left to the existing terminal rules (legacy/studio workspaces).
func (s *BotService) ValidateTerminalWorkspace(ctx context.Context, ws store.Session) error {
	task, err := s.q.GetSession(ctx, ws.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.OwnerType != ws.OwnerType || task.OwnerID != ws.OwnerID {
		return ErrBotOwnerMismatch
	}
	return s.validateWorkspacePath(OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}, ws)
}

// ValidateTerminalWorkspaceByID resolves the workspace and validates it when
// it belongs to a bot task. Used by the terminal WebSocket handler before
// upgrading the connection.
func (s *BotService) ValidateTerminalWorkspaceByID(ctx context.Context, workspaceID int64) error {
	ws, err := s.q.GetSession(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBotInvalidWorkspace
	}
	if err != nil {
		return err
	}
	return s.ValidateTerminalWorkspace(ctx, ws)
}

// NoteTerminalConnection records manual terminal activity on a terminal bot
// task: connecting moves a queued task to running, disconnecting returns a
// running task to waiting_human, and both refresh last_activity_at. The task
// status only ever moves between terminal-appropriate states and never runs
// any command on behalf of the Bot.
func (s *BotService) NoteTerminalConnection(ctx context.Context, workspaceID int64, connected bool) {
	task, err := s.q.GetSession(ctx, workspaceID)
	if err != nil || task.Kind != BotTaskTypeTerminal {
		return
	}
	if task.Status == BotTaskStatusArchived || task.Status == BotTaskStatusCancelled {
		return
	}
	switch {
	case connected && task.Status == BotTaskStatusQueued:
		_, _ = s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
			Status: BotTaskStatusRunning, ID: task.ID,
		})
	case !connected && task.Status == BotTaskStatusRunning:
		_, _ = s.q.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{
			Status: BotTaskStatusWaitingHuman, ID: task.ID,
		})
	default:
		_ = s.q.TouchSessionActivity(ctx, task.ID)
	}
}

func (s *BotService) validateWorkspacePath(owner OwnerRef, ws store.Session) error {
	if s.dataDir == "" {
		return nil
	}
	if err := normalizeOwner(owner); err != nil {
		return ErrBotOwnerMismatch
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return ErrBotOwnerMismatch
	}
	if strings.TrimSpace(ws.Path) == "" {
		return ErrBotWorkspacePathNotAllowed
	}
	expected, err := filepath.Abs(owner.WorkspacePath(s.dataDir, ws.ID))
	if err != nil {
		return ErrBotWorkspacePathNotAllowed
	}
	wantRoot, err := filepath.Abs(owner.WorkspacesDir(s.dataDir))
	if err != nil || !botPathWithin(expected, wantRoot) {
		return ErrBotWorkspacePathNotAllowed
	}
	got, err := filepath.Abs(ws.Path)
	if err != nil {
		return ErrBotWorkspacePathNotAllowed
	}
	cleanGot := filepath.Clean(got)
	cleanExpected := filepath.Clean(expected)
	if cleanGot != cleanExpected {
		return ErrBotWorkspacePathNotAllowed
	}
	// The canonical workspace path itself must not be a symlink escaping the
	// owner workspace root (e.g. a directory swapped for a host-path symlink).
	if info, lerr := os.Lstat(cleanGot); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return ErrBotWorkspacePathNotAllowed
	}
	if resolvedRoot, rerr := filepath.EvalSymlinks(wantRoot); rerr == nil {
		if resolvedGot, gerr := filepath.EvalSymlinks(cleanGot); gerr == nil && !botPathWithin(resolvedGot, resolvedRoot) {
			return ErrBotWorkspacePathNotAllowed
		}
	}
	return nil
}

func botPathWithin(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (s *BotService) validateWorkspaceProject(ctx context.Context, projectID int64, ws store.Session) error {
	if ws.ProjectID.Valid && ws.ProjectID.Int64 != projectID {
		// Staging maps legacy Workspace.IssueID to sessions.project_id.
		return ErrBotWorkspaceProjectMismatch
	}
	var totalWorktrees int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM session_worktrees WHERE session_id = ?`, ws.ID).Scan(&totalWorktrees); err != nil {
		return err
	}
	if totalWorktrees == 0 {
		return nil
	}
	var matching int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM session_worktrees w
		JOIN project_repositories pr ON pr.repository_id = w.repository_id
		WHERE w.session_id = ? AND pr.project_id = ?`, ws.ID, projectID).Scan(&matching); err != nil {
		return err
	}
	if matching == 0 {
		return ErrBotWorkspaceProjectMismatch
	}
	return nil
}

func (s *BotService) validateTaskWorkspace(ctx context.Context, owner OwnerRef, ws store.Session, projectID sql.NullInt64) error {
	remote := false
	if s.q != nil {
		if hasNode, err := s.q.SessionHasNodeID(ctx, ws.ID); err == nil {
			remote = hasNode
		}
	}
	if remote {
		if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
			return ErrBotOwnerMismatch
		}
	} else if err := s.validateWorkspacePath(owner, ws); err != nil {
		return err
	}
	if projectID.Valid {
		if err := s.validateWorkspaceProject(ctx, projectID.Int64, ws); err != nil {
			return err
		}
	}
	return nil
}

func (s *BotService) createTaskWorkspace(
	ctx context.Context,
	in CreateBotTaskInput,
	bot store.Bot,
	projectID sql.NullInt64,
	taskType string,
) (store.Session, error) {
	if s.workspaces == nil {
		return store.Session{}, errors.New("workspace service is not configured")
	}
	var projectPtr *int64
	if projectID.Valid {
		pid := projectID.Int64
		projectPtr = &pid
	}
	var repos []RepoBranch
	if projectPtr != nil {
		defs, err := s.workspaces.GetProjectDefaultRepos(ctx, *projectPtr)
		if err != nil {
			slog.Warn("bot task: resolve project default repos failed", "project_id", *projectPtr, "error", err)
		} else {
			for _, d := range defs {
				if d.Repository.ID == 0 || d.PreferredBranch == "" {
					continue
				}
				repos = append(repos, RepoBranch{RepoID: d.Repository.ID, Branch: d.PreferredBranch})
			}
		}
	}
	noRepo := taskType == BotTaskTypeTerminal && !projectID.Valid
	if noRepo {
		repos = nil
	}
	cliType := botSettingsValue(bot.Settings, "cli_type")
	if _, ok := ValidCliTypes[cliType]; !ok {
		cliType = "claude"
	}
	botIDVal := bot.ID
	result, err := s.workspaces.Create(ctx, CreateSessionInput{
		ProjectID:      projectPtr,
		BotID:          &botIDVal,
		Kind:           taskType,
		Name:           strings.TrimSpace(in.Title),
		Repos:          repos,
		OwnerType:      in.Owner.Type,
		OwnerID:        in.Owner.ID,
		CreatedBy:      in.CreatedBy,
		NoRepo:         noRepo,
		CliType:        cliType,
		PermissionMode: botSettingsPermissionMode(bot.Settings),
	})
	if err != nil {
		return store.Session{}, fmt.Errorf("create bot task workspace: %w", err)
	}
	if err := s.applyBotEnvProviderToWorkspace(ctx, result.Workspace.ID, bot.Settings, false); err != nil {
		if s.workspaces != nil {
			if delErr := s.workspaces.performDelete(ctx, result.Workspace); delErr != nil {
				slog.Warn("bot task: cleanup workspace after provider binding failed",
					"workspace_id", result.Workspace.ID, "error", delErr)
			}
		}
		return store.Session{}, err
	}
	return result.Workspace, nil
}

func IsValidBotStatus(s string) bool {
	switch s {
	case BotStatusActive, BotStatusPaused, BotStatusArchived:
		return true
	}
	return false
}

func IsValidBotTaskType(s string) bool {
	return s == BotTaskTypeAgent || s == BotTaskTypeTerminal
}

func IsValidBotTaskStatus(s string) bool {
	switch s {
	case BotTaskStatusQueued, BotTaskStatusRunning, BotTaskStatusWaitingHuman, BotTaskStatusBlocked,
		BotTaskStatusDone, BotTaskStatusFailed, BotTaskStatusCancelled, BotTaskStatusArchived:
		return true
	}
	return false
}

func IsValidBotTaskSource(s string) bool {
	switch s {
	case BotTaskSourceUser, BotTaskSourceBot, BotTaskSourceAutomation, BotTaskSourceIM:
		return true
	}
	return false
}

func IsValidBotRunStatus(s string) bool {
	switch s {
	case BotRunStatusQueued, BotRunStatusRunning, BotRunStatusWaitingHuman,
		BotRunStatusDone, BotRunStatusFailed, BotRunStatusCancelled:
		return true
	}
	return false
}

func IsValidBotTriggerType(s string) bool {
	switch s {
	case BotTriggerManual, BotTriggerMessage, BotTriggerBot,
		BotTriggerAutomation, BotTriggerIM, BotTriggerWebhook:
		return true
	}
	return false
}

func IsTerminalBotRunStatus(s string) bool {
	return s == BotRunStatusDone || s == BotRunStatusFailed || s == BotRunStatusCancelled
}

func normalizeOwner(owner OwnerRef) error {
	if owner.Type != "user" && owner.Type != "org" {
		return ErrBotInvalidOwner
	}
	if owner.ID < 0 {
		return ErrBotInvalidOwner
	}
	return nil
}

const maxBotSettingsBytes = 64 * 1024

// NormalizeBotSettings validates that raw is a JSON object with no
// secret-looking keys or secret-shaped string values and returns its compact
// JSON form. Empty input becomes "{}".
func NormalizeBotSettings(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if len(raw) > maxBotSettingsBytes {
		return "", ErrBotInvalidSettings
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "", ErrBotInvalidSettings
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return "", ErrBotInvalidSettings
	}
	if containsSensitiveSettingKey(obj) || containsSensitiveSettingValue(obj) {
		return "", ErrBotSensitiveSetting
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ErrBotInvalidSettings
	}
	return string(b), nil
}

func containsSensitiveSettingKey(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if isSensitiveSettingKey(k) || containsSensitiveSettingKey(child) {
				return true
			}
		}
	case []any:
		for _, child := range t {
			if containsSensitiveSettingKey(child) {
				return true
			}
		}
	}
	return false
}

// containsSensitiveSettingValue rejects settings whose string values embed
// credential-like material (API keys, tokens, private keys, password
// assignments). Settings values feed SOUL/policy prompts, so a raw secret here
// would leak into the model context and the database.
func containsSensitiveSettingValue(v any) bool {
	switch t := v.(type) {
	case string:
		return containsSensitiveMemoryValue(t)
	case map[string]any:
		for _, child := range t {
			if containsSensitiveSettingValue(child) {
				return true
			}
		}
	case []any:
		for _, child := range t {
			if containsSensitiveSettingValue(child) {
				return true
			}
		}
	}
	return false
}

func isSensitiveSettingKey(k string) bool {
	n := strings.ToLower(k)
	n = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(n)
	for _, bad := range []string{
		"password", "passwd", "secret", "token", "apikey", "credential",
		"privatekey", "accesskey", "authorization", "cookie", "sessionkey",
	} {
		if strings.Contains(n, bad) {
			return true
		}
	}
	return false
}

// NormalizeBotMetadata validates that raw is a JSON object (task metadata is
// free-form structured data) and returns its compact JSON form.
func NormalizeBotMetadata(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if len(raw) > maxBotSettingsBytes {
		return "", ErrBotInvalidMetadata
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "", ErrBotInvalidMetadata
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return "", ErrBotInvalidMetadata
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ErrBotInvalidMetadata
	}
	return string(b), nil
}

func (s *BotService) getBotForOwner(ctx context.Context, owner OwnerRef, id int64) (store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, err
	}
	b, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        id,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return b, err
}

func (s *BotService) getProjectForOwner(ctx context.Context, owner OwnerRef, projectID int64) (store.Project, error) {
	p, err := s.q.GetProject(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Project{}, ErrBotInvalidProject
	}
	if err != nil {
		return store.Project{}, err
	}
	if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
		return store.Project{}, ErrBotOwnerMismatch
	}
	return p, nil
}

func (s *BotService) getWorkspaceForOwner(ctx context.Context, owner OwnerRef, workspaceID int64) (store.Session, error) {
	w, err := s.q.GetSession(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Session{}, ErrBotInvalidWorkspace
	}
	if err != nil {
		return store.Session{}, err
	}
	if w.OwnerType != owner.Type || w.OwnerID != owner.ID {
		return store.Session{}, ErrBotOwnerMismatch
	}
	return w, nil
}

func (s *BotService) ensureMainWorkspaceFree(ctx context.Context, workspaceID, excludeBotID int64) error {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT s.bot_id FROM sessions s WHERE s.id = ? AND s.kind = 'main' AND s.bot_id IS NOT NULL AND s.bot_id != ? LIMIT 1`,
		workspaceID, excludeBotID).Scan(&id)
	if err == nil {
		return ErrBotMainWorkspaceUsed
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *BotService) ensureWorkspaceNotMain(ctx context.Context, workspaceID int64) error {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT s.bot_id FROM sessions s WHERE s.id = ? AND s.kind = 'main' AND s.bot_id IS NOT NULL LIMIT 1`, workspaceID).Scan(&id)
	if err == nil {
		return ErrBotMainWorkspaceUsed
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// Bot list filters.
type BotListFilter struct {
	Status string
}

func (s *BotService) ListBots(ctx context.Context, owner OwnerRef, filter BotListFilter) ([]store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if filter.Status == "" || filter.Status == "all" {
		return s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
	}
	if !IsValidBotStatus(filter.Status) {
		return nil, ErrBotInvalidStatus
	}
	return s.q.ListBotsByOwnerAndStatus(ctx, store.ListBotsByOwnerAndStatusParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		Status:    filter.Status,
	})
}

func (s *BotService) GetBot(ctx context.Context, owner OwnerRef, id int64) (store.Bot, error) {
	return s.getBotForOwner(ctx, owner, id)
}

// ListAccessibleBots lists every Bot the caller can access: their personal
// space plus every organization they belong to (any membership role — shared
// org Bots are intentionally open to all org members). Used by
// GET /api/bots?scope=all; cross-owner isolation is preserved because the
// owner set is derived solely from the caller's own membership rows.
func (s *BotService) ListAccessibleBots(ctx context.Context, userID int64, filter BotListFilter) ([]store.Bot, error) {
	if userID <= 0 {
		return s.ListBots(ctx, OwnerRef{Type: "user", ID: 0}, filter)
	}
	orgIDs, err := s.q.ListOrgIDsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	sort.Slice(orgIDs, func(i, j int) bool { return orgIDs[i] < orgIDs[j] })
	owners := make([]OwnerRef, 0, len(orgIDs)+1)
	owners = append(owners, OwnerRef{Type: "user", ID: userID})
	for _, id := range orgIDs {
		owners = append(owners, OwnerRef{Type: "org", ID: id})
	}
	out := make([]store.Bot, 0)
	for _, owner := range owners {
		bots, err := s.ListBots(ctx, owner, filter)
		if err != nil {
			return nil, err
		}
		out = append(out, bots...)
	}
	return out, nil
}

type CreateBotInput struct {
	Owner            OwnerRef
	Name             string
	Description      string
	Avatar           string
	DefaultProjectID *int64
	MainSessionID    *int64
	Status           string
	Settings         string
	ProjectIDs       []int64
	CreatedBy        *int64
	Language         string
	NodeID           *int64 // optional run node (nil/0 = local)
}

func (s *BotService) CreateBot(ctx context.Context, in CreateBotInput) (store.Bot, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return store.Bot{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return store.Bot{}, ErrBotNameRequired
	}
	status := in.Status
	if status == "" {
		status = BotStatusActive
	}
	if !IsValidBotStatus(status) {
		return store.Bot{}, ErrBotInvalidStatus
	}
	settings, err := NormalizeBotSettings(in.Settings)
	if err != nil {
		return store.Bot{}, err
	}

	var defaultProject sql.NullInt64
	if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, in.Owner, *in.DefaultProjectID); err != nil {
			return store.Bot{}, err
		}
		defaultProject = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
	}
	if in.MainSessionID != nil {
		return store.Bot{}, ErrBotMainWorkspaceManaged
	}
	var nodeRow *store.Node
	if in.NodeID != nil && *in.NodeID > 0 {
		var verr error
		nodeRow, verr = s.validateBotNodeAssignment(ctx, in.Owner, *in.NodeID, settings)
		if verr != nil {
			return store.Bot{}, verr
		}
	}
	for _, pid := range in.ProjectIDs {
		if _, err := s.getProjectForOwner(ctx, in.Owner, pid); err != nil {
			return store.Bot{}, err
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	bot, err := qtx.CreateBot(ctx, store.CreateBotParams{
		OwnerType:        in.Owner.Type,
		OwnerID:          in.Owner.ID,
		Name:             name,
		Description:      in.Description,
		Avatar:           in.Avatar,
		DefaultProjectID: defaultProject,
		Status:           status,
		Settings:         settings,
	})
	if err != nil {
		return store.Bot{}, err
	}

	seen := make(map[int64]bool, len(in.ProjectIDs)+1)
	for _, pid := range in.ProjectIDs {
		if seen[pid] {
			continue
		}
		seen[pid] = true
		isDefault := int64(0)
		if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == pid {
			isDefault = 1
		}
		if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
			BotID:     bot.ID,
			ProjectID: pid,
			IsDefault: isDefault,
			Role:      "member",
		}); err != nil {
			return store.Bot{}, err
		}
	}
	if bot.DefaultProjectID.Valid && !seen[bot.DefaultProjectID.Int64] {
		if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
			BotID:     bot.ID,
			ProjectID: bot.DefaultProjectID.Int64,
			IsDefault: 1,
			Role:      "member",
		}); err != nil {
			return store.Bot{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	// Session unification: main session requires bot_id, so provision after the
	// Bot row exists, then link it as the Bot's main session.
	mainWS, err := s.provisionMainWorkspace(ctx, in.Owner, bot.ID, name, settings, in.CreatedBy, in.Language)
	if err != nil {
		_ = s.q.DeleteBot(ctx, bot.ID)
		return store.Bot{}, err
	}
	bot.MainSessionID = sql.NullInt64{Int64: mainWS.ID, Valid: true}
	bot.MainSessionStatus = sql.NullString{String: mainWS.Status, Valid: mainWS.Status != ""}
	bot.MainSessionAgentStatus = mainWS.AgentStatus
	if in.NodeID != nil && *in.NodeID > 0 && nodeRow != nil {
		if aerr := s.applyBotNodeAssignment(ctx, in.Owner, bot, *in.NodeID, nodeRow.Name); aerr != nil {
			slog.Warn("bot create: apply run node failed", "bot_id", bot.ID, "node_id", *in.NodeID, "error", aerr)
			return store.Bot{}, aerr
		}
	}
	s.refreshBotContext(ctx, bot)
	return bot, nil
}

type UpdateBotInput struct {
	Name                *string
	Description         *string
	Avatar              *string
	Status              *string
	Settings            *string
	DefaultProjectID    *int64
	ClearDefaultProject bool
	MainSessionID       *int64
	ClearMainWorkspace  bool
	NodeID              *int64
	ClearNode           bool
}

func (s *BotService) UpdateBot(ctx context.Context, owner OwnerRef, id int64, in UpdateBotInput) (store.Bot, error) {
	bot, err := s.getBotForOwner(ctx, owner, id)
	if err != nil {
		return store.Bot{}, err
	}
	orig := bot
	oldDefault := bot.DefaultProjectID
	defaultChanged := false

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return store.Bot{}, ErrBotNameRequired
		}
		bot.Name = name
	}
	if in.Description != nil {
		bot.Description = *in.Description
	}
	if in.Avatar != nil {
		bot.Avatar = *in.Avatar
	}
	if in.Status != nil {
		if !IsValidBotStatus(*in.Status) {
			return store.Bot{}, ErrBotInvalidStatus
		}
		bot.Status = *in.Status
	}
	if in.Settings != nil {
		settings, err := NormalizeBotSettings(*in.Settings)
		if err != nil {
			return store.Bot{}, err
		}
		bot.Settings = settings
	}
	if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.DefaultProjectID); err != nil {
			return store.Bot{}, err
		}
		bot.DefaultProjectID = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
		defaultChanged = true
	} else if in.ClearDefaultProject {
		bot.DefaultProjectID = sql.NullInt64{}
		defaultChanged = true
	}
	if in.MainSessionID != nil || in.ClearMainWorkspace {
		return store.Bot{}, ErrBotMainWorkspaceManaged
	}
	var nodeRow *store.Node
	nodeChanged := false
	targetNodeID := int64(0)
	if in.NodeID != nil {
		targetNodeID = *in.NodeID
		nodeChanged = true
	} else if in.ClearNode {
		targetNodeID = 0
		nodeChanged = true
	}
	if nodeChanged && targetNodeID > 0 {
		var verr error
		nodeRow, verr = s.validateBotNodeAssignment(ctx, owner, targetNodeID, bot.Settings)
		if verr != nil {
			return store.Bot{}, verr
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	updated, err := qtx.UpdateBot(ctx, store.UpdateBotParams{
		Name:             bot.Name,
		Description:      bot.Description,
		Avatar:           bot.Avatar,
		DefaultProjectID: bot.DefaultProjectID,
		Status:           bot.Status,
		Settings:         bot.Settings,
		ID:               bot.ID,
	})
	if err != nil {
		return store.Bot{}, err
	}
	if defaultChanged && (!oldDefault.Valid || !updated.DefaultProjectID.Valid ||
		oldDefault.Int64 != updated.DefaultProjectID.Int64) {
		if err := qtx.ClearBotProjectDefaults(ctx, bot.ID); err != nil {
			return store.Bot{}, err
		}
		if updated.DefaultProjectID.Valid {
			role := "member"
			if existing, gerr := qtx.GetBotProject(ctx, store.GetBotProjectParams{
				BotID: bot.ID, ProjectID: updated.DefaultProjectID.Int64,
			}); gerr == nil {
				role = existing.Role
			}
			if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
				BotID:     bot.ID,
				ProjectID: updated.DefaultProjectID.Int64,
				IsDefault: 1,
				Role:      role,
			}); err != nil {
				return store.Bot{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	if orig.Settings != updated.Settings && updated.MainSessionID.Valid {
		oldBinding := resolveBotEnvProviderBinding(orig.Settings)
		newBinding := resolveBotEnvProviderBinding(updated.Settings)
		if oldBinding != newBinding {
			if err := s.applyBotEnvProviderToWorkspace(ctx, updated.MainSessionID.Int64, updated.Settings, true); err != nil {
				slog.Warn("bot update: sync main workspace provider binding failed",
					"bot_id", updated.ID, "workspace_id", updated.MainSessionID.Int64, "error", err)
			}
		}
		if botSettingsPermissionMode(orig.Settings) != botSettingsPermissionMode(updated.Settings) && s.workspaces != nil {
			if err := s.workspaces.SetSessionEnv(ctx, updated.MainSessionID.Int64,
				permissionModeEnvKey, botSettingsPermissionMode(updated.Settings)); err != nil {
				slog.Warn("bot update: sync main workspace permission mode failed",
					"bot_id", updated.ID, "workspace_id", updated.MainSessionID.Int64, "error", err)
			}
		}
	}
	changed := make([]string, 0, 6)
	if orig.Name != updated.Name {
		changed = append(changed, "name")
	}
	if orig.Description != updated.Description {
		changed = append(changed, "description")
	}
	if orig.Avatar != updated.Avatar {
		changed = append(changed, "avatar")
	}
	if orig.Settings != updated.Settings {
		changed = append(changed, "settings")
	}
	if (orig.DefaultProjectID.Valid != updated.DefaultProjectID.Valid) ||
		(orig.DefaultProjectID.Valid && orig.DefaultProjectID.Int64 != updated.DefaultProjectID.Int64) {
		changed = append(changed, "default_project_id")
	}
	if orig.MainSessionID != updated.MainSessionID {
		changed = append(changed, "main_workspace_id")
	}
	if nodeChanged {
		nodeName := ""
		if nodeRow != nil {
			nodeName = nodeRow.Name
		}
		if aerr := s.applyBotNodeAssignment(ctx, owner, updated, targetNodeID, nodeName); aerr != nil {
			return store.Bot{}, aerr
		}
		changed = append(changed, "node_id")
	}
	if len(changed) > 0 {
		_, _ = appendBotAuditEvent(ctx, s.q, updated, BotAuditEventBotConfigUpdate, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", nil, "", "", 0, BotAuditOutcomeAllowed, "",
			map[string]any{"changed_fields": changed})
	}
	if orig.Status != updated.Status {
		eventType := BotAuditEventBotConfigUpdate
		switch {
		case updated.Status == BotStatusPaused:
			eventType = BotAuditEventBotPause
		case orig.Status == BotStatusPaused && updated.Status == BotStatusActive:
			eventType = BotAuditEventBotResume
		}
		_, _ = appendBotAuditEvent(ctx, s.q, updated, eventType, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", nil, "", "", 0, BotAuditOutcomeAllowed, "",
			map[string]any{"previous_status": orig.Status, "status": updated.Status})
	}
	if orig.Settings != updated.Settings || orig.Name != updated.Name || orig.Description != updated.Description {
		s.refreshBotContext(ctx, updated)
	}
	return updated, nil
}

func (s *BotService) DeleteBot(ctx context.Context, owner OwnerRef, id int64) error {
	bot, err := s.getBotForOwner(ctx, owner, id)
	if err != nil {
		return err
	}
	var mainWS *store.Session
	if bot.MainSessionID.Valid {
		if ws, werr := s.q.GetSession(ctx, bot.MainSessionID.Int64); werr == nil {
			mainWS = &ws
		}
	}
	// Collect task workspaces BEFORE the Bot row cascades bot_tasks away; the
	// task rows are deleted with the Bot but their workspaces are not FK-owned
	// by bot_tasks, so they must be cleaned explicitly to avoid orphan sessions.
	tasks, terr := s.q.ListSessionsByBot(ctx, id)
	if terr != nil {
		return terr
	}
	taskWorkspaceIDs := make([]int64, 0, len(tasks))
	seenWS := map[int64]bool{}
	for _, t := range tasks {
		if !true {
			continue
		}
		wid := t.ID
		if (mainWS != nil && mainWS.ID == wid) || seenWS[wid] {
			continue
		}
		seenWS[wid] = true
		taskWorkspaceIDs = append(taskWorkspaceIDs, wid)
	}
	// Delete task/run rows explicitly as well as relying on FK cascade: older
	// SQLite databases may have foreign_keys disabled, and the Bot task rows
	// are part of the Bot lifecycle the owner expects removed with it.
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM session_events WHERE bot_id = ?`, id); derr != nil {
		return derr
	}
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM session_dependencies WHERE bot_id = ?`, id); derr != nil {
		return derr
	}
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM session_runs WHERE bot_id = ?`, id); derr != nil {
		return derr
	}
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE bot_id = ?`, id); derr != nil {
		return derr
	}
	// Explicitly remove discussion-group memberships and detach group message
	// references so older SQLite databases without foreign_keys enabled cannot
	// leave dangling member rows or stale bot references.
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM bot_group_members WHERE bot_id = ?`, id); derr != nil {
		return derr
	}
	if _, derr := s.db.ExecContext(ctx, `UPDATE bot_group_messages SET sender_bot_id = NULL WHERE sender_bot_id = ?`, id); derr != nil {
		return derr
	}
	if _, derr := s.db.ExecContext(ctx, `UPDATE bot_group_messages SET to_bot_id = NULL WHERE to_bot_id = ?`, id); derr != nil {
		return derr
	}
	if err := s.q.DeleteBot(ctx, id); err != nil {
		return err
	}
	var firstErr error
	if mainWS != nil {
		if derr := s.deleteBotWorkspace(ctx, *mainWS); derr != nil {
			firstErr = derr
		}
	}
	for _, wid := range taskWorkspaceIDs {
		ws, werr := s.q.GetSession(ctx, wid)
		if errors.Is(werr, sql.ErrNoRows) {
			continue
		}
		if werr != nil {
			if firstErr == nil {
				firstErr = werr
			}
			continue
		}
		if derr := s.deleteBotWorkspace(ctx, ws); derr != nil && firstErr == nil {
			firstErr = derr
		}
	}
	return firstErr
}

// deleteBotWorkspace removes a Bot-owned workspace row + directory. Issue-linked
// workspaces are shared with the kanban issue and must not be destroyed by a
// Bot/task deletion.
func (s *BotService) deleteBotWorkspace(ctx context.Context, ws store.Session) error {
	if s.workspaces != nil {
		return s.workspaces.performDelete(ctx, ws)
	}
	return s.q.DeleteSession(ctx, ws.ID)
}

type AddBotProjectInput struct {
	ProjectID int64
	IsDefault bool
	Role      string
}

func (s *BotService) ListBotProjects(ctx context.Context, owner OwnerRef, botID int64) ([]store.ListBotProjectsRow, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotProjects(ctx, botID)
}

func (s *BotService) AddBotProject(ctx context.Context, owner OwnerRef, botID int64, in AddBotProjectInput) (store.BotProject, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotProject{}, err
	}
	if _, err := s.getProjectForOwner(ctx, owner, in.ProjectID); err != nil {
		return store.BotProject{}, err
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "member"
		if existing, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: in.ProjectID}); err == nil {
			role = existing.Role
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.BotProject{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	if in.IsDefault {
		if err := qtx.ClearBotProjectDefaults(ctx, botID); err != nil {
			return store.BotProject{}, err
		}
	}
	bp, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
		BotID:     botID,
		ProjectID: in.ProjectID,
		IsDefault: boolToInt64(in.IsDefault),
		Role:      role,
	})
	if err != nil {
		return store.BotProject{}, err
	}
	if in.IsDefault {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{Int64: in.ProjectID, Valid: true},
			ID:               botID,
		}); err != nil {
			return store.BotProject{}, err
		}
	} else if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == in.ProjectID {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{},
			ID:               botID,
		}); err != nil {
			return store.BotProject{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.BotProject{}, err
	}
	return bp, nil
}

func (s *BotService) RemoveBotProject(ctx context.Context, owner OwnerRef, botID, projectID int64) error {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	if _, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrBotProjectNotFound
		}
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	if err := qtx.RemoveBotProject(ctx, store.RemoveBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		return err
	}
	if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == projectID {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{},
			ID:               botID,
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *BotService) SetBotProjectDefault(ctx context.Context, owner OwnerRef, botID, projectID int64) (store.Bot, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.Bot{}, err
	}
	if _, err := s.getProjectForOwner(ctx, owner, projectID); err != nil {
		return store.Bot{}, err
	}
	if _, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Bot{}, ErrBotProjectNotFound
		}
		return store.Bot{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	if err := qtx.ClearBotProjectDefaults(ctx, botID); err != nil {
		return store.Bot{}, err
	}
	if err := qtx.SetBotProjectDefault(ctx, store.SetBotProjectDefaultParams{BotID: botID, ProjectID: projectID}); err != nil {
		return store.Bot{}, err
	}
	updated, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
		DefaultProjectID: sql.NullInt64{Int64: projectID, Valid: true},
		ID:               botID,
	})
	if err != nil {
		return store.Bot{}, err
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	return updated, nil
}

// ResolveProject applies the Bot project resolution order:
// explicit -> automation/IM binding default -> Bot default -> clarification.
func (s *BotService) ResolveProject(ctx context.Context, owner OwnerRef, botID int64, in ResolveProjectInput) (ProjectResolution, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return ProjectResolution{}, err
	}
	if in.ExplicitProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.ExplicitProjectID); err != nil {
			return ProjectResolution{}, err
		}
		id := *in.ExplicitProjectID
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionExplicit}, nil
	}
	if in.BoundDefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.BoundDefaultProjectID); err != nil {
			return ProjectResolution{}, err
		}
		id := *in.BoundDefaultProjectID
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionBinding}, nil
	}
	if bot.DefaultProjectID.Valid {
		if _, err := s.getProjectForOwner(ctx, owner, bot.DefaultProjectID.Int64); err != nil {
			return ProjectResolution{}, err
		}
		id := bot.DefaultProjectID.Int64
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionBotDefault}, nil
	}
	links, err := s.q.ListBotProjects(ctx, botID)
	if err != nil {
		return ProjectResolution{}, err
	}
	candidates := make([]int64, 0, len(links))
	for _, l := range links {
		candidates = append(candidates, l.ProjectID)
	}
	return ProjectResolution{
		Source:              ProjectResolutionClarification,
		NeedsClarification:  true,
		CandidateProjectIDs: candidates,
	}, nil
}

// Task list filters. An empty Status includes every status unless
// IncludeArchived is false, in which case archived tasks are excluded.
type BotTaskListFilter struct {
	TaskType        string
	Status          string
	IncludeArchived bool
}

type CreateBotTaskInput struct {
	Owner                 OwnerRef
	BotID                 int64
	ProjectID             *int64
	BoundDefaultProjectID *int64
	WorkspaceID           *int64
	TaskType              string
	Title                 string
	Source                string
	SourceRef             string
	CreatedBy             *int64
	BotRunID              *int64
	Metadata              string
	PromptTemplateKey     string
	TemplateInput         map[string]any
	// Sandbox forces an unbound Terminal task to use the owner-isolated Bot
	// sandbox instead of resolving a default project.
	Sandbox bool

	// Structured Task Contract fields (task #52). Stored in
	// metadata.task_contract and rendered into the task start prompt. All
	// optional so existing callers keep working unchanged.
	Goal         string
	ContextRefs  json.RawMessage
	Constraints  BotTaskStringList
	Acceptance   BotTaskStringList
	Artifacts    BotTaskStringList
	ParentTaskID *int64

	// DAG scheduling fields (task #54). DependsOn lists upstream tasks that
	// must finish before this task may run (same Bot/Owner only). AutoStart
	// controls whether the scheduler may start the task once dependencies are
	// satisfied; nil defaults to true for Bot/automation Agent tasks and false
	// otherwise (manual UI tasks stay manual).
	DependsOn []int64
	AutoStart *bool

	// Task scene selection. AutoSceneSelection defaults to true; explicit
	// SceneIDs are validated against the owner's accessible scenes. Project
	// default scenes are always kept as the baseline.
	SceneIDs           []int64
	AutoSceneSelection *bool
}

func (s *BotService) CreateBotTask(ctx context.Context, in CreateBotTaskInput) (store.Session, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return store.Session{}, err
	}
	if blocked, kerr := isBotKillSwitchEnabled(ctx, s.db, in.Owner); kerr != nil {
		return store.Session{}, kerr
	} else if blocked {
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventKillSwitchBlocked, BotAssetActorOwner,
			"task", in.SourceRef, nil, "task", "", 0, BotAuditOutcomeDenied, "kill switch enabled",
			map[string]any{"action": "task_create", "title": strings.TrimSpace(in.Title)})
		return store.Session{}, ErrBotKillSwitchEnabled
	}
	taskType := in.TaskType
	if taskType == "" {
		taskType = BotTaskTypeAgent
	}
	if !IsValidBotTaskType(taskType) {
		return store.Session{}, ErrBotInvalidTaskType
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return store.Session{}, ErrBotTaskTitleRequired
	}
	source := in.Source
	if source == "" {
		source = BotTaskSourceUser
	}
	if !IsValidBotTaskSource(source) {
		return store.Session{}, ErrBotInvalidSource
	}
	metadata, err := NormalizeBotMetadata(in.Metadata)
	if err != nil {
		return store.Session{}, err
	}
	metadata, err = s.applyTaskContractToMetadata(ctx, in, bot, metadata)
	if err != nil {
		return store.Session{}, err
	}
	// Validate DAG parent/dependencies before provisioning a workspace so a bad
	// graph never leaves orphan resources behind.
	var parentTaskID sql.NullInt64
	if in.ParentTaskID != nil && *in.ParentTaskID > 0 {
		if err := s.validateTaskContractParent(ctx, in.Owner, bot.ID, in.ParentTaskID); err != nil {
			return store.Session{}, err
		}
		parentTaskID = sql.NullInt64{Int64: *in.ParentTaskID, Valid: true}
	} else if contract := TaskContractFromMetadata(metadata); contract != nil && contract.ParentTaskID != nil && *contract.ParentTaskID > 0 {
		parentTaskID = sql.NullInt64{Int64: *contract.ParentTaskID, Valid: true}
	}
	dependsOn, err := s.normalizeAndValidateNewDependencies(ctx, in.Owner, bot.ID, in.DependsOn)
	if err != nil {
		return store.Session{}, err
	}
	autoStart := int64(0)
	if taskType == BotTaskTypeAgent {
		if in.AutoStart != nil {
			if *in.AutoStart {
				autoStart = 1
			}
		} else if source == BotTaskSourceBot || source == BotTaskSourceAutomation {
			autoStart = 1
		}
	}
	initialStatus := BotTaskStatusQueued
	if len(dependsOn) > 0 {
		initialStatus = BotTaskStatusBlocked
	}
	// A task created from a Bot main conversation that was started by an IM
	// message inherits that turn's server-recorded origin (and reply policy
	// snapshot). It is marked as delegated by the main conversation: the main
	// conversation is the only IM speaker, so the subtask result is fed back to
	// it instead of being pushed to the IM origin directly.
	if _, hasOrigin := taskIMOrigin(store.Session{Metadata: metadata, SourceRef: in.SourceRef}); !hasOrigin && s.db != nil {
		if wsID, ok := parseWorkspaceSourceRef(in.SourceRef); ok && bot.MainSessionID.Valid && bot.MainSessionID.Int64 == wsID {
			if origin, ok := loadPendingIMOrigin(ctx, s.db, wsID); ok {
				if origin.ReplyPolicy == "" {
					origin.ReplyPolicy = defaultBotReplyPolicy
				}
				origin.Delegated = true
				origin.MainSessionID = wsID
				if withOrigin, oerr := attachIMOrigin(metadata, origin); oerr == nil {
					metadata = withOrigin
				}
			}
		}
	}

	sandboxRequested := taskType == BotTaskTypeTerminal && in.BoundDefaultProjectID == nil &&
		(in.Sandbox || in.ProjectID == nil || *in.ProjectID == 0)
	var resolution ProjectResolution
	if sandboxRequested {
		resolution = ProjectResolution{Source: ProjectResolutionClarification, NeedsClarification: true}
	} else {
		resolution, err = s.ResolveProject(ctx, in.Owner, in.BotID, ResolveProjectInput{
			ExplicitProjectID:     in.ProjectID,
			BoundDefaultProjectID: in.BoundDefaultProjectID,
		})
		if err != nil {
			return store.Session{}, err
		}
	}
	var projectID sql.NullInt64
	if resolution.NeedsClarification {
		if taskType == BotTaskTypeAgent {
			return store.Session{}, &ProjectClarificationError{Resolution: resolution}
		}
	} else if resolution.ProjectID != nil {
		projectID = sql.NullInt64{Int64: *resolution.ProjectID, Valid: true}
	}

	if projectID.Valid {
		if _, lerr := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: bot.ID, ProjectID: projectID.Int64}); errors.Is(lerr, sql.ErrNoRows) {
			if _, uerr := s.q.UpsertBotProject(ctx, store.UpsertBotProjectParams{
				BotID: bot.ID, ProjectID: projectID.Int64, IsDefault: 0, Role: "member",
			}); uerr != nil {
				slog.Warn("bot task: auto-link project failed", "bot_id", bot.ID, "project_id", projectID.Int64, "error", uerr)
			}
		}
	}
	if projectID.Valid {
		metadata, err = applyBotTaskPromptTemplate(ctx, s.q, bot, projectID.Int64, title, metadata, in.PromptTemplateKey, in.TemplateInput)
	} else {
		metadata, err = applyBotTaskPromptTemplate(ctx, s.q, bot, 0, title, metadata, in.PromptTemplateKey, in.TemplateInput)
	}
	if err != nil {
		return store.Session{}, err
	}

	sceneSelectionInput := TaskSceneSelectionInput{
		Title:              title,
		Description:        taskSceneTextFromMetadata(metadata, in.Goal),
		TaskType:           taskType,
		SceneIDs:           in.SceneIDs,
		AutoSceneSelection: in.AutoSceneSelection,
	}
	if projectID.Valid {
		pid := projectID.Int64
		sceneSelectionInput.ProjectID = &pid
	}
	sceneSelection, err := s.buildTaskSceneSelection(ctx, in.Owner, bot, projectID, sceneSelectionInput)
	if err != nil {
		if errors.Is(err, ErrTaskSceneNotAccessible) {
			return store.Session{}, err
		}
		slog.Warn("bot task: scene selection failed, continuing with baseline-only selection",
			"bot_id", bot.ID, "error", err)
		sceneSelection = TaskSceneSelection{
			Mode:  TaskSceneSelectionModeDisabled,
			Items: []TaskSceneSelectionItem{},
		}
	}

	// Task execution node selection (task #148): local Bot -> local; remote Bot
	// -> upstream node / Bot node / eligible owner pool; no eligible node is an
	// explicit error (never silently falls back to local).
	cliType := botSettingsValue(bot.Settings, "cli_type")
	if _, ok := ValidCliTypes[cliType]; !ok {
		cliType = "claude"
	}
	nodeRes, nodeSelErr := s.selectTaskExecutionNode(ctx, in.Owner, bot, projectID, taskType, cliType, sceneSelection, dependsOn, metadata)
	if nodeSelErr != nil {
		return store.Session{}, nodeSelErr
	}

	var createdBy sql.NullInt64
	if in.CreatedBy != nil {
		createdBy = sql.NullInt64{Int64: *in.CreatedBy, Valid: true}
	}
	var botRunID sql.NullInt64
	if in.BotRunID != nil {
		run, err := s.getRunForOwner(ctx, in.Owner, *in.BotRunID)
		if err != nil {
			return store.Session{}, err
		}
		if nullInt64Value(run.BotID) != bot.ID {
			return store.Session{}, ErrBotRunNotFound
		}
		botRunID = sql.NullInt64{Int64: *in.BotRunID, Valid: true}
	}

	var workspaceID sql.NullInt64
	var createdWorkspaceID int64
	if in.WorkspaceID != nil {
		ws, err := s.getWorkspaceForOwner(ctx, in.Owner, *in.WorkspaceID)
		if err != nil {
			return store.Session{}, err
		}
		if bot.MainSessionID.Valid && bot.MainSessionID.Int64 == *in.WorkspaceID {
			return store.Session{}, ErrBotMainWorkspaceUsed
		}
		if err := s.ensureWorkspaceNotMain(ctx, *in.WorkspaceID); err != nil {
			return store.Session{}, err
		}
		if ws.BotID.Valid {
			return store.Session{}, ErrBotWorkspaceInUse
		}
		if err := s.validateTaskWorkspace(ctx, in.Owner, ws, projectID); err != nil {
			return store.Session{}, err
		}
		workspaceID = sql.NullInt64{Int64: *in.WorkspaceID, Valid: true}
	} else if s.workspaces != nil && nodeRes.Local {
		ws, reused, err := s.prepareTaskWorkspace(ctx, in, bot, projectID, taskType)
		if err != nil {
			return store.Session{}, err
		}
		if ws.ID > 0 {
			workspaceID = sql.NullInt64{Int64: ws.ID, Valid: true}
			if !reused {
				createdWorkspaceID = ws.ID
			}
		}
	}
	// Only workspaces auto-provisioned for this task are destroyed with it on
	// delete; manually linked/reused workspaces keep their owner.
	var workspaceOwned int64
	if createdWorkspaceID > 0 {
		workspaceOwned = 1
	}
	if workspaceID.Valid {
		s.attachTaskSceneSelection(ctx, workspaceID.Int64, &sceneSelection)
	}
	if nodeRes.Local {
		metadata, err = applyTaskSceneSelectionMetadata(metadata, sceneSelection)
		if err != nil {
			return store.Session{}, err
		}
	}

	goalCondition := strings.TrimSpace(in.Goal)
	contractJSON := ""
	if contract, cerr := taskContractFromInput(in); cerr != nil {
		return store.Session{}, cerr
	} else if contract != nil {
		if goalCondition == "" {
			goalCondition = strings.TrimSpace(contract.Goal)
		}
		if encoded, merr := json.Marshal(contract); merr == nil {
			contractJSON = string(encoded)
		}
	} else if existing := TaskContractFromMetadata(metadata); existing != nil {
		if goalCondition == "" {
			goalCondition = strings.TrimSpace(existing.Goal)
		}
		if encoded, merr := json.Marshal(existing); merr == nil {
			contractJSON = string(encoded)
		}
	}
	var task store.Session
	if workspaceID.Valid {
		task, err = s.q.AdoptSessionAsTask(ctx, store.AdoptSessionAsTaskParams{
			ID:              workspaceID.Int64,
			BotID:           bot.ID,
			OwnerType:       bot.OwnerType,
			OwnerID:         bot.OwnerID,
			ProjectID:       projectID,
			Kind:            taskType,
			Title:           title,
			GoalCondition:   goalCondition,
			ContractJson:    contractJSON,
			Status:          initialStatus,
			Source:          source,
			SourceRef:       in.SourceRef,
			CreatedBy:       createdBy,
			AutoStart:       autoStart,
			ParentSessionID: parentTaskID,
			Metadata:        metadata,
			WorkspaceOwned:  workspaceOwned,
		})
	} else if !nodeRes.Local {
		task, err = s.createRemoteTaskSession(ctx, in, bot, projectID, taskType, initialStatus, autoStart, parentTaskID, createdBy, metadata, goalCondition, contractJSON, sceneSelection, nodeRes)
	} else {
		task, err = s.q.CreateSession(ctx, store.CreateSessionParams{
			OwnerType:       bot.OwnerType,
			OwnerID:         bot.OwnerID,
			Kind:            taskType,
			ProjectID:       projectID,
			BotID:           sql.NullInt64{Int64: bot.ID, Valid: true},
			ParentSessionID: parentTaskID,
			Title:           title,
			GoalCondition:   goalCondition,
			ContractJson:    contractJSON,
			Status:          initialStatus,
			Source:          source,
			SourceRef:       in.SourceRef,
			AutoStart:       autoStart,
			WorkspaceOwned:  workspaceOwned,
			Path:            "",
			CliType:         "",
			Language:        "",
			CreatedBy:       createdBy,
		})
	}
	if err != nil {
		if createdWorkspaceID > 0 && s.workspaces != nil {
			if derr := s.workspaces.Delete(context.Background(), createdWorkspaceID); derr != nil {
				slog.Warn("bot task: rollback created workspace failed",
					"session_id", createdWorkspaceID, "error", derr)
			}
		}
		return store.Session{}, err
	}
	if botRunID.Valid {
		_ = s.q.AttachSessionRunToSession(ctx, botRunID.Int64, task.ID)
	}
	actor := BotAssetActorOwner
	if source == BotTaskSourceBot || source == BotTaskSourceAutomation {
		actor = BotAssetActorBot
	}
	if len(dependsOn) > 0 {
		if derr := s.insertTaskDependencies(ctx, task, dependsOn, BotTaskDepOnFailureBlock, "bot"); derr != nil {
			// Roll back the freshly created task + workspace so a failed
			// dependency write never leaves an untracked task behind.
			_ = s.q.DeleteSession(ctx, task.ID)
			if createdWorkspaceID > 0 && s.workspaces != nil {
				_ = s.workspaces.Delete(context.Background(), createdWorkspaceID)
			}
			return store.Session{}, derr
		}
	}
	if true {
		provenanceSource := BotAssetSourceFromTaskSource(task.Source, task.SourceRef, task.Metadata)
		provenanceRef := task.SourceRef
		if origin, ok := taskIMOrigin(task); ok {
			provenanceSource = BotAssetSourceExternalIM
			if origin.SourceRef != "" {
				provenanceRef = origin.SourceRef
			}
		}
		if rerr := recordBotWorkspaceProvenance(ctx, s.db, task.ID, provenanceSource, provenanceRef); rerr != nil {
			slog.Warn("bot task: record workspace provenance failed",
				"workspace_id", task.ID, "error", rerr)
		}
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskCreate, actor, source, in.SourceRef, nil,
		"task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
			"task_id": task.ID, "task_type": task.Kind, "title": task.Title,
			"project_id": nullableBotInt64(task.ProjectID), "source": source,
		})
	if true {
		s.refreshWorkspaceContext(ctx, task.ID)
	}
	return task, nil
}

// prepareTaskWorkspace finds a reusable issue workspace or provisions a new
// one. Agent tasks and project-bound terminal tasks get a workspace under the
// target project (with its default repo worktrees); unbound terminal tasks get
// an owner-isolated sandbox directory (NoRepo). Returns reused=true when an
// existing workspace was linked.
func (s *BotService) prepareTaskWorkspace(
	ctx context.Context,
	in CreateBotTaskInput,
	bot store.Bot,
	projectID sql.NullInt64,
	taskType string,
) (store.Session, bool, error) {
	ws, err := s.createTaskWorkspace(ctx, in, bot, projectID, taskType)
	if err != nil {
		return store.Session{}, false, err
	}
	return ws, false, nil
}

func (s *BotService) ListBotTasks(ctx context.Context, owner OwnerRef, botID int64, filter BotTaskListFilter) ([]store.Session, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if filter.TaskType != "" && !IsValidBotTaskType(filter.TaskType) {
		return nil, ErrBotInvalidTaskType
	}
	if filter.Status != "" && !IsValidBotTaskStatus(filter.Status) {
		return nil, ErrBotInvalidTaskStatus
	}
	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]store.Session, 0, len(tasks))
	for _, t := range tasks {
		if filter.TaskType != "" && t.Kind != filter.TaskType {
			continue
		}
		if filter.Status != "" {
			if t.Status != filter.Status {
				continue
			}
		} else if !filter.IncludeArchived && t.Status == BotTaskStatusArchived {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// BotTaskWorkspaceGit is the aggregated git badge summary for one Bot task
// workspace across all of its worktrees. A Bot task may cover multiple
// projects/repositories, so the task surface shows one consolidated indicator
// instead of a per-project/per-repository breakdown.
type BotTaskWorkspaceGit struct {
	ChangesCount int
	AheadCount   int
}

// WorkspaceGitSummaries returns aggregated uncommitted-change and ahead counts
// for the given workspaces. It reuses the sidebar git cache (60s TTL) so the
// Bot task list stays cheap even with 15s polling.
func (s *BotService) WorkspaceGitSummaries(ctx context.Context, workspaceIDs []int64) map[int64]BotTaskWorkspaceGit {
	out := make(map[int64]BotTaskWorkspaceGit)
	if len(workspaceIDs) == 0 {
		return out
	}
	seen := make(map[int64]bool, len(workspaceIDs))
	ids := make([]int64, 0, len(workspaceIDs))
	for _, id := range workspaceIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out
	}
	rows, err := s.q.ListSessionSessionWorktreesWithRepositoryForSessions(ctx, ids)
	if err != nil {
		slog.Warn("WorkspaceGitSummaries: list worktrees failed", "error", err)
		return out
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		baseBranch := row.BaseBranch
		if baseBranch == "" && row.RDefaultBranch.Valid {
			baseBranch = row.RDefaultBranch.String
		}
		gi := worktreeGitInfoCached(row.WorktreePath, baseBranch)
		agg := out[row.SessionID]
		agg.ChangesCount += gi.changesCount
		agg.AheadCount += gi.aheadCount
		out[row.SessionID] = agg
	}
	return out
}

func (s *BotService) ListBotTasksByProject(ctx context.Context, owner OwnerRef, projectID int64) ([]store.Session, error) {
	if _, err := s.getProjectForOwner(ctx, owner, projectID); err != nil {
		return nil, err
	}
	tasks, err := s.q.ListSessionsByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]store.Session, 0, len(tasks))
	for _, t := range tasks {
		if t.OwnerType == owner.Type && t.OwnerID == owner.ID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *BotService) getTaskForBot(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.Session, error) {
	task, err := s.q.GetSessionForOwner(ctx, store.GetSessionForOwnerParams{
		ID:        taskID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Session{}, ErrBotTaskNotFound
	}
	if err != nil {
		return store.Session{}, err
	}
	if nullInt64Value(task.BotID) != botID || task.Kind == SessionKindMain {
		return store.Session{}, ErrBotTaskNotFound
	}
	return task, nil
}

func (s *BotService) GetBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.Session, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.Session{}, err
	}
	return s.getTaskForBot(ctx, owner, botID, taskID)
}

type UpdateBotTaskInput struct {
	Title     *string
	ProjectID *int64
	Status    *string
	Metadata  *string
	AutoStart *bool
}

func (s *BotService) UpdateBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64, in UpdateBotTaskInput) (store.Session, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.Session{}, err
	}
	cur, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.Session{}, err
	}

	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return store.Session{}, ErrBotTaskTitleRequired
		}
		cur.Title = title
	}
	if in.Metadata != nil {
		metadata, err := NormalizeBotMetadata(*in.Metadata)
		if err != nil {
			return store.Session{}, err
		}
		cur.Metadata = metadata
	}
	if in.ProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.ProjectID); err != nil {
			return store.Session{}, err
		}
		if true {
			ws, err := s.getWorkspaceForOwner(ctx, owner, cur.ID)
			if err != nil {
				return store.Session{}, err
			}
			if err := s.validateWorkspaceProject(ctx, *in.ProjectID, ws); err != nil {
				return store.Session{}, err
			}
		}
		cur.ProjectID = sql.NullInt64{Int64: *in.ProjectID, Valid: true}
	}
	if in.Status != nil && !IsValidBotTaskStatus(*in.Status) {
		return store.Session{}, ErrBotInvalidTaskStatus
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Session{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	if err := qtx.UpdateSessionTitle(ctx, store.UpdateSessionTitleParams{Title: cur.Title, ID: cur.ID}); err != nil {
		return store.Session{}, err
	}
	if _, err := qtx.UpdateSessionProject(ctx, store.UpdateSessionProjectParams{ProjectID: cur.ProjectID, ID: cur.ID}); err != nil {
		return store.Session{}, err
	}
	if err := qtx.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{Metadata: cur.Metadata, ID: cur.ID}); err != nil {
		return store.Session{}, err
	}
	updated, err := qtx.GetSession(ctx, cur.ID)
	if err != nil {
		return store.Session{}, err
	}
	if in.AutoStart != nil && updated.Kind == BotTaskTypeAgent {
		val := int64(0)
		if *in.AutoStart {
			val = 1
		}
		if err := qtx.SetSessionAutoStart(ctx, store.SetSessionAutoStartParams{AutoStart: val, ID: cur.ID}); err != nil {
			return store.Session{}, err
		}
		updated, err = qtx.GetSession(ctx, cur.ID)
		if err != nil {
			return store.Session{}, err
		}
	}
	if in.Status != nil {
		status := *in.Status
		switch {
		case status == BotTaskStatusArchived:
			updated, err = qtx.ArchiveSession(ctx, cur.ID)
		case cur.Status == BotTaskStatusArchived:
			updated, err = qtx.RestoreSession(ctx, store.RestoreSessionParams{Status: status, ID: cur.ID})
		default:
			updated, err = qtx.UpdateSessionStatus(ctx, store.UpdateSessionStatusParams{Status: status, ID: cur.ID})
		}
		if err != nil {
			return store.Session{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Session{}, err
	}
	bot, berr := s.getBotForOwner(ctx, owner, botID)
	if berr == nil {
		changed := make([]string, 0, 4)
		if cur.Title != updated.Title {
			changed = append(changed, "title")
		}
		if cur.Status != updated.Status {
			changed = append(changed, "status")
		}
		if cur.ProjectID != updated.ProjectID {
			changed = append(changed, "project_id")
		}
		if cur.Metadata != updated.Metadata {
			changed = append(changed, "metadata")
		}
		if len(changed) > 0 {
			_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskUpdate, BotAssetActorOwner,
				"task", "", nil, "task", "", 0, BotAuditOutcomeAllowed, "", map[string]any{
					"task_id": updated.ID, "changed_fields": changed,
					"previous_status": cur.Status, "status": updated.Status,
				})
		}
	}
	if in.Status != nil && updated.Status != cur.Status && s.notifier != nil && berr == nil {
		s.notifier.NotifyBotTaskProgress(ctx, owner, bot, updated, "status_changed")
	}
	if in.Status != nil && updated.Status != cur.Status && berr == nil {
		if s.memoryAuto != nil {
			if _, merr := s.memoryAuto.CaptureTaskStatusChange(ctx, owner, bot, updated, cur.Status); merr != nil {
				slog.Warn("bot memory auto: task outcome capture failed",
					"bot_id", bot.ID, "task_id", updated.ID, "error", merr)
			}
		}
		s.notifyTaskUsage(ctx, updated.ID)
		// A manual/API terminal status change feeds the DAG scheduler as well.
		if updated.Status == BotTaskStatusDone || updated.Status == BotTaskStatusFailed || updated.Status == BotTaskStatusCancelled {
			s.reconcileTaskDependentsBestEffort(ctx, owner, bot, updated.ID)
		}
	}
	return updated, nil
}

func (s *BotService) SetBotTaskWorkspace(ctx context.Context, owner OwnerRef, botID, taskID int64, workspaceID *int64) (store.Session, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.Session{}, err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.Session{}, err
	}
	// Unified model: a Bot task IS its session row; it cannot be re-pointed to a
	// different workspace row. Clearing the link marks the workspace unowned.
	if workspaceID != nil {
		if bot.MainSessionID.Valid && *workspaceID == bot.MainSessionID.Int64 {
			return store.Session{}, ErrBotMainWorkspaceUsed
		}
		target, gerr := s.getWorkspaceForOwner(ctx, owner, *workspaceID)
		if gerr != nil {
			return store.Session{}, gerr
		}
		if target.BotID.Valid && *workspaceID != taskID {
			return store.Session{}, ErrBotWorkspaceInUse
		}
		if verr := s.validateWorkspacePath(owner, target); verr != nil {
			return store.Session{}, verr
		}
		if task.ProjectID.Valid && target.ProjectID.Valid && task.ProjectID.Int64 != target.ProjectID.Int64 {
			return store.Session{}, ErrBotWorkspaceProjectMismatch
		}
		if *workspaceID != taskID {
			adopted, aerr := s.q.AdoptSessionAsTask(ctx, store.AdoptSessionAsTaskParams{
				ID: target.ID, BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
				ProjectID: task.ProjectID, Kind: task.Kind, Title: task.Title,
				GoalCondition: task.GoalCondition, ContractJson: task.ContractJson,
				Status: task.Status, Source: task.Source, SourceRef: task.SourceRef,
				CreatedBy: task.CreatedBy, AutoStart: task.AutoStart, ParentSessionID: task.ParentSessionID,
				Metadata: task.Metadata, WorkspaceOwned: 0,
			})
			if aerr != nil {
				return store.Session{}, aerr
			}
			return adopted, nil
		}
	}
	if workspaceID == nil && task.WorkspaceOwned != 0 {
		if err := s.db.QueryRowContext(ctx, `UPDATE sessions SET workspace_owned = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ? RETURNING id`, taskID).Scan(&task.ID); err != nil {
			return store.Session{}, err
		}
		task.WorkspaceOwned = 0
	}
	return task, nil
}

// DeleteBotTask removes a Bot task record. A task that still has an active
// run (or is running/waiting_human) is stopped first: its agent session is
// terminated and active runs are finished as cancelled, matching StopBotTask.
//
// A task-exclusive workspace auto-provisioned for this task is also deleted
// (worktrees/branches, on-disk directory and workspace row) to free disk space.
// The Bot main workspace, issue-linked shared workspaces and manually
// linked/reused workspaces are never destroyed (only the task link is removed).
// Workspace cleanup runs before the task row is removed: if it fails the task
// and workspace rows remain so DeleteBotTask can be retried, and the failure is
// recorded in the task_delete audit event. bot_runs.task_id is SET NULL by the
// schema FK so run history stays auditable. Late agent events after deletion
// find no task row and are ignored.
func (s *BotService) DeleteBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) error {
	s.taskStartMu.Lock()
	defer s.taskStartMu.Unlock()
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	task, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return err
	}
	if true {
		if bot.MainSessionID.Valid && bot.MainSessionID.Int64 == task.ID {
			return ErrBotMainWorkspaceUsed
		}
		if err := s.ensureWorkspaceNotMain(ctx, task.ID); err != nil {
			return err
		}
	}
	runs, err := s.q.ListSessionRunsByBotAndSession(ctx, store.ListSessionRunsByBotAndSessionParams{
		BotID:     bot.ID,
		SessionID: task.ID,
	})
	if err != nil {
		return err
	}
	hasActiveRun := false
	for _, r := range runs {
		if !IsTerminalBotRunStatus(r.Status) {
			hasActiveRun = true
			break
		}
	}
	stopped := false
	cancelledRuns := 0
	if hasActiveRun || task.Status == BotTaskStatusRunning || task.Status == BotTaskStatusWaitingHuman {
		res, serr := s.stopBotTaskLocked(ctx, owner, bot, task)
		if serr != nil {
			return serr
		}
		task = res.Task
		stopped = res.Stopped
		cancelledRuns = res.CancelledRuns
	}
	if true {
		s.clearProcessingReactionsForWorkspace(ctx, task.ID)
	}

	cleanupStatus := BotTaskWorkspaceCleanupDeleted
	cleanupReason := ""
	if task.WorkspaceOwned == 0 {
		// A manually linked workspace is not owned by the task: detach the
		// session back to a plain user session and keep the row + directory.
		if _, uerr := s.db.ExecContext(ctx, `UPDATE sessions SET bot_id = NULL, workspace_owned = 0, parent_session_id = NULL,
			updated_at = CURRENT_TIMESTAMP WHERE id = ?`, task.ID); uerr != nil {
			return fmt.Errorf("detach task workspace %d: %w", task.ID, uerr)
		}
		cleanupStatus = BotTaskWorkspaceCleanupSkipped
		cleanupReason = "not_task_owned"
	} else if derr := s.deleteBotWorkspace(ctx, task); derr != nil {
		slog.Warn("bot task delete: workspace cleanup failed",
			"bot_id", bot.ID, "task_id", task.ID, "error", derr)
		s.auditBotTaskDelete(ctx, bot, task, stopped, cancelledRuns,
			BotTaskWorkspaceCleanupFailed, "workspace_delete_failed", derr.Error(), BotAuditOutcomeDenied)
		return fmt.Errorf("delete task workspace %d: %w", task.ID, derr)
	}
	// Mirror the schema FK ON DELETE CASCADE explicitly so dependencies are
	// removed even on connections with FK enforcement disabled. Removing the
	// task also drops edges where it was an upstream dependency; any downstream
	// task waiting on it is reconciled by the scheduler.
	if err := s.q.DeleteSessionDependenciesForTask(ctx, store.DeleteSessionDependenciesForTaskParams{
		SessionID: taskID, DependsOnSessionID: taskID,
	}); err != nil {
		return err
	}
	// Clear real parent links explicitly for DBs without FK enforcement.
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET parent_session_id = NULL WHERE parent_session_id = ?`, taskID); err != nil {
		return err
	}
	// Mirror the schema FK ON DELETE CASCADE explicitly so task messages are
	// removed even on connections with FK enforcement disabled.
	if err := s.q.DeleteSessionEventsByTask(ctx, taskID); err != nil {
		return err
	}
	// Mirror the schema FK ON DELETE SET NULL explicitly so run history stays
	// detached from the removed task even on connections with FK enforcement
	// disabled.
	if err := s.q.DetachSessionRunsFromSession(ctx, sql.NullInt64{Int64: taskID, Valid: true}); err != nil {
		return err
	}
	s.auditBotTaskDelete(ctx, bot, task, stopped, cancelledRuns,
		cleanupStatus, cleanupReason, "", BotAuditOutcomeAllowed)
	return nil
}

func (s *BotService) auditBotTaskDelete(
	ctx context.Context,
	bot store.Bot,
	task store.Session,
	stopped bool,
	cancelledRuns int,
	workspaceCleanup, workspaceCleanupReason, cleanupError, outcome string,
) {
	details := map[string]any{
		"task_id": task.ID, "task_type": task.Kind, "title": task.Title,
		"project_id": nullableBotInt64(task.ProjectID), "status": task.Status,
		"workspace_id":             sql.NullInt64{Int64: task.ID, Valid: task.ID > 0},
		"stopped":                  stopped,
		"cancelled_runs":           cancelledRuns,
		"workspace_cleanup":        workspaceCleanup,
		"workspace_cleanup_reason": workspaceCleanupReason,
	}
	reason := ""
	if cleanupError != "" {
		reason = "workspace cleanup failed: " + cleanupError
		details["workspace_cleanup_error"] = cleanupError
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventTaskDelete, BotAssetActorOwner,
		"task", "", nil, "task", "", 0, outcome, reason, details)
}

type CreateBotRunInput struct {
	Owner                 OwnerRef
	BotID                 int64
	TaskID                *int64
	ExplicitProjectID     *int64
	BoundDefaultProjectID *int64
	TriggerType           string
	TriggerRef            string
	InputSummary          string
	AssetVersionDigest    string
	TraceID               string
}

func (s *BotService) CreateSessionRun(ctx context.Context, in CreateBotRunInput) (store.SessionRun, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return store.SessionRun{}, err
	}
	if blocked, kerr := isBotKillSwitchEnabled(ctx, s.db, in.Owner); kerr != nil {
		return store.SessionRun{}, kerr
	} else if blocked {
		_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventKillSwitchBlocked, BotAssetActorOwner,
			"run", in.TriggerRef, nil, "run", "", 0, BotAuditOutcomeDenied, "kill switch enabled",
			map[string]any{"action": "run_create", "trigger_type": in.TriggerType})
		return store.SessionRun{}, ErrBotKillSwitchEnabled
	}
	if bot.Status != BotStatusActive {
		return store.SessionRun{}, ErrBotPolicyBotInactive
	}
	trigger := in.TriggerType
	if trigger == "" {
		trigger = BotTriggerManual
	}
	if !IsValidBotTriggerType(trigger) {
		return store.SessionRun{}, ErrBotInvalidTrigger
	}

	var taskID sql.NullInt64
	explicit := in.ExplicitProjectID
	if in.TaskID != nil {
		task, err := s.getTaskForBot(ctx, in.Owner, in.BotID, *in.TaskID)
		if err != nil {
			return store.SessionRun{}, err
		}
		taskID = sql.NullInt64{Int64: task.ID, Valid: true}
		if explicit == nil && task.ProjectID.Valid {
			pid := task.ProjectID.Int64
			explicit = &pid
		}
	}

	resolution, err := s.ResolveProject(ctx, in.Owner, in.BotID, ResolveProjectInput{
		ExplicitProjectID:     explicit,
		BoundDefaultProjectID: in.BoundDefaultProjectID,
	})
	if err != nil {
		return store.SessionRun{}, err
	}
	if resolution.NeedsClarification || resolution.ProjectID == nil {
		return store.SessionRun{}, &ProjectClarificationError{Resolution: resolution}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.SessionRun{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	run, err := qtx.CreateSessionRun(ctx, store.CreateSessionRunParams{
		BotID:              sql.NullInt64{Int64: bot.ID, Valid: true},
		SessionID:          taskID,
		ProjectID:          sql.NullInt64{Int64: *resolution.ProjectID, Valid: *resolution.ProjectID > 0},
		TriggerType:        trigger,
		TriggerRef:         in.TriggerRef,
		Status:             BotRunStatusQueued,
		InputSummary:       in.InputSummary,
		AssetVersionDigest: in.AssetVersionDigest,
		TraceID:            in.TraceID,
	})
	if err != nil {
		return store.SessionRun{}, err
	}
	if taskID.Valid {
		if err := qtx.AttachSessionRunToSession(ctx, run.ID, taskID.Int64); err != nil {
			return store.SessionRun{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.SessionRun{}, err
	}
	return run, nil
}

func (s *BotService) getRunForOwner(ctx context.Context, owner OwnerRef, runID int64) (store.SessionRun, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.SessionRun{}, err
	}
	run, err := s.q.GetSessionRunForOwner(ctx, store.GetSessionRunForOwnerParams{
		ID:        runID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.SessionRun{}, ErrBotRunNotFound
	}
	return run, err
}

func (s *BotService) GetSessionRun(ctx context.Context, owner OwnerRef, botID, runID int64) (store.SessionRun, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.SessionRun{}, err
	}
	run, err := s.getRunForOwner(ctx, owner, runID)
	if err != nil {
		return store.SessionRun{}, err
	}
	if nullInt64Value(run.BotID) != botID {
		return store.SessionRun{}, ErrBotRunNotFound
	}
	return run, nil
}

type BotRunListFilter struct {
	TaskID *int64
	Status string
}

func (s *BotService) ListBotRuns(ctx context.Context, owner OwnerRef, botID int64, filter BotRunListFilter) ([]store.SessionRun, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if filter.TaskID != nil {
		if _, err := s.getTaskForBot(ctx, owner, botID, *filter.TaskID); err != nil {
			return nil, err
		}
	}
	if filter.Status != "" && !IsValidBotRunStatus(filter.Status) {
		return nil, ErrBotInvalidRunStatus
	}
	runs, err := s.q.ListSessionRunsByBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	out := make([]store.SessionRun, 0, len(runs))
	for _, r := range runs {
		if filter.TaskID != nil && (!r.SessionID.Valid || r.SessionID.Int64 != *filter.TaskID) {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

type UpdateBotRunInput struct {
	Status              string
	OutputSummary       *string
	Error               *string
	CostUSD             *float64
	InputTokens         *int64
	OutputTokens        *int64
	CacheCreationTokens *int64
	CacheReadTokens     *int64
}

func (s *BotService) UpdateBotRunStatus(ctx context.Context, owner OwnerRef, botID, runID int64, in UpdateBotRunInput) (store.SessionRun, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.SessionRun{}, err
	}
	run, err := s.getRunForOwner(ctx, owner, runID)
	if err != nil {
		return store.SessionRun{}, err
	}
	if nullInt64Value(run.BotID) != botID {
		return store.SessionRun{}, ErrBotRunNotFound
	}
	if !IsValidBotRunStatus(in.Status) {
		return store.SessionRun{}, ErrBotInvalidRunStatus
	}

	output := run.OutputSummary
	if in.OutputSummary != nil {
		output = *in.OutputSummary
	}
	errText := run.Error
	if in.Error != nil {
		errText = *in.Error
	}
	cost := run.CostUsd
	if in.CostUSD != nil {
		cost = *in.CostUSD
	}
	inputTokens := run.InputTokens
	if in.InputTokens != nil {
		inputTokens = *in.InputTokens
	}
	outputTokens := run.OutputTokens
	if in.OutputTokens != nil {
		outputTokens = *in.OutputTokens
	}
	cacheCreate := run.CacheCreationTokens
	if in.CacheCreationTokens != nil {
		cacheCreate = *in.CacheCreationTokens
	}
	cacheRead := run.CacheReadTokens
	if in.CacheReadTokens != nil {
		cacheRead = *in.CacheReadTokens
	}

	var updated store.SessionRun
	if IsTerminalBotRunStatus(in.Status) {
		updated, err = s.q.FinishSessionRun(ctx, store.FinishSessionRunParams{
			Status:              in.Status,
			OutputSummary:       output,
			Error:               errText,
			CostUsd:             cost,
			InputTokens:         inputTokens,
			OutputTokens:        outputTokens,
			CacheCreationTokens: cacheCreate,
			CacheReadTokens:     cacheRead,
			ID:                  runID,
		})
		if err != nil {
			return store.SessionRun{}, err
		}
	} else {
		if in.Status == BotRunStatusRunning && run.Status != BotRunStatusRunning {
			if _, err := s.q.StartSessionRun(ctx, runID); err != nil {
				return store.SessionRun{}, err
			}
		}
		updated, err = s.q.UpdateSessionRun(ctx, store.UpdateSessionRunParams{
			Status:        in.Status,
			OutputSummary: output,
			Error:         errText,
			CostUsd:       cost,
			InputTokens:   inputTokens,
			OutputTokens:  outputTokens,
			ID:            runID,
		})
		if err != nil {
			return store.SessionRun{}, err
		}
	}
	if run.SessionID.Valid {
		_ = s.q.TouchSessionActivity(ctx, run.SessionID.Int64)
		s.notifyTaskUsage(ctx, run.SessionID.Int64)
	}
	if s.memoryAuto != nil && updated.Status != run.Status {
		if _, merr := s.memoryAuto.CaptureRunStatusChange(ctx, owner, bot, updated, run.Status); merr != nil {
			slog.Warn("bot memory auto: run outcome capture failed",
				"bot_id", bot.ID, "run_id", updated.ID, "error", merr)
		}
	}
	return updated, nil
}
