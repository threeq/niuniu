package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotMemoryLayersService builds a unified, read-only view over every memory
// layer that belongs to a Bot: four-scope bot_memories, the unified project
// memories store (+ .learnings.generated.md), run execution context, agent
// session state (session-state.json / history / snapshots / messages), the
// niuniu-agent native markdown memory (~/.niuniu-agent/memory +
// <cwd>/.niuniu-agent/memory + impression.md) and other engines' local memory
// (Claude Code auto-memory). It also provides confirmed, audited reset
// operations for the file-backed session / native layers.
//
// Write paths stay in the owning services (BotMemoryService, MemoryService) so
// this layer never duplicates storage logic.

const (
	MemoryLayerKeyBot         = "bot"
	MemoryLayerKeyProject     = "project"
	MemoryLayerKeyRun         = "run"
	MemoryLayerKeySession     = "session"
	MemoryLayerKeyAgentNative = "agent_native"
	MemoryLayerKeyOtherEngine = "other_engine"

	MemoryResetLayerSession     = "session"
	MemoryResetLayerAgentNative = "agent_native"

	MemoryResetTargetAll        = "all"
	MemoryResetTargetState      = "state"
	MemoryResetTargetHistory    = "history"
	MemoryResetTargetSnapshots  = "snapshots"
	MemoryResetTargetMessages   = "messages"
	MemoryResetTargetTodos      = "todos"
	MemoryResetTargetProject    = "project"
	MemoryResetTargetUser       = "user"
	MemoryResetTargetImpression = "impression"

	memoryLayerMaxHistoryEntries = 100
	memoryLayerMaxSnapshots      = 50
	memoryLayerMaxMessages       = 20
	memoryLayerMaxRuns           = 100
	memoryLayerMaxTextRunes      = 4000
)

var (
	ErrBotMemoryResetConfirmRequired  = errors.New("memory reset requires explicit confirmation")
	ErrBotMemoryResetInvalidLayer     = errors.New("invalid memory reset layer")
	ErrBotMemoryResetInvalidTarget    = errors.New("invalid memory reset target")
	ErrBotMemoryResetInvalidWorkspace = errors.New("invalid workspace for this bot")
)

// MemoryLayerSummary is the per-layer boundary metadata and count summary shown
// at the top of the unified panel.
type MemoryLayerSummary struct {
	Key          string         `json:"key"`
	Scope        string         `json:"scope"`
	Count        int            `json:"count"`
	ActiveCount  int            `json:"active_count"`
	StatusCounts map[string]int `json:"status_counts"`
	UpdatedAt    *time.Time     `json:"updated_at,omitempty"`
	Ownership    string         `json:"ownership"`
	Writer       string         `json:"writer"`
	LoadTiming   string         `json:"load_timing"`
	Injected     bool           `json:"injected"`
	Editable     bool           `json:"editable"`
	Clearable    bool           `json:"clearable"`
}

// ProjectMemoryEntry pairs a unified project memory row with its status and
// project name for display.
type ProjectMemoryEntry struct {
	Memory      store.Memory
	ProjectName string
	Status      string
}

// LearningsFile describes the generated .learnings.generated.md file in a
// workspace root.
type LearningsFile struct {
	WorkspaceID   int64      `json:"session_id"`
	WorkspaceName string     `json:"workspace_name"`
	WorkspacePath string     `json:"workspace_path"`
	ProjectID     int64      `json:"project_id,omitempty"`
	Path          string     `json:"path"`
	Exists        bool       `json:"exists"`
	Content       string     `json:"content"`
	Size          int        `json:"size"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
}

type TodoStep struct {
	Content    string `json:"content"`
	Status     string `json:"status"`
	ActiveForm string `json:"active_form,omitempty"`
}

type WorkspaceTaskStep struct {
	AgentTaskID string     `json:"agent_task_id"`
	Subject     string     `json:"subject"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	ActiveForm  string     `json:"active_form,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
}

type RunMemoryContext struct {
	RunID         int64               `json:"run_id"`
	Status        string              `json:"status"`
	TriggerType   string              `json:"trigger_type"`
	TriggerRef    string              `json:"trigger_ref"`
	TaskID        *int64              `json:"-"`
	TaskTitle     string              `json:"task_title,omitempty"`
	TaskStatus    string              `json:"task_status,omitempty"`
	ProjectID     int64               `json:"project_id"`
	ProjectName   string              `json:"project_name,omitempty"`
	WorkspaceID   *int64              `json:"session_id,omitempty"`
	WorkspaceName string              `json:"workspace_name,omitempty"`
	InputSummary  string              `json:"input_summary"`
	OutputSummary string              `json:"output_summary"`
	Error         string              `json:"error"`
	CostUsd       float64             `json:"cost_usd"`
	InputTokens   int64               `json:"input_tokens"`
	OutputTokens  int64               `json:"output_tokens"`
	StartedAt     *time.Time          `json:"started_at,omitempty"`
	FinishedAt    *time.Time          `json:"finished_at,omitempty"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
	TraceID       string              `json:"trace_id,omitempty"`
	MemoryIDs     []int64             `json:"memory_ids"`
	Todos         []TodoStep          `json:"todos"`
	Steps         []WorkspaceTaskStep `json:"steps"`
}

type DbSessionSnapshot struct {
	SessionID         string     `json:"session_id"`
	LastUserMsg       string     `json:"last_user_msg"`
	LastContextTokens int64      `json:"last_context_tokens"`
	SnapshotAt        *time.Time `json:"snapshot_at,omitempty"`
	RepoStates        string     `json:"repo_states,omitempty"`
}

