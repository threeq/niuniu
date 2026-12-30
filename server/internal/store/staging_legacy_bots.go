package store

// STAGING (session-unification Phase 1): legacy Bot / BotTask / BotRun query
// surface backed by the new `bots` + `sessions` + `session_runs` tables.
// BotTask is the old task projection of a `sessions` row; BotTask.ID and
// BotTask.WorkspaceID are the same session id. Delete in Phase 2/3.

import (
	"context"
	"database/sql"
	"time"
)

const legacyBotColumns = `b.id, b.owner_type, b.owner_id, b.name, b.description, b.avatar,
	b.default_project_id,
	(SELECT s.id FROM sessions s WHERE s.bot_id = b.id AND s.kind = 'main' LIMIT 1) AS main_workspace_id,
	b.status, b.settings, b.created_at, b.updated_at`

func scanLegacyBot(row rowScanner) (Bot, error) {
	var b Bot
	err := row.Scan(&b.ID, &b.OwnerType, &b.OwnerID, &b.Name, &b.Description, &b.Avatar,
		&b.DefaultProjectID, &b.MainWorkspaceID, &b.Status, &b.Settings, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

func (q *Queries) getLegacyBot(ctx context.Context, id int64) (Bot, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b WHERE b.id = ?`, id)
	return scanLegacyBot(row)
}

func (q *Queries) setLegacyBotMain(ctx context.Context, botID int64, ws sql.NullInt64) error {
	if ws.Valid {
		if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET kind = 'agent' WHERE bot_id = ? AND kind = 'main' AND id <> ?`, botID, ws.Int64); err != nil {
			return err
		}
		if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET kind = 'main', bot_id = ?, project_id = NULL WHERE id = ?`, botID, ws.Int64); err != nil {
			return err
		}
		return nil
	}
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET kind = 'agent' WHERE bot_id = ? AND kind = 'main'`, botID)
	return err
}

type CreateBotParams struct {
	OwnerType        string        `json:"owner_type"`
	OwnerID          int64         `json:"owner_id"`
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	Avatar           string        `json:"avatar"`
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	MainWorkspaceID  sql.NullInt64 `json:"main_workspace_id"`
	Status           string        `json:"status"`
	Settings         string        `json:"settings"`
}

func (q *Queries) CreateBot(ctx context.Context, arg CreateBotParams) (Bot, error) {
	const qsql = `INSERT INTO bots (owner_type, owner_id, name, description, avatar, default_project_id, status, settings)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`
	var id int64
	if err := q.db.QueryRowContext(ctx, qsql,
		arg.OwnerType, arg.OwnerID, arg.Name, arg.Description, arg.Avatar,
		arg.DefaultProjectID, arg.Status, arg.Settings,
	).Scan(&id); err != nil {
		return Bot{}, err
	}
	if arg.MainWorkspaceID.Valid {
		if err := q.setLegacyBotMain(ctx, id, arg.MainWorkspaceID); err != nil {
			return Bot{}, err
		}
	}
	return q.getLegacyBot(ctx, id)
}

func (q *Queries) GetBot(ctx context.Context, id int64) (Bot, error) {
	return q.getLegacyBot(ctx, id)
}

type GetBotForOwnerParams struct {
	ID        int64  `json:"id"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) GetBotForOwner(ctx context.Context, arg GetBotForOwnerParams) (Bot, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b WHERE b.id = ? AND b.owner_type = ? AND b.owner_id = ?`, arg.ID, arg.OwnerType, arg.OwnerID)
	return scanLegacyBot(row)
}

func (q *Queries) GetBotByMainWorkspace(ctx context.Context, mainWorkspaceID sql.NullInt64) (Bot, error) {
	if !mainWorkspaceID.Valid {
		return Bot{}, sql.ErrNoRows
	}
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b
		WHERE EXISTS (SELECT 1 FROM sessions s WHERE s.id = ? AND s.bot_id = b.id AND s.kind = 'main') LIMIT 1`, mainWorkspaceID.Int64)
	return scanLegacyBot(row)
}

func (q *Queries) GetBotByTaskWorkspace(ctx context.Context, taskWorkspaceID sql.NullInt64) (Bot, error) {
	if !taskWorkspaceID.Valid {
		return Bot{}, sql.ErrNoRows
	}
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b
		JOIN sessions s ON s.bot_id = b.id
		WHERE s.id = ? AND s.kind IN ('agent','terminal') LIMIT 1`, taskWorkspaceID.Int64)
	return scanLegacyBot(row)
}

