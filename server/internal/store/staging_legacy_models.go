// STAGING (session-unification Phase 1/2): legacy Issue / Intake / Column / Label /
// Completion / TaskBrief model structs kept until Phase 3 removes those domains.
// The Session (workspace/bot-task) domain models are canonical in models.go.
package store

import (
	"database/sql"
	"time"
)

type Column struct {
	ID               int64          `json:"id"`
	ProjectID        int64          `json:"project_id"`
	Name             string         `json:"name"`
	Position         int64          `json:"position"`
	LifecycleMapping string         `json:"lifecycle_mapping"`
	ReviewerAgent    sql.NullString `json:"reviewer_agent"`
	PhasePrompt      sql.NullString `json:"phase_prompt"`
	AutoAdvance      int64          `json:"auto_advance"`
}

type ColumnGateSpec struct {
	ColumnID      int64  `json:"column_id"`
	SpecID        int64  `json:"spec_id"`
	Position      int64  `json:"position"`
	Applicability string `json:"applicability"`
}

type CompletionProfile struct {
	ID              int64     `json:"id"`
	ProjectID       int64     `json:"project_id"`
	Name            string    `json:"name"`
	AutohostEnabled int64     `json:"autohost_enabled"`
	MaxRounds       int64     `json:"max_rounds"`
	TokenBudget     int64     `json:"token_budget"`
	StopOnDecision  int64     `json:"stop_on_decision"`
	RequireReview   int64     `json:"require_review"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type CompletionSetting struct {
	ProjectID       int64     `json:"project_id"`
	AutohostEnabled int64     `json:"autohost_enabled"`
	MaxRounds       int64     `json:"max_rounds"`
	TokenBudget     int64     `json:"token_budget"`
	StopOnDecision  int64     `json:"stop_on_decision"`
	RequireReview   int64     `json:"require_review"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type EmailSourcePollState struct {
	ID           int64        `json:"id"`
	ProjectID    int64        `json:"project_id"`
	BindingID    int64        `json:"binding_id"`
	Mailbox      string       `json:"mailbox"`
	UidValidity  int64        `json:"uid_validity"`
	LastUid      int64        `json:"last_uid"`
	BackoffUntil sql.NullTime `json:"backoff_until"`
	LastError    string       `json:"last_error"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

type ExternalUserIdentity struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	Provider     string    `json:"provider"`
	ExternalUser string    `json:"external_user"`
	DisplayName  string    `json:"display_name"`
	AvatarUrl    string    `json:"avatar_url"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ExternalWritePref struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Provider  string    `json:"provider"`
	Enabled   int64     `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type GithubReplyDelivery struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"project_id"`
	Repo        string    `json:"repo"`
	ThreadExtID string    `json:"thread_ext_id"`
	IssueID     int64     `json:"issue_id"`
	WorkspaceID int64     `json:"workspace_id"`
	EventKey    string    `json:"event_key"`
	Status      string    `json:"status"`
	CommentID   int64     `json:"comment_id"`
	CommentUrl  string    `json:"comment_url"`
	Error       string    `json:"error"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type GithubSourcePollState struct {
	ID           int64          `json:"id"`
	ProjectID    int64          `json:"project_id"`
	Repo         string         `json:"repo"`
	Stream       string         `json:"stream"`
	SinceTs      sql.NullString `json:"since_ts"`
	Etag         string         `json:"etag"`
	FailureCount int64          `json:"failure_count"`
	BackoffUntil sql.NullString `json:"backoff_until"`
	LastPolledAt sql.NullString `json:"last_polled_at"`
	LastError    string         `json:"last_error"`
}

type GithubThreadBinding struct {
	ID          int64          `json:"id"`
	ProjectID   int64          `json:"project_id"`
	Repo        string         `json:"repo"`
	ThreadExtID string         `json:"thread_ext_id"`
	IssueID     int64          `json:"issue_id"`
	WorkspaceID int64          `json:"workspace_id"`
	State       string         `json:"state"`
	EndedReason string         `json:"ended_reason"`
	LastEventID string         `json:"last_event_id"`
	LastEventAt sql.NullString `json:"last_event_at"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type IntakeDailyUsage struct {
	ID         int64  `json:"id"`
	ProjectID  int64  `json:"project_id"`
	SourceKind string `json:"source_kind"`
	Day        string `json:"day"`
	Used       int64  `json:"used"`
}

type IntakeDecision struct {
	ID                 int64         `json:"id"`
	EventID            int64         `json:"event_id"`
	ProjectID          int64         `json:"project_id"`
	ModeAtDecision     string        `json:"mode_at_decision"`
	Strength           string        `json:"strength"`
	Decision           string        `json:"decision"`
	Executed           int64         `json:"executed"`
	ReasonCode         string        `json:"reason_code"`
	ReasonText         string        `json:"reason_text"`
	MatchedRuleIdsJson string        `json:"matched_rule_ids_json"`
	PolicyVersion      int64         `json:"policy_version"`
	IssueID            sql.NullInt64 `json:"issue_id"`
	WorkspaceID        sql.NullInt64 `json:"workspace_id"`
	ConversationExtID  string        `json:"conversation_ext_id"`
	ConsumedAt         sql.NullTime  `json:"consumed_at"`
	WouldDoJson        string        `json:"would_do_json"`
	CreatedAt          time.Time     `json:"created_at"`
}

type IntakeEvent struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"project_id"`
	SourceKind  string    `json:"source_kind"`
	SourceRef   string    `json:"source_ref"`
	EventExtID  string    `json:"event_ext_id"`
	EventKind   string    `json:"event_kind"`
	ActorExtID  string    `json:"actor_ext_id"`
	ActorName   string    `json:"actor_name"`
	ThreadExtID string    `json:"thread_ext_id"`
	PayloadJson string    `json:"payload_json"`
	ReceivedAt  time.Time `json:"received_at"`
}

type IntakePolicyVersion struct {
	ID           int64     `json:"id"`
	ProjectID    int64     `json:"project_id"`
	SourceKind   string    `json:"source_kind"`
	Version      int64     `json:"version"`
	SnapshotJson string    `json:"snapshot_json"`
	CreatedAt    time.Time `json:"created_at"`
}

type IntakeProjectState struct {
	ProjectID int64     `json:"project_id"`
	Paused    int64     `json:"paused"`
	UpdatedAt time.Time `json:"updated_at"`
}

type IntakeRule struct {
	ID             int64     `json:"id"`
	ProjectID      int64     `json:"project_id"`
	SourceKind     string    `json:"source_kind"`
	Name           string    `json:"name"`
	Instruction    string    `json:"instruction"`
	ConditionsJson string    `json:"conditions_json"`
	Priority       int64     `json:"priority"`
	Enabled        int64     `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
}

type IntakeSetting struct {
	ID            int64     `json:"id"`
	ProjectID     int64     `json:"project_id"`
	SourceKind    string    `json:"source_kind"`
	Enabled       int64     `json:"enabled"`
	Mode          string    `json:"mode"`
	DailyCap      int64     `json:"daily_cap"`
	AllowListJson string    `json:"allow_list_json"`
	BotListJson   string    `json:"bot_list_json"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type Issue struct {
	ID                         int64           `json:"id"`
	ColumnID                   int64           `json:"column_id"`
	Title                      string          `json:"title"`
	Description                sql.NullString  `json:"description"`
	Priority                   sql.NullInt64   `json:"priority"`
	Position                   int64           `json:"position"`
	LifecycleStatus            string          `json:"lifecycle_status"`
	StartDate                  sql.NullString  `json:"start_date"`
	DueDate                    sql.NullString  `json:"due_date"`
	EstimateType               sql.NullString  `json:"estimate_type"`
	Estimate                   sql.NullFloat64 `json:"estimate"`
	ActualTime                 sql.NullFloat64 `json:"actual_time"`
	ExternalSource             sql.NullString  `json:"external_source"`
	ExternalID                 sql.NullString  `json:"external_id"`
	ExternalUrl                sql.NullString  `json:"external_url"`
	ExternalSnapshotAt         sql.NullTime    `json:"external_snapshot_at"`
	ExternalCommentsSnapshot   sql.NullString  `json:"external_comments_snapshot"`
	ExternalCommentsSnapshotAt sql.NullTime    `json:"external_comments_snapshot_at"`
	GoalCondition              string          `json:"goal_condition"`
	ParentIssueID              sql.NullInt64   `json:"parent_issue_id"`
	IssueType                  string          `json:"issue_type"`
	ExecWave                   int64           `json:"exec_wave"`
	ExecStatus                 string          `json:"exec_status"`
	ExecStatusReason           sql.NullString  `json:"exec_status_reason"`
	CompletionProfileID        sql.NullInt64   `json:"completion_profile_id"`
	CreatedAt                  time.Time       `json:"created_at"`
	UpdatedAt                  time.Time       `json:"updated_at"`
	CreatedBy                  sql.NullInt64   `json:"created_by"`
}

type IssueActivity struct {
	ID        int64          `json:"id"`
	IssueID   int64          `json:"issue_id"`
	Action    string         `json:"action"`
	Field     sql.NullString `json:"field"`
	OldValue  sql.NullString `json:"old_value"`
	NewValue  sql.NullString `json:"new_value"`
	Author    sql.NullString `json:"author"`
	CreatedAt time.Time      `json:"created_at"`
}

type IssueAssignee struct {
	IssueID    int64     `json:"issue_id"`
	UserID     int64     `json:"user_id"`
	AssignedAt time.Time `json:"assigned_at"`
}

type IssueChecklist struct {
	ID          int64         `json:"id"`
	IssueID     int64         `json:"issue_id"`
	Title       string        `json:"title"`
	IsCompleted int64         `json:"is_completed"`
	Position    int64         `json:"position"`
	Kind        string        `json:"kind"`
	BriefID     sql.NullInt64 `json:"brief_id"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

type IssueComment struct {
	ID        int64     `json:"id"`
	IssueID   int64     `json:"issue_id"`
	Author    string    `json:"author"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type IssueExecEvent struct {
	ID          int64          `json:"id"`
	IssueID     int64          `json:"issue_id"`
	WorkspaceID sql.NullInt64  `json:"workspace_id"`
	Kind        string         `json:"kind"`
	Summary     string         `json:"summary"`
	DetailJson  sql.NullString `json:"detail_json"`
	CostUsd     float64        `json:"cost_usd"`
	CreatedAt   time.Time      `json:"created_at"`
}

type IssueLabel struct {
	IssueID int64 `json:"issue_id"`
	LabelID int64 `json:"label_id"`
}

type IssueRouteVisit struct {
	IssueID    int64 `json:"issue_id"`
	ColumnID   int64 `json:"column_id"`
	VisitCount int64 `json:"visit_count"`
}

type Label struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"project_id"`
	Name        string    `json:"name"`
	Color       string    `json:"color"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	CreatedBy   int64     `json:"created_by"`
}

type TaskBrief struct {
	ID               int64         `json:"id"`
	IssueID          int64         `json:"issue_id"`
	Version          int64         `json:"version"`
	Goal             string        `json:"goal"`
	AcceptanceJson   string        `json:"acceptance_json"`
	ScopeInJson      string        `json:"scope_in_json"`
	ScopeOutJson     string        `json:"scope_out_json"`
	DeliveryJson     string        `json:"delivery_json"`
	ProvenanceJson   string        `json:"provenance_json"`
	IntakeDecisionID sql.NullInt64 `json:"intake_decision_id"`
	PolicyVersion    int64         `json:"policy_version"`
	CreatedBy        sql.NullInt64 `json:"created_by"`
	CreatedAt        time.Time     `json:"created_at"`
}

type WorkspaceStartQueue struct {
	ID         int64        `json:"id"`
	OwnerType  string       `json:"owner_type"`
	OwnerID    int64        `json:"owner_id"`
	IssueID    int64        `json:"issue_id"`
	Status     string       `json:"status"`
	EnqueuedAt time.Time    `json:"enqueued_at"`
	StartedAt  sql.NullTime `json:"started_at"`
}