type CompactStateFile struct {
	Path         string     `json:"path"`
	Exists       bool       `json:"exists"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	Goal         string     `json:"goal,omitempty"`
	Constraints  []string   `json:"constraints,omitempty"`
	KeyDecisions []string   `json:"key_decisions,omitempty"`
	DeadEnds     []string   `json:"dead_ends,omitempty"`
	FilesTouched []string   `json:"files_touched,omitempty"`
	OpenItems    []string   `json:"open_items,omitempty"`
	Compactions  int        `json:"compactions"`
	Raw          string     `json:"raw,omitempty"`
}

type HistoryEntry struct {
	File      string     `json:"file"`
	At        int64      `json:"at,omitempty"`
	Role      string     `json:"role"`
	Text      string     `json:"text"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type SessionSnapshot struct {
	ID           string     `json:"id"`
	SavedAt      *time.Time `json:"saved_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	MessageCount int        `json:"message_count"`
	Preview      string     `json:"preview,omitempty"`
	Path         string     `json:"path"`
}

type SessionMessage struct {
	ID        string     `json:"id"`
	Role      string     `json:"role"`
	EventType string     `json:"event_type"`
	Content   string     `json:"content"`
	ToolName  string     `json:"tool_name,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
}

type ImpressionFile struct {
	Path      string     `json:"path"`
	Exists    bool       `json:"exists"`
	Content   string     `json:"content"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type SessionMemoryContext struct {
	WorkspaceID    int64               `json:"session_id"`
	WorkspaceName  string              `json:"workspace_name"`
	WorkspacePath  string              `json:"workspace_path"`
	IsMain         bool                `json:"is_main"`
	ProjectID      *int64              `json:"project_id,omitempty"`
	CliType        string              `json:"cli_type"`
	SessionID      string              `json:"agent_session_id,omitempty"`
	AgentStatus    string              `json:"agent_status,omitempty"`
	SessionStatus  string              `json:"session_status,omitempty"`
	StateDir       string              `json:"state_dir"`
	SessionState   CompactStateFile    `json:"session_state"`
	DbSnapshots    []DbSessionSnapshot `json:"db_snapshots"`
	History        []HistoryEntry      `json:"history"`
	HistoryTotal   int                 `json:"history_total"`
	Snapshots      []SessionSnapshot   `json:"snapshots"`
	SnapshotsTotal int                 `json:"snapshots_total"`
	Messages       []SessionMessage    `json:"messages"`
	MessagesTotal  int                 `json:"messages_total"`
	Impression     ImpressionFile      `json:"impression"`
	Todos          []TodoStep          `json:"todos"`
}

type NativeMemoryEntry struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Type      string     `json:"type"`
	Domain    string     `json:"domain,omitempty"`
	Tags      []string   `json:"tags,omitempty"`
	Content   string     `json:"content"`
	Lifecycle string     `json:"lifecycle"`
	Status    string     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Layer     string     `json:"layer"`
	Path      string     `json:"path"`
	Source    string     `json:"source"`
}

type NativeMemoryLayer struct {
	Dir       string              `json:"dir"`
	Exists    bool                `json:"exists"`
	Entries   []NativeMemoryEntry `json:"entries"`
	UpdatedAt *time.Time          `json:"updated_at,omitempty"`
}

type NativeProjectLayer struct {
	WorkspaceID   int64               `json:"session_id"`
	WorkspaceName string              `json:"workspace_name"`
	WorkspacePath string              `json:"workspace_path"`
	Dir           string              `json:"dir"`
	Exists        bool                `json:"exists"`
	Entries       []NativeMemoryEntry `json:"entries"`
	UpdatedAt     *time.Time          `json:"updated_at,omitempty"`
	Impression    ImpressionFile      `json:"impression"`
	Todos         []TodoStep          `json:"todos"`
}

type AgentNativeContext struct {
	UserLayer     NativeMemoryLayer    `json:"user_layer"`
	ProjectLayers []NativeProjectLayer `json:"project_layers"`
}

type OtherEngineEntry struct {
	Name        string     `json:"name"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Type        string     `json:"type,omitempty"`
	Content     string     `json:"content"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
	Path        string     `json:"path"`
}

type OtherEngineMemory struct {
	Engine        string             `json:"engine"`
	WorkspaceID   int64              `json:"session_id"`
	WorkspaceName string             `json:"workspace_name"`
	WorkspacePath string             `json:"workspace_path"`
	Path          string             `json:"path"`
	Dirs          []string           `json:"dirs"`
	Exists        bool               `json:"exists"`
	Entries       []OtherEngineEntry `json:"entries"`
	UpdatedAt     *time.Time         `json:"updated_at,omitempty"`
}

type BotMemoryLayersSnapshot struct {
	BotID           int64
	GeneratedAt     time.Time
	Bot             store.Bot
	Layers          []MemoryLayerSummary
	BotMemories     []store.BotMemory
	ProjectMemories []ProjectMemoryEntry
	LearningsFiles  []LearningsFile
	Runs            []RunMemoryContext
	Sessions        []SessionMemoryContext
	AgentNative     AgentNativeContext
	OtherEngines    []OtherEngineMemory
}

type BotMemoryLayersInput struct {
	Owner OwnerRef
	BotID int64
	Query string
}

type ResetBotMemoryLayerInput struct {
	Owner       OwnerRef
	BotID       int64
	Layer       string
	Target      string
	WorkspaceID *int64
	Confirm     bool
}

type ResetBotMemoryLayerResult struct {
	Layer          string  `json:"layer"`
	Target         string  `json:"target"`
	WorkspaceIDs   []int64 `json:"session_ids"`
	RemovedFiles   int     `json:"removed_files"`
	RemovedRows    int64   `json:"removed_rows"`
	RemovedEntries int     `json:"removed_entries"`
	AuditEventID   int64   `json:"audit_event_id,omitempty"`
}

type BotMemoryLayersService struct {
	q        *store.Queries
	db       *store.DB
	memories *BotMemoryService
	now      func() time.Time
}

func NewBotMemoryLayersService(q *store.Queries, rawDB *sql.DB, memories *BotMemoryService) *BotMemoryLayersService {
	return &BotMemoryLayersService{
		q:        q,
		db:       store.Wrap(rawDB),
		memories: memories,
		now:      time.Now,
	}
}

type memoryLayerWorkspace struct {
	ws        store.Session
	isMain    bool
	projectID int64
}

func (s *BotMemoryLayersService) getBotForOwner(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, err
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

func (s *BotMemoryLayersService) listWorkspaces(ctx context.Context, owner OwnerRef, bot store.Bot) ([]memoryLayerWorkspace, map[int64]store.Session, error) {
	tasks, err := s.q.ListSessionsByBotForOwner(ctx, store.ListSessionsByBotForOwnerParams{
		BotID:     bot.ID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, nil, err
	}
	taskByID := make(map[int64]store.Session, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	var out []memoryLayerWorkspace
	seen := map[int64]bool{}
	add := func(wsID int64, isMain bool, projectID int64) {
		if wsID <= 0 || seen[wsID] {
			return
		}
		ws, werr := s.q.GetSession(ctx, wsID)
		if werr != nil {
			return
		}
		if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
			return
		}
		seen[wsID] = true
		out = append(out, memoryLayerWorkspace{ws: ws, isMain: isMain, projectID: projectID})
	}
	if bot.MainSessionID.Valid {
		add(bot.MainSessionID.Int64, true, 0)
	}
	for _, t := range tasks {
		if !true {
			continue
		}
		var pid int64
		if t.ProjectID.Valid {
			pid = t.ProjectID.Int64
		}
		add(t.ID, false, pid)
	}
	return out, taskByID, nil
}

func memoryLayerBotMemoryStatus(m store.BotMemory, now time.Time) string {
	if m.DeletedAt.Valid {
		return "deleted"
	}
	if m.SupersededBy.Valid {
		return "superseded"
	}
	if botMemoryExpired(m, now) {
		return "expired"
	}
	return "active"
}

func memoryLayerProjectMemoryStatus(m store.Memory) string {
	if m.SupersededBy.Valid {
		return "superseded"
	}
	if m.PendingReview != 0 {
		return "pending_review"
	}
	if m.DeletedAt.Valid {
		return "archived"
	}
	return "active"
}

func memoryLayerMatches(q string, values ...string) bool {
	needle := strings.ToLower(strings.TrimSpace(q))
	if needle == "" {
		return true
	}
	for _, v := range values {
		if strings.Contains(strings.ToLower(v), needle) {
			return true
		}
	}
	return false
}

func memoryLayerTruncate(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func memoryLayerTimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func memoryLayerMaxTime(cur *time.Time, candidate time.Time) *time.Time {
	if candidate.IsZero() {
		return cur
	}
	if cur == nil || candidate.After(*cur) {
		t := candidate
		return &t
	}
	return cur
}

func memoryLayerNullTime(t sql.NullTime) *time.Time {
	if !t.Valid || t.Time.IsZero() {
		return nil
	}
	v := t.Time
	return &v
}

func memoryLayerStatusCounts(statuses []string) map[string]int {
	out := map[string]int{}
	for _, st := range statuses {
		out[st]++
	}
	return out
}

// Snapshot assembles every memory layer for a Bot. The Query filters memory
// items and text entries across all layers while keeping layer metadata
// available so the panel can render counts and boundary info consistently.
func (s *BotMemoryLayersService) Snapshot(ctx context.Context, in BotMemoryLayersInput) (BotMemoryLayersSnapshot, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return BotMemoryLayersSnapshot{}, err
	}
	now := s.now()
	out := BotMemoryLayersSnapshot{
		BotID:       bot.ID,
		GeneratedAt: now,
		Bot:         bot,
	}
	query := strings.TrimSpace(in.Query)

	// 1. Raw four-scope Bot memories (all statuses so archived/expired rows are
	// visible and restorable). Write/read management stays on the Bot memory API.
	var botMemories []store.BotMemory
	if s.memories != nil {
		rows, lerr := s.memories.List(ctx, in.Owner, bot.ID, BotMemoryListFilter{
			IncludeInactive:   true,
			IncludeDeleted:    true,
			IncludeSuperseded: true,
		})
		if lerr != nil {
			return BotMemoryLayersSnapshot{}, lerr
		}
		for _, m := range rows {
			if !memoryLayerMatches(query, m.Content, m.Kind, m.SourceType, m.SourceRef, m.Scope) {
				continue
			}
			botMemories = append(botMemories, m)
		}
	}
	out.BotMemories = botMemories

	// 2. Projects linked to the Bot.
	projectNames := map[int64]string{}
	if rows, perr := s.q.ListBotProjects(ctx, bot.ID); perr == nil {
		for _, p := range rows {
			projectNames[p.ProjectID] = p.ProjectName
		}
	}
	if bot.DefaultProjectID.Valid {
		if _, ok := projectNames[bot.DefaultProjectID.Int64]; !ok {
			if p, gerr := s.q.GetProject(ctx, bot.DefaultProjectID.Int64); gerr == nil {
				projectNames[p.ID] = p.Name
			}
		}
	}

	// 3. Workspaces owned by this Bot (main + task workspaces).
	workspaces, taskByID, werr := s.listWorkspaces(ctx, in.Owner, bot)
	if werr != nil {
		return BotMemoryLayersSnapshot{}, werr
	}
	for _, w := range workspaces {
		if w.projectID > 0 {
			if _, ok := projectNames[w.projectID]; !ok {
				if p, gerr := s.q.GetProject(ctx, w.projectID); gerr == nil {
					projectNames[p.ID] = p.Name
				}
			}
		}
	}
	// Task project IDs also make their unified memories discoverable even if
	// the task workspace was deleted/reassigned.
	for _, t := range taskByID {
		if t.ProjectID.Valid && t.ProjectID.Int64 > 0 {
			if _, ok := projectNames[t.ProjectID.Int64]; !ok {
				if p, gerr := s.q.GetProject(ctx, t.ProjectID.Int64); gerr == nil {
					projectNames[p.ID] = p.Name
				}
			}
		}
	}

	// 4. Unified project memories (+ archived rows) scoped to the Bot's projects.
	alive, aerr := s.q.ListMemoriesForOwner(ctx, store.ListMemoriesForOwnerParams{
		OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	})
	if aerr != nil {
		return BotMemoryLayersSnapshot{}, aerr
	}
	deleted, derr := s.q.ListDeletedMemoriesForOwner(ctx, store.ListDeletedMemoriesForOwnerParams{
		OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	})
	if derr != nil {
		return BotMemoryLayersSnapshot{}, derr
	}
	allProjectMemories := append(append([]store.Memory{}, alive...), deleted...)
	for _, m := range allProjectMemories {
		if !m.ProjectID.Valid {
			continue
		}
		name, ok := projectNames[m.ProjectID.Int64]
		if !ok {
			continue
		}
		if !memoryLayerMatches(query, m.Title, m.Content, m.MemType, m.Source, m.SourcePath, name) {
			continue
		}
		out.ProjectMemories = append(out.ProjectMemories, ProjectMemoryEntry{
			Memory:      m,
			ProjectName: name,
			Status:      memoryLayerProjectMemoryStatus(m),
		})
	}
	sort.SliceStable(out.ProjectMemories, func(i, j int) bool {
		return out.ProjectMemories[i].Memory.UpdatedAt.After(out.ProjectMemories[j].Memory.UpdatedAt)
	})

	// 5. Generated .learnings.generated.md per workspace.
	for _, w := range workspaces {
		file := readLearningsFile(w.ws, w.projectID)
		if file.Exists && !memoryLayerMatches(query, file.Content, file.Path) {
			continue
		}
		out.LearningsFiles = append(out.LearningsFiles, file)
	}

	// 6. Run execution contexts + run-scope memories.
	runMemoryIDs := map[int64][]int64{}
	for _, m := range botMemories {
		if m.Scope == BotMemoryScopeRun && m.ScopeID > 0 {
			runMemoryIDs[m.ScopeID] = append(runMemoryIDs[m.ScopeID], m.ID)
		}
	}
	runs, rerr := s.q.ListSessionRunsByBot(ctx, bot.ID)
	if rerr != nil {
		return BotMemoryLayersSnapshot{}, rerr
	}
	sort.SliceStable(runs, func(i, j int) bool {
		ai, aj := !IsTerminalBotRunStatus(runs[i].Status), !IsTerminalBotRunStatus(runs[j].Status)
		if ai != aj {
			return ai
		}
		if !runs[i].UpdatedAt.Equal(runs[j].UpdatedAt) {
			return runs[i].UpdatedAt.After(runs[j].UpdatedAt)
		}
		return runs[i].ID > runs[j].ID
	})
	todoCache := map[int64][]TodoStep{}
	stepCache := map[int64][]WorkspaceTaskStep{}
	for _, w := range workspaces {
		todoCache[w.ws.ID] = readTodosFile(filepath.Join(memoryLayerAgentStateDir(w.ws.Path), "todos.json"))
		stepCache[w.ws.ID] = s.readWorkspaceTaskSteps(ctx, w.ws.ID)
	}
	for _, run := range runs {
		rc := buildRunMemoryContext(run, taskByID, workspaces, projectNames, runMemoryIDs[run.ID], todoCache, stepCache)
		if query != "" {
			matched := memoryLayerMatches(query, rc.InputSummary, rc.OutputSummary, rc.Error, rc.TaskTitle,
				rc.TriggerType, rc.TriggerRef, rc.ProjectName, rc.WorkspaceName, rc.TraceID)
			if !matched && len(rc.MemoryIDs) == 0 {
				for _, h := range rc.Todos {
					if memoryLayerMatches(query, h.Content, h.ActiveForm) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		out.Runs = append(out.Runs, rc)
		if len(out.Runs) >= memoryLayerMaxRuns {
			break
		}
	}

	// 7. Session memory per workspace.
	for _, w := range workspaces {
		sess := s.readSessionMemory(ctx, w, query)
		out.Sessions = append(out.Sessions, sess)
	}

	// 8. niuniu-agent native memory (user + project layers + impressions).
	out.AgentNative = s.readAgentNative(workspaces, query)

	// 9. Other engines' local memory (Claude Code auto-memory).
	for _, w := range workspaces {
		other := readClaudeAutoMemory(w.ws, query)
		out.OtherEngines = append(out.OtherEngines, other)
	}

	out.Layers = buildMemoryLayerSummaries(out, now)
	return out, nil
}

func buildRunMemoryContext(
	run store.SessionRun,
	tasks map[int64]store.Session,
	workspaces []memoryLayerWorkspace,
	projectNames map[int64]string,
	memoryIDs []int64,
	todoCache map[int64][]TodoStep,
	stepCache map[int64][]WorkspaceTaskStep,
) RunMemoryContext {
	rc := RunMemoryContext{
		RunID:         run.ID,
		Status:        run.Status,
		TriggerType:   run.TriggerType,
		TriggerRef:    run.TriggerRef,
		ProjectID:     nullInt64Value(run.ProjectID),
		ProjectName:   projectNames[nullInt64Value(run.ProjectID)],
		InputSummary:  run.InputSummary,
		OutputSummary: run.OutputSummary,
		Error:         run.Error,
		CostUsd:       run.CostUsd,
		InputTokens:   run.InputTokens,
		OutputTokens:  run.OutputTokens,
		StartedAt:     memoryLayerNullTime(run.StartedAt),
		FinishedAt:    memoryLayerNullTime(run.FinishedAt),
		CreatedAt:     run.CreatedAt,
		UpdatedAt:     run.UpdatedAt,
		TraceID:       run.TraceID,
		MemoryIDs:     memoryIDs,
		Todos:         []TodoStep{},
		Steps:         []WorkspaceTaskStep{},
	}
	if rc.MemoryIDs == nil {
		rc.MemoryIDs = []int64{}
	}
	wsID := int64(0)
	if run.SessionID.Valid {
		if task, ok := tasks[run.SessionID.Int64]; ok {
			id := task.ID
			rc.TaskID = &id
			rc.TaskTitle = task.Title
			rc.TaskStatus = task.Status
			if true {
				wsID = task.ID
			}
		}
	}
	if wsID > 0 {
		id := wsID
		rc.WorkspaceID = &id
		for _, w := range workspaces {
			if w.ws.ID == wsID {
				rc.WorkspaceName = w.ws.Title
				break
			}
		}
		if todos, ok := todoCache[wsID]; ok {
			rc.Todos = todos
		}
		if steps, ok := stepCache[wsID]; ok {
			rc.Steps = steps
		}
	}
	return rc
}

func (s *BotMemoryLayersService) readWorkspaceTaskSteps(ctx context.Context, wsID int64) []WorkspaceTaskStep {
	out := []WorkspaceTaskStep{}
	batchID, err := s.q.SessionGetLatestBatchId(ctx, wsID)
	if err != nil || strings.TrimSpace(batchID) == "" {
		return out
	}
	rows, err := s.q.ListSessionTasksByBatch(ctx, store.ListSessionTasksByBatchParams{
		SessionID: wsID,
		BatchID:   batchID,
	})
	if err != nil {
		return out
	}
	for _, r := range rows {
		step := WorkspaceTaskStep{
			AgentTaskID: r.AgentTaskID,
			Subject:     r.Subject,
			Description: r.Description,
			Status:      r.Status,
			ActiveForm:  r.ActiveForm,
		}
		if !r.UpdatedAt.IsZero() {
			t := r.UpdatedAt
			step.UpdatedAt = &t
		}
		out = append(out, step)
	}
	return out
}

func readLearningsFile(ws store.Session, projectID int64) LearningsFile {
	path := filepath.Join(ws.Path, ".learnings.generated.md")
	out := LearningsFile{
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.Title,
		WorkspacePath: ws.Path,
		ProjectID:     projectID,
		Path:          path,
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	info, serr := os.Stat(path)
	out.Exists = true
	out.Content = string(data)
	out.Size = len(data)
	if serr == nil {
		out.UpdatedAt = memoryLayerTimePtr(info.ModTime())
	}
	return out
}

func (s *BotMemoryLayersService) readSessionMemory(ctx context.Context, w memoryLayerWorkspace, query string) SessionMemoryContext {
	ws := w.ws
	out := SessionMemoryContext{
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.Title,
		WorkspacePath: ws.Path,
		IsMain:        w.isMain,
		CliType:       ws.CliType,
		StateDir:      memoryLayerAgentStateDir(ws.Path),
	}
	if w.projectID > 0 {
		pid := w.projectID
		out.ProjectID = &pid
	}
	if ws.AgentSessionID.Valid {
		out.SessionID = ws.AgentSessionID.String
	}
	if ws.AgentStatus.Valid {
		out.AgentStatus = ws.AgentStatus.String
	}
	if ws.AgentRuntimeStatus.Valid {
		out.SessionStatus = ws.AgentRuntimeStatus.String
	}
	out.SessionState = readCompactStateFile(filepath.Join(out.StateDir, "session-state.json"))
	out.DbSnapshots = s.readDbSessionSnapshots(ctx, ws.ID)
	out.History, out.HistoryTotal = readHistoryArchive(out.StateDir, query)
	out.Snapshots, out.SnapshotsTotal = readSessionSnapshots(out.StateDir, query)
	out.Messages, out.MessagesTotal = s.readSessionMessages(ctx, ws.ID, query)
	out.Impression = readImpressionFile(filepath.Join(out.StateDir, "impression.md"))
	out.Todos = readTodosFile(filepath.Join(out.StateDir, "todos.json"))
	if query != "" {
		filtered := make([]TodoStep, 0, len(out.Todos))
		for _, t := range out.Todos {
			if memoryLayerMatches(query, t.Content, t.ActiveForm, t.Status) {
				filtered = append(filtered, t)
			}
		}
		out.Todos = filtered
	}
	if out.DbSnapshots == nil {
		out.DbSnapshots = []DbSessionSnapshot{}
	}
	if out.History == nil {
		out.History = []HistoryEntry{}
	}
	if out.Snapshots == nil {
		out.Snapshots = []SessionSnapshot{}
	}
	if out.Messages == nil {
		out.Messages = []SessionMessage{}
	}
	if out.Todos == nil {
		out.Todos = []TodoStep{}
	}
	return out
}

func readCompactStateFile(path string) CompactStateFile {
	out := CompactStateFile{Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	info, serr := os.Stat(path)
	if serr == nil {
		out.UpdatedAt = memoryLayerTimePtr(info.ModTime())
	}
	out.Exists = true
	var parsed struct {
		Goal         string   `json:"goal"`
		Constraints  []string `json:"constraints"`
		KeyDecisions []string `json:"key_decisions"`
		DeadEnds     []string `json:"dead_ends"`
		FilesTouched []string `json:"files_touched"`
		OpenItems    []string `json:"open_items"`
		Compactions  int      `json:"compactions"`
	}
	if err := json.Unmarshal(data, &parsed); err == nil {
		out.Goal = parsed.Goal
		out.Constraints = parsed.Constraints
		out.KeyDecisions = parsed.KeyDecisions
		out.DeadEnds = parsed.DeadEnds
		out.FilesTouched = parsed.FilesTouched
		out.OpenItems = parsed.OpenItems
		out.Compactions = parsed.Compactions
	} else {
		out.Raw = memoryLayerTruncate(string(data), memoryLayerMaxTextRunes)
	}
	return out
}

func readHistoryArchive(stateDir, query string) ([]HistoryEntry, int) {
	dir := filepath.Join(stateDir, "history")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []HistoryEntry{}, 0
	}
	var files []os.DirEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		files = append(files, e)
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Name() > files[j].Name() })
	total := len(files)
	out := make([]HistoryEntry, 0, len(files))
	for _, e := range files {
		if len(out) >= memoryLayerMaxHistoryEntries {
			break
		}
		path := filepath.Join(dir, e.Name())
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		var chunk struct {
			At   int64  `json:"at"`
			Role string `json:"role"`
			Text string `json:"text"`
		}
		if jerr := json.Unmarshal(data, &chunk); jerr != nil {
			continue
		}
		if !memoryLayerMatches(query, chunk.Text, chunk.Role, e.Name()) {
			continue
		}
		item := HistoryEntry{
			File: e.Name(),
			At:   chunk.At,
			Role: chunk.Role,
			Text: memoryLayerTruncate(chunk.Text, memoryLayerMaxTextRunes),
		}
		if info, ierr := e.Info(); ierr == nil {
			item.UpdatedAt = memoryLayerTimePtr(info.ModTime())
		}
		out = append(out, item)
	}
	return out, total
}

func readSessionSnapshots(stateDir, query string) ([]SessionSnapshot, int) {
	dir := filepath.Join(stateDir, "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []SessionSnapshot{}, 0
	}
	type fileEntry struct {
		name    string
		modTime time.Time
	}
	var files []fileEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		files = append(files, fileEntry{name: e.Name(), modTime: info.ModTime()})
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	total := len(files)
	out := make([]SessionSnapshot, 0, len(files))
	for _, f := range files {
		if len(out) >= memoryLayerMaxSnapshots {
			break
		}
		path := filepath.Join(dir, f.name)
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		var snap struct {
			ID       string    `json:"id"`
			SavedAt  time.Time `json:"saved_at"`
			Messages []struct {
				Role   string `json:"role"`
				Blocks []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"blocks"`
			} `json:"messages"`
		}
		if jerr := json.Unmarshal(data, &snap); jerr != nil {
			continue
		}
		id := snap.ID
		if id == "" {
			id = strings.TrimSuffix(f.name, ".json")
		}
		preview := ""
		for i := len(snap.Messages) - 1; i >= 0; i-- {
			var sb strings.Builder
			for _, b := range snap.Messages[i].Blocks {
				if b.Type == "text" {
					sb.WriteString(b.Text)
				}
			}
			text := strings.TrimSpace(sb.String())
			if text != "" {
				preview = memoryLayerTruncate(text, 300)
				break
			}
		}
		if !memoryLayerMatches(query, id, preview) {
			continue
		}
		item := SessionSnapshot{
			ID:           id,
			UpdatedAt:    memoryLayerTimePtr(f.modTime),
			MessageCount: len(snap.Messages),
			Preview:      preview,
			Path:         path,
		}
		if !snap.SavedAt.IsZero() {
			item.SavedAt = memoryLayerTimePtr(snap.SavedAt)
		}
		out = append(out, item)
	}
	return out, total
}

