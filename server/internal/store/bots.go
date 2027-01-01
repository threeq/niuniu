package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Bot is the canonical read model over the bots table. MainSessionID is
// computed from sessions (kind='main' AND bot_id=?), replacing the removed
// bots.main_workspace_id column (design section 2.2 / 2.3).
type Bot struct {
	ID                     int64          `json:"id"`
	OwnerType              string         `json:"owner_type"`
	OwnerID                int64          `json:"owner_id"`
	Name                   string         `json:"name"`
	Description            string         `json:"description"`
	Avatar                 string         `json:"avatar"`
	DefaultProjectID       sql.NullInt64  `json:"default_project_id"`
	Status                 string         `json:"status"`
	Settings               string         `json:"settings"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
	MainSessionID          sql.NullInt64  `json:"main_session_id"`
	MainSessionStatus      sql.NullString `json:"main_session_status"`
	MainSessionAgentStatus sql.NullString `json:"main_session_agent_status"`
}

const botColumns = `b.id, b.owner_type, b.owner_id, b.name, b.description, b.avatar,
	b.default_project_id, b.status, b.settings, b.created_at, b.updated_at,
	(SELECT s.id FROM sessions s WHERE s.bot_id = b.id AND s.kind = 'main' LIMIT 1) AS main_session_id,
	(SELECT s.status FROM sessions s WHERE s.bot_id = b.id AND s.kind = 'main' LIMIT 1) AS main_session_status,
	(SELECT s.agent_status FROM sessions s WHERE s.bot_id = b.id AND s.kind = 'main' LIMIT 1) AS main_session_agent_status`

func scanBot(row rowScanner) (Bot, error) {
	var b Bot
	err := row.Scan(&b.ID, &b.OwnerType, &b.OwnerID, &b.Name, &b.Description, &b.Avatar,
		&b.DefaultProjectID, &b.Status, &b.Settings, &b.CreatedAt, &b.UpdatedAt, &b.MainSessionID,
		&b.MainSessionStatus, &b.MainSessionAgentStatus)
	return b, err
}

func scanBots(rows *sql.Rows) ([]Bot, error) {
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

type CreateBotParams struct {
	OwnerType        string        `json:"owner_type"`
	OwnerID          int64         `json:"owner_id"`
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	Avatar           string        `json:"avatar"`
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	Status           string        `json:"status"`
	Settings         string        `json:"settings"`
}

func (q *Queries) CreateBot(ctx context.Context, arg CreateBotParams) (Bot, error) {
	var id int64
	err := q.db.QueryRowContext(ctx, `INSERT INTO bots
		(owner_type, owner_id, name, description, avatar, default_project_id, status, settings)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		arg.OwnerType, arg.OwnerID, arg.Name, arg.Description, arg.Avatar,
		arg.DefaultProjectID, arg.Status, arg.Settings).Scan(&id)
	if err != nil {
		return Bot{}, err
	}
	return q.GetBot(ctx, id)
}

func (q *Queries) GetBot(ctx context.Context, id int64) (Bot, error) {
	return scanBot(q.db.QueryRowContext(ctx, `SELECT `+botColumns+` FROM bots b WHERE b.id = ?`, id))
}

type GetBotForOwnerParams struct {
	ID        int64  `json:"id"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) GetBotForOwner(ctx context.Context, arg GetBotForOwnerParams) (Bot, error) {
	return scanBot(q.db.QueryRowContext(ctx,
		`SELECT `+botColumns+` FROM bots b WHERE b.id = ? AND b.owner_type = ? AND b.owner_id = ?`,
		arg.ID, arg.OwnerType, arg.OwnerID))
}

// GetBotByMainSession returns the Bot that owns the given main session.
func (q *Queries) GetBotByMainSession(ctx context.Context, mainSessionID int64) (Bot, error) {
	return scanBot(q.db.QueryRowContext(ctx,
		`SELECT `+botColumns+` FROM bots b
		 JOIN sessions s ON s.bot_id = b.id AND s.kind = 'main'
		 WHERE s.id = ? LIMIT 1`, mainSessionID))
}

// GetBotBySession returns the Bot a session belongs to (main or task session).
func (q *Queries) GetBotBySession(ctx context.Context, sessionID int64) (Bot, error) {
	return scanBot(q.db.QueryRowContext(ctx,
		`SELECT `+botColumns+` FROM bots b
		 JOIN sessions s ON s.bot_id = b.id
		 WHERE s.id = ? LIMIT 1`, sessionID))
}

type ListBotsByOwnerParams struct {
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

func (q *Queries) ListBotsByOwner(ctx context.Context, arg ListBotsByOwnerParams) ([]Bot, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT `+botColumns+` FROM bots b WHERE b.owner_type = ? AND b.owner_id = ?
		 ORDER BY b.created_at DESC, b.id DESC`, arg.OwnerType, arg.OwnerID)
	if err != nil {
		return nil, err
	}
	return scanBots(rows)
}

type ListBotsByOwnerAndStatusParams struct {
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
	Status    string `json:"status"`
}