type ListBotsByOwnerParams struct {
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

type ListBotsByOwnerAndStatusParams struct {
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
	Status    string `json:"status"`
}

func (q *Queries) ListBotsByOwner(ctx context.Context, arg ListBotsByOwnerParams) ([]Bot, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b WHERE b.owner_type = ? AND b.owner_id = ? ORDER BY b.created_at DESC, b.id DESC`, arg.OwnerType, arg.OwnerID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBots(rows)
}

func (q *Queries) ListBotsByOwnerAndStatus(ctx context.Context, arg ListBotsByOwnerAndStatusParams) ([]Bot, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotColumns+` FROM bots b WHERE b.owner_type = ? AND b.owner_id = ? AND b.status = ? ORDER BY b.created_at DESC, b.id DESC`, arg.OwnerType, arg.OwnerID, arg.Status)
	if err != nil {
		return nil, err
	}
	return scanLegacyBots(rows)
}

func scanLegacyBots(rows *sql.Rows) ([]Bot, error) {
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		b, err := scanLegacyBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

type UpdateBotParams struct {
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	Avatar           string        `json:"avatar"`
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	MainWorkspaceID  sql.NullInt64 `json:"main_workspace_id"`
	Status           string        `json:"status"`
	Settings         string        `json:"settings"`
	ID               int64         `json:"id"`
}

func (q *Queries) UpdateBot(ctx context.Context, arg UpdateBotParams) (Bot, error) {
	_, err := q.db.ExecContext(ctx, `UPDATE bots SET name = ?, description = ?, avatar = ?, default_project_id = ?,
		status = ?, settings = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		arg.Name, arg.Description, arg.Avatar, arg.DefaultProjectID, arg.Status, arg.Settings, arg.ID)
	if err != nil {
		return Bot{}, err
	}
	if err := q.setLegacyBotMain(ctx, arg.ID, arg.MainWorkspaceID); err != nil {
		return Bot{}, err
	}
	return q.getLegacyBot(ctx, arg.ID)
}

type UpdateBotStatusParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

func (q *Queries) UpdateBotStatus(ctx context.Context, arg UpdateBotStatusParams) (Bot, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE bots SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.Status, arg.ID); err != nil {
		return Bot{}, err
	}
	return q.getLegacyBot(ctx, arg.ID)
}

type UpdateBotDefaultProjectParams struct {
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	ID               int64         `json:"id"`
}

func (q *Queries) UpdateBotDefaultProject(ctx context.Context, arg UpdateBotDefaultProjectParams) (Bot, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE bots SET default_project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.DefaultProjectID, arg.ID); err != nil {
		return Bot{}, err
	}
	return q.getLegacyBot(ctx, arg.ID)
}

type UpdateBotMainWorkspaceParams struct {
	MainWorkspaceID sql.NullInt64 `json:"main_workspace_id"`
	ID              int64         `json:"id"`
}

func (q *Queries) UpdateBotMainWorkspace(ctx context.Context, arg UpdateBotMainWorkspaceParams) (Bot, error) {
	if err := q.setLegacyBotMain(ctx, arg.ID, arg.MainWorkspaceID); err != nil {
		return Bot{}, err
	}
	return q.getLegacyBot(ctx, arg.ID)
}

func (q *Queries) DeleteBot(ctx context.Context, id int64) error {
	// New-model FKs: sessions.bot_id is SET NULL, which would violate the
	// project_id/bot_id CHECK for bot sessions. Delete the bot's sessions first
	// (matching the old cascade semantics for bot-owned tasks).
	if _, err := q.db.ExecContext(ctx, `DELETE FROM sessions WHERE bot_id = ?`, id); err != nil {
		return err
	}
	_, err := q.db.ExecContext(ctx, `DELETE FROM bots WHERE id = ?`, id)
	return err
}

// ---- bot_projects ----

type UpsertBotProjectParams struct {
	BotID     int64  `json:"bot_id"`
	ProjectID int64  `json:"project_id"`
	IsDefault int64  `json:"is_default"`
	Role      string `json:"role"`
}