func (s *BotMemoryLayersService) readDbSessionSnapshots(ctx context.Context, wsID int64) []DbSessionSnapshot {
	out := []DbSessionSnapshot{}
	if s.db == nil {
		return out
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, last_user_msg, last_context_tokens, snapshot_at, repo_states
		 FROM session_agent_state WHERE session_id = ? ORDER BY snapshot_at DESC LIMIT 20`, wsID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var item DbSessionSnapshot
		var snapshotAt sql.NullTime
		if err := rows.Scan(&item.SessionID, &item.LastUserMsg, &item.LastContextTokens, &snapshotAt, &item.RepoStates); err != nil {
			continue
		}
		item.SnapshotAt = memoryLayerNullTime(snapshotAt)
		out = append(out, item)
	}
	return out
}

func (s *BotMemoryLayersService) readSessionMessages(ctx context.Context, wsID int64, query string) ([]SessionMessage, int) {
	total64, _ := s.q.CountSessionMessages(ctx, wsID)
	total := int(total64)
	rows, err := s.q.ListSessionMessagesLatest(ctx, store.ListSessionMessagesLatestParams{
		SessionID: wsID,
		Limit:     int64(memoryLayerMaxMessages),
	})
	if err != nil {
		return []SessionMessage{}, total
	}
	out := make([]SessionMessage, 0, len(rows))
	for _, m := range rows {
		toolName := ""
		if m.ToolName.Valid {
			toolName = m.ToolName.String
		}
		if !memoryLayerMatches(query, m.Content, m.Role, m.EventType, toolName) {
			continue
		}
		out = append(out, SessionMessage{
			ID:        m.ID,
			Role:      m.Role,
			EventType: m.EventType,
			Content:   memoryLayerTruncate(m.Content, memoryLayerMaxTextRunes),
			ToolName:  toolName,
			CreatedAt: memoryLayerTimePtr(m.CreatedAt),
		})
	}
	return out, total
}

func readTodosFile(path string) []TodoStep {
	data, err := os.ReadFile(path)
	if err != nil {
		return []TodoStep{}
	}
	var items []TodoStep
	if err := json.Unmarshal(data, &items); err != nil {
		return []TodoStep{}
	}
	if items == nil {
		return []TodoStep{}
	}
	return items
}

func readImpressionFile(path string) ImpressionFile {
	out := ImpressionFile{Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	info, serr := os.Stat(path)
	if serr == nil {
		out.UpdatedAt = memoryLayerTimePtr(info.ModTime())
	}
	out.Exists = true
	out.Content = strings.TrimSpace(string(data))
	return out
}

func (s *BotMemoryLayersService) readAgentNative(workspaces []memoryLayerWorkspace, query string) AgentNativeContext {
	out := AgentNativeContext{
		UserLayer:     readMemoryLayerNativeDir(memoryLayerAgentUserMemoryDir(), "user", query),
		ProjectLayers: []NativeProjectLayer{},
	}
	for _, w := range workspaces {
		dir := filepath.Join(w.ws.Path, ".niuniu-agent", "memory")
		layer := readMemoryLayerNativeDir(dir, "project", query)
		stateDir := memoryLayerAgentStateDir(w.ws.Path)
		pl := NativeProjectLayer{
			WorkspaceID:   w.ws.ID,
			WorkspaceName: w.ws.Title,
			WorkspacePath: w.ws.Path,
			Dir:           dir,
			Exists:        layer.Exists,
			Entries:       layer.Entries,
			UpdatedAt:     layer.UpdatedAt,
			Impression:    readImpressionFile(filepath.Join(stateDir, "impression.md")),
			Todos:         readTodosFile(filepath.Join(stateDir, "todos.json")),
		}
		if pl.Impression.Exists && !memoryLayerMatches(query, pl.Impression.Content) {
			pl.Impression = ImpressionFile{Path: pl.Impression.Path}
		}
		if query != "" {
			filtered := make([]TodoStep, 0, len(pl.Todos))
			for _, t := range pl.Todos {
				if memoryLayerMatches(query, t.Content, t.ActiveForm, t.Status) {
					filtered = append(filtered, t)
				}
			}
			pl.Todos = filtered
		}
		if pl.Entries == nil {
			pl.Entries = []NativeMemoryEntry{}
		}
		if pl.Todos == nil {
			pl.Todos = []TodoStep{}
		}
		out.ProjectLayers = append(out.ProjectLayers, pl)
	}
	if out.UserLayer.Entries == nil {
		out.UserLayer.Entries = []NativeMemoryEntry{}
	}
	return out
}

func readMemoryLayerNativeDir(dir, layerName, query string) NativeMemoryLayer {
	out := NativeMemoryLayer{Dir: dir, Entries: []NativeMemoryEntry{}}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return out
	}
	out.Exists = true
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		entry, ok := parseNativeMemoryEntry(path, layerName)
		if !ok {
			continue
		}
		if !memoryLayerMatches(query, entry.Title, entry.Content, entry.Type, entry.Domain, strings.Join(entry.Tags, " ")) {
			continue
		}
		out.Entries = append(out.Entries, entry)
		if entry.UpdatedAt != nil {
			out.UpdatedAt = memoryLayerMaxTime(out.UpdatedAt, *entry.UpdatedAt)
		}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		ti, tj := time.Time{}, time.Time{}
		if out.Entries[i].UpdatedAt != nil {
			ti = *out.Entries[i].UpdatedAt
		}
		if out.Entries[j].UpdatedAt != nil {
			tj = *out.Entries[j].UpdatedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out.Entries[i].Title < out.Entries[j].Title
	})
	return out
}

func parseNativeMemoryEntry(path, layerName string) (NativeMemoryEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return NativeMemoryEntry{}, false
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	entry := NativeMemoryEntry{
		ID:     strings.TrimSuffix(filepath.Base(path), ".md"),
		Layer:  layerName,
		Path:   path,
		Source: "memory_save",
	}
	var body string
	if rest, ok := strings.CutPrefix(text, "---\n"); ok {
		if fm, after, found := strings.Cut(rest, "\n---"); found {
			body = after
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
					entry.Lifecycle = val
				case "tags":
					if val != "" {
						for _, t := range strings.Split(val, ",") {
							if t = strings.TrimSpace(t); t != "" {
								entry.Tags = append(entry.Tags, t)
							}
						}
					}
				case "expires_at":
					if t := parseNativeMemoryTime(val); !t.IsZero() {
						entry.ExpiresAt = memoryLayerTimePtr(t)
					}
				case "created":
					if t := parseNativeMemoryTime(val); !t.IsZero() {
						entry.CreatedAt = memoryLayerTimePtr(t)
					}
				case "updated":
					if t := parseNativeMemoryTime(val); !t.IsZero() {
						entry.UpdatedAt = memoryLayerTimePtr(t)
					}
				}
			}
		} else {
			body = text
		}
	} else {
		body = text
	}
	entry.Content = memoryLayerTruncate(strings.TrimSpace(body), memoryLayerMaxTextRunes)
	if entry.Title == "" {
		entry.Title = entry.ID
	}
	if entry.Lifecycle == "" {
		entry.Lifecycle = "open"
	}
	if entry.Type == "" {
		entry.Type = "pattern"
	}
	entry.Status = nativeMemoryStatus(entry.Lifecycle, entry.ExpiresAt)
	if entry.UpdatedAt == nil {
		if info, ierr := os.Stat(path); ierr == nil {
			entry.UpdatedAt = memoryLayerTimePtr(info.ModTime())
		}
	}
	return entry, true
}

func parseNativeMemoryTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Add(24*time.Hour - time.Second)
	}
	return time.Time{}
}

func nativeMemoryStatus(lifecycle string, expiresAt *time.Time) string {
	lc := strings.TrimSpace(lifecycle)
	if lc == "" || lc == "open" {
		if expiresAt != nil && time.Now().After(*expiresAt) {
			return "expired"
		}
		return "active"
	}
	switch lc {
	case "expired":
		return "expired"
	case "deprecated":
		return "superseded"
	case "done", "cancelled":
		return "archived"
	}
	return lc
}

func readClaudeAutoMemory(ws store.Session, query string) OtherEngineMemory {
	key := memoryLayerClaudeProjectKey(ws.Path)
	out := OtherEngineMemory{
		Engine:        "claude",
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.Title,
		WorkspacePath: ws.Path,
		Dirs:          []string{},
		Entries:       []OtherEngineEntry{},
	}
	if key == "" {
		return out
	}
	roots := memoryLayerClaudeProjectRoots()
	var found []string
	var candidates []string
	for _, root := range roots {
		dir := filepath.Join(root, key, "memory")
		candidates = append(candidates, dir)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			found = append(found, dir)
		}
	}
	if len(candidates) > 0 {
		out.Path = candidates[0]
	}
	if len(found) == 0 {
		return out
	}
	out.Exists = true
	out.Dirs = found
	out.Path = found[0]
	for _, dir := range found {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			entry, ok := parseClaudeAutoMemoryEntry(path)
			if !ok {
				continue
			}
			if !memoryLayerMatches(query, entry.Title, entry.Description, entry.Type, entry.Content, entry.Name) {
				continue
			}
			out.Entries = append(out.Entries, entry)
			if entry.UpdatedAt != nil {
				out.UpdatedAt = memoryLayerMaxTime(out.UpdatedAt, *entry.UpdatedAt)
			}
		}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		ti, tj := time.Time{}, time.Time{}
		if out.Entries[i].UpdatedAt != nil {
			ti = *out.Entries[i].UpdatedAt
		}
		if out.Entries[j].UpdatedAt != nil {
			tj = *out.Entries[j].UpdatedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out.Entries[i].Name < out.Entries[j].Name
	})
	return out
}

func parseClaudeAutoMemoryEntry(path string) (OtherEngineEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return OtherEngineEntry{}, false
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	entry := OtherEngineEntry{
		Name: strings.TrimSuffix(filepath.Base(path), ".md"),
		Path: path,
	}
	body := text
	if strings.HasPrefix(strings.TrimSpace(text), "---") {
		lines := strings.Split(text, "\n")
		if strings.TrimSpace(lines[0]) == "---" {
			end := -1
			for i := 1; i < len(lines); i++ {
				if strings.TrimSpace(lines[i]) == "---" {
					end = i
					break
				}
			}
			if end > 0 {
				for _, line := range lines[1:end] {
					trimmed := strings.TrimSpace(line)
					key, val, ok := strings.Cut(trimmed, ":")
					if !ok {
						continue
					}
					key = strings.ToLower(strings.TrimSpace(key))
					val = strings.Trim(strings.TrimSpace(val), `"'`)
					switch key {
					case "name":
						if entry.Title == "" {
							entry.Title = val
						}
					case "description":
						if entry.Description == "" {
							entry.Description = val
						}
					case "type":
						if entry.Type == "" {
							entry.Type = val
						}
					}
				}
				body = strings.Join(lines[end+1:], "\n")
			}
		}
	}
	entry.Content = memoryLayerTruncate(strings.TrimSpace(body), memoryLayerMaxTextRunes)
	if entry.Title == "" {
		entry.Title = entry.Name
	}
	if info, ierr := os.Stat(path); ierr == nil {
		entry.UpdatedAt = memoryLayerTimePtr(info.ModTime())
	}
	return entry, true
}

