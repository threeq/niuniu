package store

// Session unification (Phase 1) — one-shot copy-based migration from the old
// workspaces + bot_tasks model to the unified sessions model.
// Blueprint: docs/architecture/session-model-unification.md (§3).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// MigrationReportDir overrides where the session-unification JSON report is
// written. cmd/niuniu sets it to cfg.DataDir; when empty the directory is
// derived from the SQLite database file (or ~/.niuniu for PostgreSQL).
var MigrationReportDir string

const sessionUnificationMarker = "session_unification_v1"

type sessionUnificationReport struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Driver     string    `json:"driver"`
	Marker     string    `json:"marker"`

	Tables map[string]sessionTableCount `json:"tables"`

	Dropped map[string]droppedCategory `json:"dropped"`

	MultiWorkspaceIssues            int `json:"multi_workspace_issues"`
	OrphanTasks                     int `json:"orphan_tasks"`
	OrphanWorkspacesDropped         int `json:"orphan_workspaces_dropped"`
	BackfilledBotProjects           int `json:"backfilled_bot_projects"`
	StatusConflicts                 int `json:"status_conflicts"`
	BrokenDependenciesDropped       int `json:"broken_dependencies_dropped"`
	DeletingWorkspacesDropped       int `json:"deleting_workspaces_dropped"`
	ProjectBlueprintsColumnsStripped int `json:"project_blueprints_columns_stripped"`

	Notes []string `json:"notes,omitempty"`
}

type sessionTableCount struct {
	Before int64 `json:"before"`
	After  int64 `json:"after"`
}

type droppedCategory struct {
	Count     int     `json:"count"`
	SampleIDs []int64 `json:"sample_ids"`
}

func (r *sessionUnificationReport) addDropped(kind string, id int64) {
	if r.Dropped == nil {
		r.Dropped = map[string]droppedCategory{}
	}
	c := r.Dropped[kind]
	c.Count++
	if len(c.SampleIDs) < 20 {
		c.SampleIDs = append(c.SampleIDs, id)
	}
	r.Dropped[kind] = c
}

type migTx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// MigrateSessionUnification is the exported entry point used by cmd/niuniu and
// tests. It is a no-op when the legacy `workspaces` table is absent (fresh DB)
// or when the marker is already recorded.
func MigrateSessionUnification(db *sql.DB) error {
	ctx := context.Background()
	if Driver == "" {
		Driver = "sqlite"
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		key TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}
	var dummy string
	err := Wrap(db).QueryRowContext(ctx, `SELECT key FROM schema_migrations WHERE key = ?`, sessionUnificationMarker).Scan(&dummy)
	if err == nil {
		return ensureSessionUnificationIndexesDB(db)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check session unification marker: %w", err)
	}
	hasWorkspaces, err := tableExistsDB(db, "workspaces")
	if err != nil {
		return fmt.Errorf("check legacy workspaces table: %w", err)
	}
	if !hasWorkspaces {
		// Fresh database (new schema only): just ensure migrated-column indexes.
		return ensureSessionUnificationIndexesDB(db)
	}

	if Driver == "sqlite" {
		backupSQLiteBeforeSessionUnification(db)
	}

	report := &sessionUnificationReport{
		StartedAt: time.Now().UTC(),
		Driver:    Driver,
		Marker:    sessionUnificationMarker,
		Tables:    map[string]sessionTableCount{},
		Dropped:   map[string]droppedCategory{},
	}

	var runErr error
	if Driver == "postgres" {
		runErr = runSessionUnificationPostgres(ctx, db, report)
	} else {
		runErr = runSessionUnificationSQLite(ctx, db, report)
	}
	if runErr != nil {
		return runErr
	}
	report.FinishedAt = time.Now().UTC()

	// Report is written after the transaction commits; a report write failure
	// never invalidates the committed migration.
	if p, werr := writeSessionUnificationReport(report); werr != nil {
		slog.Warn("session unification: write report failed", "error", werr)
	} else if p != "" {
		slog.Info("session unification report written", "path", p)
	}
	slog.Info("session_unification_v1 applied",
		"driver", Driver,
		"sessions", report.Tables["sessions"].After,
		"orphan_tasks", report.OrphanTasks,
		"orphan_workspaces_dropped", report.OrphanWorkspacesDropped,
		"status_conflicts", report.StatusConflicts,
		"backfilled_bot_projects", report.BackfilledBotProjects,
		"broken_dependencies_dropped", report.BrokenDependenciesDropped)
	return nil
}

func runSessionUnificationSQLite(ctx context.Context, db *sql.DB, report *sessionUnificationReport) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("disable sqlite foreign keys: %w", err)
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := runSessionUnificationTx(ctx, tx, "sqlite", report); err != nil {
		_ = tx.Rollback()
		return err
	}
	// Verify no FK violations before committing.
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("foreign_key_check failed: %w", err)
	}
	var fkViolations []string
	for rows.Next() {
		var tbl string
		var rowid sql.NullInt64
		var parent string
		var fkid sql.NullInt64
		if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			rows.Close()
			_ = tx.Rollback()
			return fmt.Errorf("foreign_key_check scan: %w", err)
		}
		fkViolations = append(fkViolations, fmt.Sprintf("%s row %d -> %s", tbl, rowid.Int64, parent))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if len(fkViolations) > 0 {
		_ = tx.Rollback()
		return fmt.Errorf("session unification foreign_key_check failed: %v", fkViolations)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func runSessionUnificationPostgres(ctx context.Context, db *sql.DB, report *sessionUnificationReport) error {
	wtx, err := Wrap(db).BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := runSessionUnificationTx(ctx, wtx, "postgres", report); err != nil {
		_ = wtx.Rollback()
		return err
	}
	return wtx.Commit()
}

func backupSQLiteBeforeSessionUnification(db *sql.DB) {
	rows, err := db.Query(`PRAGMA database_list`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			continue
		}
		if name != "main" || file == "" || strings.Contains(file, ":memory:") {
			continue
		}
		bak := file + ".pre-session-unification.bak"
		if _, err := os.Stat(bak); err == nil {
			return
		}
		src, err := os.Open(file)
		if err != nil {
			slog.Warn("session unification: open sqlite for backup failed", "error", err)
			return
		}
		_ = src.Close()
		if err := copyFile(file, bak); err != nil {
			slog.Warn("session unification: backup failed", "path", bak, "error", err)
		} else {
			slog.Info("session unification: sqlite backup written", "path", bak)
		}
		return
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeSessionUnificationReport(r *sessionUnificationReport) (string, error) {
	dir := MigrationReportDir
	if dir == "" {
		dir = os.Getenv("NIUNIU_DATA_DIR")
	}
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".niuniu")
		}
	}
	if dir == "" {
		return "", nil
	}
	reportDir := filepath.Join(dir, "migration-reports")
	if err := os.MkdirAll(reportDir, 0755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("session-unification-%s.json", r.FinishedAt.Format("20060102T150405Z"))
	p := filepath.Join(reportDir, name)
	body, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, body, 0644); err != nil {
		return "", err
	}
	return p, nil
}

// ---- migration core ----

type legacyWorkspace struct {
	ID                    int64
	IssueID               sql.NullInt64
	Name                  string
	Path                  string
	Status                string
	AgentPid              sql.NullInt64
	AgentStatus           sql.NullString
	SessionID             sql.NullString
	SessionStatus         sql.NullString
	OwnerType             string
	OwnerID               int64
	CurrentSessionUserID  sql.NullInt64
	CreatedBy             sql.NullInt64
	CreatedAt             time.Time
	UpdatedAt             time.Time
	IsTemporary           int64
	IsArchived            int64
	ArchivedAt            sql.NullTime
	McpServers            string
	CliType               string
	CodexSandboxMode      string
	CodexApprovalPolicy   string
	IsStudio              int64
	StrictMcpConfig       int64
	Language              string
	EnvProviderID         sql.NullInt64
	EnvProviderGroup      string
	ActiveEnvProviderName string
}

type legacyBotInfo struct {
	ID              int64
	MainSessionID sql.NullInt64
}

