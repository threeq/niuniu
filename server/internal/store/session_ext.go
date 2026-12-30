package store

import (
	"context"
	"database/sql"
)

// Canonical Session helper queries used by the Phase 2 session services.

// GetSessionCliType returns the session's cli_type.
func (q *Queries) GetSessionCliType(ctx context.Context, id int64) (string, error) {
	var cli string
	err := q.db.QueryRowContext(ctx, `SELECT cli_type FROM sessions WHERE id = ?`, id).Scan(&cli)
	return cli, err
}

// GetSessionProjectIDValue returns the session's project id or an error when the
// session has no project (unbound Bot task / main conversation) or is missing.
func (q *Queries) GetSessionProjectIDValue(ctx context.Context, id int64) (int64, error) {
	var pid int64
	err := q.db.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE id = ? AND project_id IS NOT NULL`, id).Scan(&pid)
	return pid, err
}

// GetSessionAlertableUserIDs returns the distinct creator(s) of a session so
// attention notifications can be addressed.
func (q *Queries) GetSessionAlertableUserIDs(ctx context.Context, sessionID int64) ([]sql.NullInt64, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT created_by AS user_id FROM sessions WHERE id = ? AND created_by IS NOT NULL`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sql.NullInt64{}
	for rows.Next() {
		var v sql.NullInt64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListArchivedSessionsWithMeta returns archived sessions with their project name.
type ListArchivedSessionsWithMetaRow struct {
	Session
	ProjectName string `json:"project_name"`
}

func (q *Queries) ListArchivedSessionsWithMeta(ctx context.Context) ([]ListArchivedSessionsWithMetaRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT s.*, COALESCE(p.name, '') AS project_name
		FROM sessions s LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.status = 'archived' ORDER BY s.archived_at DESC, s.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListArchivedSessionsWithMetaRow{}
	for rows.Next() {
		var r ListArchivedSessionsWithMetaRow
		if err := rows.Scan(
			&r.ID, &r.OwnerType, &r.OwnerID, &r.Kind, &r.ProjectID, &r.BotID,
			&r.ParentSessionID, &r.Title, &r.GoalCondition, &r.ContractJson,
			&r.Status, &r.StatusReason, &r.Source, &r.SourceRef, &r.AutoStart,
			&r.WorkspaceOwned, &r.Path, &r.IsTemporary, &r.IsStudio, &r.CliType,
			&r.CodexSandboxMode, &r.CodexApprovalPolicy, &r.McpServers,
			&r.StrictMcpConfig, &r.Language, &r.EnvProviderID, &r.EnvProviderGroup,
			&r.ActiveEnvProviderName, &r.CreatedBy, &r.CurrentSessionUserID,
			&r.AgentPid, &r.AgentStatus, &r.AgentSessionID, &r.AgentRuntimeStatus,
			&r.Metadata, &r.LastActivityAt, &r.ArchivedAt, &r.CreatedAt,
			&r.UpdatedAt, &r.ProjectName,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateSessionStatusIfActive transitions a session status unless it is already
// cancelled or archived (late agent outcomes must not overwrite a stop/archive).
func (q *Queries) UpdateSessionStatusIfActive(ctx context.Context, id int64, status string) (Session, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions
		SET status = ?, status_reason = '', last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status NOT IN ('cancelled', 'archived')`, status, id); err != nil {
		return Session{}, err
	}
	return q.GetSession(ctx, id)
}

// AdoptSessionAsTaskParams promotes an existing session row (typically the
// freshly provisioned task workspace) into a Bot task session.
type AdoptSessionAsTaskParams struct {
	ID              int64
	BotID           int64
	OwnerType       string
	OwnerID         int64
	ProjectID       sql.NullInt64
	Kind            string
	Title           string
	GoalCondition   string
	ContractJson    string
	Status          string
	Source          string
	SourceRef       string
	CreatedBy       sql.NullInt64
	AutoStart       int64
	ParentSessionID sql.NullInt64
	Metadata        string
	WorkspaceOwned  int64
}

func (q *Queries) AdoptSessionAsTask(ctx context.Context, arg AdoptSessionAsTaskParams) (Session, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET
		bot_id = ?, owner_type = ?, owner_id = ?, project_id = ?,
		kind = ?, title = ?, goal_condition = ?, contract_json = ?,
		status = ?, status_reason = '', source = ?, source_ref = ?,
		created_by = ?, auto_start = ?, parent_session_id = ?, metadata = ?,
		workspace_owned = ?, archived_at = NULL,
		last_activity_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		arg.BotID, arg.OwnerType, arg.OwnerID, arg.ProjectID,
		arg.Kind, arg.Title, arg.GoalCondition, arg.ContractJson,
		arg.Status, arg.Source, arg.SourceRef,
		arg.CreatedBy, arg.AutoStart, arg.ParentSessionID, arg.Metadata,
		arg.WorkspaceOwned, arg.ID); err != nil {
		return Session{}, err
	}
	return q.GetSession(ctx, arg.ID)
}

// AttachSessionRunToSession links a session_runs row to a session.
func (q *Queries) AttachSessionRunToSession(ctx context.Context, runID, sessionID int64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE session_runs SET session_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, sessionID, runID)
	return err
}

// MarkSessionDeleting marks a session as being deleted (cancelled + reason
// 'deleting'); returns rows affected (0 when already marked). Used by
// BatchDelete as the dedup gate.
func (q *Queries) MarkSessionDeleting(ctx context.Context, id int64) (int64, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE sessions
		SET status = 'cancelled', status_reason = 'deleting', updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND NOT (status = 'cancelled' AND status_reason = 'deleting')`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListActiveSessionProjectIDs returns the distinct project ids that have at
// least one non-archived session among the given ids.
func (q *Queries) ListActiveSessionProjectIDs(ctx context.Context, projectIDs []sql.NullInt64) ([]sql.NullInt64, error) {
	if len(projectIDs) == 0 {
		return []sql.NullInt64{}, nil
	}
	ph := ""
	args := make([]any, len(projectIDs))
	for i, v := range projectIDs {
		if i > 0 {
			ph += ","
		}
		ph += "?"
		args[i] = v
	}
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT project_id FROM sessions
		WHERE status <> 'archived' AND project_id IS NOT NULL AND project_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sql.NullInt64{}
	for rows.Next() {
		var v sql.NullInt64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListSessionEventsForSession returns the structured event timeline for a
// session without bot scoping (caller enforces ACL).
func (q *Queries) ListSessionEventsForSession(ctx context.Context, sessionID, limit int64) ([]SessionEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, bot_id, owner_type, owner_id, session_id, run_id, kind, sender_role, content, payload, message_id, thread_id, parent_message_id, idempotency_key, delivered_at, read_at, created_at
		FROM session_events WHERE session_id = ? ORDER BY id ASC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionEvent{}
	for rows.Next() {
		var e SessionEvent
		if err := rows.Scan(&e.ID, &e.BotID, &e.OwnerType, &e.OwnerID, &e.SessionID, &e.RunID,
			&e.Kind, &e.SenderRole, &e.Content, &e.Payload, &e.MessageID, &e.ThreadID,
			&e.ParentMessageID, &e.IdempotencyKey, &e.DeliveredAt, &e.ReadAt, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListSessionEventsSinceForSession returns events with id > sinceID.
func (q *Queries) ListSessionEventsSinceForSession(ctx context.Context, sessionID, sinceID, limit int64) ([]SessionEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, bot_id, owner_type, owner_id, session_id, run_id, kind, sender_role, content, payload, message_id, thread_id, parent_message_id, idempotency_key, delivered_at, read_at, created_at
		FROM session_events WHERE session_id = ? AND id > ? ORDER BY id ASC LIMIT ?`, sessionID, sinceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionEvent{}
	for rows.Next() {
		var e SessionEvent
		if err := rows.Scan(&e.ID, &e.BotID, &e.OwnerType, &e.OwnerID, &e.SessionID, &e.RunID,
			&e.Kind, &e.SenderRole, &e.Content, &e.Payload, &e.MessageID, &e.ThreadID,
			&e.ParentMessageID, &e.IdempotencyKey, &e.DeliveredAt, &e.ReadAt, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