func (q *Queries) UpsertBotProject(ctx context.Context, arg UpsertBotProjectParams) (BotProject, error) {
	row := q.db.QueryRowContext(ctx, `INSERT INTO bot_projects (bot_id, project_id, is_default, role)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(bot_id, project_id) DO UPDATE SET is_default = excluded.is_default, role = excluded.role
		RETURNING bot_id, project_id, is_default, role, created_at`,
		arg.BotID, arg.ProjectID, arg.IsDefault, arg.Role)
	var p BotProject
	err := row.Scan(&p.BotID, &p.ProjectID, &p.IsDefault, &p.Role, &p.CreatedAt)
	return p, err
}

type GetBotProjectParams struct {
	BotID     int64 `json:"bot_id"`
	ProjectID int64 `json:"project_id"`
}

func (q *Queries) GetBotProject(ctx context.Context, arg GetBotProjectParams) (BotProject, error) {
	row := q.db.QueryRowContext(ctx, `SELECT bot_id, project_id, is_default, role, created_at FROM bot_projects WHERE bot_id = ? AND project_id = ?`, arg.BotID, arg.ProjectID)
	var p BotProject
	err := row.Scan(&p.BotID, &p.ProjectID, &p.IsDefault, &p.Role, &p.CreatedAt)
	return p, err
}

type ListBotProjectsRow struct {
	BotID              int64          `json:"bot_id"`
	ProjectID          int64          `json:"project_id"`
	IsDefault          int64          `json:"is_default"`
	Role               string         `json:"role"`
	CreatedAt          time.Time      `json:"created_at"`
	ProjectName        string         `json:"project_name"`
	ProjectDescription sql.NullString `json:"project_description"`
	ProjectStatus      string         `json:"project_status"`
}

func (q *Queries) ListBotProjects(ctx context.Context, botID int64) ([]ListBotProjectsRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT bp.bot_id, bp.project_id, bp.is_default, bp.role, bp.created_at,
		p.name AS project_name, p.description AS project_description, p.status AS project_status
		FROM bot_projects bp JOIN projects p ON p.id = bp.project_id
		WHERE bp.bot_id = ? ORDER BY bp.is_default DESC, bp.created_at ASC, bp.project_id ASC`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListBotProjectsRow{}
	for rows.Next() {
		var r ListBotProjectsRow
		if err := rows.Scan(&r.BotID, &r.ProjectID, &r.IsDefault, &r.Role, &r.CreatedAt, &r.ProjectName, &r.ProjectDescription, &r.ProjectStatus); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ListBotProjectsByProject(ctx context.Context, projectID int64) ([]BotProject, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT bot_id, project_id, is_default, role, created_at FROM bot_projects WHERE project_id = ? ORDER BY created_at ASC, bot_id ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BotProject{}
	for rows.Next() {
		var p BotProject
		if err := rows.Scan(&p.BotID, &p.ProjectID, &p.IsDefault, &p.Role, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type RemoveBotProjectParams struct {
	BotID     int64 `json:"bot_id"`
	ProjectID int64 `json:"project_id"`
}

func (q *Queries) RemoveBotProject(ctx context.Context, arg RemoveBotProjectParams) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM bot_projects WHERE bot_id = ? AND project_id = ?`, arg.BotID, arg.ProjectID)
	return err
}

func (q *Queries) ClearBotProjectDefaults(ctx context.Context, botID int64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE bot_projects SET is_default = 0 WHERE bot_id = ?`, botID)
	return err
}

type SetBotProjectDefaultParams struct {
	BotID     int64 `json:"bot_id"`
	ProjectID int64 `json:"project_id"`
}

func (q *Queries) SetBotProjectDefault(ctx context.Context, arg SetBotProjectDefaultParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE bot_projects SET is_default = 1 WHERE bot_id = ? AND project_id = ?`, arg.BotID, arg.ProjectID)
	return err
}

// ---- sessions-as-bot-tasks ----

const legacyBotTaskColumns = `s.id, s.bot_id, s.owner_type, s.owner_id, s.project_id,
	NULL AS issue_id, s.id AS workspace_id, s.workspace_owned, s.kind AS task_type,
	s.title, s.status, s.source, s.source_ref, s.created_by, NULL AS bot_run_id,
	s.last_activity_at, s.archived_at, s.auto_start,
	s.parent_session_id AS parent_task_id, s.metadata, s.created_at, s.updated_at`

