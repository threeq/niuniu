package store

// STAGING (session-unification Phase 1): legacy workspace-shaped query surface
// backed by the new `sessions` table. Service/API code still calls these until
// Phase 2 rewrites it to the canonical `sessions.sql` queries. Delete in Phase 2.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const legacyWorkspaceColumns = `s.id,
	CASE WHEN s.bot_id IS NULL THEN s.project_id ELSE NULL END AS issue_id,
	s.title AS name,
	s.path,
	CASE
		WHEN s.status = 'cancelled' AND s.status_reason = 'deleting' THEN 'deleting'
		WHEN s.status = 'queued' THEN 'created'
		WHEN s.status = 'done' THEN 'completed'
		WHEN s.status = 'waiting_human' THEN 'paused'
		WHEN s.status = 'archived' THEN 'completed'
		ELSE s.status
	END AS status,
	s.agent_pid,
	s.agent_status,
	s.agent_session_id AS session_id,
	s.agent_runtime_status AS session_status,
	s.owner_type,
	s.owner_id,
	s.current_session_user_id,
	s.created_by,
	s.created_at,
	s.updated_at,
	s.is_temporary,
	CASE WHEN s.status = 'archived' THEN 1 ELSE 0 END AS is_archived,
	s.archived_at,
	s.mcp_servers,
	s.cli_type,
	s.codex_sandbox_mode,
	s.codex_approval_policy,
	s.is_studio,
	s.strict_mcp_config,
	s.language,
	s.env_provider_id,
	s.env_provider_group,
	s.active_env_provider_name`

func scanLegacyWorkspace(row rowScanner) (Workspace, error) {
	var w Workspace
	err := row.Scan(
		&w.ID, &w.IssueID, &w.Name, &w.Path, &w.Status,
		&w.AgentPid, &w.AgentStatus, &w.SessionID, &w.SessionStatus,
		&w.OwnerType, &w.OwnerID, &w.CurrentSessionUserID, &w.CreatedBy,
		&w.CreatedAt, &w.UpdatedAt, &w.IsTemporary, &w.IsArchived, &w.ArchivedAt,
		&w.McpServers, &w.CliType, &w.CodexSandboxMode, &w.CodexApprovalPolicy,
		&w.IsStudio, &w.StrictMcpConfig, &w.Language, &w.EnvProviderID,
		&w.EnvProviderGroup, &w.ActiveEnvProviderName,
	)
	return w, err
}

func legacyStatusToSessionStatus(status string) (newStatus, reason string) {
	switch status {
	case "created":
		return "queued", ""
	case "completed":
		return "done", ""
	case "paused":
		return "waiting_human", ""
	case "deleting":
		return "cancelled", "deleting"
	case "active", "stopped", "error", "":
		return "queued", ""
	default:
		if status == "queued" || status == "running" || status == "needs_review" || status == "waiting_human" ||
			status == "attention" || status == "blocked" || status == "done" || status == "failed" ||
			status == "cancelled" || status == "archived" {
			return status, ""
		}
		return "queued", ""
	}
}

type CreateWorkspaceParams struct {
	IssueID   sql.NullInt64 `json:"issue_id"`
	Name      string        `json:"name"`
	Path      string        `json:"path"`
	Status    string        `json:"status"`
	OwnerType string        `json:"owner_type"`
	OwnerID   int64         `json:"owner_id"`
	CreatedBy sql.NullInt64 `json:"created_by"`
	CliType   string        `json:"cli_type"`
	Language  string        `json:"language"`
}

// CreateSessionWorkspaceParams is the session-aware creation path used by the
// staging service layer. Phase 2 replaces it with the canonical CreateSession.
type CreateSessionWorkspaceParams struct {
	ProjectID sql.NullInt64
	BotID     sql.NullInt64
	Kind      string
	Name      string
	Path      string
	Status    string
	OwnerType string
	OwnerID   int64
	CreatedBy sql.NullInt64
	CliType   string
	Language  string
}

// CreateWorkspace keeps the legacy signature. New sessions must carry a
// project_id or a bot_id; issue_id-based creation is no longer possible because
// the Issue domain was removed. Callers that know project/bot should use
// CreateSessionWorkspace.
func (q *Queries) CreateWorkspace(ctx context.Context, arg CreateWorkspaceParams) (Workspace, error) {
	var projectID sql.NullInt64
	if arg.IssueID.Valid {
		// Best-effort staging: legacy callers passed an issue id. Treat it as a
		// project id only when that project exists; otherwise reject.
		var n int
		if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id = ?`, arg.IssueID.Int64).Scan(&n); err != nil {
			return Workspace{}, err
		}
		if n > 0 {
			projectID = arg.IssueID
		}
	}
	return q.CreateSessionWorkspace(ctx, CreateSessionWorkspaceParams{
		ProjectID: projectID,
		Name:      arg.Name,
		Path:      arg.Path,
		Status:    arg.Status,
		OwnerType: arg.OwnerType,
		OwnerID:   arg.OwnerID,
		CreatedBy: arg.CreatedBy,
		CliType:   arg.CliType,
		Language:  arg.Language,
	})
}