type legacyBotTask struct {
	ID             int64
	BotID          int64
	OwnerType      string
	OwnerID        int64
	ProjectID      sql.NullInt64
	IssueID        sql.NullInt64
	WorkspaceID    sql.NullInt64
	WorkspaceOwned int64
	TaskType       string
	Title          string
	Status         string
	Source         string
	SourceRef      string
	CreatedBy      sql.NullInt64
	BotRunID       sql.NullInt64
	LastActivityAt time.Time
	ArchivedAt     sql.NullTime
	AutoStart      int64
	ParentTaskID   sql.NullInt64
	Metadata       string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type legacyIssueInfo struct {
	ID            int64
	Title         string
	GoalCondition string
	ParentIssueID sql.NullInt64
	ProjectID     int64
	CreatedBy     sql.NullInt64
}

type newSessionRow struct {
	ID                    int64
	OwnerType             string
	OwnerID               int64
	Kind                  string
	ProjectID             sql.NullInt64
	BotID                 sql.NullInt64
	ParentSessionID       sql.NullInt64
	Title                 string
	GoalCondition         string
	ContractJSON          string
	Status                string
	StatusReason          string
	Source                string
	SourceRef             string
	AutoStart             int64
	WorkspaceOwned        int64
	Path                  string
	IsTemporary           int64
	IsStudio              int64
	CliType               string
	CodexSandboxMode      string
	CodexApprovalPolicy   string
	McpServers            string
	StrictMcpConfig       int64
	Language              string
	EnvProviderID         sql.NullInt64
	EnvProviderGroup      string
	ActiveEnvProviderName string
	CreatedBy             sql.NullInt64
	CurrentSessionUserID  sql.NullInt64
	AgentPid              sql.NullInt64
	AgentStatus           sql.NullString
	AgentSessionID        sql.NullString
	AgentRuntimeStatus    sql.NullString
	Metadata              string
	LastActivityAt        time.Time
	ArchivedAt            sql.NullTime
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

func (s *newSessionRow) insert(ctx context.Context, tx migTx) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO sessions (
		id, owner_type, owner_id, kind, project_id, bot_id, parent_session_id,
		title, goal_condition, contract_json, status, status_reason,
		source, source_ref, auto_start, workspace_owned, path,
		is_temporary, is_studio, cli_type, codex_sandbox_mode, codex_approval_policy,
		mcp_servers, strict_mcp_config, language, env_provider_id, env_provider_group,
		active_env_provider_name, created_by, current_session_user_id,
		agent_pid, agent_status, agent_session_id, agent_runtime_status,
		metadata, last_activity_at, archived_at, created_at, updated_at
	) VALUES (
		?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?,
		?, ?, ?, ?,
		?, ?, ?, ?, ?
	) RETURNING id`,
		s.ID, s.OwnerType, s.OwnerID, s.Kind, s.ProjectID, s.BotID, s.ParentSessionID,
		s.Title, s.GoalCondition, s.ContractJSON, s.Status, s.StatusReason,
		s.Source, s.SourceRef, s.AutoStart, s.WorkspaceOwned, s.Path,
		s.IsTemporary, s.IsStudio, s.CliType, s.CodexSandboxMode, s.CodexApprovalPolicy,
		s.McpServers, s.StrictMcpConfig, s.Language, s.EnvProviderID, s.EnvProviderGroup,
		s.ActiveEnvProviderName, s.CreatedBy, s.CurrentSessionUserID,
		s.AgentPid, s.AgentStatus, s.AgentSessionID, s.AgentRuntimeStatus,
		s.Metadata, s.LastActivityAt, s.ArchivedAt, s.CreatedAt, s.UpdatedAt,
	).Scan(new(int64))
	return err
}

func runSessionUnificationTx(ctx context.Context, tx migTx, driver string, report *sessionUnificationReport) error {
	// Step 0: precheck + before counts.
	var sessionCount int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&sessionCount); err != nil {
		return fmt.Errorf("count sessions: %w", err)
	}
	if sessionCount > 0 {
		return fmt.Errorf("sessions table is not empty (%d rows) and migration marker is missing; aborting", sessionCount)
	}

	// Collect old-table row counts.
	oldTables := []string{
		"workspaces", "bot_tasks", "bot_runs", "bot_task_messages", "bot_task_dependencies",
		"worktrees", "workspace_local_runner", "comments", "workspace_env", "agent_messages", "issue_checkpoints",
		"workspace_costs", "workspace_stats", "workspace_token_hourly", "session_state",
		"workspace_tasks", "pinned_messages", "workspace_queue", "workspace_schedules",
		"schedule_runs", "workspace_pins", "workspace_scene_layers", "workspace_scene_projection",
		"workspace_kbs", "workspace_shares", "bot_workspace_provenance",
		"harness_checks", "blackboard_entries", "mcp_session_tokens", "agent_permission_requests",
		"agent_permission_allowlist", "agent_ask_user_requests", "scene_asset_imports",
		"memories", "saved_queries", "provider_rate_limit_events", "model_usage_hourly",
		"function_call_audit", "credential_usage_grants", "bot_automation_runs", "bot_workflow_runs",
		"bots",
	}
	beforeCounts := map[string]int64{}
	for _, t := range oldTables {
		if ok, err := migTableExists(ctx, tx, driver, t); err != nil {
			return err
		} else if ok {
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err != nil {
				return err
			}
			beforeCounts[t] = n
		}
	}

	// Step 1 + classify: read legacy rows.
	workspaces, err := readLegacyWorkspaces(ctx, tx, driver)
	if err != nil {
		return err
	}
	wsByID := map[int64]*legacyWorkspace{}
	var maxWorkspaceID int64
	for i := range workspaces {
		w := &workspaces[i]
		wsByID[w.ID] = w
		if w.ID > maxWorkspaceID {
			maxWorkspaceID = w.ID
		}
	}

	bots, err := readLegacyBots(ctx, tx, driver)
	if err != nil {
		return err
	}
	mainByWS := map[int64]int64{} // workspace id -> bot id
	for _, b := range bots {
		if b.MainSessionID.Valid {
			w := wsByID[b.MainSessionID.Int64]
			if w != nil && w.Status != "deleting" {
				mainByWS[w.ID] = b.ID
			}
		}
	}

	issues, err := readLegacyIssues(ctx, tx, driver)
	if err != nil {
		return err
	}

	tasks, err := readLegacyBotTasks(ctx, tx, driver)
	if err != nil {
		return err
	}

	// Step 1: task mapping.
	if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS session_mig_map`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE session_mig_map (
		old_task_id BIGINT PRIMARY KEY,
		session_id BIGINT NOT NULL
	)`); err != nil {
		return err
	}
	type taskPlan struct {
		task      legacyBotTask
		sessionID int64
		ws        *legacyWorkspace
		orphan    bool
	}
	taskPlans := make([]taskPlan, 0, len(tasks))
	taskByOldID := map[int64]*taskPlan{}
	usedSession := map[int64]string{}
	nextID := maxWorkspaceID
	for _, t := range tasks {
		p := taskPlan{task: t}
		var ws *legacyWorkspace
		if t.WorkspaceID.Valid {
			ws = wsByID[t.WorkspaceID.Int64]
		}
		if ws != nil && ws.Status != "deleting" && mainByWS[ws.ID] == 0 {
			if _, taken := usedSession[ws.ID]; !taken {
				p.sessionID = ws.ID
				p.ws = ws
				usedSession[ws.ID] = "task"
			}
		}
		if p.sessionID == 0 {
			nextID++
			p.sessionID = nextID
			p.orphan = true
			p.ws = ws // may be nil or deleting/main workspace (metadata only)
			if ws != nil && (ws.Status == "deleting" || mainByWS[ws.ID] != 0) {
				p.ws = nil // no workspace fields copied for orphan task without own workspace
			}
		}
		taskPlans = append(taskPlans, p)
	}
	for i := range taskPlans {
		taskByOldID[taskPlans[i].task.ID] = &taskPlans[i]
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_mig_map (old_task_id, session_id) VALUES (?, ?)`,
			taskPlans[i].task.ID, taskPlans[i].sessionID); err != nil {
			return fmt.Errorf("insert task map: %w", err)
		}
	}

	// Multi-workspace issues count (kept non-deleting issue-linked workspaces).
	issueWS := map[int64][]int64{}
	for _, w := range workspaces {
		if w.Status == "deleting" || !w.IssueID.Valid {
			continue
		}
		if mainByWS[w.ID] != 0 || usedSession[w.ID] != "" {
			continue
		}
		if _, ok := issues[w.IssueID.Int64]; ok {
			issueWS[w.IssueID.Int64] = append(issueWS[w.IssueID.Int64], w.ID)
		}
	}
	for _, ids := range issueWS {
		if len(ids) > 1 {
			report.MultiWorkspaceIssues++
		}
	}
	issuePrimary := map[int64]int64{}
	for issueID, ids := range issueWS {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		issuePrimary[issueID] = ids[0]
	}

	// Step 2: insert sessions.
	var sessionRows []*newSessionRow
	parentBySession := map[int64]int64{}

	// (a) Bot main conversations.
	for _, b := range bots {
		if !b.MainSessionID.Valid {
			continue
		}
		w := wsByID[b.MainSessionID.Int64]
		if w == nil || w.Status == "deleting" {
			if w != nil {
				report.DeletingWorkspacesDropped++
				report.addDropped("deleting_workspaces", w.ID)
			}
			continue
		}
		status := mapWorkspaceStatus(w.Status, w.IsArchived)
		if status == "" {
			status = "queued"
		}
		row := newSessionFromWorkspace(w)
		row.ID = w.ID
		row.Kind = "main"
		row.BotID = sql.NullInt64{Int64: b.ID, Valid: true}
		row.ProjectID = sql.NullInt64{}
		row.Title = w.Name
		row.Status = status
		row.Source = "user"
		row.SourceRef = ""
		row.LastActivityAt = w.UpdatedAt
		sessionRows = append(sessionRows, &row)
	}

	// (b) bot_tasks sessions.
	for i := range taskPlans {
		p := &taskPlans[i]
		row, err := buildTaskSessionRow(p.task, p.sessionID, p.ws, p.orphan, issues, report)
		if err != nil {
			return err
		}
		sessionRows = append(sessionRows, row)
		if p.task.ParentTaskID.Valid {
			if parent, ok := taskByOldID[p.task.ParentTaskID.Int64]; ok && parent.sessionID != p.sessionID {
				parentBySession[p.sessionID] = parent.sessionID
			}
		}
	}

	// (c) ordinary issue-linked workspaces.
	for _, w := range workspaces {
		if w.Status == "deleting" {
			report.DeletingWorkspacesDropped++
			report.addDropped("deleting_workspaces", w.ID)
			continue
		}
		if mainByWS[w.ID] != 0 || usedSession[w.ID] != "" {
			continue
		}
		var issue *legacyIssueInfo
		if w.IssueID.Valid {
			issue = issues[w.IssueID.Int64]
		}
		if issue == nil || issue.ProjectID <= 0 {
			report.OrphanWorkspacesDropped++
			report.addDropped("orphan_workspaces", w.ID)
			continue
		}
		status := mapWorkspaceStatus(w.Status, w.IsArchived)
		if status == "" {
			status = "queued"
		}
		row := newSessionFromWorkspace(&w)
		row.ID = w.ID
		row.Kind = "agent"
		row.BotID = sql.NullInt64{}
		row.ProjectID = sql.NullInt64{Int64: issue.ProjectID, Valid: true}
		row.Title = w.Name
		if strings.TrimSpace(row.Title) == "" {
			row.Title = issue.Title
		}
		row.GoalCondition = issue.GoalCondition
		row.Status = status
		row.Source = "user"
		row.SourceRef = ""
		row.LastActivityAt = w.UpdatedAt
		sessionRows = append(sessionRows, &row)
		if issuePrimary[w.IssueID.Int64] == w.ID && issue.ParentIssueID.Valid {
			if pSession, ok := issuePrimary[issue.ParentIssueID.Int64]; ok && pSession != w.ID {
				parentBySession[w.ID] = pSession
			}
		}
	}

	for _, r := range sessionRows {
		if err := r.insert(ctx, tx); err != nil {
			return fmt.Errorf("insert session %d: %w", r.ID, err)
		}
	}
	// Apply parent links after every session exists (self-FK safe).
	ids := make([]int64, 0, len(parentBySession))
	for id := range parentBySession {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET parent_session_id = ? WHERE id = ?`, parentBySession[id], id); err != nil {
			return fmt.Errorf("link parent session %d: %w", id, err)
		}
	}

	// Step 3: bot_projects hard ACL backfill.
	res, err := tx.ExecContext(ctx, `INSERT INTO bot_projects (bot_id, project_id, is_default, role, created_at)
		SELECT DISTINCT s.bot_id, s.project_id, 0, 'member', CURRENT_TIMESTAMP
		FROM sessions s
		WHERE s.bot_id IS NOT NULL AND s.project_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM bot_projects bp WHERE bp.bot_id = s.bot_id AND bp.project_id = s.project_id)`)
	if err != nil {
		return fmt.Errorf("backfill bot_projects: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil {
		report.BackfilledBotProjects = int(n)
	}

	// Step 4: child tables.
	if err := migrateSessionChildTables(ctx, tx, driver, report); err != nil {
		return err
	}

	// Step 5: drop legacy tables.
	if err := dropLegacySessionTables(ctx, tx, driver); err != nil {
		return err
	}

	// Project blueprint content cleanup (D class, keep table).
	stripped, err := stripProjectBlueprintColumns(ctx, tx)
	if err != nil {
		return err
	}
	report.ProjectBlueprintsColumnsStripped = stripped

	// Step 6: sequences.
	if err := resetSessionSequences(ctx, tx, driver); err != nil {
		return err
	}

	// Step 7: validation + marker.
	if err := validateSessionUnification(ctx, tx); err != nil {
		return err
	}
	if err := ensureSessionUnificationIndexesTx(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (key, applied_at) VALUES (?, CURRENT_TIMESTAMP)`,
		sessionUnificationMarker); err != nil {
		return fmt.Errorf("mark session_unification_v1: %w", err)
	}

	if report.Tables == nil {
		report.Tables = map[string]sessionTableCount{}
	}
	for _, t := range oldTables {
		if t == "workspaces" {
			continue
		}
		report.Tables["old:"+t] = sessionTableCount{Before: beforeCounts[t]}
	}
	report.Tables["old:workspaces"] = sessionTableCount{Before: beforeCounts["workspaces"]}
	// after counts for all new/explicit tables
	afterTables := []string{
		"sessions", "session_messages", "session_events", "session_runs", "session_dependencies", "session_checkpoints",
		"session_worktrees", "session_local_runner", "session_comments", "session_env",
		"session_costs", "session_stats", "session_token_hourly", "session_agent_state",
		"session_agent_tasks", "session_pinned_messages", "session_queue", "session_schedules",
		"session_schedule_runs", "session_pins", "session_scene_layers", "session_scene_projection",
		"session_kbs", "session_shares", "session_provenance", "harness_checks", "blackboard_entries",
		"mcp_session_tokens", "agent_permission_requests", "agent_permission_allowlist",
		"agent_ask_user_requests", "scene_asset_imports", "memories", "saved_queries",
		"provider_rate_limit_events", "model_usage_hourly", "function_call_audit",
		"credential_usage_grants", "bot_automation_runs", "bot_workflow_runs", "bots",
	}
	for _, t := range afterTables {
		ok, err := migTableExists(ctx, tx, driver, t)
		if err != nil {
			return err
		}
		c := report.Tables[t]
		if ok {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&c.After); err != nil {
				return err
			}
		}
		report.Tables[t] = c
	}
	return nil
}