func scanLegacyBotTask(row rowScanner) (BotTask, error) {
	var t BotTask
	err := row.Scan(
		&t.ID, &t.BotID, &t.OwnerType, &t.OwnerID, &t.ProjectID, &t.IssueID, &t.WorkspaceID,
		&t.WorkspaceOwned, &t.TaskType, &t.Title, &t.Status, &t.Source, &t.SourceRef,
		&t.CreatedBy, &t.BotRunID, &t.LastActivityAt, &t.ArchivedAt, &t.AutoStart,
		&t.ParentTaskID, &t.Metadata, &t.CreatedAt, &t.UpdatedAt,
	)
	return t, err
}

func (q *Queries) fillLegacyBotRunID(ctx context.Context, t *BotTask) {
	var runID int64
	if err2 := q.db.QueryRowContext(ctx, `SELECT id FROM session_runs WHERE session_id = ? ORDER BY id DESC LIMIT 1`, t.ID).Scan(&runID); err2 == nil {
		t.BotRunID = sql.NullInt64{Int64: runID, Valid: true}
	}
}

func (q *Queries) getLegacyBotTask(ctx context.Context, id int64) (BotTask, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.id = ? AND s.bot_id IS NOT NULL AND s.kind IN ('agent','terminal')`, id)
	t, err := scanLegacyBotTask(row)
	if err == nil {
		// sessions has no bot_run_id column; surface the latest linked run on the
		// legacy BotTask shape (staging compatibility).
		var runID int64
		if err2 := q.db.QueryRowContext(ctx, `SELECT id FROM session_runs WHERE session_id = ? ORDER BY id DESC LIMIT 1`, t.ID).Scan(&runID); err2 == nil {
			t.BotRunID = sql.NullInt64{Int64: runID, Valid: true}
		}
	}
	return t, err
}

func scanLegacyBotTasks(rows *sql.Rows) ([]BotTask, error) {
	defer rows.Close()
	out := []BotTask{}
	for rows.Next() {
		t, err := scanLegacyBotTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type CreateBotTaskParams struct {
	BotID          int64         `json:"bot_id"`
	OwnerType      string        `json:"owner_type"`
	OwnerID        int64         `json:"owner_id"`
	ProjectID      sql.NullInt64 `json:"project_id"`
	IssueID        sql.NullInt64 `json:"issue_id"`
	WorkspaceID    sql.NullInt64 `json:"workspace_id"`
	WorkspaceOwned int64         `json:"workspace_owned"`
	TaskType       string        `json:"task_type"`
	Title          string        `json:"title"`
	Status         string        `json:"status"`
	Source         string        `json:"source"`
	SourceRef      string        `json:"source_ref"`
	CreatedBy      sql.NullInt64 `json:"created_by"`
	BotRunID       sql.NullInt64 `json:"bot_run_id"`
	AutoStart      int64         `json:"auto_start"`
	ParentTaskID   sql.NullInt64 `json:"parent_task_id"`
	Metadata       string        `json:"metadata"`
}

func (q *Queries) CreateBotTask(ctx context.Context, arg CreateBotTaskParams) (BotTask, error) {
	kind := arg.TaskType
	if kind == "" {
		kind = "agent"
	}
	meta := arg.Metadata
	if meta == "" {
		meta = "{}"
	}
	if arg.WorkspaceID.Valid {
		// The task workspace was already provisioned as a session row; promote it
		// to a bot task session.
		if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET
			bot_id = ?, owner_type = ?, owner_id = ?, project_id = COALESCE(?, project_id),
			kind = ?, title = ?, status = ?, status_reason = '', source = ?, source_ref = ?,
			created_by = ?, auto_start = ?, parent_session_id = ?, metadata = ?,
			workspace_owned = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
			WHERE id = ?`,
			arg.BotID, arg.OwnerType, arg.OwnerID, arg.ProjectID, kind, arg.Title, arg.Status,
			arg.Source, arg.SourceRef, arg.CreatedBy, arg.AutoStart, arg.ParentTaskID, meta,
			arg.WorkspaceOwned, arg.WorkspaceID.Int64); err != nil {
			return BotTask{}, err
		}
		if arg.BotRunID.Valid {
			_, _ = q.db.ExecContext(ctx, `UPDATE session_runs SET session_id = ? WHERE id = ?`, arg.WorkspaceID.Int64, arg.BotRunID.Int64)
		}
		return q.getLegacyBotTask(ctx, arg.WorkspaceID.Int64)
	}
	var id int64
	err := q.db.QueryRowContext(ctx, `INSERT INTO sessions
		(bot_id, owner_type, owner_id, project_id, kind, title, status, source, source_ref,
		 created_by, auto_start, parent_session_id, metadata, workspace_owned, path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')
		RETURNING id`,
		arg.BotID, arg.OwnerType, arg.OwnerID, arg.ProjectID, kind, arg.Title, arg.Status,
		arg.Source, arg.SourceRef, arg.CreatedBy, arg.AutoStart, arg.ParentTaskID, meta, arg.WorkspaceOwned).Scan(&id)
	if err != nil {
		return BotTask{}, err
	}
	if arg.BotRunID.Valid {
		_, _ = q.db.ExecContext(ctx, `UPDATE session_runs SET session_id = ? WHERE id = ?`, id, arg.BotRunID.Int64)
	}
	return q.getLegacyBotTask(ctx, id)
}

