package store

import (
	"context"
	"database/sql"
	"time"
)

// BotWorkflowRun is a persisted multi-step workflow execution. The full
// normalized definition, input, outputs and state are stored as JSON so a run
// can be inspected and resumed after a wait or retry without re-executing
// completed steps.
type BotWorkflowRun struct {
	ID              int64         `json:"id"`
	AutomationID    sql.NullInt64 `json:"automation_id"`
	AutomationRunID sql.NullInt64 `json:"automation_run_id"`
	BotID           int64         `json:"bot_id"`
	OwnerType       string        `json:"owner_type"`
	OwnerID         int64         `json:"owner_id"`
	ProjectID       sql.NullInt64 `json:"project_id"`
	TaskID          sql.NullInt64 `json:"task_id"`
	WorkflowKey     string        `json:"workflow_key"`
	TriggerType     string        `json:"trigger_type"`
	TriggerRef      string        `json:"trigger_ref"`
	IdempotencyKey  string        `json:"idempotency_key"`
	Status          string        `json:"status"`
	CurrentStepID   string        `json:"current_step_id"`
	WakeAt          sql.NullTime  `json:"wake_at"`
	ResumeToken     string        `json:"resume_token"`
	Input           string        `json:"input"`
	Outputs         string        `json:"outputs"`
	Spec            string        `json:"spec"`
	State           string        `json:"state"`
	Error           string        `json:"error"`
	Hint            string        `json:"hint"`
	CostUsd         float64       `json:"cost_usd"`
	StartedAt       sql.NullTime  `json:"started_at"`
	FinishedAt      sql.NullTime  `json:"finished_at"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
}

// BotWorkflowStep is one durable step checkpoint of a workflow run.
type BotWorkflowStep struct {
	ID             int64        `json:"id"`
	WorkflowRunID  int64        `json:"workflow_run_id"`
	StepID         string       `json:"step_id"`
	Name           string       `json:"name"`
	Status         string       `json:"status"`
	Attempt        int64        `json:"attempt"`
	MaxAttempts    int64        `json:"max_attempts"`
	NextAttemptAt  sql.NullTime `json:"next_attempt_at"`
	WakeAt         sql.NullTime `json:"wake_at"`
	ResumeToken    string       `json:"resume_token"`
	Input          string       `json:"input"`
	Output         string       `json:"output"`
	Error          string       `json:"error"`
	Hint           string       `json:"hint"`
	Details        string       `json:"details"`
	IdempotencyKey string       `json:"idempotency_key"`
	StartedAt      sql.NullTime `json:"started_at"`
	FinishedAt     sql.NullTime `json:"finished_at"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

type CreateBotWorkflowRunParams struct {
	AutomationID    sql.NullInt64
	AutomationRunID sql.NullInt64
	BotID           int64
	OwnerType       string
	OwnerID         int64
	ProjectID       sql.NullInt64
	TaskID          sql.NullInt64
	WorkflowKey     string
	TriggerType     string
	TriggerRef      string
	IdempotencyKey  string
	Status          string
	CurrentStepID   string
	WakeAt          sql.NullTime
	ResumeToken     string
	Input           string
	Outputs         string
	Spec            string
	State           string
	Error           string
	Hint            string
	CostUsd         float64
	StartedAt       sql.NullTime
	FinishedAt      sql.NullTime
}

type ListBotWorkflowRunsParams struct {
	BotID           int64
	OwnerType       string
	OwnerID         int64
	AutomationID    sql.NullInt64
	AutomationRunID sql.NullInt64
	Status          string
	Limit           int64
}

const botWorkflowRunColumns = `id, automation_id, automation_run_id, bot_id, owner_type, owner_id,
	project_id, task_id, workflow_key, trigger_type, trigger_ref, idempotency_key,
	status, current_step_id, wake_at, resume_token, input, outputs, spec, state,
	error, hint, cost_usd, started_at, finished_at, created_at, updated_at`

const botWorkflowStepColumns = `id, workflow_run_id, step_id, name, status, attempt, max_attempts,
	next_attempt_at, wake_at, resume_token, input, output, error, hint, details,
	idempotency_key, started_at, finished_at, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBotWorkflowRun(row rowScanner) (BotWorkflowRun, error) {
	var r BotWorkflowRun
	err := row.Scan(
		&r.ID, &r.AutomationID, &r.AutomationRunID, &r.BotID, &r.OwnerType, &r.OwnerID,
		&r.ProjectID, &r.TaskID, &r.WorkflowKey, &r.TriggerType, &r.TriggerRef, &r.IdempotencyKey,
		&r.Status, &r.CurrentStepID, &r.WakeAt, &r.ResumeToken, &r.Input, &r.Outputs,
		&r.Spec, &r.State, &r.Error, &r.Hint, &r.CostUsd, &r.StartedAt, &r.FinishedAt,
		&r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

func scanBotWorkflowStep(row rowScanner) (BotWorkflowStep, error) {
	var s BotWorkflowStep
	err := row.Scan(
		&s.ID, &s.WorkflowRunID, &s.StepID, &s.Name, &s.Status, &s.Attempt, &s.MaxAttempts,
		&s.NextAttemptAt, &s.WakeAt, &s.ResumeToken, &s.Input, &s.Output, &s.Error,
		&s.Hint, &s.Details, &s.IdempotencyKey, &s.StartedAt, &s.FinishedAt,
		&s.CreatedAt, &s.UpdatedAt,
	)
	return s, err
}

func (q *Queries) CreateBotWorkflowRun(ctx context.Context, arg CreateBotWorkflowRunParams) (BotWorkflowRun, error) {
	const query = `INSERT INTO bot_workflow_runs (
		automation_id, automation_run_id, bot_id, owner_type, owner_id, project_id, task_id,
		workflow_key, trigger_type, trigger_ref, idempotency_key, status, current_step_id,
		wake_at, resume_token, input, outputs, spec, state, error, hint, cost_usd, started_at, finished_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	RETURNING ` + botWorkflowRunColumns
	row := q.db.QueryRowContext(ctx, query,
		arg.AutomationID, arg.AutomationRunID, arg.BotID, arg.OwnerType, arg.OwnerID,
		arg.ProjectID, arg.TaskID, arg.WorkflowKey, arg.TriggerType, arg.TriggerRef,
		arg.IdempotencyKey, arg.Status, arg.CurrentStepID, arg.WakeAt, arg.ResumeToken,
		arg.Input, arg.Outputs, arg.Spec, arg.State, arg.Error, arg.Hint, arg.CostUsd,
		arg.StartedAt, arg.FinishedAt,
	)
	return scanBotWorkflowRun(row)
}

func (q *Queries) GetBotWorkflowRun(ctx context.Context, id int64) (BotWorkflowRun, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+botWorkflowRunColumns+` FROM bot_workflow_runs WHERE id = ?`, id)
	return scanBotWorkflowRun(row)
}

func (q *Queries) GetBotWorkflowRunForOwner(ctx context.Context, id int64, ownerType string, ownerID int64) (BotWorkflowRun, error) {
	row := q.db.QueryRowContext(ctx,
		`SELECT `+botWorkflowRunColumns+` FROM bot_workflow_runs WHERE id = ? AND owner_type = ? AND owner_id = ?`,
		id, ownerType, ownerID)
	return scanBotWorkflowRun(row)
}

func (q *Queries) GetBotWorkflowRunByAutomationRun(ctx context.Context, automationRunID int64) (BotWorkflowRun, error) {
	row := q.db.QueryRowContext(ctx,
		`SELECT `+botWorkflowRunColumns+` FROM bot_workflow_runs WHERE automation_run_id = ? ORDER BY id DESC LIMIT 1`,
		automationRunID)
	return scanBotWorkflowRun(row)
}

func (q *Queries) ListBotWorkflowRuns(ctx context.Context, arg ListBotWorkflowRunsParams) ([]BotWorkflowRun, error) {
	limit := arg.Limit
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT ` + botWorkflowRunColumns + ` FROM bot_workflow_runs
		WHERE bot_id = ? AND owner_type = ? AND owner_id = ?`
	args := []any{arg.BotID, arg.OwnerType, arg.OwnerID}
	if arg.AutomationID.Valid {
		query += ` AND automation_id = ?`
		args = append(args, arg.AutomationID.Int64)
	}
	if arg.AutomationRunID.Valid {
		query += ` AND automation_run_id = ?`
		args = append(args, arg.AutomationRunID.Int64)
	}
	if arg.Status != "" {
		query += ` AND status = ?`
		args = append(args, arg.Status)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BotWorkflowRun, 0)
	for rows.Next() {
		r, err := scanBotWorkflowRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) ListDueBotWorkflowRuns(ctx context.Context, now time.Time) ([]BotWorkflowRun, error) {
	query := `SELECT ` + botWorkflowRunColumns + ` FROM bot_workflow_runs
		WHERE status IN ('waiting','waiting_retry')
		  AND wake_at IS NOT NULL AND wake_at <= ?
		ORDER BY id ASC LIMIT 100`
	rows, err := q.db.QueryContext(ctx, query, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BotWorkflowRun, 0)
	for rows.Next() {
		r, err := scanBotWorkflowRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (q *Queries) UpdateBotWorkflowRun(ctx context.Context, arg BotWorkflowRun) (BotWorkflowRun, error) {
	const query = `UPDATE bot_workflow_runs SET
		automation_id = ?, automation_run_id = ?, bot_id = ?, owner_type = ?, owner_id = ?,
		project_id = ?, task_id = ?, workflow_key = ?, trigger_type = ?, trigger_ref = ?,
		idempotency_key = ?, status = ?, current_step_id = ?, wake_at = ?, resume_token = ?,
		input = ?, outputs = ?, spec = ?, state = ?, error = ?, hint = ?, cost_usd = ?,
		started_at = ?, finished_at = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
		RETURNING ` + botWorkflowRunColumns
	row := q.db.QueryRowContext(ctx, query,
		arg.AutomationID, arg.AutomationRunID, arg.BotID, arg.OwnerType, arg.OwnerID,
		arg.ProjectID, arg.TaskID, arg.WorkflowKey, arg.TriggerType, arg.TriggerRef,
		arg.IdempotencyKey, arg.Status, arg.CurrentStepID, arg.WakeAt, arg.ResumeToken,
		arg.Input, arg.Outputs, arg.Spec, arg.State, arg.Error, arg.Hint, arg.CostUsd,
		arg.StartedAt, arg.FinishedAt, arg.ID,
	)
	return scanBotWorkflowRun(row)
}

func (q *Queries) SaveBotWorkflowStep(ctx context.Context, arg BotWorkflowStep) (BotWorkflowStep, error) {
	const query = `INSERT INTO bot_workflow_steps (
		workflow_run_id, step_id, name, status, attempt, max_attempts, next_attempt_at,
		wake_at, resume_token, input, output, error, hint, details, idempotency_key,
		started_at, finished_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(workflow_run_id, step_id) DO UPDATE SET
		name = excluded.name, status = excluded.status, attempt = excluded.attempt,
		max_attempts = excluded.max_attempts, next_attempt_at = excluded.next_attempt_at,
		wake_at = excluded.wake_at, resume_token = excluded.resume_token,
		input = excluded.input, output = excluded.output, error = excluded.error,
		hint = excluded.hint, details = excluded.details,
		idempotency_key = excluded.idempotency_key, started_at = excluded.started_at,
		finished_at = excluded.finished_at, updated_at = CURRENT_TIMESTAMP
	RETURNING ` + botWorkflowStepColumns
	row := q.db.QueryRowContext(ctx, query,
		arg.WorkflowRunID, arg.StepID, arg.Name, arg.Status, arg.Attempt, arg.MaxAttempts,
		arg.NextAttemptAt, arg.WakeAt, arg.ResumeToken, arg.Input, arg.Output, arg.Error,
		arg.Hint, arg.Details, arg.IdempotencyKey, arg.StartedAt, arg.FinishedAt,
	)
	return scanBotWorkflowStep(row)
}

func (q *Queries) ListBotWorkflowSteps(ctx context.Context, workflowRunID int64) ([]BotWorkflowStep, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT `+botWorkflowStepColumns+` FROM bot_workflow_steps WHERE workflow_run_id = ? ORDER BY id ASC`,
		workflowRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BotWorkflowStep, 0)
	for rows.Next() {
		s, err := scanBotWorkflowStep(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