func mapWorkspaceStatus(status string, isArchived int64) string {
	if isArchived == 1 {
		return "archived"
	}
	switch status {
	case "created":
		return "queued"
	case "running":
		return "running"
	case "needs_review":
		return "needs_review"
	case "attention":
		return "attention"
	case "completed":
		return "done"
	case "paused":
		return "waiting_human"
	case "deleting":
		return ""
	default:
		return "queued"
	}
}

func newSessionFromWorkspace(w *legacyWorkspace) newSessionRow {
	cli := w.CliType
	if cli == "" {
		cli = "claude"
	}
	cs := w.CodexSandboxMode
	if cs == "" {
		cs = "danger-full-access"
	}
	ca := w.CodexApprovalPolicy
	if ca == "" {
		ca = "never"
	}
	mcp := w.McpServers
	if mcp == "" {
		mcp = "[]"
	}
	agStatus := w.AgentStatus
	if !agStatus.Valid {
		agStatus = sql.NullString{String: "idle", Valid: true}
	}
	rtStatus := w.SessionStatus
	if !rtStatus.Valid {
		rtStatus = sql.NullString{String: "idle", Valid: true}
	}
	return newSessionRow{
		OwnerType:             w.OwnerType,
		OwnerID:               w.OwnerID,
		Title:                 w.Name,
		Path:                  w.Path,
		Source:                "user",
		IsTemporary:           w.IsTemporary,
		IsStudio:              w.IsStudio,
		CliType:               cli,
		CodexSandboxMode:      cs,
		CodexApprovalPolicy:   ca,
		McpServers:            mcp,
		StrictMcpConfig:       w.StrictMcpConfig,
		Language:              w.Language,
		EnvProviderID:         w.EnvProviderID,
		EnvProviderGroup:      w.EnvProviderGroup,
		ActiveEnvProviderName: w.ActiveEnvProviderName,
		CreatedBy:             w.CreatedBy,
		CurrentSessionUserID:  w.CurrentSessionUserID,
		AgentPid:              w.AgentPid,
		AgentStatus:           agStatus,
		AgentSessionID:        w.SessionID,
		AgentRuntimeStatus:    rtStatus,
		Metadata:              "{}",
		LastActivityAt:        w.UpdatedAt,
		ArchivedAt:            w.ArchivedAt,
		CreatedAt:             w.CreatedAt,
		UpdatedAt:             w.UpdatedAt,
	}
}

