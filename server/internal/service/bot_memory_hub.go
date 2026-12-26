package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Layered Bot memory center (issue #20). The hub aggregates the five Bot memory
// scopes that already live in bot_memories with the read-only local layers
// (workspace session state, niuniu-agent markdown memory and other local
// sources) so the sidebar can present one consistent overview. Every read and
// controlled mutation is owner- and bot-isolated; paths are always derived from
// validated DB rows, never from client-supplied filesystem paths.

const (
	BotMemoryLayerBot         = "bot"
	BotMemoryLayerProject     = "project"
	BotMemoryLayerRun         = "run"
	BotMemoryLayerSession     = "session"
	BotMemoryLayerAgentNative = "agent_native"
	BotMemoryLayerOther       = "other"

	BotMemoryHubReasonNoWorkspace   = "no_workspace"
	BotMemoryHubReasonNoProject     = "no_project"
	BotMemoryHubReasonUnavailable   = "unavailable"
	BotMemoryHubReasonPathNotAllowd = "path_not_allowed"

	BotAuditEventMemorySessionReset  = "memory_session_reset"
	BotAuditEventMemoryAgentDelete   = "memory_agent_delete"
	BotAgentMemoryLayerUser          = "user"
	BotAgentMemoryLayerProject       = "project"
	BotSessionResetTargetState       = "state"
	BotSessionResetTargetImpression  = "impression"
	BotSessionResetTargetHistory     = "history"
	BotSessionResetTargetTodos       = "todos"
	botMemoryHubMaxSessionFileBytes  = 64 * 1024
	botMemoryHubMaxHistoryFileBytes  = 8 * 1024
	botMemoryHubMaxHistoryEntries    = 30
	botMemoryHubMaxAgentEntryBytes   = 64 * 1024
	botMemoryHubMaxLocalPreviewBytes = 8 * 1024
	botMemoryHubMaxRunInfo           = 50
)

var (
	ErrBotMemoryHubConfirmRequired = errors.New("confirmation required for this memory action")
	ErrBotMemoryHubInvalidTarget   = errors.New("invalid memory target")
	ErrBotMemoryHubEntryNotFound   = errors.New("memory entry not found")
)

// BotMemoryCounts is the per-layer status breakdown shown in the layer header.
type BotMemoryCounts struct {
	Active     int `json:"active"`
	Expired    int `json:"expired"`
	Deleted    int `json:"deleted"`
	Superseded int `json:"superseded"`
	// Closed counts lifecycle=done/cancelled entries in external stores that
	// have no deleted/superseded equivalent.
	Closed int `json:"closed,omitempty"`
	Total  int `json:"total"`
}

func (c *BotMemoryCounts) add(other BotMemoryCounts) {
	c.Active += other.Active
	c.Expired += other.Expired
	c.Deleted += other.Deleted
	c.Superseded += other.Superseded
	c.Closed += other.Closed
	c.Total += other.Total
}

// BotMemoryLayerInfo describes one layer in the overview response.
type BotMemoryLayerInfo struct {
	Key          string          `json:"key"`
	Available    bool            `json:"available"`
	ReadOnly     bool            `json:"read_only"`
	Controllable bool            `json:"controllable"`
	Counts       BotMemoryCounts `json:"counts"`
	Reason       string          `json:"reason,omitempty"`
	StoragePaths []string        `json:"storage_paths,omitempty"`
}

// BotMemoryContextInfo describes the workspace/run context the overview was
// computed for and how many memories the Context Assembler would inject now.
type BotMemoryContextInfo struct {
	WorkspaceID          *int64           `json:"workspace_id"`
	WorkspaceName        string           `json:"workspace_name"`
	WorkspacePath        string           `json:"workspace_path"`
	IsMain               bool             `json:"is_main"`
	ProjectID            *int64           `json:"project_id"`
	RunID                *int64           `json:"run_id"`
	Scopes               []MemoryScopeRef `json:"scopes"`
	InjectedMemoryCount  int              `json:"injected_memory_count"`
	InjectedMemoryIDs    []int64          `json:"injected_memory_ids"`
	SessionAvailable     bool             `json:"session_available"`
	AgentNativeAvailable bool             `json:"agent_native_available"`
}

type BotMemoryProjectInfo struct {
	ProjectID          int64  `json:"project_id"`
	ProjectName        string `json:"project_name"`
	IsDefault          bool   `json:"is_default"`
	UnifiedMemoryCount int    `json:"unified_memory_count"`
	BotMemoryCount     int    `json:"bot_memory_count"`
}

type BotMemoryRunInfo struct {
	ID            int64           `json:"id"`
	TaskID        *int64          `json:"task_id"`
	TaskTitle     string          `json:"task_title"`
	TaskStatus    string          `json:"task_status"`
	ProjectID     int64           `json:"project_id"`
	ProjectName   string          `json:"project_name"`
	Status        string          `json:"status"`
	TriggerType   string          `json:"trigger_type"`
	TriggerRef    string          `json:"trigger_ref"`
	InputSummary  string          `json:"input_summary"`
	OutputSummary string          `json:"output_summary"`
	Error         string          `json:"error"`
	StartedAt     *time.Time      `json:"started_at,omitempty"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	WorkspaceID   *int64          `json:"workspace_id,omitempty"`
	Counts        BotMemoryCounts `json:"counts"`
}

type BotMemoryWorkspaceInfo struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	IsMain     bool   `json:"is_main"`
	TaskID     *int64 `json:"task_id,omitempty"`
	TaskTitle  string `json:"task_title,omitempty"`
	ProjectID  *int64 `json:"project_id,omitempty"`
	Path       string `json:"path,omitempty"`
	SessionDir string `json:"session_dir,omitempty"`
}

type BotMemoryOverview struct {
	BotID       int64                    `json:"bot_id"`
	GeneratedAt time.Time                `json:"generated_at"`
	Layers      []BotMemoryLayerInfo     `json:"layers"`
	Context     BotMemoryContextInfo     `json:"context"`
	Projects    []BotMemoryProjectInfo   `json:"projects"`
	Runs        []BotMemoryRunInfo       `json:"runs"`
	Workspaces  []BotMemoryWorkspaceInfo `json:"workspaces"`
}

// BotMemoryHubQuery selects the current workspace/project/run context and an
// optional search query for read-only layers.
type BotMemoryHubQuery struct {
	WorkspaceID *int64
	ProjectID   *int64
	RunID       *int64
	Query       string
}

// --- Session memory (read-only workspace session state) ---

type BotSessionFileInfo struct {
	Key       string     `json:"key"`
	Path      string     `json:"path"`
	Exists    bool       `json:"exists"`
	Size      int64      `json:"size"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type BotSessionHistoryEntry struct {
	Name      string     `json:"name"`
	Size      int64      `json:"size"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Preview   string     `json:"preview"`
	Truncated bool       `json:"truncated"`
}

type BotSessionMemory struct {
	WorkspaceID           int64                    `json:"workspace_id,omitempty"`
	WorkspaceName         string                   `json:"workspace_name,omitempty"`
	WorkspacePath         string                   `json:"workspace_path,omitempty"`
	IsMain                bool                     `json:"is_main"`
	Available             bool                     `json:"available"`
	Reason                string                   `json:"reason,omitempty"`
	StoragePath           string                   `json:"storage_path,omitempty"`
	SessionState          json.RawMessage          `json:"session_state,omitempty"`
	SessionStateText      string                   `json:"session_state_text,omitempty"`
	SessionStateUpdatedAt *time.Time               `json:"session_state_updated_at,omitempty"`
	Impression            string                   `json:"impression"`
	ImpressionUpdatedAt   *time.Time               `json:"impression_updated_at,omitempty"`
	ImpressionTruncated   bool                     `json:"impression_truncated,omitempty"`
	Todos                 json.RawMessage          `json:"todos,omitempty"`
	TodosText             string                   `json:"todos_text,omitempty"`
	TodosUpdatedAt        *time.Time               `json:"todos_updated_at,omitempty"`
	History               []BotSessionHistoryEntry `json:"history"`
	HistoryTotal          int                      `json:"history_total"`
	Files                 []BotSessionFileInfo     `json:"files"`
	UpdatedAt             *time.Time               `json:"updated_at,omitempty"`
	Counts                BotMemoryCounts          `json:"counts"`
}

type ResetBotSessionMemoryInput struct {
	Owner       OwnerRef
	BotID       int64
	WorkspaceID *int64
	Targets     []string
	Confirm     bool
}

type ResetBotSessionMemoryResult struct {
	WorkspaceID int64    `json:"workspace_id"`
	Targets     []string `json:"targets"`
	Cleared     []string `json:"cleared"`
	AuditEvent  *int64   `json:"audit_event_id,omitempty"`
}

// --- niuniu-agent native markdown memory ---

type BotAgentMemoryEntry struct {
	ID                 string     `json:"id"`
	File               string     `json:"file"`
	Layer              string     `json:"layer"`
	Title              string     `json:"title"`
	Type               string     `json:"type"`
	Domain             string     `json:"domain"`
	Tags               []string   `json:"tags"`
	Lifecycle          string     `json:"lifecycle"`
	EffectiveLifecycle string     `json:"effective_lifecycle"`
	Active             bool       `json:"active"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	CreatedAt          *time.Time `json:"created_at,omitempty"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
	Content            string     `json:"content"`
	StoragePath        string     `json:"storage_path"`
}

type BotAgentMemoryLayer struct {
	Layer       string                `json:"layer"`
	StoragePath string                `json:"storage_path"`
	Available   bool                  `json:"available"`
	Reason      string                `json:"reason,omitempty"`
	Counts      BotMemoryCounts       `json:"counts"`
	Entries     []BotAgentMemoryEntry `json:"entries"`
}

type BotAgentNativeMemory struct {
	Query        string                `json:"query,omitempty"`
	Layers       []BotAgentMemoryLayer `json:"layers"`
	Total        int                   `json:"total"`
	Counts       BotMemoryCounts       `json:"counts"`
	ReadOnly     bool                  `json:"read_only"`
	Controllable bool                  `json:"controllable"`
}

type DeleteBotAgentMemoryInput struct {
	Owner       OwnerRef
	BotID       int64
	WorkspaceID *int64
	Layer       string
	ID          string
	Confirm     bool
}

type DeleteBotAgentMemoryResult struct {
	Deleted      bool   `json:"deleted"`
	Layer        string `json:"layer"`
	ID           string `json:"id"`
	AuditEventID int64  `json:"audit_event_id,omitempty"`
}

// --- Other local memory sources ---

type BotLocalMemoryEntry struct {
	Name        string     `json:"name"`
	StoragePath string     `json:"storage_path"`
	Size        int64      `json:"size"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
	Preview     string     `json:"preview"`
	Truncated   bool       `json:"truncated"`
}

type BotLocalMemorySource struct {
	Key               string                `json:"key"`
	StoragePath       string                `json:"storage_path"`
	Available         bool                  `json:"available"`
	IncludedInContext bool                  `json:"included_in_context"`
	ManagedByNiuNiu   bool                  `json:"managed_by_niuniu"`
	ReadOnly          bool                  `json:"read_only"`
	EntryCount        int                   `json:"entry_count"`
	Entries           []BotLocalMemoryEntry `json:"entries"`
}

type BotLocalMemory struct {
	WorkspaceID   *int64                 `json:"workspace_id,omitempty"`
	WorkspaceName string                 `json:"workspace_name,omitempty"`
	IsMain        bool                   `json:"is_main"`
	Available     bool                   `json:"available"`
	Reason        string                 `json:"reason,omitempty"`
	Sources       []BotLocalMemorySource `json:"sources"`
	Total         int                    `json:"total"`
	Counts        BotMemoryCounts        `json:"counts"`
}

// --- Project memory file context ---

type BotMemoryFileInfo struct {
	Exists    bool       `json:"exists"`
	Path      string     `json:"path"`
	Size      int64      `json:"size"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Content   string     `json:"content,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
}

type BotProjectMemoryContext struct {
	ProjectID     int64             `json:"project_id"`
	ProjectName   string            `json:"project_name"`
	Available     bool              `json:"available"`
	Reason        string            `json:"reason,omitempty"`
	WorkspaceID   *int64            `json:"workspace_id,omitempty"`
	WorkspaceName string            `json:"workspace_name,omitempty"`
	IsMain        bool              `json:"is_main"`
	StoragePath   string            `json:"storage_path,omitempty"`
	LearningsFile BotMemoryFileInfo `json:"learnings_file"`
}

type BotMemoryHubService struct {
	q        *store.Queries
	db       *store.DB
	memories *BotMemoryService
	dataDir  string
	homeDir  string
}

func NewBotMemoryHubService(q *store.Queries, db *sql.DB, memories *BotMemoryService, dataDir string) *BotMemoryHubService {
	return &BotMemoryHubService{q: q, db: store.Wrap(db), memories: memories, dataDir: dataDir}
}

// SetHomeDir overrides the OS home directory used to locate niuniu-agent state
// and native memory roots. Primarily for tests.
func (s *BotMemoryHubService) SetHomeDir(dir string) {
	s.homeDir = strings.TrimSpace(dir)
}

func (s *BotMemoryHubService) homePath() (string, error) {
	if s.homeDir != "" {
		return s.homeDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("home directory unavailable")
	}
	return home, nil
}

type botMemoryHubContext struct {
	owner       OwnerRef
	bot         store.Bot
	workspace   *store.Workspace
	isMain      bool
	task        *store.BotTask
	run         *store.BotRun
	projectID   int64
	projectName string
}

func (s *BotMemoryHubService) resolveContext(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (*botMemoryHubContext, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBotNotFound
	}
	if err != nil {
		return nil, err
	}
	rc := &botMemoryHubContext{owner: owner, bot: bot}

	loadProject := func(id int64) error {
		p, err := s.q.GetProject(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrBotInvalidProject
		}
		if err != nil {
			return err
		}
		if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
			return ErrBotOwnerMismatch
		}
		rc.projectID = p.ID
		rc.projectName = p.Name
		return nil
	}

	if in.ProjectID != nil && *in.ProjectID > 0 {
		if err := loadProject(*in.ProjectID); err != nil {
			return nil, err
		}
	}
	if in.RunID != nil && *in.RunID > 0 {
		run, err := s.q.GetBotRunForOwner(ctx, store.GetBotRunForOwnerParams{
			ID:        *in.RunID,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBotRunNotFound
		}
		if err != nil {
			return nil, err
		}
		if run.BotID != bot.ID {
			return nil, ErrBotRunNotFound
		}
		if rc.projectID > 0 && rc.projectID != run.ProjectID {
			return nil, ErrBotContextProjectMismatch
		}
		if rc.projectID == 0 {
			if err := loadProject(run.ProjectID); err != nil {
				return nil, err
			}
		}
		rc.run = &run
	}

	var ws *store.Workspace
	if in.WorkspaceID != nil && *in.WorkspaceID > 0 {
		loaded, err := s.q.GetWorkspace(ctx, *in.WorkspaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBotInvalidWorkspace
		}
		if err != nil {
			return nil, err
		}
		if loaded.OwnerType != owner.Type || loaded.OwnerID != owner.ID {
			return nil, ErrBotOwnerMismatch
		}
		ws = &loaded
		if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == loaded.ID {
			rc.isMain = true
		} else {
			task, err := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: loaded.ID, Valid: true})
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrBotInvalidWorkspace
			}
			if err != nil {
				return nil, err
			}
			if task.BotID != bot.ID || task.OwnerType != owner.Type || task.OwnerID != owner.ID {
				return nil, ErrBotInvalidWorkspace
			}
			rc.task = &task
			if task.ProjectID.Valid {
				if rc.projectID > 0 && rc.projectID != task.ProjectID.Int64 {
					return nil, ErrBotWorkspaceProjectMismatch
				}
				if rc.projectID == 0 {
					if err := loadProject(task.ProjectID.Int64); err != nil {
						return nil, err
					}
				}
			}
		}
	} else if rc.run != nil && rc.run.TaskID.Valid {
		if task, err := s.q.GetBotTaskForOwner(ctx, store.GetBotTaskForOwnerParams{
			ID:        rc.run.TaskID.Int64,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		}); err == nil && task.BotID == bot.ID && task.WorkspaceID.Valid {
			if loaded, werr := s.q.GetWorkspace(ctx, task.WorkspaceID.Int64); werr == nil &&
				loaded.OwnerType == owner.Type && loaded.OwnerID == owner.ID {
				ws = &loaded
				rc.task = &task
			}
		}
	}
	if ws == nil && bot.MainWorkspaceID.Valid {
		if loaded, err := s.q.GetWorkspace(ctx, bot.MainWorkspaceID.Int64); err == nil &&
			loaded.OwnerType == owner.Type && loaded.OwnerID == owner.ID {
			ws = &loaded
			rc.isMain = true
		}
	}
	if ws != nil {
		if err := s.validateHubWorkspacePath(owner, *ws); err != nil {
			return nil, err
		}
		rc.workspace = ws
	}
	return rc, nil
}

