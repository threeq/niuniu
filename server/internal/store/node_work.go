package store

import (
	"context"
	"database/sql"
	"time"
)

// Node job lifecycle states (persisted in node_jobs).
const (
	NodeJobStatusRunning     = "running"
	NodeJobStatusWaitingNode = "waiting_node"
	NodeJobStatusDone        = "done"
	NodeJobStatusFailed      = "failed"
	NodeJobStatusCancelled   = "cancelled"
)

// NodeJob tracks one task/main-session job dispatched from the control plane to
// an execution node. Used for reconnect reconciliation and offline/removal
// semantics.
type NodeJob struct {
	ID        int64          `json:"id"`
	JobID     string         `json:"job_id"`
	NodeID    int64          `json:"node_id"`
	SessionID int64          `json:"session_id"`
	RunID     sql.NullInt64  `json:"run_id"`
	OwnerType string         `json:"owner_type"`
	OwnerID   int64          `json:"owner_id"`
	Status    string         `json:"status"`
	Error     string         `json:"error"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

const nodeJobColumns = `id, job_id, node_id, session_id, run_id, owner_type, owner_id, status, error, created_at, updated_at`

func scanNodeJob(row rowScanner) (NodeJob, error) {
	var j NodeJob
	err := row.Scan(&j.ID, &j.JobID, &j.NodeID, &j.SessionID, &j.RunID, &j.OwnerType, &j.OwnerID, &j.Status, &j.Error, &j.CreatedAt, &j.UpdatedAt)
	return j, err
}

// SetBotNodeID updates a Bot's run node (0 clears back to local).
func (q *Queries) SetBotNodeID(ctx context.Context, botID, nodeID int64) error {
	var v any
	if nodeID > 0 {
		v = nodeID
	}
	_, err := q.db.ExecContext(ctx,
		`UPDATE bots SET node_id = ?, updated_at = ? WHERE id = ?`, v, time.Now().UTC(), botID)
	return err
}

// GetBotNodeID returns a Bot's configured run node (0 = local).
func (q *Queries) GetBotNodeID(ctx context.Context, botID int64) (int64, error) {
	var v sql.NullInt64
	if err := q.db.QueryRowContext(ctx, `SELECT node_id FROM bots WHERE id = ?`, botID).Scan(&v); err != nil {
		return 0, err
	}
	return v.Int64, nil
}

// SetSessionNodeID updates a session's execution node (0 clears to local).
func (q *Queries) SetSessionNodeID(ctx context.Context, sessionID, nodeID int64) error {
	var v any
	if nodeID > 0 {
		v = nodeID
	}
	_, err := q.db.ExecContext(ctx,
		`UPDATE sessions SET node_id = ?, updated_at = ? WHERE id = ?`, v, time.Now().UTC(), sessionID)
	return err
}

// GetSessionNodeID returns a session's execution node (0 = local).
func (q *Queries) GetSessionNodeID(ctx context.Context, sessionID int64) (int64, error) {
	var v sql.NullInt64
	if err := q.db.QueryRowContext(ctx, `SELECT node_id FROM sessions WHERE id = ?`, sessionID).Scan(&v); err != nil {
		return 0, err
	}
	return v.Int64, nil
}

// SessionHasNodeID reports whether a session is bound to a remote execution node.
func (q *Queries) SessionHasNodeID(ctx context.Context, sessionID int64) (bool, error) {
	var v sql.NullInt64
	if err := q.db.QueryRowContext(ctx, `SELECT node_id FROM sessions WHERE id = ?`, sessionID).Scan(&v); err != nil {
		return false, err
	}
	return v.Valid && v.Int64 > 0, nil
}

// ListSessionIDsByNodeID returns the ids of sessions assigned to nodeID.
func (q *Queries) ListSessionIDsByNodeID(ctx context.Context, nodeID int64, statuses []string) ([]int64, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id FROM sessions WHERE node_id = ? ORDER BY id ASC`, nodeID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(statuses) == 0 {
		return ids, nil
	}
	want := make(map[string]bool, len(statuses))
	for _, s := range statuses {
		want[s] = true
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		sess, err := q.GetSession(ctx, id)
		if err != nil {
			continue
		}
		if want[sess.Status] {
			out = append(out, id)
		}
	}
	return out, nil
}