func (q *Queries) CreateSessionWorkspace(ctx context.Context, arg CreateSessionWorkspaceParams) (Workspace, error) {
	if !arg.ProjectID.Valid && !arg.BotID.Valid {
		return Workspace{}, errors.New("session requires project_id or bot_id")
	}
	kind := arg.Kind
	if kind == "" {
		kind = "agent"
	}
	if kind == "main" {
		if !arg.BotID.Valid || arg.ProjectID.Valid {
			return Workspace{}, errors.New("kind=main requires bot_id and no project_id")
		}
	}
	status, reason := legacyStatusToSessionStatus(arg.Status)
	if status == "" {
		status = "queued"
	}
	cli := strings.TrimSpace(arg.CliType)
	if cli == "" {
		cli = "claude"
	}
	const qsql = `INSERT INTO sessions
		(owner_type, owner_id, kind, project_id, bot_id, title, path, status, status_reason, source, created_by, cli_type, language)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'user', ?, ?, ?)
		RETURNING id`
	var id int64
	if err := q.db.QueryRowContext(ctx, qsql,
		arg.OwnerType, arg.OwnerID, kind, arg.ProjectID, arg.BotID, arg.Name, arg.Path,
		status, reason, arg.CreatedBy, cli, arg.Language,
	).Scan(&id); err != nil {
		return Workspace{}, err
	}
	return q.GetWorkspace(ctx, id)
}

func (q *Queries) GetWorkspace(ctx context.Context, id int64) (Workspace, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+legacyWorkspaceColumns+` FROM sessions s WHERE s.id = ?`, id)
	return scanLegacyWorkspace(row)
}

func (q *Queries) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyWorkspaceColumns+` FROM sessions s
		WHERE s.is_temporary = 0 AND s.status <> 'archived' AND s.kind <> 'main'
		  AND NOT (s.bot_id IS NOT NULL AND s.project_id IS NULL AND s.kind IN ('agent','terminal'))
		ORDER BY s.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		w, err := scanLegacyWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (q *Queries) GetWorkspaceCliType(ctx context.Context, id int64) (string, error) {
	var cli string
	err := q.db.QueryRowContext(ctx, `SELECT cli_type FROM sessions WHERE id = ?`, id).Scan(&cli)
	return cli, err
}

func (q *Queries) GetWorkspaceEnvProviderID(ctx context.Context, id int64) (int64, error) {
	var pid int64
	err := q.db.QueryRowContext(ctx, `SELECT COALESCE(env_provider_id, 0) AS env_provider_id FROM sessions WHERE id = ?`, id).Scan(&pid)
	return pid, err
}

func (q *Queries) SetWorkspaceEnvProvider(ctx context.Context, arg SetWorkspaceEnvProviderParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET env_provider_id = ?, env_provider_group = '' WHERE id = ?`, arg.EnvProviderID, arg.ID)
	return err
}

func (q *Queries) SetWorkspaceEnvProviderGroup(ctx context.Context, arg SetWorkspaceEnvProviderGroupParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET env_provider_group = ?, env_provider_id = NULL WHERE id = ?`, arg.EnvProviderGroup, arg.ID)
	return err
}

func (q *Queries) SetWorkspaceActiveEnvProvider(ctx context.Context, arg SetWorkspaceActiveEnvProviderParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET active_env_provider_name = ? WHERE id = ?`, arg.ActiveEnvProviderName, arg.ID)
	return err
}