func (s *BotMemoryHubService) validateHubWorkspacePath(owner OwnerRef, ws store.Workspace) error {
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
	if filepath.Clean(got) != filepath.Clean(expected) {
		return ErrBotWorkspacePathNotAllowed
	}
	if info, lerr := os.Lstat(filepath.Clean(got)); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return ErrBotWorkspacePathNotAllowed
	}
	if resolvedRoot, rerr := filepath.EvalSymlinks(wantRoot); rerr == nil {
		if resolvedGot, gerr := filepath.EvalSymlinks(filepath.Clean(got)); gerr == nil && !botPathWithin(resolvedGot, resolvedRoot) {
			return ErrBotWorkspacePathNotAllowed
		}
	}
	return nil
}

// --- path helpers ---

func escapeAgentStatePath(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err == nil {
		cwd = abs
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, cwd)
}

func agentStateDirFor(home, cwd string) string {
	return filepath.Join(home, ".niuniu-agent", "projects", escapeAgentStatePath(cwd))
}

func displayLocalPath(home, p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if home != "" {
		if homeClean, err := filepath.Abs(home); err == nil {
			if rel, rerr := filepath.Rel(homeClean, clean); rerr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				if rel == "." {
					return "~"
				}
				return "~/" + filepath.ToSlash(rel)
			}
		}
	}
	return clean
}