// ListBotIDsByNodeID returns the ids of Bots whose run node is nodeID.
func (q *Queries) ListBotIDsByNodeID(ctx context.Context, nodeID int64) ([]int64, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id FROM bots WHERE node_id = ? ORDER BY id ASC`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (q *Queries) CreateNodeJob(ctx context.Context, arg NodeJob) (NodeJob, error) {
	now := time.Now().UTC()
	if arg.CreatedAt.IsZero() {
		arg.CreatedAt = now
	}
	arg.UpdatedAt = now
	res, err := q.db.ExecContext(ctx,
		`INSERT INTO node_jobs (job_id, node_id, session_id, run_id, owner_type, owner_id, status, error, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(job_id) DO UPDATE SET
		   node_id = excluded.node_id, session_id = excluded.session_id, run_id = excluded.run_id,
		   owner_type = excluded.owner_type, owner_id = excluded.owner_id,
		   status = excluded.status, error = excluded.error, updated_at = excluded.updated_at`,
		arg.JobID, arg.NodeID, arg.SessionID, arg.RunID, arg.OwnerType, arg.OwnerID, arg.Status, arg.Error, arg.CreatedAt, arg.UpdatedAt)
	if err != nil {
		return NodeJob{}, err
	}
	id, _ := res.LastInsertId()
	arg.ID = id
	return arg, nil
}

func (q *Queries) GetNodeJobByJobID(ctx context.Context, jobID string) (NodeJob, error) {
	return scanNodeJob(q.db.QueryRowContext(ctx, `SELECT `+nodeJobColumns+` FROM node_jobs WHERE job_id = ?`, jobID))
}

func (q *Queries) GetActiveNodeJobBySession(ctx context.Context, sessionID int64) (NodeJob, error) {
	return scanNodeJob(q.db.QueryRowContext(ctx,
		`SELECT `+nodeJobColumns+` FROM node_jobs WHERE session_id = ? AND status IN (?, ?) ORDER BY id DESC LIMIT 1`,
		sessionID, NodeJobStatusRunning, NodeJobStatusWaitingNode))
}

func (q *Queries) ListNodeJobsByNode(ctx context.Context, nodeID int64, statuses []string) ([]NodeJob, error) {
	query := `SELECT ` + nodeJobColumns + ` FROM node_jobs WHERE node_id = ?`
	args := []any{nodeID}
	if len(statuses) > 0 {
		query += ` AND status IN (`
		for i, s := range statuses {
			if i > 0 {
				query += `, `
			}
			query += `?`
			args = append(args, s)
		}
		query += `)`
	}
	query += ` ORDER BY id ASC`
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeJob{}
	for rows.Next() {
		j, err := scanNodeJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (q *Queries) UpdateNodeJobStatus(ctx context.Context, jobID, status, errText string) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE node_jobs SET status = ?, error = ?, updated_at = ? WHERE job_id = ?`,
		status, errText, time.Now().UTC(), jobID)
	return err
}

func (q *Queries) CountActiveNodeJobsByNode(ctx context.Context) (map[int64]int, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT j.node_id, COUNT(*) FROM node_jobs j
		 JOIN sessions s ON s.id = j.session_id
		 WHERE j.status IN (?, ?) AND s.status IN ('running', 'waiting_human')
		 GROUP BY j.node_id`,
		NodeJobStatusRunning, NodeJobStatusWaitingNode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var nodeID int64
		var n int
		if err := rows.Scan(&nodeID, &n); err != nil {
			return nil, err
		}
		out[nodeID] = n
	}
	return out, rows.Err()
}