func (q *Queries) UpdateWorkspaceName(ctx context.Context, arg UpdateWorkspaceNameParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET title = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.Name, arg.ID)
	return err
}

func (q *Queries) UpdateWorkspaceStatus(ctx context.Context, arg UpdateWorkspaceStatusParams) error {
	status, reason := legacyStatusToSessionStatus(arg.Status)
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, reason, arg.ID)
	return err
}

func (q *Queries) UpdateWorkspaceStatusConditional(ctx context.Context, arg UpdateWorkspaceStatusConditionalParams) error {
	newStatus, reason := legacyStatusToSessionStatus(arg.Status)
	oldStatus, oldReason := legacyStatusToSessionStatus(arg.Status_2)
	if oldStatus == "cancelled" && oldReason == "deleting" {
		_, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ? AND status = 'cancelled' AND status_reason = 'deleting'`, newStatus, reason, arg.ID)
		return err
	}
	if oldReason != "" {
		_, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ? AND status = ? AND status_reason = ?`, newStatus, reason, arg.ID, oldStatus, oldReason)
		return err
	}
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = ?, status_reason = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ? AND status_reason <> 'deleting'`, newStatus, reason, arg.ID, oldStatus)
	return err
}

func (q *Queries) UpdateAgentStatus(ctx context.Context, arg UpdateAgentStatusParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET agent_pid = ?, agent_status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.AgentPid, arg.AgentStatus, arg.ID)
	return err
}

func (q *Queries) DeleteWorkspace(ctx context.Context, id int64) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

func (q *Queries) MarkWorkspaceDeleting(ctx context.Context, id int64) (int64, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = 'cancelled', status_reason = 'deleting', updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND NOT (status = 'cancelled' AND status_reason = 'deleting')`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (q *Queries) UpdateWorkspacePath(ctx context.Context, arg UpdateWorkspacePathParams) (Workspace, error) {
	if _, err := q.db.ExecContext(ctx, `UPDATE sessions SET path = ? WHERE id = ?`, arg.Path, arg.ID); err != nil {
		return Workspace{}, err
	}
	return q.GetWorkspace(ctx, arg.ID)
}

func (q *Queries) SetWorkspaceStudio(ctx context.Context, arg SetWorkspaceStudioParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET is_studio = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.IsStudio, arg.ID)
	return err
}

func (q *Queries) UpdateSessionColumns(ctx context.Context, arg UpdateSessionColumnsParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET agent_session_id = ?, agent_runtime_status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.SessionID, arg.SessionStatus, arg.ID)
	return err
}