func parseTaskMetadata(raw string) (map[string]any, string) {
	meta := map[string]any{}
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && trimmed != "null" {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && obj != nil {
			meta = obj
		}
	}
	contract := ""
	if tc, ok := meta["task_contract"]; ok && tc != nil {
		if b, err := json.Marshal(tc); err == nil {
			contract = string(b)
		}
		delete(meta, "task_contract")
	}
	return meta, contract
}

func buildTaskSessionRow(t legacyBotTask, sessionID int64, w *legacyWorkspace, orphan bool, issues map[int64]*legacyIssueInfo, report *sessionUnificationReport) (*newSessionRow, error) {
	meta, contract := parseTaskMetadata(t.Metadata)

	kind := t.TaskType
	if kind != "terminal" {
		kind = "agent"
	}
	status := t.Status
	switch status {
	case "queued", "running", "waiting_human", "blocked", "done", "failed", "cancelled", "archived":
	default:
		status = "queued"
	}

	var wsMapped string
	wsExists := w != nil
	if wsExists {
		wsMapped = mapWorkspaceStatus(w.Status, w.IsArchived)
		if w.IsArchived == 1 {
			status = "archived"
		}
		if status == "archived" {
			if status == "" {
				status = "archived"
			}
		}
	}
	if t.Status == "archived" || (wsExists && w.IsArchived == 1) {
		status = "archived"
	}
	if orphan {
		switch status {
		case "queued", "running", "waiting_human", "blocked":
			status = "attention"
		}
		meta["migration_note"] = "orphan_task_no_workspace"
		report.OrphanTasks++
		report.addDropped("orphan_tasks", t.ID)
	}
	if wsExists && wsMapped != "" && wsMapped != status {
		report.StatusConflicts++
		meta["migrated_workspace_status"] = w.Status
	}

	projectID := t.ProjectID
	if !projectID.Valid && t.IssueID.Valid {
		if issue, ok := issues[t.IssueID.Int64]; ok && issue.ProjectID > 0 {
			projectID = sql.NullInt64{Int64: issue.ProjectID, Valid: true}
		}
	}
	goal := ""
	if t.IssueID.Valid {
		if issue, ok := issues[t.IssueID.Int64]; ok {
			goal = issue.GoalCondition
		}
	}
	if strings.TrimSpace(goal) == "" {
		var tcObj map[string]any
		if contract != "" && json.Unmarshal([]byte(contract), &tcObj) == nil {
			if g, ok := tcObj["goal"].(string); ok {
				goal = g
			}
		}
	}

	row := newSessionRow{
		ID:             sessionID,
		OwnerType:      t.OwnerType,
		OwnerID:        t.OwnerID,
		Kind:           kind,
		ProjectID:      projectID,
		BotID:          sql.NullInt64{Int64: t.BotID, Valid: true},
		Title:          strings.TrimSpace(t.Title),
		GoalCondition:  goal,
		ContractJSON:   contract,
		Status:         status,
		Source:         t.Source,
		SourceRef:      t.SourceRef,
		AutoStart:      t.AutoStart,
		WorkspaceOwned: t.WorkspaceOwned,
		IsTemporary:    0,
		IsStudio:       0,
		CliType:        "claude",
		CodexSandboxMode:     "danger-full-access",
		CodexApprovalPolicy:  "never",
		McpServers:     "[]",
		StrictMcpConfig: 0,
		Language:       "",
		Metadata:       "{}",
		LastActivityAt: t.LastActivityAt,
		ArchivedAt:     t.ArchivedAt,
		CreatedAt:      t.CreatedAt,
		UpdatedAt:      t.UpdatedAt,
		CreatedBy:      t.CreatedBy,
	}
	if row.Source == "" {
		row.Source = "user"
	}
	switch row.Source {
	case "user", "bot", "automation", "im":
	default:
		row.Source = "user"
	}
	if wsExists {
		wsRow := newSessionFromWorkspace(w)
		if row.Title == "" {
			row.Title = w.Name
		}
		row.Path = w.Path
		row.IsTemporary = w.IsTemporary
		row.IsStudio = w.IsStudio
		row.CliType = wsRow.CliType
		row.CodexSandboxMode = wsRow.CodexSandboxMode
		row.CodexApprovalPolicy = wsRow.CodexApprovalPolicy
		row.McpServers = wsRow.McpServers
		row.StrictMcpConfig = w.StrictMcpConfig
		row.Language = w.Language
		row.EnvProviderID = w.EnvProviderID
		row.EnvProviderGroup = w.EnvProviderGroup
		row.ActiveEnvProviderName = w.ActiveEnvProviderName
		if !row.CreatedBy.Valid {
			row.CreatedBy = w.CreatedBy
		}
		row.CurrentSessionUserID = w.CurrentSessionUserID
		row.AgentPid = w.AgentPid
		row.AgentStatus = wsRow.AgentStatus
		row.AgentSessionID = w.SessionID
		row.AgentRuntimeStatus = wsRow.AgentRuntimeStatus
		if status == "archived" && !row.ArchivedAt.Valid {
			row.ArchivedAt = w.ArchivedAt
		}
	} else {
		row.AgentStatus = sql.NullString{String: "idle", Valid: true}
		row.AgentRuntimeStatus = sql.NullString{String: "idle", Valid: true}
		row.Path = ""
	}
	if row.Metadata == "" {
		row.Metadata = "{}"
	}
	if b, err := json.Marshal(meta); err == nil {
		row.Metadata = string(b)
	}
	return &row, nil
}

// ---- legacy readers ----