func (q *Queries) ListBotsByOwnerAndStatus(ctx context.Context, arg ListBotsByOwnerAndStatusParams) ([]Bot, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT `+botColumns+` FROM bots b WHERE b.owner_type = ? AND b.owner_id = ? AND b.status = ?
		 ORDER BY b.created_at DESC, b.id DESC`, arg.OwnerType, arg.OwnerID, arg.Status)
	if err != nil {
		return nil, err
	}
	return scanBots(rows)
}

type UpdateBotParams struct {
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	Avatar           string        `json:"avatar"`
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	Status           string        `json:"status"`
	Settings         string        `json:"settings"`
	ID               int64         `json:"id"`
}

func (q *Queries) UpdateBot(ctx context.Context, arg UpdateBotParams) (Bot, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE bots SET
		name = ?, description = ?, avatar = ?, default_project_id = ?, status = ?, settings = ?,
		updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		arg.Name, arg.Description, arg.Avatar, arg.DefaultProjectID, arg.Status, arg.Settings, arg.ID); err != nil {
		return Bot{}, err
	}
	return q.GetBot(ctx, arg.ID)
}

type UpdateBotStatusParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

func (q *Queries) UpdateBotStatus(ctx context.Context, arg UpdateBotStatusParams) (Bot, error) {
	if _, err := q.db.ExecContext(ctx,
		`UPDATE bots SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.Status, arg.ID); err != nil {
		return Bot{}, err
	}
	return q.GetBot(ctx, arg.ID)
}

type UpdateBotDefaultProjectParams struct {
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	ID               int64         `json:"id"`
}

func (q *Queries) UpdateBotDefaultProject(ctx context.Context, arg UpdateBotDefaultProjectParams) (Bot, error) {
	if _, err := q.db.ExecContext(ctx,
		`UPDATE bots SET default_project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		arg.DefaultProjectID, arg.ID); err != nil {
		return Bot{}, err
	}
	return q.GetBot(ctx, arg.ID)
}

func (q *Queries) DeleteBot(ctx context.Context, id int64) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM bots WHERE id = ?`, id)
	return err
}

type UpsertBotProjectParams struct {
	BotID     int64  `json:"bot_id"`
	ProjectID int64  `json:"project_id"`
	IsDefault int64  `json:"is_default"`
	Role      string `json:"role"`
}

func (q *Queries) UpsertBotProject(ctx context.Context, arg UpsertBotProjectParams) (BotProject, error) {
	return scanBotProject(q.db.QueryRowContext(ctx, `INSERT INTO bot_projects (bot_id, project_id, is_default, role)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(bot_id, project_id) DO UPDATE SET is_default = excluded.is_default, role = excluded.role
		RETURNING bot_id, project_id, is_default, role, created_at`,
		arg.BotID, arg.ProjectID, arg.IsDefault, arg.Role))
}

type GetBotProjectParams struct {
	BotID     int64 `json:"bot_id"`
	ProjectID int64 `json:"project_id"`
}

func (q *Queries) GetBotProject(ctx context.Context, arg GetBotProjectParams) (BotProject, error) {
	return scanBotProject(q.db.QueryRowContext(ctx,
		`SELECT bot_id, project_id, is_default, role, created_at FROM bot_projects WHERE bot_id = ? AND project_id = ?`,
		arg.BotID, arg.ProjectID))
}

func scanBotProject(row rowScanner) (BotProject, error) {
	var p BotProject
	err := row.Scan(&p.BotID, &p.ProjectID, &p.IsDefault, &p.Role, &p.CreatedAt)
	return p, err
}

type ListBotProjectsRow struct {
	BotID              int64     `json:"bot_id"`
	ProjectID          int64     `json:"project_id"`
	IsDefault          int64     `json:"is_default"`
	Role               string    `json:"role"`
	CreatedAt          time.Time `json:"created_at"`
	ProjectName        string    `json:"project_name"`
	ProjectDescription string    `json:"project_description"`
	ProjectStatus      string    `json:"project_status"`
}

func (q *Queries) ListBotProjects(ctx context.Context, botID int64) ([]ListBotProjectsRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT bp.bot_id, bp.project_id, bp.is_default, bp.role, bp.created_at,
		p.name AS project_name, COALESCE(p.description, '') AS project_description, COALESCE(p.status, 'active') AS project_status
		FROM bot_projects bp JOIN projects p ON p.id = bp.project_id
		WHERE bp.bot_id = ?
		ORDER BY bp.is_default DESC, bp.created_at ASC, bp.project_id ASC`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListBotProjectsRow{}
	for rows.Next() {
		var r ListBotProjectsRow
		if err := rows.Scan(&r.BotID, &r.ProjectID, &r.IsDefault, &r.Role, &r.CreatedAt,
			&r.ProjectName, &r.ProjectDescription, &r.ProjectStatus); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ListBotProjectsByProject(ctx context.Context, projectID int64) ([]BotProject, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT bot_id, project_id, is_default, role, created_at FROM bot_projects WHERE project_id = ? ORDER BY created_at ASC, bot_id ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BotProject{}
	for rows.Next() {
		p, err := scanBotProject(rows)
		if err != nil {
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
	_, err := q.db.ExecContext(ctx, `UPDATE bot_projects SET is_default = 1 WHERE bot_id = ? AND project_id = ?`,
		arg.BotID, arg.ProjectID)
	return err
}

// Robot helper to keep strings import used if future queries append filters.
var _ = strings.TrimSpace

// GetBotByAnySession returns the Bot owning a session (main or task session).
func (q *Queries) GetBotByAnySession(ctx context.Context, sessionID int64) (Bot, error) {
	bot, err := q.GetBotByMainSession(ctx, sessionID)
	if err == nil {
		return bot, nil
	}
	if err != sql.ErrNoRows {
		return Bot{}, err
	}
	return q.GetBotBySession(ctx, sessionID)
}