func (q *Queries) GetProjectIDForWorkspace(ctx context.Context, id int64) (int64, error) {
	var pid int64
	err := q.db.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE id = ? AND project_id IS NOT NULL`, id).Scan(&pid)
	return pid, err
}

func (q *Queries) GetProjectIDByWorkspaceID(ctx context.Context, id int64) (int64, error) {
	return q.GetProjectIDForWorkspace(ctx, id)
}

func (q *Queries) CountSchedulesByWorkspace(ctx context.Context) ([]CountSchedulesByWorkspaceRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT session_id AS workspace_id, COUNT(*) AS count FROM session_schedules WHERE enabled = 1 GROUP BY session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CountSchedulesByWorkspaceRow{}
	for rows.Next() {
		var r CountSchedulesByWorkspaceRow
		if err := rows.Scan(&r.WorkspaceID, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ArchiveWorkspace(ctx context.Context, id int64) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET status = 'archived', archived_at = CURRENT_TIMESTAMP, path = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	return err
}

func (q *Queries) ListArchivedWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyWorkspaceColumns+` FROM sessions s WHERE s.status = 'archived' ORDER BY s.archived_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		w, err := scanLegacyWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (q *Queries) ListArchivedWorkspacesWithMeta(ctx context.Context) ([]ListArchivedWorkspacesWithMetaRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyWorkspaceColumns+`,
		COALESCE(s.title, '') AS issue_title,
		COALESCE(p.name, '') AS project_name
		FROM sessions s LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.status = 'archived' ORDER BY s.archived_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListArchivedWorkspacesWithMetaRow{}
	for rows.Next() {
		var r ListArchivedWorkspacesWithMetaRow
		if err := rows.Scan(
			&r.ID, &r.IssueID, &r.Name, &r.Path, &r.Status,
			&r.AgentPid, &r.AgentStatus, &r.SessionID, &r.SessionStatus,
			&r.OwnerType, &r.OwnerID, &r.CurrentSessionUserID, &r.CreatedBy,
			&r.CreatedAt, &r.UpdatedAt, &r.IsTemporary, &r.IsArchived, &r.ArchivedAt,
			&r.McpServers, &r.CliType, &r.CodexSandboxMode, &r.CodexApprovalPolicy,
			&r.IsStudio, &r.StrictMcpConfig, &r.Language, &r.EnvProviderID,
			&r.EnvProviderGroup, &r.ActiveEnvProviderName,
			&r.IssueTitle, &r.ProjectName,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) UpdateWorkspaceSessionUser(ctx context.Context, arg UpdateWorkspaceSessionUserParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET current_session_user_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.CurrentSessionUserID, arg.ID)
	return err
}

func (q *Queries) GetWorkspaceAlertableUserIDs(ctx context.Context, workspaceID int64) ([]sql.NullInt64, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT created_by AS user_id FROM sessions WHERE id = ? AND created_by IS NOT NULL`, workspaceID)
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

func (q *Queries) UpdateWorkspaceMcpServers(ctx context.Context, arg UpdateWorkspaceMcpServersParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET mcp_servers = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.McpServers, arg.ID)
	return err
}

func (q *Queries) UpdateWorkspaceStrictMCP(ctx context.Context, arg UpdateWorkspaceStrictMCPParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET strict_mcp_config = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, arg.StrictMcpConfig, arg.ID)
	return err
}

func (q *Queries) SetWorkspaceCodexSandbox(ctx context.Context, arg SetWorkspaceCodexSandboxParams) error {
	_, err := q.db.ExecContext(ctx, `UPDATE sessions SET codex_sandbox_mode = ?, codex_approval_policy = ? WHERE id = ?`, arg.CodexSandboxMode, arg.CodexApprovalPolicy, arg.ID)
	return err
}

func (q *Queries) GetWorkspaceCodexConfig(ctx context.Context, id int64) (GetWorkspaceCodexConfigRow, error) {
	var r GetWorkspaceCodexConfigRow
	err := q.db.QueryRowContext(ctx, `SELECT cli_type, codex_sandbox_mode, codex_approval_policy FROM sessions WHERE id = ?`, id).
		Scan(&r.CliType, &r.CodexSandboxMode, &r.CodexApprovalPolicy)
	return r, err
}