func readLegacyWorkspaces(ctx context.Context, tx migTx, driver string) ([]legacyWorkspace, error) {
	cols, err := migTableColumns(ctx, tx, driver, "workspaces")
	if err != nil {
		return nil, err
	}
	col := func(name, def string) string {
		if cols[name] {
			return name
		}
		return def
	}
	q := `SELECT id, ` + col("issue_id", "NULL") + `, ` + col("name", "''") + `, ` + col("path", "''") + `, ` +
		col("status", "'created'") + `, ` + col("agent_pid", "NULL") + `, ` + col("agent_status", "'idle'") + `, ` +
		col("session_id", "NULL") + `, ` + col("session_status", "'idle'") + `, ` + col("owner_type", "'user'") + `, ` +
		col("owner_id", "0") + `, ` + col("current_session_user_id", "NULL") + `, ` + col("created_by", "NULL") + `, ` +
		col("created_at", "CURRENT_TIMESTAMP") + `, ` + col("updated_at", "CURRENT_TIMESTAMP") + `, ` +
		col("is_temporary", "0") + `, ` + col("is_archived", "0") + `, ` + col("archived_at", "NULL") + `, ` +
		col("mcp_servers", "'[]'") + `, ` + col("cli_type", "'claude'") + `, ` + col("codex_sandbox_mode", "'danger-full-access'") + `, ` +
		col("codex_approval_policy", "'never'") + `, ` + col("is_studio", "0") + `, ` + col("strict_mcp_config", "0") + `, ` +
		col("language", "''") + `, ` + col("env_provider_id", "NULL") + `, ` + col("env_provider_group", "''") + `, ` +
		col("active_env_provider_name", "''") + `
		FROM workspaces ORDER BY id`
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}
	defer rows.Close()
	var out []legacyWorkspace
	for rows.Next() {
		var w legacyWorkspace
		if err := rows.Scan(&w.ID, &w.IssueID, &w.Name, &w.Path, &w.Status, &w.AgentPid, &w.AgentStatus,
			&w.SessionID, &w.SessionStatus, &w.OwnerType, &w.OwnerID, &w.CurrentSessionUserID, &w.CreatedBy,
			&w.CreatedAt, &w.UpdatedAt, &w.IsTemporary, &w.IsArchived, &w.ArchivedAt, &w.McpServers, &w.CliType,
			&w.CodexSandboxMode, &w.CodexApprovalPolicy, &w.IsStudio, &w.StrictMcpConfig, &w.Language,
			&w.EnvProviderID, &w.EnvProviderGroup, &w.ActiveEnvProviderName); err != nil {
			return nil, fmt.Errorf("scan workspace: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func readLegacyBots(ctx context.Context, tx migTx, driver string) ([]legacyBotInfo, error) {
	ok, err := migTableExists(ctx, tx, driver, "bots")
	if err != nil || !ok {
		return nil, err
	}
	cols, err := migTableColumns(ctx, tx, driver, "bots")
	if err != nil {
		return nil, err
	}
	if !cols["main_workspace_id"] {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, main_workspace_id FROM bots ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legacyBotInfo
	for rows.Next() {
		var b legacyBotInfo
		if err := rows.Scan(&b.ID, &b.MainSessionID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func readLegacyIssues(ctx context.Context, tx migTx, driver string) (map[int64]*legacyIssueInfo, error) {
	out := map[int64]*legacyIssueInfo{}
	hasIssues, err := migTableExists(ctx, tx, driver, "issues")
	if err != nil || !hasIssues {
		return out, err
	}
	hasColumns, err := migTableExists(ctx, tx, driver, "columns")
	if err != nil || !hasColumns {
		return out, err
	}
	icols, err := migTableColumns(ctx, tx, driver, "issues")
	if err != nil {
		return nil, err
	}
	col := func(name, def string) string {
		if icols[name] {
			return "i." + name
		}
		return def
	}
	q := `SELECT i.id, i.title, COALESCE(` + col("goal_condition", "''") + `, ''),
		` + col("parent_issue_id", "NULL") + `, c.project_id, ` + col("created_by", "NULL") + `
		FROM issues i JOIN columns c ON c.id = i.column_id`
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read issues: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var info legacyIssueInfo
		var goal sql.NullString
		if err := rows.Scan(&info.ID, &info.Title, &goal, &info.ParentIssueID, &info.ProjectID, &info.CreatedBy); err != nil {
			return nil, fmt.Errorf("scan issue: %w", err)
		}
		info.GoalCondition = goal.String
		out[info.ID] = &info
	}
	return out, rows.Err()
}

func readLegacyBotTasks(ctx context.Context, tx migTx, driver string) ([]legacyBotTask, error) {
	ok, err := migTableExists(ctx, tx, driver, "bot_tasks")
	if err != nil || !ok {
		return nil, err
	}
	cols, err := migTableColumns(ctx, tx, driver, "bot_tasks")
	if err != nil {
		return nil, err
	}
	col := func(name, def string) string {
		if cols[name] {
			return name
		}
		return def
	}
	// Databases predating task scheduling have neither of these columns.
	// Keep existing values when present; older tasks must not auto-start.
	rows, err := tx.QueryContext(ctx, `SELECT id, bot_id, owner_type, owner_id, project_id, issue_id, workspace_id,
		workspace_owned, task_type, title, status, source, source_ref, created_by, bot_run_id,
		last_activity_at, archived_at, `+col("auto_start", "0")+`, `+col("parent_task_id", "NULL")+`, metadata, created_at, updated_at
		FROM bot_tasks ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("read bot_tasks: %w", err)
	}
	defer rows.Close()
	var out []legacyBotTask
	for rows.Next() {
		var t legacyBotTask
		if err := rows.Scan(&t.ID, &t.BotID, &t.OwnerType, &t.OwnerID, &t.ProjectID, &t.IssueID, &t.WorkspaceID,
			&t.WorkspaceOwned, &t.TaskType, &t.Title, &t.Status, &t.Source, &t.SourceRef, &t.CreatedBy,
			&t.BotRunID, &t.LastActivityAt, &t.ArchivedAt, &t.AutoStart, &t.ParentTaskID, &t.Metadata,
			&t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan bot_task: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---- schema introspection ----

func migTableExists(ctx context.Context, tx migTx, driver, table string) (bool, error) {
	var n int64
	var err error
	if driver == "postgres" {
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = ?`, table).Scan(&n)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n)
	}
	return n > 0, err
}

func migTableColumns(ctx context.Context, tx migTx, driver, table string) (map[string]bool, error) {
	cols := map[string]bool{}
	if driver == "postgres" {
		rows, err := tx.QueryContext(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = ?
			ORDER BY ordinal_position`, table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			cols[name] = true
		}
		return cols, rows.Err()
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// ---- child tables ----

type simpleCopySpec struct {
	Old        string
	New        string
	SessionCol string
	ColMap     map[string]string
}

func migrateSessionChildTables(ctx context.Context, tx migTx, driver string, report *sessionUnificationReport) error {
	// (1) workspace-dimension tables whose shape is identical modulo
	// workspace_id -> session_id (and a few column renames).
	specs := []simpleCopySpec{
		{Old: "worktrees", New: "session_worktrees", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_local_runner", New: "session_local_runner", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "comments", New: "session_comments", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "issue_checkpoints", New: "session_checkpoints", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_env", New: "session_env", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_costs", New: "session_costs", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id", "agent_session_id": "session_id"}},
		{Old: "workspace_stats", New: "session_stats", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_token_hourly", New: "session_token_hourly", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "session_state", New: "session_agent_state", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id", "agent_session_id": "session_id"}},
		{Old: "workspace_tasks", New: "session_agent_tasks", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "pinned_messages", New: "session_pinned_messages", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_queue", New: "session_queue", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_schedules", New: "session_schedules", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "schedule_runs", New: "session_schedule_runs", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_pins", New: "session_pins", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_scene_layers", New: "session_scene_layers", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_scene_projection", New: "session_scene_projection", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_kbs", New: "session_kbs", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "workspace_shares", New: "session_shares", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "bot_workspace_provenance", New: "session_provenance", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id"}},
		{Old: "agent_messages", New: "session_messages", SessionCol: "workspace_id", ColMap: map[string]string{"session_id": "workspace_id", "agent_id": "workspace_agent_id"}},
	}
	for _, sp := range specs {
		n, err := copyRenamedSimple(ctx, tx, driver, sp)
		if err != nil {
			return fmt.Errorf("copy %s -> %s: %w", sp.Old, sp.New, err)
		}
		if sp.Old != "workspaces" {
			report.Tables["old:"+sp.Old] = sessionTableCount{Before: n}
		}
	}

	// (2) task-keyed tables: bot_runs -> session_runs, bot_task_messages ->
	// session_events, bot_automation_runs / bot_workflow_runs session_id.
	runSpecs := []struct {
		Old, New string
		Exprs    map[string]string
		Filter   string
		Join     string
	}{
		{
			Old: "bot_runs", New: "session_runs",
			Exprs: map[string]string{
				"session_id": "(SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = o.task_id)",
			},
		},
		{
			Old: "bot_automation_runs", New: "bot_automation_runs",
			Exprs: map[string]string{
				"session_id": "(SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = o.task_id)",
			},
		},
		{
			Old: "bot_workflow_runs", New: "bot_workflow_runs",
			Exprs: map[string]string{
				"session_id": "(SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = o.task_id)",
			},
		},
		{
			Old: "bot_task_messages", New: "session_events",
			Exprs: map[string]string{
				"session_id":  "m.session_id",
				"run_id":      "o.task_run_id",
				"sender_role": "CASE o.sender_role WHEN 'main' THEN 'parent' WHEN 'task' THEN 'session' ELSE o.sender_role END",
			},
			Join:   "JOIN session_mig_map m ON m.old_task_id = o.task_id",
			Filter: "m.session_id IN (SELECT id FROM sessions)",
		},
	}
	for _, sp := range runSpecs {
		if sp.Old == sp.New {
			// Retained table: handled below via SQLite rebuild / PG ALTER.
			continue
		}
		n, err := copyTableWithExprs(ctx, tx, driver, sp.Old, sp.New, sp.Exprs, sp.Filter, sp.Join)
		if err != nil {
			return fmt.Errorf("copy %s -> %s: %w", sp.Old, sp.New, err)
		}
		report.Tables["old:"+sp.Old] = sessionTableCount{Before: n}
	}

	// (3) bot_task_dependencies -> session_dependencies (mapped both ends,
	// cycle/self edges dropped).
	if err := copyBotTaskDependencies(ctx, tx, driver, report); err != nil {
		return err
	}

	// (4) retained tables with renamed columns (and bots drops main_workspace_id).
	if err := migrateRetainedSessionTables(ctx, tx, driver, report); err != nil {
		return err
	}
	return nil
}

func copyRenamedSimple(ctx context.Context, tx migTx, driver string, sp simpleCopySpec) (int64, error) {
	oldExists, err := migTableExists(ctx, tx, driver, sp.Old)
	if err != nil {
		return 0, err
	}
	if !oldExists {
		return 0, nil
	}
	oldCols, err := migTableColumns(ctx, tx, driver, sp.Old)
	if err != nil {
		return 0, err
	}
	newCols, err := migTableColumns(ctx, tx, driver, sp.New)
	if err != nil {
		return 0, err
	}
	// Preserve schema column order for the INSERT list.
	newOrder, err := migTableColumnOrder(ctx, tx, driver, sp.New)
	if err != nil {
		return 0, err
	}
	var targets, exprs []string
	for _, nc := range newOrder {
		if !newCols[nc] {
			continue
		}
		src := nc
		if mapped, ok := sp.ColMap[nc]; ok {
			src = mapped
		}
		if !oldCols[src] {
			continue
		}
		targets = append(targets, nc)
		exprs = append(exprs, "o."+src)
	}
	if len(targets) == 0 {
		return 0, nil
	}
	where := ""
	if sp.SessionCol != "" && oldCols[sp.SessionCol] {
		where = " WHERE o." + sp.SessionCol + " IN (SELECT id FROM sessions)"
	}
	qsql := `INSERT INTO ` + sp.New + ` (` + strings.Join(targets, ", ") + `) SELECT ` +
		strings.Join(exprs, ", ") + ` FROM ` + sp.Old + ` o` + where
	res, err := tx.ExecContext(ctx, qsql)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func migTableColumnOrder(ctx context.Context, tx migTx, driver, table string) ([]string, error) {
	var out []string
	if driver == "postgres" {
		rows, err := tx.QueryContext(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = ANY(current_schemas(false)) AND table_name = ?
			ORDER BY ordinal_position`, table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			out = append(out, name)
		}
		return out, rows.Err()
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func copyTableWithExprs(ctx context.Context, tx migTx, driver, oldTable, newTable string, exprs map[string]string, filter, join string) (int64, error) {
	oldExists, err := migTableExists(ctx, tx, driver, oldTable)
	if err != nil {
		return 0, err
	}
	if !oldExists {
		return 0, nil
	}
	oldCols, err := migTableColumns(ctx, tx, driver, oldTable)
	if err != nil {
		return 0, err
	}
	newOrder, err := migTableColumnOrder(ctx, tx, driver, newTable)
	if err != nil {
		return 0, err
	}
	var targets, selectExprs []string
	for _, nc := range newOrder {
		if e, ok := exprs[nc]; ok {
			targets = append(targets, nc)
			selectExprs = append(selectExprs, e)
			continue
		}
		if oldCols[nc] {
			targets = append(targets, nc)
			selectExprs = append(selectExprs, "o."+nc)
		}
	}
	if len(targets) == 0 {
		return 0, nil
	}
	qsql := `INSERT INTO ` + newTable + ` (` + strings.Join(targets, ", ") + `) SELECT ` +
		strings.Join(selectExprs, ", ") + ` FROM ` + oldTable + ` o ` + join
	if filter != "" {
		qsql += ` WHERE ` + filter
	}
	res, err := tx.ExecContext(ctx, qsql)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func copyBotTaskDependencies(ctx context.Context, tx migTx, driver string, report *sessionUnificationReport) error {
	ok, err := migTableExists(ctx, tx, driver, "bot_task_dependencies")
	if err != nil || !ok {
		return err
	}
	// Load mapping.
	mapping := map[int64]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT old_task_id, session_id FROM session_mig_map`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var oldID, sid int64
		if err := rows.Scan(&oldID, &sid); err != nil {
			rows.Close()
			return err
		}
		mapping[oldID] = sid
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Determine kept sessions.
	sessions := map[int64]bool{}
	srows, err := tx.QueryContext(ctx, `SELECT id FROM sessions`)
	if err != nil {
		return err
	}
	for srows.Next() {
		var id int64
		if err := srows.Scan(&id); err != nil {
			srows.Close()
			return err
		}
		sessions[id] = true
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return err
	}

	type dep struct {
		ID, BotID, OwnerID, SessionID, DependsOn int64
		OwnerType, OnFailure, CreatedBy        string
		CreatedAt                              time.Time
	}
	drows, err := tx.QueryContext(ctx, `SELECT id, bot_id, owner_type, owner_id, task_id, depends_on_task_id,
		on_failure, created_by, created_at FROM bot_task_dependencies ORDER BY id`)
	if err != nil {
		return err
	}
	var deps []dep
	for drows.Next() {
		var d dep
		if err := drows.Scan(&d.ID, &d.BotID, &d.OwnerType, &d.OwnerID, &d.SessionID, &d.DependsOn, &d.OnFailure, &d.CreatedBy, &d.CreatedAt); err != nil {
			drows.Close()
			return err
		}
		deps = append(deps, d)
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return err
	}

	// Cycle detection over accepted edges (session -> depends_on).
	adj := map[int64]map[int64]bool{}
	reaches := func(from, to int64) bool {
		seen := map[int64]bool{}
		stack := []int64{from}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if cur == to {
				return true
			}
			if seen[cur] {
				continue
			}
			seen[cur] = true
			for nxt := range adj[cur] {
				stack = append(stack, nxt)
			}
		}
		return false
	}
	for _, d := range deps {
		sid, ok1 := mapping[d.SessionID]
		depID, ok2 := mapping[d.DependsOn]
		if !ok1 || !ok2 || !sessions[sid] || !sessions[depID] || sid == depID || reaches(depID, sid) {
			report.BrokenDependenciesDropped++
			report.addDropped("broken_dependencies", d.ID)
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_dependencies
			(id, bot_id, owner_type, owner_id, session_id, depends_on_session_id, on_failure, created_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.BotID, d.OwnerType, d.OwnerID, sid, depID, d.OnFailure, d.CreatedBy, d.CreatedAt); err != nil {
			return fmt.Errorf("insert session dependency %d: %w", d.ID, err)
		}
		if adj[sid] == nil {
			adj[sid] = map[int64]bool{}
		}
		adj[sid][depID] = true
	}
	return nil
}

type retainedSpec struct {
	Name    string
	Map     map[string]string // new col -> old col
	Exprs   map[string]string // new col -> SQL expr referencing o
	Filter  string
	FK      string // ON DELETE action when old FK to workspaces is replaced ("" = no FK)
	NullFK  bool   // nullable session FK: dangling values -> NULL instead of row filter
}

func migrateRetainedSessionTables(ctx context.Context, tx migTx, driver string, report *sessionUnificationReport) error {
	specs := []retainedSpec{
		{Name: "bots"},
		{Name: "memories", Map: map[string]string{"session_id": "workspace_id"}, FK: "SET NULL", NullFK: true},
		{Name: "saved_queries", Map: map[string]string{"session_id": "workspace_id"}, FK: "SET NULL", NullFK: true},
		{Name: "provider_rate_limit_events", Map: map[string]string{"session_id": "workspace_id"}, FK: "SET NULL", NullFK: true},
		{Name: "model_usage_hourly", Map: map[string]string{"session_id": "workspace_id"}},
		{Name: "function_call_audit", Map: map[string]string{"session_id": "workspace_id"}},
		{Name: "credential_usage_grants", Exprs: map[string]string{
			"scope_type": "CASE WHEN o.scope_type = 'workspace' THEN 'session' ELSE o.scope_type END",
		}},
		{Name: "harness_checks", Map: map[string]string{"session_id": "workspace_id"}, FK: "CASCADE"},
		{Name: "blackboard_entries", Map: map[string]string{"session_id": "workspace_id"}, FK: "CASCADE"},
		{Name: "mcp_session_tokens", Map: map[string]string{"session_id": "workspace_id"}, FK: "CASCADE"},
		{Name: "agent_permission_requests", Map: map[string]string{"session_id": "workspace_id", "agent_session_id": "session_id"}, FK: "CASCADE"},
		{Name: "agent_permission_allowlist", Map: map[string]string{"session_id": "workspace_id"}, FK: "CASCADE"},
		{Name: "agent_ask_user_requests", Map: map[string]string{"session_id": "workspace_id", "agent_session_id": "session_id"}, FK: "CASCADE"},
		{Name: "scene_asset_imports", Map: map[string]string{"session_id": "workspace_id"}, FK: "CASCADE"},
		{Name: "bot_automation_runs", Exprs: map[string]string{
			"session_id": "(SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = o.task_id)",
		}, FK: "SET NULL", NullFK: true},
		{Name: "bot_workflow_runs", Exprs: map[string]string{
			"session_id": "(SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = o.task_id)",
		}, FK: "SET NULL", NullFK: true},
	}
	for _, sp := range specs {
		exists, err := migTableExists(ctx, tx, driver, sp.Name)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if driver == "postgres" {
			if err := migrateRetainedPG(ctx, tx, sp); err != nil {
				return fmt.Errorf("retained pg %s: %w", sp.Name, err)
			}
		} else {
			if err := migrateRetainedSQLite(ctx, tx, sp); err != nil {
				return fmt.Errorf("retained sqlite %s: %w", sp.Name, err)
			}
		}
	}
	return nil
}

func migrateRetainedSQLite(ctx context.Context, tx migTx, sp retainedSpec) error {
	oldCols, err := migTableColumns(ctx, tx, "sqlite", sp.Name)
	if err != nil {
		return err
	}
	ddl, ok := extractSchemaCreateTable(Schema, sp.Name)
	if !ok {
		return fmt.Errorf("final DDL for %s not found in schema.sql", sp.Name)
	}
	temp := sp.Name + "__session_unification_new"
	if sp.Name == "bots" {
		// SQLite validates cross-table trigger bodies when a referenced table
		// is dropped/renamed; drop the audit triggers and recreate them after.
		for _, trg := range []string{"trg_bot_audit_events_no_update", "trg_bot_audit_events_no_delete"} {
			if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS `+trg); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+temp); err != nil {
		return err
	}
	createSQL := strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS "+sp.Name, "CREATE TABLE "+temp, 1)
	if _, err := tx.ExecContext(ctx, createSQL); err != nil {
		return fmt.Errorf("create temp %s: %w", temp, err)
	}
	newOrder, err := migTableColumnOrder(ctx, tx, "sqlite", temp)
	if err != nil {
		return err
	}
	// Build copy query.
	targets, selectExprs, filter := retainedCopyParts(oldCols, newOrder, sp)
	if len(targets) > 0 {
		qsql := fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s o", temp, strings.Join(targets, ", "), strings.Join(selectExprs, ", "), sp.Name)
		if filter != "" {
			qsql += " WHERE " + filter
		}
		if _, err := tx.ExecContext(ctx, qsql); err != nil {
			return fmt.Errorf("copy %s: %w", sp.Name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE `+sp.Name); err != nil {
		return fmt.Errorf("drop old %s: %w", sp.Name, err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+temp+` RENAME TO `+sp.Name); err != nil {
		return fmt.Errorf("rename %s: %w", sp.Name, err)
	}
	if sp.Name == "bots" {
		for _, trg := range []string{"trg_bot_audit_events_no_update", "trg_bot_audit_events_no_delete"} {
			if ddl := extractSchemaTrigger(Schema, trg); ddl != "" {
				if _, err := tx.ExecContext(ctx, ddl); err != nil {
					return fmt.Errorf("recreate trigger %s: %w", trg, err)
				}
			}
		}
	}
	return nil
}

func extractSchemaTrigger(schema, trigger string) string {
	re := regexp.MustCompile(`(?s)CREATE TRIGGER IF NOT EXISTS ` + regexp.QuoteMeta(trigger) + `.*?\nEND;`)
	m := re.FindString(schema)
	if m == "" {
		re = regexp.MustCompile(`(?s)CREATE TRIGGER IF NOT EXISTS ` + regexp.QuoteMeta(trigger) + `.*?END;`)
		m = re.FindString(schema)
	}
	return m
}

func retainedCopyParts(oldCols map[string]bool, newOrder []string, sp retainedSpec) (targets, exprs []string, filter string) {
	for _, nc := range newOrder {
		if e, ok := sp.Exprs[nc]; ok {
			targets = append(targets, nc)
			exprs = append(exprs, e)
			continue
		}
		src := nc
		if mapped, ok := sp.Map[nc]; ok {
			src = mapped
		}
		if !oldCols[src] {
			continue
		}
		targets = append(targets, nc)
		expr := "o." + src
		if nc == "session_id" && sp.NullFK {
			expr = fmt.Sprintf("CASE WHEN o.%s IN (SELECT id FROM sessions) THEN o.%s ELSE NULL END", src, src)
		}
		exprs = append(exprs, expr)
	}
	if sp.FK != "" && !sp.NullFK {
		// Row-scoped FK: drop child rows whose old workspace/session was dropped.
		// Exprs-based tables (automation runs) only keep rows whose mapped
		// session exists (or NULL when nullable).
		if sp.Exprs != nil && sp.Exprs["session_id"] != "" {
			filter = "(" + sp.Exprs["session_id"] + ") IS NULL OR (" + sp.Exprs["session_id"] + ") IN (SELECT id FROM sessions)"
		} else {
			src := "workspace_id"
			if mapped, ok := sp.Map["session_id"]; ok {
				src = mapped
			} else if sp.Name == "agent_permission_requests" || sp.Name == "agent_ask_user_requests" {
				src = "workspace_id"
			}
			filter = fmt.Sprintf("o.%s IN (SELECT id FROM sessions)", src)
		}
	}
	return
}

func extractSchemaCreateTable(schema, table string) (string, bool) {
	re := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS ` + regexp.QuoteMeta(table) + ` \(.*?\n\);`)
	m := re.FindString(schema)
	if m == "" {
		return "", false
	}
	return m, true
}

func migrateRetainedPG(ctx context.Context, tx migTx, sp retainedSpec) error {
	cols, err := migTableColumns(ctx, tx, "postgres", sp.Name)
	if err != nil {
		return err
	}
	// Rename columns (conflict tables rename old CLI session_id first).
	if sp.Name == "agent_permission_requests" || sp.Name == "agent_ask_user_requests" {
		if cols["session_id"] && !cols["agent_session_id"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+sp.Name+` RENAME COLUMN session_id TO agent_session_id`); err != nil {
				return err
			}
			cols["agent_session_id"] = true
			delete(cols, "session_id")
		}
	}
	for newCol, oldCol := range sp.Map {
		if cols[oldCol] && !cols[newCol] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+sp.Name+` RENAME COLUMN `+oldCol+` TO `+newCol); err != nil {
				return err
			}
			cols[newCol] = true
			delete(cols, oldCol)
		}
	}
	if sp.Name == "bots" {
		if cols["main_workspace_id"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE bots DROP COLUMN main_workspace_id`); err != nil {
				return err
			}
		}
	}
	if sp.Name == "credential_usage_grants" {
		if _, err := tx.ExecContext(ctx, `UPDATE credential_usage_grants SET scope_type = 'session' WHERE scope_type = 'workspace'`); err != nil {
			return err
		}
		_, _ = tx.ExecContext(ctx, `ALTER TABLE credential_usage_grants DROP CONSTRAINT IF EXISTS credential_usage_grants_scope_type_check`)
		if _, err := tx.ExecContext(ctx, `ALTER TABLE credential_usage_grants ADD CONSTRAINT credential_usage_grants_scope_type_check CHECK (scope_type IN ('project','session'))`); err != nil {
			return err
		}
	}
	if sp.Exprs != nil {
		if e := sp.Exprs["session_id"]; e != "" {
			// automation runs / workflow runs: task_id renamed to session_id already
			// via Map? Those specs use Exprs only; rename happens below.
		}
	}
	if sp.Name == "bot_automation_runs" || sp.Name == "bot_workflow_runs" {
		if cols["task_id"] && !cols["session_id"] {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+sp.Name+` RENAME COLUMN task_id TO session_id`); err != nil {
				return err
			}
			cols["session_id"] = true
			delete(cols, "task_id")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+sp.Name+` SET session_id = (SELECT m.session_id FROM session_mig_map m WHERE m.old_task_id = `+sp.Name+`.session_id) WHERE session_id IS NOT NULL`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+sp.Name+` SET session_id = NULL WHERE session_id IS NOT NULL AND session_id NOT IN (SELECT id FROM sessions)`); err != nil {
			return err
		}
	}
	if sp.FK != "" {
		// Handle dangling values (nullable -> NULL, cascade -> delete).
		if sp.NullFK {
			if _, err := tx.ExecContext(ctx, `UPDATE `+sp.Name+` SET session_id = NULL WHERE session_id IS NOT NULL AND session_id NOT IN (SELECT id FROM sessions)`); err != nil {
				return err
			}
		} else if sp.Name != "bot_automation_runs" && sp.Name != "bot_workflow_runs" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+sp.Name+` WHERE session_id NOT IN (SELECT id FROM sessions)`); err != nil {
				return err
			}
		}
		if err := pgReplaceWorkspacesFK(ctx, tx, sp.Name, sp.FK); err != nil {
			return err
		}
	}
	return nil
}

func pgReplaceWorkspacesFK(ctx context.Context, tx migTx, table, onDelete string) error {
	// Drop any FK on `table.session_id` that references workspaces or bot_tasks.
	rows, err := tx.QueryContext(ctx, `SELECT con.conname FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_class frel ON frel.oid = con.confrelid
		WHERE con.contype = 'f'
		  AND rel.relnamespace = ANY(current_schemas(false)::regnamespace[])
		  AND rel.relname = ?
		  AND frel.relname IN ('workspaces', 'bot_tasks')`, table)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range names {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` DROP CONSTRAINT `+n); err != nil {
			return err
		}
	}
	// Also drop a legacy auto-named FK if a previous partial run left it.
	_, _ = tx.ExecContext(ctx, `ALTER TABLE `+table+` DROP CONSTRAINT IF EXISTS `+table+`_session_id_fkey`)
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s ADD CONSTRAINT %s_session_id_fkey
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE %s`, table, table, onDelete))
	return err
}

func dropLegacySessionTables(ctx context.Context, tx migTx, driver string) error {
	order := []string{
		"bot_task_messages", "bot_task_dependencies", "bot_tasks", "bot_runs",
		"schedule_runs", "worktrees", "workspace_local_runner", "comments", "workspace_env",
		"agent_messages", "workspace_costs", "workspace_stats", "workspace_token_hourly",
		"session_state", "workspace_tasks", "pinned_messages", "workspace_queue",
		"workspace_schedules", "workspace_pins", "workspace_scene_layers",
		"workspace_scene_projection", "workspace_kbs", "workspace_shares",
		"bot_workspace_provenance",
		// C-class + D-class deleted
		"issue_checkpoints", "issue_exec_events", "issue_checklists", "issue_comments", "issue_activities",
		"issue_route_visits", "issue_labels", "issue_assignees", "column_gate_specs",
		"task_briefs", "completion_profiles", "completion_settings", "intake_decisions",
		"intake_events", "intake_policy_versions", "intake_rules", "intake_settings",
		"intake_project_state", "intake_daily_usage", "email_source_poll_state",
		"github_source_poll_state", "github_thread_bindings", "github_reply_deliveries",
		"workspace_start_queue", "external_user_identities", "external_write_prefs",
		"labels", "issues", "columns",
		"workspaces",
	}
	suffix := ""
	if driver == "postgres" {
		// Legacy tables reference each other (e.g. bot_tasks <-> bot_runs); the
		// new session_* tables never reference them, so CASCADE is safe here.
		suffix = " CASCADE"
	}
	for _, t := range order {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+t+suffix); err != nil {
			return fmt.Errorf("drop legacy table %s: %w", t, err)
		}
	}
	return nil
}

func stripProjectBlueprintColumns(ctx context.Context, tx migTx) (int, error) {
	ok, err := migTableExists(ctx, tx, migDriverFromTx(tx), "project_blueprints")
	if err != nil || !ok {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, content FROM project_blueprints`)
	if err != nil {
		return 0, err
	}
	type bp struct {
		id      int64
		content string
	}
	var list []bp
	for rows.Next() {
		var b bp
		if err := rows.Scan(&b.id, &b.content); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	cleaned := 0
	for _, b := range list {
		var obj map[string]any
		if err := json.Unmarshal([]byte(b.content), &obj); err != nil {
			continue
		}
		if _, has := obj["columns"]; !has {
			continue
		}
		delete(obj, "columns")
		out, err := json.Marshal(obj)
		if err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE project_blueprints SET content = ? WHERE id = ?`, string(out), b.id); err != nil {
			return 0, err
		}
		cleaned++
	}
	return cleaned, nil
}

// migDriverFromTx returns the active Driver (the migration only runs one driver
// per process; tests mutate store.Driver explicitly).
func migDriverFromTx(_ migTx) string {
	if Driver == "" {
		return "sqlite"
	}
	return Driver
}

func resetSessionSequences(ctx context.Context, tx migTx, driver string) error {
	autoIncTables := []string{
		"sessions", "session_worktrees", "session_comments", "session_env", "session_costs",
		"session_agent_state", "session_agent_tasks", "session_pinned_messages", "session_queue",
		"session_schedules", "session_schedule_runs", "session_pins", "session_scene_layers",
		"session_kbs", "session_shares", "session_runs", "session_events", "session_dependencies", "session_checkpoints",
	}
	if driver == "postgres" {
		for _, t := range autoIncTables {
			var seq sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT pg_get_serial_sequence(?, 'id')`, t).Scan(&seq); err != nil {
				return err
			}
			if !seq.Valid || seq.String == "" {
				continue
			}
			var maxID int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+t).Scan(&maxID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `SELECT setval(CAST(? AS regclass), ?, ?)`, seq.String, max(maxID, 1), maxID > 0); err != nil {
				return err
			}
		}
		return nil
	}
	// SQLite: keep sqlite_sequence in sync for explicit-id inserts.
	for _, t := range autoIncTables {
		var maxID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+t).Scan(&maxID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sqlite_sequence WHERE name = ?`, t); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)`, t, maxID); err != nil {
			return err
		}
	}
	return nil
}

func validateSessionUnification(ctx context.Context, tx migTx) error {
	checks := []struct {
		name string
		q    string
	}{
		{"sessions with neither project nor bot", `SELECT COUNT(*) FROM sessions WHERE project_id IS NULL AND bot_id IS NULL`},
		{"main sessions with invalid shape", `SELECT COUNT(*) FROM sessions WHERE kind = 'main' AND (bot_id IS NULL OR project_id IS NOT NULL)`},
		{"bots with duplicate main sessions", `SELECT COUNT(*) FROM (SELECT bot_id FROM sessions WHERE kind = 'main' GROUP BY bot_id HAVING COUNT(*) > 1) t`},
		{"sessions with unlinked bot+project ACL", `SELECT COUNT(*) FROM sessions s WHERE s.bot_id IS NOT NULL AND s.project_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM bot_projects bp WHERE bp.bot_id = s.bot_id AND bp.project_id = s.project_id)`},
	}
	for _, c := range checks {
		var n int64
		if err := tx.QueryRowContext(ctx, c.q).Scan(&n); err != nil {
			return fmt.Errorf("validate %s: %w", c.name, err)
		}
		if n != 0 {
			return fmt.Errorf("session unification validation failed: %s = %d", c.name, n)
		}
	}
	return nil
}

func ensureSessionUnificationIndexesDB(db *sql.DB) error {
	ctx := context.Background()
	wtx, err := Wrap(db).BeginTx(ctx, nil)
	if err != nil {
		// SQLite sql.Open can't use Wrap? Wrap works for any *sql.DB.
		return err
	}
	if err := ensureSessionUnificationIndexesTx(ctx, wtx); err != nil {
		_ = wtx.Rollback()
		return err
	}
	return wtx.Commit()
}

func ensureSessionUnificationIndexesTx(ctx context.Context, tx migTx) error {
	driver := Driver
	if driver == "" {
		driver = "sqlite"
	}
	drops := []string{
		`DROP INDEX IF EXISTS idx_harness_checks_workspace`,
		`DROP INDEX IF EXISTS idx_harness_checks_run`,
		`DROP INDEX IF EXISTS idx_blackboard_workspace`,
		`DROP INDEX IF EXISTS idx_memories_workspace`,
		`DROP INDEX IF EXISTS idx_mcp_session_workspace`,
		`DROP INDEX IF EXISTS idx_apr_workspace_status`,
		`DROP INDEX IF EXISTS idx_apa_workspace_tool`,
		`DROP INDEX IF EXISTS uq_apa_ws_tool_kind_value`,
		`DROP INDEX IF EXISTS idx_aaur_workspace_status`,
		`DROP INDEX IF EXISTS idx_scene_asset_imports_ws`,
	}
	for _, s := range drops {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("session index drop %q: %w", s, err)
		}
	}
	creates := []struct{ table, stmt string }{
		{"harness_checks", `CREATE INDEX IF NOT EXISTS idx_harness_checks_session ON harness_checks(session_id, created_at DESC)`},
		{"blackboard_entries", `CREATE INDEX IF NOT EXISTS idx_blackboard_session ON blackboard_entries(session_id)`},
		{"memories", `CREATE INDEX IF NOT EXISTS idx_memories_session ON memories(session_id)`},
		{"mcp_session_tokens", `CREATE INDEX IF NOT EXISTS idx_mcp_session_tokens_session ON mcp_session_tokens(session_id)`},
		{"agent_permission_requests", `CREATE INDEX IF NOT EXISTS idx_apr_session_status ON agent_permission_requests(session_id, status)`},
		{"agent_permission_allowlist", `CREATE INDEX IF NOT EXISTS idx_apa_session_tool ON agent_permission_allowlist(session_id, tool_name)`},
		{"agent_permission_allowlist", `CREATE UNIQUE INDEX IF NOT EXISTS uq_apa_session_tool_kind_value ON agent_permission_allowlist(session_id, tool_name, matcher_kind, matcher_value)`},
		{"agent_ask_user_requests", `CREATE INDEX IF NOT EXISTS idx_aaur_session_status ON agent_ask_user_requests(session_id, status)`},
		{"scene_asset_imports", `CREATE INDEX IF NOT EXISTS idx_scene_asset_imports_session ON scene_asset_imports(session_id)`},
	}
	for _, c := range creates {
		ok, err := migTableExists(ctx, tx, driver, c.table)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, c.stmt); err != nil {
			return fmt.Errorf("session index %q: %w", c.stmt, err)
		}
	}
	return nil
}