func memoryLayerClaudeProjectRoots() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		dir = filepath.Clean(dir)
		if seen[dir] {
			return
		}
		seen[dir] = true
		roots = append(roots, dir)
	}
	if env := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); env != "" {
		for _, part := range strings.Split(env, ",") {
			if p := strings.TrimSpace(part); p != "" {
				add(filepath.Join(p, "projects"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".claude", "projects"))
		add(filepath.Join(home, ".config", "claude", "projects"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		add(filepath.Join(xdg, "claude", "projects"))
	}
	return roots
}

func memoryLayerClaudeProjectKey(workspacePath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(workspacePath))
	var b strings.Builder
	for _, r := range cleaned {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}

func memoryLayerEscapeAgentPath(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err == nil {
		cwd = abs
	}
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func memoryLayerAgentUserMemoryDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".niuniu-agent", "memory")
}

func memoryLayerAgentStateDir(cwd string) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(cwd, ".niuniu-agent")
	}
	return filepath.Join(home, ".niuniu-agent", "projects", memoryLayerEscapeAgentPath(cwd))
}

func buildMemoryLayerSummaries(snap BotMemoryLayersSnapshot, now time.Time) []MemoryLayerSummary {
	botStatuses := []string{}
	botUpdated := (*time.Time)(nil)
	for _, m := range snap.BotMemories {
		if m.Scope == BotMemoryScopeBot || m.Scope == BotMemoryScopeUser {
			botStatuses = append(botStatuses, memoryLayerBotMemoryStatus(m, now))
			botUpdated = memoryLayerMaxTime(botUpdated, m.UpdatedAt)
		}
	}
	botActive := 0
	for _, st := range botStatuses {
		if st == "active" {
			botActive++
		}
	}

	projectStatuses := []string{}
	projectUpdated := (*time.Time)(nil)
	for _, pm := range snap.ProjectMemories {
		projectStatuses = append(projectStatuses, pm.Status)
		projectUpdated = memoryLayerMaxTime(projectUpdated, pm.Memory.UpdatedAt)
	}
	for _, m := range snap.BotMemories {
		if m.Scope == BotMemoryScopeProject {
			projectStatuses = append(projectStatuses, memoryLayerBotMemoryStatus(m, now))
			projectUpdated = memoryLayerMaxTime(projectUpdated, m.UpdatedAt)
		}
	}
	for _, f := range snap.LearningsFiles {
		if f.Exists {
			projectStatuses = append(projectStatuses, "active")
			if f.UpdatedAt != nil {
				projectUpdated = memoryLayerMaxTime(projectUpdated, *f.UpdatedAt)
			}
		}
	}
	projectActive := 0
	for _, st := range projectStatuses {
		if st == "active" {
			projectActive++
		}
	}

	runStatuses := []string{}
	runUpdated := (*time.Time)(nil)
	for _, m := range snap.BotMemories {
		if m.Scope == BotMemoryScopeRun {
			runStatuses = append(runStatuses, memoryLayerBotMemoryStatus(m, now))
			runUpdated = memoryLayerMaxTime(runUpdated, m.UpdatedAt)
		}
	}
	for _, rc := range snap.Runs {
		if IsTerminalBotRunStatus(rc.Status) {
			runStatuses = append(runStatuses, "archived")
		} else {
			runStatuses = append(runStatuses, "active")
		}
		runUpdated = memoryLayerMaxTime(runUpdated, rc.UpdatedAt)
	}
	runActive := 0
	for _, st := range runStatuses {
		if st == "active" {
			runActive++
		}
	}

	sessionStatuses := []string{}
	sessionUpdated := (*time.Time)(nil)
	for _, sess := range snap.Sessions {
		if sess.SessionState.Exists {
			sessionStatuses = append(sessionStatuses, "active")
			if sess.SessionState.UpdatedAt != nil {
				sessionUpdated = memoryLayerMaxTime(sessionUpdated, *sess.SessionState.UpdatedAt)
			}
		}
		for _, db := range sess.DbSnapshots {
			sessionStatuses = append(sessionStatuses, "active")
			if db.SnapshotAt != nil {
				sessionUpdated = memoryLayerMaxTime(sessionUpdated, *db.SnapshotAt)
			}
		}
		for _, h := range sess.History {
			sessionStatuses = append(sessionStatuses, "active")
			if h.UpdatedAt != nil {
				sessionUpdated = memoryLayerMaxTime(sessionUpdated, *h.UpdatedAt)
			}
		}
		for _, s := range sess.Snapshots {
			sessionStatuses = append(sessionStatuses, "active")
			if s.UpdatedAt != nil {
				sessionUpdated = memoryLayerMaxTime(sessionUpdated, *s.UpdatedAt)
			}
		}
		for _, m := range sess.Messages {
			sessionStatuses = append(sessionStatuses, "active")
			if m.CreatedAt != nil {
				sessionUpdated = memoryLayerMaxTime(sessionUpdated, *m.CreatedAt)
			}
		}
		for _, t := range sess.Todos {
			sessionStatuses = append(sessionStatuses, t.Status)
		}
	}
	sessionActive := len(sessionStatuses)

	nativeStatuses := []string{}
	nativeUpdated := (*time.Time)(nil)
	for _, e := range snap.AgentNative.UserLayer.Entries {
		nativeStatuses = append(nativeStatuses, e.Status)
		if e.UpdatedAt != nil {
			nativeUpdated = memoryLayerMaxTime(nativeUpdated, *e.UpdatedAt)
		}
	}
	for _, pl := range snap.AgentNative.ProjectLayers {
		for _, e := range pl.Entries {
			nativeStatuses = append(nativeStatuses, e.Status)
			if e.UpdatedAt != nil {
				nativeUpdated = memoryLayerMaxTime(nativeUpdated, *e.UpdatedAt)
			}
		}
		if pl.Impression.Exists {
			nativeStatuses = append(nativeStatuses, "active")
			if pl.Impression.UpdatedAt != nil {
				nativeUpdated = memoryLayerMaxTime(nativeUpdated, *pl.Impression.UpdatedAt)
			}
		}
	}
	nativeActive := 0
	for _, st := range nativeStatuses {
		if st == "active" {
			nativeActive++
		}
	}

	otherStatuses := []string{}
	otherUpdated := (*time.Time)(nil)
	for _, oe := range snap.OtherEngines {
		for _, e := range oe.Entries {
			otherStatuses = append(otherStatuses, "active")
			if e.UpdatedAt != nil {
				otherUpdated = memoryLayerMaxTime(otherUpdated, *e.UpdatedAt)
			}
		}
	}

	return []MemoryLayerSummary{
		{
			Key: MemoryLayerKeyBot, Scope: "bot,user",
			Count: len(botStatuses), ActiveCount: botActive, StatusCounts: memoryLayerStatusCounts(botStatuses),
			UpdatedAt: botUpdated, Ownership: "bot", Writer: "bot_memory_write,automation,manual",
			LoadTiming: "runtime_context_assemble", Injected: true, Editable: true, Clearable: false,
		},
		{
			Key: MemoryLayerKeyProject, Scope: "project",
			Count: len(projectStatuses), ActiveCount: projectActive, StatusCounts: memoryLayerStatusCounts(projectStatuses),
			UpdatedAt: projectUpdated, Ownership: "project", Writer: "memory_generate,memory_extract,mcp,bot_memory_write,session_extract",
			LoadTiming: "session_start", Injected: true, Editable: true, Clearable: false,
		},
		{
			Key: MemoryLayerKeyRun, Scope: "run",
			Count: len(runStatuses), ActiveCount: runActive, StatusCounts: memoryLayerStatusCounts(runStatuses),
			UpdatedAt: runUpdated, Ownership: "run", Writer: "task_result,bot_task_runtime,bot_memory_write",
			LoadTiming: "runtime_context_assemble", Injected: true, Editable: true, Clearable: false,
		},
		{
			Key: MemoryLayerKeySession, Scope: "session,workspace",
			Count: len(sessionStatuses), ActiveCount: sessionActive, StatusCounts: memoryLayerStatusCounts(sessionStatuses),
			UpdatedAt: sessionUpdated, Ownership: "session", Writer: "agent_runtime,auto_compact,chat_history,todowrite",
			LoadTiming: "session_resume", Injected: true, Editable: false, Clearable: true,
		},
		{
			Key: MemoryLayerKeyAgentNative, Scope: "user,project",
			Count: len(nativeStatuses), ActiveCount: nativeActive, StatusCounts: memoryLayerStatusCounts(nativeStatuses),
			UpdatedAt: nativeUpdated, Ownership: "agent", Writer: "memory_save,memory_search,auto_compact_impression",
			LoadTiming: "session_start", Injected: true, Editable: false, Clearable: true,
		},
		{
			Key: MemoryLayerKeyOtherEngine, Scope: "external",
			Count: len(otherStatuses), ActiveCount: len(otherStatuses), StatusCounts: memoryLayerStatusCounts(otherStatuses),
			UpdatedAt: otherUpdated, Ownership: "external", Writer: "claude_code_auto_memory",
			LoadTiming: "external_engine_session_start", Injected: false, Editable: false, Clearable: false,
		},
	}
}