func (q *Queries) GetWorkspacesByIssue(ctx context.Context, issueID sql.NullInt64) ([]Workspace, error) {
	if !issueID.Valid {
		return []Workspace{}, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT `+legacyWorkspaceColumns+` FROM sessions s WHERE s.project_id = ? ORDER BY s.status = 'archived' ASC, s.created_at DESC`, issueID.Int64)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		w, err := scanLegacyWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (q *Queries) HasActiveWorkspaceForIssue(ctx context.Context, issueID sql.NullInt64) (int64, error) {
	var id int64
	err := q.db.QueryRowContext(ctx, `SELECT id FROM sessions WHERE project_id = ? AND status <> 'archived' LIMIT 1`, issueID).Scan(&id)
	return id, err
}

func (q *Queries) ListActiveWorkspaceIssueIDs(ctx context.Context, issueIds []sql.NullInt64) ([]sql.NullInt64, error) {
	if len(issueIds) == 0 {
		return []sql.NullInt64{}, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(issueIds)), ",")
	args := make([]any, len(issueIds))
	for i, v := range issueIds {
		args[i] = v
	}
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT project_id FROM sessions WHERE status <> 'archived' AND project_id IS NOT NULL AND project_id IN (`+ph+`)`, args...)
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

func (q *Queries) ListProjectWorkspacesForCleanup(ctx context.Context, projectID int64) ([]ListProjectWorkspacesForCleanupRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT
		s.id AS workspace_id,
		COALESCE(s.project_id, 0) AS issue_id,
		s.agent_status AS agent_status,
		s.agent_runtime_status AS session_status,
		s.updated_at AS updated_at,
		s.status AS lifecycle_status,
		s.status AS exec_status,
		st.last_activity_at AS last_activity_at
	FROM sessions s
	LEFT JOIN session_stats st ON st.session_id = s.id
	WHERE s.project_id = ? AND s.status <> 'archived'
	  AND NOT (s.status = 'cancelled' AND s.status_reason = 'deleting')`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListProjectWorkspacesForCleanupRow{}
	for rows.Next() {
		var r ListProjectWorkspacesForCleanupRow
		if err := rows.Scan(&r.WorkspaceID, &r.IssueID, &r.AgentStatus, &r.SessionStatus, &r.UpdatedAt, &r.LifecycleStatus, &r.ExecStatus, &r.LastActivityAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ListWorkspacesForExpiry(ctx context.Context) ([]ListWorkspacesForExpiryRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT
		s.id AS workspace_id,
		CAST(COALESCE(s.project_id, 0) AS BIGINT) AS issue_id,
		s.agent_status AS agent_status,
		s.agent_runtime_status AS session_status,
		s.updated_at AS updated_at,
		st.last_activity_at AS last_activity_at
	FROM sessions s
	LEFT JOIN session_stats st ON st.session_id = s.id
	WHERE s.status <> 'archived'
	  AND s.is_temporary = 0
	  AND NOT (s.status = 'cancelled' AND s.status_reason = 'deleting')
	  AND s.kind <> 'main'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListWorkspacesForExpiryRow{}
	for rows.Next() {
		var r ListWorkspacesForExpiryRow
		if err := rows.Scan(&r.WorkspaceID, &r.IssueID, &r.AgentStatus, &r.SessionStatus, &r.UpdatedAt, &r.LastActivityAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ListProjectPlansWithWorkspace(ctx context.Context, projectID int64) ([]ListProjectPlansWithWorkspaceRow, error) {
	return []ListProjectPlansWithWorkspaceRow{}, nil
}

func (q *Queries) ListProjectWorkspacesForMessaging(ctx context.Context, projectID int64) ([]ListProjectWorkspacesForMessagingRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT
		s.id AS workspace_id,
		s.title AS workspace_name,
		s.status AS status,
		s.agent_status AS agent_status,
		s.id AS issue_id,
		s.title AS issue_title,
		s.kind AS issue_type,
		COALESCE(s.parent_session_id, 0) AS parent_issue_id
	FROM sessions s
	WHERE s.project_id = ? AND s.status <> 'archived' AND s.status <> 'done'
	ORDER BY s.created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListProjectWorkspacesForMessagingRow{}
	for rows.Next() {
		var r ListProjectWorkspacesForMessagingRow
		if err := rows.Scan(&r.WorkspaceID, &r.WorkspaceName, &r.Status, &r.AgentStatus, &r.IssueID, &r.IssueTitle, &r.IssueType, &r.ParentIssueID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- workspaces_owner_filter.sql legacy surface ----

type ListWorkspacesForOwnersParams struct {
	OwnerID   int64         `json:"owner_id"`
	OrgIds    []int64       `json:"org_ids"`
	Column3   interface{}   `json:"column_3"`
	CreatedBy sql.NullInt64 `json:"created_by"`
	OwnerID_2 int64         `json:"owner_id_2"`
}

type ListWorkspaceCreatorsForOwnersParams struct {
	OwnerID int64   `json:"owner_id"`
	OrgIds  []int64 `json:"org_ids"`
}

type ListWorkspaceCreatorsForOwnersRow struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func (q *Queries) ListWorkspacesForOwners(ctx context.Context, arg ListWorkspacesForOwnersParams) ([]Workspace, error) {
	query := `SELECT ` + legacyWorkspaceColumns + ` FROM sessions s
		WHERE s.status <> 'archived' AND s.kind <> 'main'
		  AND NOT (s.bot_id IS NOT NULL AND s.project_id IS NULL AND s.kind IN ('agent','terminal'))
		  AND ((s.owner_type = 'user' AND s.owner_id = ?)
		    OR (s.owner_type = 'org' AND s.owner_id IN (`
	args := []any{}
	// sqlc flattens OwnerID_2 first in the generated query; keep its order:
	// owner filter uses Column3? We assemble args matching ? order.
	// Simpler: build placeholders and args in sequence matching the SQL below.
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(arg.OrgIds)), ",")
	if placeholders == "" {
		placeholders = "NULL"
	}
	query += placeholders + `)))`
	args = append(args, arg.OwnerID)
	for _, id := range arg.OrgIds {
		args = append(args, id)
	}
	query += ` AND (
		? = 0
		OR s.created_by = ?
		OR (s.created_by IS NULL AND s.owner_type = 'user' AND s.owner_id = ?)
	) ORDER BY s.created_at DESC`
	args = append(args, arg.Column3, arg.CreatedBy, arg.OwnerID_2)
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list workspaces for owners: %w", err)
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		w, err := scanLegacyWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (q *Queries) ListWorkspaceCreatorsForOwners(ctx context.Context, arg ListWorkspaceCreatorsForOwnersParams) ([]ListWorkspaceCreatorsForOwnersRow, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(arg.OrgIds)), ",")
	if ph == "" {
		ph = "NULL"
	}
	qsql := `SELECT DISTINCT u.id, u.username, u.display_name
		FROM sessions s JOIN users u ON u.id = s.created_by
		WHERE s.status <> 'archived' AND s.kind <> 'main' AND s.created_by IS NOT NULL
		  AND ((s.owner_type = 'user' AND s.owner_id = ?)
		    OR (s.owner_type = 'org' AND s.owner_id IN (` + ph + `)))
		ORDER BY u.display_name, u.username`
	args := []any{arg.OwnerID}
	for _, id := range arg.OrgIds {
		args = append(args, id)
	}
	rows, err := q.db.QueryContext(ctx, qsql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListWorkspaceCreatorsForOwnersRow{}
	for rows.Next() {
		var r ListWorkspaceCreatorsForOwnersRow
		if err := rows.Scan(&r.ID, &r.Username, &r.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var _ = time.Time{}

// ---- legacy workspaces param/row types (copied from pre-unification sqlc output) ----

type CountSchedulesByWorkspaceRow struct {
	WorkspaceID int64 `json:"workspace_id"`
	Count       int64 `json:"count"`
}

type GetWorkspaceCodexConfigRow struct {
	CliType             string `json:"cli_type"`
	CodexSandboxMode    string `json:"codex_sandbox_mode"`
	CodexApprovalPolicy string `json:"codex_approval_policy"`
}

type ListArchivedWorkspacesWithMetaRow struct {
	ID                    int64          `json:"id"`
	IssueID               sql.NullInt64  `json:"issue_id"`
	Name                  string         `json:"name"`
	Path                  string         `json:"path"`
	Status                string         `json:"status"`
	AgentPid              sql.NullInt64  `json:"agent_pid"`
	AgentStatus           sql.NullString `json:"agent_status"`
	SessionID             sql.NullString `json:"session_id"`
	SessionStatus         sql.NullString `json:"session_status"`
	OwnerType             string         `json:"owner_type"`
	OwnerID               int64          `json:"owner_id"`
	CurrentSessionUserID  sql.NullInt64  `json:"current_session_user_id"`
	CreatedBy             sql.NullInt64  `json:"created_by"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
	IsTemporary           int64          `json:"is_temporary"`
	IsArchived            int64          `json:"is_archived"`
	ArchivedAt            sql.NullTime   `json:"archived_at"`
	McpServers            string         `json:"mcp_servers"`
	CliType               string         `json:"cli_type"`
	CodexSandboxMode      string         `json:"codex_sandbox_mode"`
	CodexApprovalPolicy   string         `json:"codex_approval_policy"`
	IsStudio              int64          `json:"is_studio"`
	StrictMcpConfig       int64          `json:"strict_mcp_config"`
	Language              string         `json:"language"`
	EnvProviderID         sql.NullInt64  `json:"env_provider_id"`
	EnvProviderGroup      string         `json:"env_provider_group"`
	ActiveEnvProviderName string         `json:"active_env_provider_name"`
	IssueTitle            string         `json:"issue_title"`
	ProjectName           string         `json:"project_name"`
}

type ListProjectPlansWithWorkspaceRow struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	ColumnID    int64  `json:"column_id"`
	WorkspaceID int64  `json:"workspace_id"`
}