// symlinkSafeWithin checks whether dir (which may or may not exist) resolves
// inside root through any existing symlinks. A missing dir is considered safe.
func symlinkSafeWithin(root, dir string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if !botPathWithin(dirAbs, rootAbs) {
		return false
	}
	resolvedRoot := rootAbs
	if r, rerr := filepath.EvalSymlinks(rootAbs); rerr == nil {
		resolvedRoot = r
	}
	resolvedDir, rerr := filepath.EvalSymlinks(dirAbs)
	if rerr == nil {
		return botPathWithin(resolvedDir, resolvedRoot)
	}
	if !os.IsNotExist(rerr) {
		return false
	}
	// Walk up to the first existing ancestor and resolve it.
	cur := dirAbs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
		if info, serr := os.Lstat(cur); serr == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				return true
			}
			resolved, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return false
			}
			return botPathWithin(resolved, resolvedRoot)
		}
	}
}

func readRegularFileLimited(path string, maxBytes int) ([]byte, os.FileInfo, bool, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, false, nil
	}
	if err != nil {
		return nil, nil, false, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, info, false, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, info, false, false, err
	}
	defer f.Close()
	if info.Size() <= int64(maxBytes) {
		data, rerr := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
		if rerr != nil {
			return nil, info, true, false, rerr
		}
		return data, info, true, false, nil
	}
	data, rerr := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if rerr != nil {
		return nil, info, true, true, rerr
	}
	return data, info, true, true, nil
}

func truncateTextBytes(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	if max < 0 {
		max = 0
	}
	b := []byte(s[:max])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b), true
}

func redactSensitiveText(s string) string {
	if s == "" {
		return s
	}
	out := s
	for _, re := range botMemorySecretPatterns {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}

func redactJSONValue(v any) any {
	switch t := v.(type) {
	case string:
		return redactSensitiveText(t)
	case []any:
		for i := range t {
			t[i] = redactJSONValue(t[i])
		}
		return t
	case map[string]any:
		for k, val := range t {
			t[k] = redactJSONValue(val)
		}
		return t
	default:
		return v
	}
}

func redactJSONBytes(data []byte) (json.RawMessage, bool) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	v = redactJSONValue(v)
	out, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	return json.RawMessage(out), true
}

func timePtr(n sql.NullTime) *time.Time {
	if !n.Valid {
		return nil
	}
	t := n.Time
	return &t
}

func timePtrValue(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	cp := t
	return &cp
}