func (q *Queries) GetBotTask(ctx context.Context, id int64) (BotTask, error) {
	return q.getLegacyBotTask(ctx, id)
}

type GetBotTaskForOwnerParams struct {
	ID        int64  `json:"id"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) GetBotTaskForOwner(ctx context.Context, arg GetBotTaskForOwnerParams) (BotTask, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.id = ? AND s.owner_type = ? AND s.owner_id = ? AND s.bot_id IS NOT NULL AND s.kind IN ('agent','terminal')`,
		arg.ID, arg.OwnerType, arg.OwnerID)
	t, err := scanLegacyBotTask(row)
	if err == nil {
		q.fillLegacyBotRunID(ctx, &t)
	}
	return t, err
}

func (q *Queries) GetBotTaskByWorkspace(ctx context.Context, workspaceID sql.NullInt64) (BotTask, error) {
	if !workspaceID.Valid {
		return BotTask{}, sql.ErrNoRows
	}
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.id = ? AND s.bot_id IS NOT NULL AND s.kind IN ('agent','terminal')`, workspaceID.Int64)
	t, err := scanLegacyBotTask(row)
	if err == nil {
		q.fillLegacyBotRunID(ctx, &t)
	}
	return t, err
}

func (q *Queries) ListBotTasksByBot(ctx context.Context, botID int64) ([]BotTask, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.bot_id = ? AND s.kind IN ('agent','terminal')
		ORDER BY s.last_activity_at DESC, s.id DESC`, botID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotTasks(rows)
}

type ListBotTasksByBotForOwnerParams struct {
	BotID     int64  `json:"bot_id"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) ListBotTasksByBotForOwner(ctx context.Context, arg ListBotTasksByBotForOwnerParams) ([]BotTask, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.bot_id = ? AND s.owner_type = ? AND s.owner_id = ? AND s.kind IN ('agent','terminal')
		ORDER BY s.last_activity_at DESC, s.id DESC`, arg.BotID, arg.OwnerType, arg.OwnerID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotTasks(rows)
}

func (q *Queries) ListBotTasksByProject(ctx context.Context, projectID sql.NullInt64) ([]BotTask, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotTaskColumns+` FROM sessions s
		WHERE s.project_id = ? AND s.bot_id IS NOT NULL AND s.kind IN ('agent','terminal')
		ORDER BY s.last_activity_at DESC, s.id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotTasks(rows)
}

type UpdateBotTaskParams struct {
	Title     string        `json:"title"`
	ProjectID sql.NullInt64 `json:"project_id"`
	IssueID   sql.NullInt64 `json:"issue_id"`
	Metadata  string        `json:"metadata"`
	ID        int64         `json:"id"`
}

func (q *Queries) UpdateBotTask(ctx context.Context, arg UpdateBotTaskParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET title = ?, project_id = ?, metadata = ?,
		last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal')`,
		arg.Title, arg.ProjectID, arg.Metadata, arg.ID); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

type UpdateBotTaskStatusParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