type ListProjectWorkspacesForCleanupRow struct {
	WorkspaceID     int64          `json:"workspace_id"`
	IssueID         int64          `json:"issue_id"`
	AgentStatus     sql.NullString `json:"agent_status"`
	SessionStatus   sql.NullString `json:"session_status"`
	UpdatedAt       time.Time      `json:"updated_at"`
	LifecycleStatus string         `json:"lifecycle_status"`
	ExecStatus      string         `json:"exec_status"`
	LastActivityAt  sql.NullTime   `json:"last_activity_at"`
}

type ListProjectWorkspacesForMessagingRow struct {
	WorkspaceID   int64          `json:"workspace_id"`
	WorkspaceName string         `json:"workspace_name"`
	Status        string         `json:"status"`
	AgentStatus   sql.NullString `json:"agent_status"`
	IssueID       int64          `json:"issue_id"`
	IssueTitle    string         `json:"issue_title"`
	IssueType     string         `json:"issue_type"`
	ParentIssueID int64          `json:"parent_issue_id"`
}

type ListWorkspacesForExpiryRow struct {
	WorkspaceID    int64          `json:"workspace_id"`
	IssueID        int64          `json:"issue_id"`
	AgentStatus    sql.NullString `json:"agent_status"`
	SessionStatus  sql.NullString `json:"session_status"`
	UpdatedAt      time.Time      `json:"updated_at"`
	LastActivityAt sql.NullTime   `json:"last_activity_at"`
}