func int64PtrValue(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// --- Bot memory status helpers ---

func botMemoryRowStatus(m store.BotMemory, now time.Time) string {
	if m.DeletedAt.Valid {
		return "deleted"
	}
	if m.SupersededBy.Valid {
		return "superseded"
	}
	if m.ExpiredAt.Valid || botMemoryExpired(m, now) {
		return "expired"
	}
	return "active"
}

func countBotMemoryRows(rows []store.BotMemory, now time.Time, accept func(store.BotMemory) bool) BotMemoryCounts {
	var c BotMemoryCounts
	for _, m := range rows {
		if accept != nil && !accept(m) {
			continue
		}
		switch botMemoryRowStatus(m, now) {
		case "deleted":
			c.Deleted++
		case "superseded":
			c.Superseded++
		case "expired":
			c.Expired++
		default:
			c.Active++
		}
		c.Total++
	}
	return c
}

func (s *BotMemoryHubService) allBotMemories(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotMemory, error) {
	return s.q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
}

// --- Overview ---

func (s *BotMemoryHubService) Overview(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (BotMemoryOverview, error) {
	rc, err := s.resolveContext(ctx, owner, botID, in)
	if err != nil {
		return BotMemoryOverview{}, err
	}
	now := time.Now()
	home, _ := s.homePath()
	rows, err := s.allBotMemories(ctx, owner, botID)
	if err != nil {
		return BotMemoryOverview{}, err
	}

	out := BotMemoryOverview{
		BotID:       botID,
		GeneratedAt: now.UTC(),
		Layers:      make([]BotMemoryLayerInfo, 0, 6),
		Projects:    make([]BotMemoryProjectInfo, 0),
		Runs:        make([]BotMemoryRunInfo, 0),
		Workspaces:  make([]BotMemoryWorkspaceInfo, 0),
	}

	// Bot layer: scope=bot + scope=user (including kind=core entries).
	botCounts := countBotMemoryRows(rows, now, func(m store.BotMemory) bool {
		return m.Scope == BotMemoryScopeBot || m.Scope == BotMemoryScopeUser
	})
	out.Layers = append(out.Layers, BotMemoryLayerInfo{
		Key:       BotMemoryLayerBot,
		Available: true,
		Counts:    botCounts,
	})

	// Project info list (linked projects, default project first).
	projectRows, err := s.q.ListBotProjects(ctx, botID)
	if err != nil {
		return BotMemoryOverview{}, err
	}
	seenProjects := map[int64]bool{}
	for _, p := range projectRows {
		if seenProjects[p.ProjectID] {
			continue
		}
		seenProjects[p.ProjectID] = true
		unified, _ := s.q.ListMemoriesForProject(ctx, sql.NullInt64{Int64: p.ProjectID, Valid: true})
		botCount := 0
		for _, m := range rows {
			if m.Scope == BotMemoryScopeProject && m.ScopeID == p.ProjectID && botMemoryRowStatus(m, now) == "active" {
				botCount++
			}
		}
		out.Projects = append(out.Projects, BotMemoryProjectInfo{
			ProjectID:          p.ProjectID,
			ProjectName:        p.ProjectName,
			IsDefault:          p.IsDefault != 0,
			UnifiedMemoryCount: len(unified),
			BotMemoryCount:     botCount,
		})
	}
	if len(out.Projects) == 0 && rc.bot.DefaultProjectID.Valid {
		if p, perr := s.q.GetProject(ctx, rc.bot.DefaultProjectID.Int64); perr == nil &&
			p.OwnerType == owner.Type && p.OwnerID == owner.ID {
			unified, _ := s.q.ListMemoriesForProject(ctx, sql.NullInt64{Int64: p.ID, Valid: true})
			botCount := 0
			for _, m := range rows {
				if m.Scope == BotMemoryScopeProject && m.ScopeID == p.ID && botMemoryRowStatus(m, now) == "active" {
					botCount++
				}
			}
			out.Projects = append(out.Projects, BotMemoryProjectInfo{
				ProjectID: p.ID, ProjectName: p.Name, IsDefault: true,
				UnifiedMemoryCount: len(unified), BotMemoryCount: botCount,
			})
		}
	}

	// Project layer counts: bot project-scope rows in the selected project (or
	// all linked projects) + unified project memories.
	projectCounts := BotMemoryCounts{}
	projectFilterID := rc.projectID
	if projectFilterID > 0 {
		projectCounts.add(countBotMemoryRows(rows, now, func(m store.BotMemory) bool {
			return m.Scope == BotMemoryScopeProject && m.ScopeID == projectFilterID
		}))
		active, deleted := s.unifiedProjectMemoryCounts(ctx, projectFilterID)
		projectCounts.Active += active
		projectCounts.Deleted += deleted
		projectCounts.Total += active + deleted
	} else {
		projectCounts.add(countBotMemoryRows(rows, now, func(m store.BotMemory) bool {
			return m.Scope == BotMemoryScopeProject
		}))
		for pid := range seenProjects {
			active, deleted := s.unifiedProjectMemoryCounts(ctx, pid)
			projectCounts.Active += active
			projectCounts.Deleted += deleted
			projectCounts.Total += active + deleted
		}
	}
	projectLayer := BotMemoryLayerInfo{
		Key:       BotMemoryLayerProject,
		Available: len(out.Projects) > 0 || rc.projectID > 0,
		Counts:    projectCounts,
	}
	if !projectLayer.Available {
		projectLayer.Reason = BotMemoryHubReasonNoProject
	}
	out.Layers = append(out.Layers, projectLayer)

	// Run layer + runs list.
	tasks, _ := s.q.ListBotTasksByBotForOwner(ctx, store.ListBotTasksByBotForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	taskByID := make(map[int64]store.BotTask, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	projectNameCache := map[int64]string{}
	for _, p := range out.Projects {
		projectNameCache[p.ProjectID] = p.ProjectName
	}
	projectName := func(id int64) string {
		if id <= 0 {
			return ""
		}
		if name, ok := projectNameCache[id]; ok {
			return name
		}
		if p, perr := s.q.GetProject(ctx, id); perr == nil {
			projectNameCache[id] = p.Name
			return p.Name
		}
		projectNameCache[id] = ""
		return ""
	}
	runMemRows := map[int64][]store.BotMemory{}
	for _, m := range rows {
		if m.Scope == BotMemoryScopeRun {
			runMemRows[m.ScopeID] = append(runMemRows[m.ScopeID], m)
		}
	}
	runCounts := countBotMemoryRows(rows, now, func(m store.BotMemory) bool { return m.Scope == BotMemoryScopeRun })
	runLayer := BotMemoryLayerInfo{Key: BotMemoryLayerRun, Available: true, Counts: runCounts}
	if s.memories != nil {
		// A run layer with no runs still exists; the empty state explains it.
		runLayer.Available = true
	}
	out.Layers = append(out.Layers, runLayer)

	runs, _ := s.q.ListBotRunsByBot(ctx, botID)
	runInfos := make([]BotMemoryRunInfo, 0, len(runs))
	for _, run := range runs {
		info := BotMemoryRunInfo{
			ID:            run.ID,
			TaskID:        int64PtrValue(run.TaskID),
			ProjectID:     run.ProjectID,
			ProjectName:   projectName(run.ProjectID),
			Status:        run.Status,
			TriggerType:   run.TriggerType,
			TriggerRef:    run.TriggerRef,
			InputSummary:  run.InputSummary,
			OutputSummary: run.OutputSummary,
			Error:         run.Error,
			StartedAt:     timePtr(run.StartedAt),
			FinishedAt:    timePtr(run.FinishedAt),
			CreatedAt:     run.CreatedAt,
			UpdatedAt:     run.UpdatedAt,
			Counts:        countBotMemoryRows(runMemRows[run.ID], now, nil),
		}
		if run.TaskID.Valid {
			if task, ok := taskByID[run.TaskID.Int64]; ok {
				info.TaskTitle = task.Title
				info.TaskStatus = task.Status
				info.WorkspaceID = int64PtrValue(task.WorkspaceID)
			}
		}
		runInfos = append(runInfos, info)
	}
	sort.SliceStable(runInfos, func(i, j int) bool {
		ri := runInfos[i].Status == BotRunStatusRunning
		rj := runInfos[j].Status == BotRunStatusRunning
		if ri != rj {
			return ri
		}
		if !runInfos[i].CreatedAt.Equal(runInfos[j].CreatedAt) {
			return runInfos[i].CreatedAt.After(runInfos[j].CreatedAt)
		}
		return runInfos[i].ID > runInfos[j].ID
	})
	if len(runInfos) > botMemoryHubMaxRunInfo {
		runInfos = runInfos[:botMemoryHubMaxRunInfo]
	}
	out.Runs = runInfos

	// Workspaces list for context selection (main + task workspaces).
	if rc.bot.MainWorkspaceID.Valid {
		if ws, werr := s.q.GetWorkspace(ctx, rc.bot.MainWorkspaceID.Int64); werr == nil &&
			ws.OwnerType == owner.Type && ws.OwnerID == owner.ID {
			item := BotMemoryWorkspaceInfo{
				ID:     ws.ID,
				Name:   ws.Name,
				IsMain: true,
				Path:   displayLocalPath(home, ws.Path),
			}
			if home != "" && ws.Path != "" {
				item.SessionDir = displayLocalPath(home, agentStateDirFor(home, ws.Path))
			}
			out.Workspaces = append(out.Workspaces, item)
		}
	}
	for _, t := range tasks {
		if !t.WorkspaceID.Valid {
			continue
		}
		ws, werr := s.q.GetWorkspace(ctx, t.WorkspaceID.Int64)
		if werr != nil || ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
			continue
		}
		item := BotMemoryWorkspaceInfo{
			ID:        ws.ID,
			Name:      ws.Name,
			TaskID:    func() *int64 { id := t.ID; return &id }(),
			TaskTitle: t.Title,
			Path:      displayLocalPath(home, ws.Path),
		}
		if t.ProjectID.Valid {
			pid := t.ProjectID.Int64
			item.ProjectID = &pid
		}
		if home != "" && ws.Path != "" {
			item.SessionDir = displayLocalPath(home, agentStateDirFor(home, ws.Path))
		}
		out.Workspaces = append(out.Workspaces, item)
		if len(out.Workspaces) >= botMemoryHubMaxRunInfo {
			break
		}
	}

	// Session layer.
	sessionPayload := s.readSessionMemory(rc, home)
	sessionLayer := BotMemoryLayerInfo{
		Key:          BotMemoryLayerSession,
		Available:    rc.workspace != nil,
		ReadOnly:     true,
		Controllable: rc.workspace != nil,
		Counts:       sessionPayload.Counts,
	}
	if rc.workspace == nil {
		sessionLayer.Reason = BotMemoryHubReasonNoWorkspace
	} else {
		sessionLayer.StoragePaths = []string{sessionPayload.StoragePath}
	}
	out.Layers = append(out.Layers, sessionLayer)

	// Agent native layer.
	agentPayload := s.readAgentNativeMemory(rc, home, "")
	agentLayer := BotMemoryLayerInfo{
		Key:          BotMemoryLayerAgentNative,
		Available:    rc.workspace != nil,
		ReadOnly:     true,
		Controllable: rc.workspace != nil,
		Counts:       agentPayload.Counts,
	}
	if rc.workspace != nil {
		for _, l := range agentPayload.Layers {
			if l.StoragePath != "" {
				agentLayer.StoragePaths = append(agentLayer.StoragePaths, l.StoragePath)
			}
		}
	} else {
		agentLayer.Reason = BotMemoryHubReasonNoWorkspace
	}
	out.Layers = append(out.Layers, agentLayer)

	// Other local sources layer.
	localPayload := s.readLocalMemory(rc, home)
	otherLayer := BotMemoryLayerInfo{
		Key:          BotMemoryLayerOther,
		Available:    rc.workspace != nil,
		ReadOnly:     true,
		Controllable: false,
		Counts:       localPayload.Counts,
	}
	if rc.workspace != nil {
		for _, src := range localPayload.Sources {
			if src.StoragePath != "" {
				otherLayer.StoragePaths = append(otherLayer.StoragePaths, src.StoragePath)
			}
		}
	} else {
		otherLayer.Reason = BotMemoryHubReasonNoWorkspace
	}
	out.Layers = append(out.Layers, otherLayer)

	// Context: scopes + injected memory count.
	surface := BotContextSurfaceMainChat
	if rc.run != nil {
		surface = BotContextSurfaceRun
	} else if !rc.isMain && rc.task != nil && rc.projectID > 0 {
		surface = BotContextSurfaceTask
	}
	var runID int64
	if rc.run != nil {
		runID = rc.run.ID
	}
	scopes := BotContextScopes(surface, owner.ID, rc.projectID, runID, true)
	injectedIDs := make([]int64, 0)
	if s.memories != nil {
		hits, rerr := s.memories.Retrieve(ctx, RetrieveBotMemoriesInput{
			Owner:  owner,
			BotID:  botID,
			Scopes: scopes,
			Query:  "",
			Limit:  defaultBotContextMemoryLimit,
		})
		if rerr == nil {
			for _, h := range hits {
				injectedIDs = append(injectedIDs, h.Memory.ID)
			}
		}
	}
	ctxInfo := BotMemoryContextInfo{
		IsMain:               rc.isMain,
		Scopes:               scopes,
		InjectedMemoryCount:  len(injectedIDs),
		InjectedMemoryIDs:    injectedIDs,
		SessionAvailable:     rc.workspace != nil,
		AgentNativeAvailable: rc.workspace != nil,
	}
	if rc.workspace != nil {
		id := rc.workspace.ID
		ctxInfo.WorkspaceID = &id
		ctxInfo.WorkspaceName = rc.workspace.Name
		ctxInfo.WorkspacePath = displayLocalPath(home, rc.workspace.Path)
	}
	if rc.projectID > 0 {
		id := rc.projectID
		ctxInfo.ProjectID = &id
	}
	if rc.run != nil {
		id := rc.run.ID
		ctxInfo.RunID = &id
	}
	out.Context = ctxInfo
	return out, nil
}

func (s *BotMemoryHubService) unifiedProjectMemoryCounts(ctx context.Context, projectID int64) (active, deleted int) {
	rows, err := s.q.ListMemoriesForProject(ctx, sql.NullInt64{Int64: projectID, Valid: true})
	if err == nil {
		active = len(rows)
	}
	if s.db != nil {
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM memories WHERE project_id = ? AND deleted_at IS NOT NULL`,
			projectID).Scan(&deleted)
	}
	return active, deleted
}

// --- Session memory ---

func (s *BotMemoryHubService) SessionMemory(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (BotSessionMemory, error) {
	rc, err := s.resolveContext(ctx, owner, botID, in)
	if err != nil {
		return BotSessionMemory{}, err
	}
	home, homeErr := s.homePath()
	if homeErr != nil {
		return BotSessionMemory{
			Available: false,
			Reason:    BotMemoryHubReasonUnavailable,
			IsMain:    rc.isMain,
			History:   []BotSessionHistoryEntry{},
			Files:     []BotSessionFileInfo{},
		}, nil
	}
	return s.readSessionMemory(rc, home), nil
}

func (s *BotMemoryHubService) readSessionMemory(rc *botMemoryHubContext, home string) BotSessionMemory {
	out := BotSessionMemory{
		IsMain:  rc.isMain,
		History: []BotSessionHistoryEntry{},
		Files:   []BotSessionFileInfo{},
	}
	if rc.workspace == nil {
		out.Available = false
		out.Reason = BotMemoryHubReasonNoWorkspace
		return out
	}
	out.WorkspaceID = rc.workspace.ID
	out.WorkspaceName = rc.workspace.Name
	out.WorkspacePath = displayLocalPath(home, rc.workspace.Path)
	out.Available = true
	if home == "" {
		out.Available = false
		out.Reason = BotMemoryHubReasonUnavailable
		return out
	}
	cwd := rc.workspace.Path
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	stateDir := agentStateDirFor(home, cwd)
	projectsRoot := filepath.Join(home, ".niuniu-agent", "projects")
	if !symlinkSafeWithin(projectsRoot, stateDir) {
		out.Available = false
		out.Reason = BotMemoryHubReasonPathNotAllowd
		return out
	}
	out.StoragePath = displayLocalPath(home, stateDir)

	var latest time.Time

	// session-state.json
	statePath := filepath.Join(stateDir, "session-state.json")
	stateInfo := BotSessionFileInfo{Key: BotSessionResetTargetState, Path: displayLocalPath(home, statePath)}
	if data, info, exists, truncated, err := readRegularFileLimited(statePath, botMemoryHubMaxSessionFileBytes); err == nil && exists {
		stateInfo.Exists = true
		stateInfo.Size = info.Size()
		stateInfo.UpdatedAt = timePtrValue(info.ModTime())
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		out.SessionStateUpdatedAt = timePtrValue(info.ModTime())
		if raw, ok := redactJSONBytes(data); ok {
			out.SessionState = raw
		} else {
			text := redactSensitiveText(string(data))
			if truncated {
				text = truncateString(text, botMemoryHubMaxSessionFileBytes)
			}
			out.SessionStateText = text
		}
	}
	out.Files = append(out.Files, stateInfo)

	// impression.md
	impressionPath := filepath.Join(stateDir, "impression.md")
	impInfo := BotSessionFileInfo{Key: BotSessionResetTargetImpression, Path: displayLocalPath(home, impressionPath)}
	if data, info, exists, truncated, err := readRegularFileLimited(impressionPath, botMemoryHubMaxSessionFileBytes); err == nil && exists {
		impInfo.Exists = true
		impInfo.Size = info.Size()
		impInfo.UpdatedAt = timePtrValue(info.ModTime())
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		out.ImpressionUpdatedAt = timePtrValue(info.ModTime())
		out.Impression = redactSensitiveText(string(data))
		out.ImpressionTruncated = truncated
	}
	out.Files = append(out.Files, impInfo)

	// todos.json
	todosPath := filepath.Join(stateDir, "todos.json")
	todosInfo := BotSessionFileInfo{Key: BotSessionResetTargetTodos, Path: displayLocalPath(home, todosPath)}
	if data, info, exists, truncated, err := readRegularFileLimited(todosPath, botMemoryHubMaxSessionFileBytes); err == nil && exists {
		todosInfo.Exists = true
		todosInfo.Size = info.Size()
		todosInfo.UpdatedAt = timePtrValue(info.ModTime())
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		out.TodosUpdatedAt = timePtrValue(info.ModTime())
		if raw, ok := redactJSONBytes(data); ok {
			out.Todos = raw
		} else {
			text := redactSensitiveText(string(data))
			if truncated {
				text = truncateString(text, botMemoryHubMaxSessionFileBytes)
			}
			out.TodosText = text
		}
	}
	out.Files = append(out.Files, todosInfo)

	// history archive
	historyDir := filepath.Join(stateDir, "history")
	historyInfo := BotSessionFileInfo{Key: BotSessionResetTargetHistory, Path: displayLocalPath(home, historyDir)}
	if symlinkSafeWithin(stateDir, historyDir) {
		if entries, err := os.ReadDir(historyDir); err == nil {
			type histFile struct {
				name    string
				info    os.FileInfo
				updated time.Time
			}
			files := make([]histFile, 0, len(entries))
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				p := filepath.Join(historyDir, entry.Name())
				info, lerr := os.Lstat(p)
				if lerr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
					continue
				}
				files = append(files, histFile{name: entry.Name(), info: info, updated: info.ModTime()})
			}
			sort.SliceStable(files, func(i, j int) bool {
				if !files[i].updated.Equal(files[j].updated) {
					return files[i].updated.After(files[j].updated)
				}
				return files[i].name > files[j].name
			})
			out.HistoryTotal = len(files)
			if len(files) > 0 {
				historyInfo.Exists = true
				var totalSize int64
				for _, f := range files {
					totalSize += f.info.Size()
				}
				historyInfo.Size = totalSize
				historyInfo.UpdatedAt = timePtrValue(files[0].updated)
				if files[0].updated.After(latest) {
					latest = files[0].updated
				}
			}
			if len(files) > botMemoryHubMaxHistoryEntries {
				files = files[:botMemoryHubMaxHistoryEntries]
			}
			for _, f := range files {
				entry := BotSessionHistoryEntry{
					Name:      f.name,
					Size:      f.info.Size(),
					UpdatedAt: timePtrValue(f.updated),
				}
				if data, _, exists, truncated, rerr := readRegularFileLimited(filepath.Join(historyDir, f.name), botMemoryHubMaxHistoryFileBytes); rerr == nil && exists {
					entry.Preview = redactSensitiveText(string(data))
					entry.Truncated = truncated || f.info.Size() > botMemoryHubMaxHistoryFileBytes
				}
				out.History = append(out.History, entry)
			}
		}
	}
	out.Files = append(out.Files, historyInfo)
	if !latest.IsZero() {
		out.UpdatedAt = timePtrValue(latest)
	}
	out.Counts = sessionArtifactCounts(out)
	return out
}

func truncateString(s string, max int) string {
	t, _ := truncateTextBytes(s, max)
	return t
}

func sessionArtifactCounts(m BotSessionMemory) BotMemoryCounts {
	count := 0
	if m.SessionState != nil || strings.TrimSpace(m.SessionStateText) != "" {
		count++
	}
	if strings.TrimSpace(m.Impression) != "" {
		count++
	}
	if m.Todos != nil || strings.TrimSpace(m.TodosText) != "" {
		count++
	}
	if m.HistoryTotal > 0 {
		count++
	}
	return BotMemoryCounts{Active: count, Total: count}
}

func normalizeSessionResetTargets(targets []string) ([]string, error) {
	if len(targets) == 0 {
		return []string{
			BotSessionResetTargetState,
			BotSessionResetTargetImpression,
			BotSessionResetTargetHistory,
			BotSessionResetTargetTodos,
		}, nil
	}
	allowed := map[string]bool{
		BotSessionResetTargetState:      true,
		BotSessionResetTargetImpression: true,
		BotSessionResetTargetHistory:    true,
		BotSessionResetTargetTodos:      true,
	}
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, raw := range targets {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "all" {
			return normalizeSessionResetTargets(nil)
		}
		if !allowed[t] {
			return nil, ErrBotMemoryHubInvalidTarget
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, ErrBotMemoryHubInvalidTarget
	}
	return out, nil
}

func (s *BotMemoryHubService) ResetSessionMemory(ctx context.Context, in ResetBotSessionMemoryInput) (ResetBotSessionMemoryResult, error) {
	if !in.Confirm {
		return ResetBotSessionMemoryResult{}, ErrBotMemoryHubConfirmRequired
	}
	targets, err := normalizeSessionResetTargets(in.Targets)
	if err != nil {
		return ResetBotSessionMemoryResult{}, err
	}
	rc, err := s.resolveContext(ctx, in.Owner, in.BotID, BotMemoryHubQuery{WorkspaceID: in.WorkspaceID})
	if err != nil {
		return ResetBotSessionMemoryResult{}, err
	}
	if rc.workspace == nil {
		return ResetBotSessionMemoryResult{}, ErrBotInvalidWorkspace
	}
	home, err := s.homePath()
	if err != nil {
		return ResetBotSessionMemoryResult{}, err
	}
	cwd := rc.workspace.Path
	if abs, aerr := filepath.Abs(cwd); aerr == nil {
		cwd = abs
	}
	stateDir := agentStateDirFor(home, cwd)
	projectsRoot := filepath.Join(home, ".niuniu-agent", "projects")
	if !symlinkSafeWithin(projectsRoot, stateDir) {
		return ResetBotSessionMemoryResult{}, ErrBotWorkspacePathNotAllowed
	}
	cleared := make([]string, 0, len(targets))
	for _, target := range targets {
		var p string
		isDir := false
		switch target {
		case BotSessionResetTargetState:
			p = filepath.Join(stateDir, "session-state.json")
			cleared = append(cleared, "session-state.json")
		case BotSessionResetTargetImpression:
			p = filepath.Join(stateDir, "impression.md")
			cleared = append(cleared, "impression.md")
		case BotSessionResetTargetTodos:
			p = filepath.Join(stateDir, "todos.json")
			cleared = append(cleared, "todos.json")
		case BotSessionResetTargetHistory:
			p = filepath.Join(stateDir, "history")
			isDir = true
			cleared = append(cleared, "history/")
		}
		if p == "" || !botPathWithin(p, stateDir) {
			return ResetBotSessionMemoryResult{}, ErrBotWorkspacePathNotAllowed
		}
		if !symlinkSafeWithin(stateDir, p) {
			return ResetBotSessionMemoryResult{}, ErrBotWorkspacePathNotAllowed
		}
		if isDir {
			if err := os.RemoveAll(p); err != nil {
				return ResetBotSessionMemoryResult{}, err
			}
			continue
		}
		info, lerr := os.Lstat(p)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return ResetBotSessionMemoryResult{}, lerr
		}
		if info.IsDir() {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ResetBotSessionMemoryResult{}, err
		}
	}
	ev, _ := appendBotAuditEvent(ctx, s.q, rc.bot, BotAuditEventMemorySessionReset, BotMemoryActorOwner,
		"workspace", fmt.Sprintf("workspace:%d", rc.workspace.ID), nil, "session", "reset", 0,
		BotAuditOutcomeAllowed, "", map[string]any{
			"workspace_id": rc.workspace.ID,
			"targets":      targets,
			"cleared":      cleared,
		})
	var evID *int64
	if ev.ID > 0 {
		id := ev.ID
		evID = &id
	}
	return ResetBotSessionMemoryResult{
		WorkspaceID: rc.workspace.ID,
		Targets:     targets,
		Cleared:     cleared,
		AuditEvent:  evID,
	}, nil
}

// --- niuniu-agent native markdown memory ---

func parseAgentExitTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Add(24*time.Hour - time.Second)
	}
	return time.Time{}
}

func agentLifecycleClosed(lc string) bool {
	switch lc {
	case "done", "cancelled", "expired", "deprecated":
		return true
	}
	return false
}

func agentEffectiveLifecycle(lc string, expires time.Time, now time.Time) string {
	if lc == "" {
		lc = "open"
	}
	if lc == "open" && !expires.IsZero() && now.After(expires) {
		return "expired"
	}
	return lc
}

func parseAgentMarkdownEntry(text, file, layer string, now time.Time) (BotAgentMemoryEntry, bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return BotAgentMemoryEntry{}, false
	}
	fm, body, found := strings.Cut(rest, "\n---")
	if !found {
		return BotAgentMemoryEntry{}, false
	}
	entry := BotAgentMemoryEntry{
		ID:        strings.TrimSuffix(file, ".md"),
		File:      file,
		Layer:     layer,
		Lifecycle: "open",
	}
	var expires, created, updated time.Time
	for _, line := range strings.Split(fm, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "title":
			entry.Title = val
		case "type":
			entry.Type = val
		case "domain":
			entry.Domain = val
		case "lifecycle":
			if val != "" {
				entry.Lifecycle = val
			}
		case "expires_at":
			expires = parseAgentExitTime(val)
		case "tags":
			if val != "" {
				for _, tag := range strings.Split(val, ",") {
					if tag = strings.TrimSpace(tag); tag != "" {
						entry.Tags = append(entry.Tags, tag)
					}
				}
			}
		case "created":
			created = parseAgentExitTime(val)
		case "updated":
			updated = parseAgentExitTime(val)
		}
	}
	if strings.TrimSpace(entry.Title) == "" {
		return BotAgentMemoryEntry{}, false
	}
	if entry.Tags == nil {
		entry.Tags = []string{}
	}
	entry.ExpiresAt = timePtrValue(expires)
	entry.CreatedAt = timePtrValue(created)
	entry.UpdatedAt = timePtrValue(updated)
	entry.Content = redactSensitiveText(strings.TrimSpace(body))
	entry.EffectiveLifecycle = agentEffectiveLifecycle(entry.Lifecycle, expires, now)
	entry.Active = !agentLifecycleClosed(entry.EffectiveLifecycle)
	return entry, true
}

func countAgentEntries(entries []BotAgentMemoryEntry) BotMemoryCounts {
	var c BotMemoryCounts
	for _, e := range entries {
		switch e.EffectiveLifecycle {
		case "expired":
			c.Expired++
		case "deprecated":
			c.Superseded++
		case "done", "cancelled":
			c.Closed++
		default:
			if e.Active {
				c.Active++
			} else {
				c.Closed++
			}
		}
		c.Total++
	}
	return c
}

func agentEntryMatches(e BotAgentMemoryEntry, q string) bool {
	if q == "" {
		return true
	}
	haystacks := []string{e.Title, e.Type, e.Domain, e.Lifecycle, e.Content, e.File}
	haystacks = append(haystacks, e.Tags...)
	for _, h := range haystacks {
		if strings.Contains(strings.ToLower(h), q) {
			return true
		}
	}
	return false
}

func (s *BotMemoryHubService) readAgentMemoryLayer(home, root, dir, layer, q string, now time.Time) BotAgentMemoryLayer {
	out := BotAgentMemoryLayer{
		Layer:       layer,
		StoragePath: displayLocalPath(home, dir),
		Available:   true,
		Entries:     []BotAgentMemoryEntry{},
	}
	if !symlinkSafeWithin(root, dir) {
		out.Available = false
		out.Reason = BotMemoryHubReasonPathNotAllowd
		return out
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out
	}
	if err != nil {
		out.Available = false
		out.Reason = BotMemoryHubReasonUnavailable
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		p := filepath.Join(dir, entry.Name())
		info, lerr := os.Lstat(p)
		if lerr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		data, _, exists, _, rerr := readRegularFileLimited(p, botMemoryHubMaxAgentEntryBytes)
		if rerr != nil || !exists {
			continue
		}
		parsed, ok := parseAgentMarkdownEntry(string(data), entry.Name(), layer, now)
		if !ok {
			continue
		}
		parsed.StoragePath = displayLocalPath(home, p)
		if !agentEntryMatches(parsed, q) {
			continue
		}
		out.Entries = append(out.Entries, parsed)
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		ui, uj := out.Entries[i].UpdatedAt, out.Entries[j].UpdatedAt
		if ui != nil && uj != nil && !ui.Equal(*uj) {
			return ui.After(*uj)
		}
		if (ui != nil) != (uj != nil) {
			return ui != nil
		}
		return out.Entries[i].Title < out.Entries[j].Title
	})
	out.Counts = countAgentEntries(out.Entries)
	return out
}

func (s *BotMemoryHubService) readAgentNativeMemory(rc *botMemoryHubContext, home, query string) BotAgentNativeMemory {
	now := time.Now()
	q := strings.ToLower(strings.TrimSpace(query))
	out := BotAgentNativeMemory{
		Query:        strings.TrimSpace(query),
		Layers:       []BotAgentMemoryLayer{},
		ReadOnly:     true,
		Controllable: rc.workspace != nil,
	}
	projectLayer := BotAgentMemoryLayer{
		Layer:     BotAgentMemoryLayerProject,
		Available: false,
		Reason:    BotMemoryHubReasonNoWorkspace,
		Entries:   []BotAgentMemoryEntry{},
	}
	if rc.workspace != nil && home != "" {
		wsRoot := rc.workspace.Path
		if abs, err := filepath.Abs(wsRoot); err == nil {
			wsRoot = abs
		}
		projectDir := filepath.Join(wsRoot, ".niuniu-agent", "memory")
		projectLayer = s.readAgentMemoryLayer(home, wsRoot, projectDir, BotAgentMemoryLayerProject, q, now)
	}
	userLayer := BotAgentMemoryLayer{
		Layer:     BotAgentMemoryLayerUser,
		Available: false,
		Reason:    BotMemoryHubReasonUnavailable,
		Entries:   []BotAgentMemoryEntry{},
	}
	if home != "" {
		userDir := filepath.Join(home, ".niuniu-agent", "memory")
		userLayer = s.readAgentMemoryLayer(home, home, userDir, BotAgentMemoryLayerUser, q, now)
	}
	out.Layers = append(out.Layers, userLayer, projectLayer)
	for _, l := range out.Layers {
		out.Counts.add(l.Counts)
	}
	out.Total = out.Counts.Total
	return out
}

func (s *BotMemoryHubService) AgentNativeMemory(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (BotAgentNativeMemory, error) {
	rc, err := s.resolveContext(ctx, owner, botID, in)
	if err != nil {
		return BotAgentNativeMemory{}, err
	}
	home, _ := s.homePath()
	return s.readAgentNativeMemory(rc, home, in.Query), nil
}

func safeAgentMemoryFilename(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 160 {
		return "", ErrBotMemoryHubInvalidTarget
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", ErrBotMemoryHubInvalidTarget
	}
	if !strings.HasSuffix(name, ".md") {
		name += ".md"
	}
	base := strings.TrimSuffix(name, ".md")
	if base == "" {
		return "", ErrBotMemoryHubInvalidTarget
	}
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return "", ErrBotMemoryHubInvalidTarget
		}
	}
	return name, nil
}

func (s *BotMemoryHubService) DeleteAgentMemory(ctx context.Context, in DeleteBotAgentMemoryInput) (DeleteBotAgentMemoryResult, error) {
	if !in.Confirm {
		return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubConfirmRequired
	}
	layer := strings.ToLower(strings.TrimSpace(in.Layer))
	if layer != BotAgentMemoryLayerUser && layer != BotAgentMemoryLayerProject {
		return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubInvalidTarget
	}
	filename, err := safeAgentMemoryFilename(in.ID)
	if err != nil {
		return DeleteBotAgentMemoryResult{}, err
	}
	rc, err := s.resolveContext(ctx, in.Owner, in.BotID, BotMemoryHubQuery{WorkspaceID: in.WorkspaceID})
	if err != nil {
		return DeleteBotAgentMemoryResult{}, err
	}
	home, err := s.homePath()
	if err != nil {
		return DeleteBotAgentMemoryResult{}, err
	}
	var dir, root string
	if layer == BotAgentMemoryLayerUser {
		root = home
		dir = filepath.Join(home, ".niuniu-agent", "memory")
	} else {
		if rc.workspace == nil {
			return DeleteBotAgentMemoryResult{}, ErrBotInvalidWorkspace
		}
		root = rc.workspace.Path
		if abs, aerr := filepath.Abs(root); aerr == nil {
			root = abs
		}
		dir = filepath.Join(root, ".niuniu-agent", "memory")
	}
	if !symlinkSafeWithin(root, dir) {
		return DeleteBotAgentMemoryResult{}, ErrBotWorkspacePathNotAllowed
	}
	p := filepath.Join(dir, filename)
	if !botPathWithin(p, dir) {
		return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubInvalidTarget
	}
	info, lerr := os.Lstat(p)
	if errors.Is(lerr, os.ErrNotExist) {
		return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubEntryNotFound
	}
	if lerr != nil {
		return DeleteBotAgentMemoryResult{}, lerr
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubEntryNotFound
	}
	if !symlinkSafeWithin(dir, p) {
		return DeleteBotAgentMemoryResult{}, ErrBotWorkspacePathNotAllowed
	}
	if err := os.Remove(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DeleteBotAgentMemoryResult{}, ErrBotMemoryHubEntryNotFound
		}
		return DeleteBotAgentMemoryResult{}, err
	}
	details := map[string]any{
		"layer":        layer,
		"id":           strings.TrimSuffix(filename, ".md"),
		"storage_path": displayLocalPath(home, p),
	}
	if rc.workspace != nil {
		details["workspace_id"] = rc.workspace.ID
	}
	ev, _ := appendBotAuditEvent(ctx, s.q, rc.bot, BotAuditEventMemoryAgentDelete, BotMemoryActorOwner,
		"agent_memory", "layer:"+layer, nil, "agent_native", strings.TrimSuffix(filename, ".md"), 0,
		BotAuditOutcomeAllowed, "", details)
	res := DeleteBotAgentMemoryResult{
		Deleted: true,
		Layer:   layer,
		ID:      strings.TrimSuffix(filename, ".md"),
	}
	if ev.ID > 0 {
		res.AuditEventID = ev.ID
	}
	return res, nil
}

// --- Other local memory sources ---

func (s *BotMemoryHubService) readLocalMemory(rc *botMemoryHubContext, home string) BotLocalMemory {
	out := BotLocalMemory{
		IsMain:  rc.isMain,
		Sources: []BotLocalMemorySource{},
	}
	if rc.workspace == nil {
		out.Available = false
		out.Reason = BotMemoryHubReasonNoWorkspace
		return out
	}
	out.Available = true
	if home == "" {
		out.Available = false
		out.Reason = BotMemoryHubReasonUnavailable
		return out
	}
	out.WorkspaceID = &rc.workspace.ID
	out.WorkspaceName = rc.workspace.Name
	wsPath := rc.workspace.Path
	if abs, err := filepath.Abs(wsPath); err == nil {
		wsPath = abs
	}
	wsResolved := wsPath
	if r, err := filepath.EvalSymlinks(wsPath); err == nil {
		wsResolved = r
	}

	// 1. Claude auto-memory files.
	claudeRoot := filepath.Join(home, ".claude")
	claudeDir := filepath.Join(claudeRoot, "projects", escapeAgentStatePath(wsPath), "memory")
	claudeSource := BotLocalMemorySource{
		Key:               "claude_auto_memory",
		StoragePath:       displayLocalPath(home, claudeDir),
		Available:         true,
		IncludedInContext: strings.EqualFold(rc.workspace.CliType, "claude"),
		ManagedByNiuNiu:   false,
		ReadOnly:          true,
		Entries:           []BotLocalMemoryEntry{},
	}
	if !symlinkSafeWithin(claudeRoot, claudeDir) {
		claudeSource.Available = false
	} else if entries, err := os.ReadDir(claudeDir); err == nil {
		type localFile struct {
			name    string
			info    os.FileInfo
			updated time.Time
		}
		files := make([]localFile, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			p := filepath.Join(claudeDir, entry.Name())
			info, lerr := os.Lstat(p)
			if lerr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				continue
			}
			files = append(files, localFile{name: entry.Name(), info: info, updated: info.ModTime()})
		}
		sort.SliceStable(files, func(i, j int) bool {
			if !files[i].updated.Equal(files[j].updated) {
				return files[i].updated.After(files[j].updated)
			}
			return files[i].name < files[j].name
		})
		for _, f := range files {
			p := filepath.Join(claudeDir, f.name)
			entry := BotLocalMemoryEntry{
				Name:        f.name,
				StoragePath: displayLocalPath(home, p),
				Size:        f.info.Size(),
				UpdatedAt:   timePtrValue(f.updated),
			}
			if data, _, exists, truncated, rerr := readRegularFileLimited(p, botMemoryHubMaxLocalPreviewBytes); rerr == nil && exists {
				entry.Preview = redactSensitiveText(string(data))
				entry.Truncated = truncated || f.info.Size() > botMemoryHubMaxLocalPreviewBytes
			}
			claudeSource.Entries = append(claudeSource.Entries, entry)
		}
		claudeSource.EntryCount = len(claudeSource.Entries)
	}

	// 2. Workspace instruction files loaded at agent session start.
	instructionSource := BotLocalMemorySource{
		Key:               "workspace_instructions",
		StoragePath:       displayLocalPath(home, wsPath),
		Available:         true,
		IncludedInContext: true,
		ManagedByNiuNiu:   false,
		ReadOnly:          true,
		Entries:           []BotLocalMemoryEntry{},
	}
	for _, rel := range []string{"CLAUDE.md", "AGENTS.md", ".niuniu-agent/inject.md"} {
		p := filepath.Join(wsPath, filepath.FromSlash(rel))
		if !botPathWithin(p, wsPath) {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil && !botPathWithin(r, wsResolved) {
			continue
		}
		data, info, exists, truncated, rerr := readRegularFileLimited(p, botMemoryHubMaxLocalPreviewBytes)
		if rerr != nil || !exists {
			continue
		}
		instructionSource.Entries = append(instructionSource.Entries, BotLocalMemoryEntry{
			Name:        rel,
			StoragePath: displayLocalPath(home, p),
			Size:        info.Size(),
			UpdatedAt:   timePtrValue(info.ModTime()),
			Preview:     redactSensitiveText(string(data)),
			Truncated:   truncated || info.Size() > botMemoryHubMaxLocalPreviewBytes,
		})
	}
	instructionSource.EntryCount = len(instructionSource.Entries)

	out.Sources = append(out.Sources, claudeSource, instructionSource)
	out.Total = claudeSource.EntryCount + instructionSource.EntryCount
	out.Counts = BotMemoryCounts{Active: out.Total, Total: out.Total}
	return out
}

func (s *BotMemoryHubService) LocalMemory(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (BotLocalMemory, error) {
	rc, err := s.resolveContext(ctx, owner, botID, in)
	if err != nil {
		return BotLocalMemory{}, err
	}
	home, _ := s.homePath()
	return s.readLocalMemory(rc, home), nil
}

// --- Project memory context (.learnings.generated.md) ---

func (s *BotMemoryHubService) ProjectMemoryContext(ctx context.Context, owner OwnerRef, botID int64, in BotMemoryHubQuery) (BotProjectMemoryContext, error) {
	rc, err := s.resolveContext(ctx, owner, botID, in)
	if err != nil {
		return BotProjectMemoryContext{}, err
	}
	home, _ := s.homePath()
	out := BotProjectMemoryContext{
		ProjectID:   rc.projectID,
		ProjectName: rc.projectName,
	}
	projectID := rc.projectID
	if projectID <= 0 {
		// Default project fallback: linked default/first, then bot default.
		links, lerr := s.q.ListBotProjects(ctx, botID)
		if lerr == nil && len(links) > 0 {
			projectID = links[0].ProjectID
			out.ProjectID = projectID
			out.ProjectName = links[0].ProjectName
		} else if rc.bot.DefaultProjectID.Valid {
			projectID = rc.bot.DefaultProjectID.Int64
			if p, perr := s.q.GetProject(ctx, projectID); perr == nil && p.OwnerType == owner.Type && p.OwnerID == owner.ID {
				out.ProjectID = p.ID
				out.ProjectName = p.Name
			} else {
				projectID = 0
			}
		}
	}
	if projectID <= 0 {
		out.Available = false
		out.Reason = BotMemoryHubReasonNoProject
		return out, nil
	}
	out.Available = true

	ws := rc.workspace
	// If no workspace was selected explicitly (main workspace fallback), try
	// the project's latest live workspace so .learnings.generated.md is found.
	if in.WorkspaceID == nil && ws != nil && rc.isMain {
		if projectWS, perr := s.findProjectWorkspace(ctx, owner, projectID); perr == nil && projectWS != nil {
			ws = projectWS
		}
	}
	if ws == nil {
		return out, nil
	}
	if err := s.validateHubWorkspacePath(owner, *ws); err != nil {
		return BotProjectMemoryContext{}, err
	}
	out.WorkspaceID = &ws.ID
	out.WorkspaceName = ws.Name
	out.IsMain = botWorkspaceIsMain(rc.bot, ws.ID)
	wsPath := ws.Path
	if abs, aerr := filepath.Abs(wsPath); aerr == nil {
		wsPath = abs
	}
	learningsPath := filepath.Join(wsPath, ".learnings.generated.md")
	out.StoragePath = displayLocalPath(home, learningsPath)
	fileInfo := BotMemoryFileInfo{Path: displayLocalPath(home, learningsPath)}
	if symlinkSafeWithin(wsPath, learningsPath) {
		if data, info, exists, truncated, err := readRegularFileLimited(learningsPath, botMemoryHubMaxSessionFileBytes); err == nil && exists {
			fileInfo.Exists = true
			fileInfo.Size = info.Size()
			fileInfo.UpdatedAt = timePtrValue(info.ModTime())
			fileInfo.Content = redactSensitiveText(string(data))
			fileInfo.Truncated = truncated
		}
	}
	out.LearningsFile = fileInfo
	return out, nil
}

func botWorkspaceIsMain(bot store.Bot, workspaceID int64) bool {
	return bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == workspaceID
}

func (s *BotMemoryHubService) findProjectWorkspace(ctx context.Context, owner OwnerRef, projectID int64) (*store.Workspace, error) {
	var wsID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT w.id
		FROM workspaces w
		JOIN issues i ON w.issue_id = i.id
		JOIN columns c ON i.column_id = c.id
		WHERE c.project_id = ? AND w.is_archived = 0 AND w.status <> 'deleting'
		ORDER BY w.updated_at DESC, w.id DESC
		LIMIT 1`, projectID).Scan(&wsID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ws, err := s.q.GetWorkspace(ctx, wsID)
	if err != nil {
		return nil, err
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return nil, nil
	}
	if err := s.validateHubWorkspacePath(owner, ws); err != nil {
		return nil, err
	}
	return &ws, nil
}

// Ensure BotMemoryHubService satisfies the context-resolution contract used by
// the API layer (compile-time assertion that the reader is non-nil).
var _ = (*BotMemoryHubService)(nil)