func (q *Queries) UpdateBotTaskStatus(ctx context.Context, arg UpdateBotTaskStatusParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal')`, arg.Status, arg.ID); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

type UpdateBotTaskStatusIfActiveParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

func (q *Queries) UpdateBotTaskStatusIfActive(ctx context.Context, arg UpdateBotTaskStatusIfActiveParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal') AND status NOT IN ('cancelled','archived')`,
		arg.Status, arg.ID); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

type UpdateBotTaskStatusIfInParams struct {
	Status   string `json:"status"`
	ID       int64  `json:"id"`
	Status_2 string `json:"status_2"`
	Status_3 string `json:"status_3"`
}

func (q *Queries) UpdateBotTaskStatusIfIn(ctx context.Context, arg UpdateBotTaskStatusIfInParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status IN (?, ?)`, arg.Status, arg.ID, arg.Status_2, arg.Status_3); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

func (q *Queries) ArchiveBotTask(ctx context.Context, id int64) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = 'archived', archived_at = CURRENT_TIMESTAMP,
		last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, id)
}

type RestoreBotTaskParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

func (q *Queries) RestoreBotTask(ctx context.Context, arg RestoreBotTaskParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, archived_at = NULL,
		last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.Status, arg.ID); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

type SetBotTaskWorkspaceParams struct {
	WorkspaceID    sql.NullInt64 `json:"workspace_id"`
	WorkspaceOwned int64         `json:"workspace_owned"`
	ID             int64         `json:"id"`
}

func (q *Queries) SetBotTaskWorkspace(ctx context.Context, arg SetBotTaskWorkspaceParams) (BotTask, error) {
	if !arg.WorkspaceID.Valid || arg.WorkspaceID.Int64 == arg.ID {
		if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET workspace_owned = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.WorkspaceOwned, arg.ID); err != nil {
			return BotTask{}, err
		}
		return q.getLegacyBotTask(ctx, arg.ID)
	}
	// Linking a different workspace row: the unified model has one row per
	// session. Move the task attributes onto the target row and drop the old
	// task row (Phase 2 removes this legacy attach path).
	target := arg.WorkspaceID.Int64
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET
		bot_id = (SELECT bot_id FROM sessions WHERE id = ?),
		owner_type = (SELECT owner_type FROM sessions WHERE id = ?),
		owner_id = (SELECT owner_id FROM sessions WHERE id = ?),
		kind = (SELECT kind FROM sessions WHERE id = ?),
		title = (SELECT title FROM sessions WHERE id = ?),
		status = (SELECT status FROM sessions WHERE id = ?),
		source = (SELECT source FROM sessions WHERE id = ?),
		source_ref = (SELECT source_ref FROM sessions WHERE id = ?),
		metadata = (SELECT metadata FROM sessions WHERE id = ?),
		auto_start = (SELECT auto_start FROM sessions WHERE id = ?),
		parent_session_id = (SELECT parent_session_id FROM sessions WHERE id = ?),
		workspace_owned = ?,
		updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID, arg.ID,
		arg.WorkspaceOwned, target); err != nil {
		return BotTask{}, err
	}
	// Staging limitation: the unified model has one row per session, so the
	// target row becomes the task. Keep the legacy task row too so stale
	// task-id callers keep resolving (Phase 2 replaces this attach path).
	return q.getLegacyBotTask(ctx, target)
}

type SetBotTaskRunParams struct {
	BotRunID sql.NullInt64 `json:"bot_run_id"`
	ID       int64         `json:"id"`
}

func (q *Queries) SetBotTaskRun(ctx context.Context, arg SetBotTaskRunParams) (BotTask, error) {
	if arg.BotRunID.Valid {
		_, _ = q.db.ExecContext(ctx, `UPDATE session_runs SET session_id = ? WHERE id = ?`, arg.ID, arg.BotRunID.Int64)
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

type SetBotTaskAutoStartParams struct {
	AutoStart int64 `json:"auto_start"`
	ID        int64 `json:"id"`
}

func (q *Queries) SetBotTaskAutoStart(ctx context.Context, arg SetBotTaskAutoStartParams) (BotTask, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET auto_start = ?, last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.AutoStart, arg.ID); err != nil {
		return BotTask{}, err
	}
	return q.getLegacyBotTask(ctx, arg.ID)
}

func (q *Queries) TouchBotTask(ctx context.Context, id int64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	return err
}

func (q *Queries) DetachBotRunsFromTask(ctx context.Context, taskID sql.NullInt64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE session_runs SET session_id = NULL, updated_at = CURRENT_TIMESTAMP WHERE session_id = ?`, taskID)
	return err
}