type SetWorkspaceActiveEnvProviderParams struct {
	ActiveEnvProviderName string `json:"active_env_provider_name"`
	ID                    int64  `json:"id"`
}

type SetWorkspaceCodexSandboxParams struct {
	CodexSandboxMode    string `json:"codex_sandbox_mode"`
	CodexApprovalPolicy string `json:"codex_approval_policy"`
	ID                  int64  `json:"id"`
}

type SetWorkspaceEnvProviderParams struct {
	EnvProviderID sql.NullInt64 `json:"env_provider_id"`
	ID            int64         `json:"id"`
}

type SetWorkspaceEnvProviderGroupParams struct {
	EnvProviderGroup string `json:"env_provider_group"`
	ID               int64  `json:"id"`
}

type SetWorkspaceStudioParams struct {
	IsStudio int64 `json:"is_studio"`
	ID       int64 `json:"id"`
}

type UpdateAgentStatusParams struct {
	AgentPid    sql.NullInt64  `json:"agent_pid"`
	AgentStatus sql.NullString `json:"agent_status"`
	ID          int64          `json:"id"`
}

type UpdateSessionColumnsParams struct {
	SessionID     sql.NullString `json:"session_id"`
	SessionStatus sql.NullString `json:"session_status"`
	ID            int64          `json:"id"`
}

type UpdateWorkspaceMcpServersParams struct {
	McpServers string `json:"mcp_servers"`
	ID         int64  `json:"id"`
}

type UpdateWorkspaceNameParams struct {
	Name string `json:"name"`
	ID   int64  `json:"id"`
}

type UpdateWorkspacePathParams struct {
	Path string `json:"path"`
	ID   int64  `json:"id"`
}

type UpdateWorkspaceSessionUserParams struct {
	CurrentSessionUserID sql.NullInt64 `json:"current_session_user_id"`
	ID                   int64         `json:"id"`
}

type UpdateWorkspaceStatusParams struct {
	Status string `json:"status"`
	ID     int64  `json:"id"`
}

type UpdateWorkspaceStatusConditionalParams struct {
	Status   string `json:"status"`
	ID       int64  `json:"id"`
	Status_2 string `json:"status_2"`
}

type UpdateWorkspaceStrictMCPParams struct {
	StrictMcpConfig int64 `json:"strict_mcp_config"`
	ID              int64 `json:"id"`
}