// Reset clears file-backed session or native memory for the selected Bot
// workspaces. It requires explicit confirmation and always writes an audit
// event (including denied attempts).
func (s *BotMemoryLayersService) Reset(ctx context.Context, in ResetBotMemoryLayerInput) (ResetBotMemoryLayerResult, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return ResetBotMemoryLayerResult{}, err
	}
	layer := strings.TrimSpace(in.Layer)
	target := strings.TrimSpace(in.Target)
	if target == "" {
		target = MemoryResetTargetAll
	}
	if !validMemoryResetTarget(layer, target) {
		if layer != MemoryResetLayerSession && layer != MemoryResetLayerAgentNative {
			return ResetBotMemoryLayerResult{}, ErrBotMemoryResetInvalidLayer
		}
		return ResetBotMemoryLayerResult{}, ErrBotMemoryResetInvalidTarget
	}
	workspaces, _, werr := s.listWorkspaces(ctx, in.Owner, bot)
	if werr != nil {
		return ResetBotMemoryLayerResult{}, werr
	}
	var selected []memoryLayerWorkspace
	if in.WorkspaceID != nil {
		var found bool
		for _, w := range workspaces {
			if w.ws.ID == *in.WorkspaceID {
				selected = []memoryLayerWorkspace{w}
				found = true
				break
			}
		}
		if !found {
			return ResetBotMemoryLayerResult{}, ErrBotMemoryResetInvalidWorkspace
		}
	} else {
		selected = workspaces
	}
	wsIDs := make([]int64, 0, len(selected))
	for _, w := range selected {
		wsIDs = append(wsIDs, w.ws.ID)
	}
	audit := func(outcome, reason string, res ResetBotMemoryLayerResult) int64 {
		details := map[string]any{
			"layer":           layer,
			"target":          target,
			"workspace_ids":   wsIDs,
			"removed_files":   res.RemovedFiles,
			"removed_rows":    res.RemovedRows,
			"removed_entries": res.RemovedEntries,
		}
		ev, aerr := appendBotAuditEvent(ctx, s.q, bot, BotAuditEventMemoryReset, BotMemoryActorOwner,
			layer, target, nil, "memory_layer", layer, 0, outcome, reason, details)
		if aerr != nil {
			slog.Warn("bot memory layers: append reset audit failed", "bot_id", bot.ID, "error", aerr)
			return 0
		}
		return ev.ID
	}
	if !in.Confirm {
		audit(BotAuditOutcomeDenied, "confirmation required", ResetBotMemoryLayerResult{Layer: layer, Target: target, WorkspaceIDs: wsIDs})
		return ResetBotMemoryLayerResult{}, ErrBotMemoryResetConfirmRequired
	}

	res := ResetBotMemoryLayerResult{Layer: layer, Target: target, WorkspaceIDs: wsIDs}
	switch layer {
	case MemoryResetLayerSession:
		res = s.resetSessionLayer(ctx, selected, target, res)
	case MemoryResetLayerAgentNative:
		res = s.resetAgentNativeLayer(selected, target, res)
	}
	res.AuditEventID = audit(BotAuditOutcomeAllowed, "", res)
	return res, nil
}