func (q *Queries) DeleteBotTask(ctx context.Context, id int64) error {
	// In the unified schema a bot task and its workspace share one sessions row.
	// For manually linked (not task-owned) workspaces, deleting the task must
	// keep the workspace: detach the task fields instead of deleting the row.
	res, err := q.db.ExecContext(ctx, `UPDATE sessions SET
		bot_id = NULL, title = '', metadata = '{}', status_reason = '',
		parent_session_id = NULL, workspace_owned = 0, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal')
		  AND workspace_owned = 0 AND project_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = q.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND bot_id IS NOT NULL AND kind IN ('agent','terminal')`, id)
	return err
}

// ---- bot_runs -> session_runs (legacy BotRun shape) ----

const legacyBotRunColumns = `r.id, r.bot_id, r.session_id AS task_id, COALESCE(r.project_id, 0) AS project_id,
	r.trigger_type, r.trigger_ref, r.status, r.started_at, r.finished_at,
	r.input_summary, r.output_summary, r.error, r.cost_usd,
	r.input_tokens, r.output_tokens, r.cache_creation_tokens, r.cache_read_tokens,
	r.asset_version_digest, r.trace_id, r.created_at, r.updated_at`

func scanLegacyBotRun(row rowScanner) (BotRun, error) {
	var r BotRun
	err := row.Scan(
		&r.ID, &r.BotID, &r.TaskID, &r.ProjectID, &r.TriggerType, &r.TriggerRef, &r.Status,
		&r.StartedAt, &r.FinishedAt, &r.InputSummary, &r.OutputSummary, &r.Error, &r.CostUsd,
		&r.InputTokens, &r.OutputTokens, &r.CacheCreationTokens, &r.CacheReadTokens,
		&r.AssetVersionDigest, &r.TraceID, &r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

func (q *Queries) getLegacyBotRun(ctx context.Context, id int64) (BotRun, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotRunColumns+` FROM session_runs r WHERE r.id = ?`, id)
	return scanLegacyBotRun(row)
}

type CreateBotRunParams struct {
	BotID              int64         `json:"bot_id"`
	TaskID             sql.NullInt64 `json:"task_id"`
	ProjectID          int64         `json:"project_id"`
	TriggerType        string        `json:"trigger_type"`
	TriggerRef         string        `json:"trigger_ref"`
	Status             string        `json:"status"`
	InputSummary       string        `json:"input_summary"`
	AssetVersionDigest string        `json:"asset_version_digest"`
	TraceID            string        `json:"trace_id"`
}

func (q *Queries) CreateBotRun(ctx context.Context, arg CreateBotRunParams) (BotRun, error) {
	var id int64
	err := q.db.QueryRowContext(ctx, `INSERT INTO session_runs
		(bot_id, session_id, project_id, trigger_type, trigger_ref, status, input_summary, asset_version_digest, trace_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		arg.BotID, arg.TaskID, arg.ProjectID, arg.TriggerType, arg.TriggerRef, arg.Status,
		arg.InputSummary, arg.AssetVersionDigest, arg.TraceID).Scan(&id)
	if err != nil {
		return BotRun{}, err
	}
	return q.getLegacyBotRun(ctx, id)
}

func (q *Queries) GetBotRun(ctx context.Context, id int64) (BotRun, error) {
	return q.getLegacyBotRun(ctx, id)
}

type GetBotRunForOwnerParams struct {
	ID        int64  `json:"id"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) GetBotRunForOwner(ctx context.Context, arg GetBotRunForOwnerParams) (BotRun, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyBotRunColumns+` FROM session_runs r
		JOIN bots b ON b.id = r.bot_id
		WHERE r.id = ? AND b.owner_type = ? AND b.owner_id = ?`, arg.ID, arg.OwnerType, arg.OwnerID)
	return scanLegacyBotRun(row)
}

func (q *Queries) ListBotRunsByBot(ctx context.Context, botID int64) ([]BotRun, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotRunColumns+` FROM session_runs r WHERE r.bot_id = ? ORDER BY r.created_at DESC, r.id DESC`, botID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotRuns(rows)
}

type ListBotRunsByBotAndTaskParams struct {
	BotID  int64         `json:"bot_id"`
	TaskID sql.NullInt64 `json:"task_id"`
}

func (q *Queries) ListBotRunsByBotAndTask(ctx context.Context, arg ListBotRunsByBotAndTaskParams) ([]BotRun, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotRunColumns+` FROM session_runs r
		WHERE r.bot_id = ? AND r.session_id = ? ORDER BY r.created_at DESC, r.id DESC`, arg.BotID, arg.TaskID)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotRuns(rows)
}

type ListBotRunsByBotAndStatusParams struct {
	BotID  int64  `json:"bot_id"`
	Status string `json:"status"`
}

func (q *Queries) ListBotRunsByBotAndStatus(ctx context.Context, arg ListBotRunsByBotAndStatusParams) ([]BotRun, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyBotRunColumns+` FROM session_runs r
		WHERE r.bot_id = ? AND r.status = ? ORDER BY r.created_at DESC, r.id DESC`, arg.BotID, arg.Status)
	if err != nil {
		return nil, err
	}
	return scanLegacyBotRuns(rows)
}

func scanLegacyBotRuns(rows *sql.Rows) ([]BotRun, error) {
	defer rows.Close()
	out := []BotRun{}
	for rows.Next() {
		r, err := scanLegacyBotRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) StartBotRun(ctx context.Context, id int64) (BotRun, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE session_runs SET status = 'running',
		started_at = COALESCE(started_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id); err != nil {
		return BotRun{}, err
	}
	return q.getLegacyBotRun(ctx, id)
}

type FinishBotRunParams struct {
	Status              string  `json:"status"`
	OutputSummary       string  `json:"output_summary"`
	Error               string  `json:"error"`
	CostUsd             float64 `json:"cost_usd"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	ID                  int64   `json:"id"`
}

func (q *Queries) FinishBotRun(ctx context.Context, arg FinishBotRunParams) (BotRun, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE session_runs SET status = ?, finished_at = CURRENT_TIMESTAMP,
		started_at = COALESCE(started_at, CURRENT_TIMESTAMP), output_summary = ?, error = ?, cost_usd = ?,
		input_tokens = ?, output_tokens = ?, cache_creation_tokens = ?, cache_read_tokens = ?,
		updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		arg.Status, arg.OutputSummary, arg.Error, arg.CostUsd, arg.InputTokens, arg.OutputTokens,
		arg.CacheCreationTokens, arg.CacheReadTokens, arg.ID); err != nil {
		return BotRun{}, err
	}
	return q.getLegacyBotRun(ctx, arg.ID)
}

type FinishActiveBotRunParams struct {
	Status              string  `json:"status"`
	OutputSummary       string  `json:"output_summary"`
	Error               string  `json:"error"`
	CostUsd             float64 `json:"cost_usd"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	ID                  int64   `json:"id"`
}

func (q *Queries) FinishActiveBotRun(ctx context.Context, arg FinishActiveBotRunParams) (BotRun, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE session_runs SET status = ?, finished_at = CURRENT_TIMESTAMP,
		started_at = COALESCE(started_at, CURRENT_TIMESTAMP), output_summary = ?, error = ?, cost_usd = ?,
		input_tokens = ?, output_tokens = ?, cache_creation_tokens = ?, cache_read_tokens = ?,
		updated_at = CURRENT_TIMESTAMP WHERE id = ? AND status NOT IN ('done','failed','cancelled')`,
		arg.Status, arg.OutputSummary, arg.Error, arg.CostUsd, arg.InputTokens, arg.OutputTokens,
		arg.CacheCreationTokens, arg.CacheReadTokens, arg.ID); err != nil {
		return BotRun{}, err
	}
	return q.getLegacyBotRun(ctx, arg.ID)
}

type UpdateBotRunParams struct {
	Status        string  `json:"status"`
	OutputSummary string  `json:"output_summary"`
	Error         string  `json:"error"`
	CostUsd       float64 `json:"cost_usd"`
	InputTokens   int64   `json:"input_tokens"`
	OutputTokens  int64   `json:"output_tokens"`
	ID            int64   `json:"id"`
}

func (q *Queries) UpdateBotRun(ctx context.Context, arg UpdateBotRunParams) (BotRun, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE session_runs SET status = ?, output_summary = ?, error = ?, cost_usd = ?,
		input_tokens = ?, output_tokens = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		arg.Status, arg.OutputSummary, arg.Error, arg.CostUsd, arg.InputTokens, arg.OutputTokens, arg.ID); err != nil {
		return BotRun{}, err
	}
	return q.getLegacyBotRun(ctx, arg.ID)
}