func validMemoryResetTarget(layer, target string) bool {
	switch layer {
	case MemoryResetLayerSession:
		switch target {
		case MemoryResetTargetAll, MemoryResetTargetState, MemoryResetTargetHistory,
			MemoryResetTargetSnapshots, MemoryResetTargetMessages, MemoryResetTargetTodos:
			return true
		}
	case MemoryResetLayerAgentNative:
		switch target {
		case MemoryResetTargetAll, MemoryResetTargetProject, MemoryResetTargetUser, MemoryResetTargetImpression:
			return true
		}
	}
	return false
}

func (s *BotMemoryLayersService) resetSessionLayer(ctx context.Context, selected []memoryLayerWorkspace, target string, res ResetBotMemoryLayerResult) ResetBotMemoryLayerResult {
	for _, w := range selected {
		stateDir := memoryLayerAgentStateDir(w.ws.Path)
		if target == MemoryResetTargetAll || target == MemoryResetTargetState {
			res.RemovedFiles += removeFileCount(filepath.Join(stateDir, "session-state.json"))
			if s.db != nil {
				var n int64
				_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_agent_state WHERE session_id = ?`, w.ws.ID).Scan(&n)
				res.RemovedRows += n
			}
			if err := s.q.DeleteSessionSessionAgentStates(ctx, w.ws.ID); err == nil {
				_ = s.q.UpdateSessionAgentRuntime(ctx, store.UpdateSessionAgentRuntimeParams{
					AgentSessionID:     sql.NullString{},
					AgentRuntimeStatus: sql.NullString{String: "idle", Valid: true},
					ID:                 w.ws.ID,
				})
			}
		}
		if target == MemoryResetTargetAll || target == MemoryResetTargetHistory {
			n, removed := removeDirWithCount(filepath.Join(stateDir, "history"))
			res.RemovedFiles += n
			res.RemovedEntries += removed
		}
		if target == MemoryResetTargetAll || target == MemoryResetTargetSnapshots {
			n, removed := removeDirWithCount(filepath.Join(stateDir, "sessions"))
			res.RemovedFiles += n
			res.RemovedEntries += removed
		}
		if target == MemoryResetTargetAll || target == MemoryResetTargetMessages {
			count, _ := s.q.CountSessionMessages(ctx, w.ws.ID)
			if _, err := s.db.ExecContext(ctx, `DELETE FROM session_messages WHERE session_id = ?`, w.ws.ID); err == nil {
				res.RemovedRows += count
			}
		}
		if target == MemoryResetTargetAll || target == MemoryResetTargetTodos {
			res.RemovedFiles += removeFileCount(filepath.Join(stateDir, "todos.json"))
			if r, err := s.db.ExecContext(ctx, `DELETE FROM session_agent_tasks WHERE session_id = ?`, w.ws.ID); err == nil {
				if n, aerr := r.RowsAffected(); aerr == nil {
					res.RemovedRows += n
				}
			}
		}
	}
	return res
}

func (s *BotMemoryLayersService) resetAgentNativeLayer(selected []memoryLayerWorkspace, target string, res ResetBotMemoryLayerResult) ResetBotMemoryLayerResult {
	if target == MemoryResetTargetAll || target == MemoryResetTargetProject {
		for _, w := range selected {
			n, removed := removeDirWithCount(filepath.Join(w.ws.Path, ".niuniu-agent", "memory"))
			res.RemovedFiles += n
			res.RemovedEntries += removed
		}
	}
	if target == MemoryResetTargetAll || target == MemoryResetTargetImpression {
		for _, w := range selected {
			res.RemovedFiles += removeFileCount(filepath.Join(memoryLayerAgentStateDir(w.ws.Path), "impression.md"))
		}
	}
	if target == MemoryResetTargetAll || target == MemoryResetTargetUser {
		dir := memoryLayerAgentUserMemoryDir()
		if dir != "" {
			n, removed := removeDirWithCount(dir)
			res.RemovedFiles += n
			res.RemovedEntries += removed
		}
	}
	return res
}

func removeFileCount(path string) int {
	if _, err := os.Stat(path); err != nil {
		return 0
	}
	if err := os.Remove(path); err != nil {
		return 0
	}
	return 1
}

func removeDirWithCount(dir string) (int, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	files := 0
	for _, e := range entries {
		if !e.IsDir() {
			files++
		}
	}
	removed := 0
	for _, e := range entries {
		if !e.IsDir() {
			if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
				removed++
			}
		}
	}
	_ = os.Remove(dir)
	return files, removed
}
