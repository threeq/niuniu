// STAGING (session-unification Phase 1): legacy model structs for tables that
// were renamed, merged, or removed. Copied verbatim from the pre-unification
// schema so the legacy query surface compiles; deleted in Phase 2/3.
package store

import (
	"database/sql"
	"time"
)

type AgentMessage struct {
	ID               string          `json:"id"`
	WorkspaceID      int64           `json:"workspace_id"`
	Role             string          `json:"role"`
	Content          string          `json:"content"`
	MessageID        string          `json:"message_id"`
	EventType        string          `json:"event_type"`
	ToolName         sql.NullString  `json:"tool_name"`
	ToolInput        sql.NullString  `json:"tool_input"`
	ToolUseID        sql.NullString  `json:"tool_use_id"`
	IsError          int64           `json:"is_error"`
	CostUsd          sql.NullFloat64 `json:"cost_usd"`
	NumTurns         sql.NullInt64   `json:"num_turns"`
	DurationMs       sql.NullInt64   `json:"duration_ms"`
	InputTokens      sql.NullInt64   `json:"input_tokens"`
	OutputTokens     sql.NullInt64   `json:"output_tokens"`
	HarnessRunID     sql.NullInt64   `json:"harness_run_id"`
	Attachments      sql.NullString  `json:"attachments"`
	WorkspaceAgentID sql.NullInt64   `json:"workspace_agent_id"`
	CreatedAt        time.Time       `json:"created_at"`
}

type Bot struct {
	ID               int64         `json:"id"`
	OwnerType        string        `json:"owner_type"`
	OwnerID          int64         `json:"owner_id"`
	Name             string        `json:"name"`
	Description      string        `json:"description"`
	Avatar           string        `json:"avatar"`
	DefaultProjectID sql.NullInt64 `json:"default_project_id"`
	MainWorkspaceID  sql.NullInt64 `json:"main_workspace_id"`
	Status           string        `json:"status"`
	Settings         string        `json:"settings"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

type BotRun struct {
	ID                  int64         `json:"id"`
	BotID               int64         `json:"bot_id"`
	TaskID              sql.NullInt64 `json:"task_id"`
	ProjectID           int64         `json:"project_id"`
	TriggerType         string        `json:"trigger_type"`
	TriggerRef          string        `json:"trigger_ref"`
	Status              string        `json:"status"`
	StartedAt           sql.NullTime  `json:"started_at"`
	FinishedAt          sql.NullTime  `json:"finished_at"`
	InputSummary        string        `json:"input_summary"`
	OutputSummary       string        `json:"output_summary"`
	Error               string        `json:"error"`
	CostUsd             float64       `json:"cost_usd"`
	InputTokens         int64         `json:"input_tokens"`
	OutputTokens        int64         `json:"output_tokens"`
	CacheCreationTokens int64         `json:"cache_creation_tokens"`
	CacheReadTokens     int64         `json:"cache_read_tokens"`
	AssetVersionDigest  string        `json:"asset_version_digest"`
	TraceID             string        `json:"trace_id"`
	CreatedAt           time.Time     `json:"created_at"`
	UpdatedAt           time.Time     `json:"updated_at"`
}

type BotTask struct {
	ID             int64         `json:"id"`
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
	LastActivityAt time.Time     `json:"last_activity_at"`
	ArchivedAt     sql.NullTime  `json:"archived_at"`
	AutoStart      int64         `json:"auto_start"`
	ParentTaskID   sql.NullInt64 `json:"parent_task_id"`
	Metadata       string        `json:"metadata"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

type BotTaskDependency struct {
	ID              int64     `json:"id"`
	BotID           int64     `json:"bot_id"`
	OwnerType       string    `json:"owner_type"`
	OwnerID         int64     `json:"owner_id"`
	TaskID          int64     `json:"task_id"`
	DependsOnTaskID int64     `json:"depends_on_task_id"`
	OnFailure       string    `json:"on_failure"`
	CreatedBy       string    `json:"created_by"`
	CreatedAt       time.Time `json:"created_at"`
}

type BotTaskMessage struct {
	ID              int64          `json:"id"`
	BotID           int64          `json:"bot_id"`
	OwnerType       string         `json:"owner_type"`
	OwnerID         int64          `json:"owner_id"`
	TaskID          int64          `json:"task_id"`
	TaskRunID       sql.NullInt64  `json:"task_run_id"`
	Kind            string         `json:"kind"`
	SenderRole      string         `json:"sender_role"`
	Content         string         `json:"content"`
	Payload         string         `json:"payload"`
	MessageID       sql.NullString `json:"message_id"`
	ThreadID        sql.NullString `json:"thread_id"`
	ParentMessageID sql.NullString `json:"parent_message_id"`
	IdempotencyKey  string         `json:"idempotency_key"`
	DeliveredAt     sql.NullTime   `json:"delivered_at"`
	ReadAt          sql.NullTime   `json:"read_at"`
	CreatedAt       time.Time      `json:"created_at"`
}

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

type BotWorkspaceProvenance struct {
	WorkspaceID int64     `json:"workspace_id"`
	SourceType  string    `json:"source_type"`
	SourceRef   string    `json:"source_ref"`
	UpdatedAt   time.Time `json:"updated_at"`
}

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

type Comment struct {
	ID           int64         `json:"id"`
	WorkspaceID  int64         `json:"workspace_id"`
	Repo         string        `json:"repo"`
	FilePath     string        `json:"file_path"`
	LineNumber   sql.NullInt64 `json:"line_number"`
	Content      string        `json:"content"`
	SentToAgent  sql.NullBool  `json:"sent_to_agent"`
	CreatedAt    time.Time     `json:"created_at"`
	Side         string        `json:"side"`
	CommitSha    string        `json:"commit_sha"`
	BlobSha      string        `json:"blob_sha"`
	ContextLines string        `json:"context_lines"`
	Resolved     bool          `json:"resolved"`
	ResolvedAt   sql.NullTime  `json:"resolved_at"`
	ResolvedBy   string        `json:"resolved_by"`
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

type PinnedMessage struct {
	ID          int64     `json:"id"`
	WorkspaceID int64     `json:"workspace_id"`
	MessageID   string    `json:"message_id"`
	Role        string    `json:"role"`
	Preview     string    `json:"preview"`
	CreatedAt   time.Time `json:"created_at"`
}

type ScheduleRun struct {
	ID          int64     `json:"id"`
	ScheduleID  int64     `json:"schedule_id"`
	WorkspaceID int64     `json:"workspace_id"`
	Status      string    `json:"status"`
	Message     string    `json:"message"`
	CreatedAt   time.Time `json:"created_at"`
}

type SessionState struct {
	ID                int64     `json:"id"`
	WorkspaceID       int64     `json:"workspace_id"`
	SessionID         string    `json:"session_id"`
	RepoStates        string    `json:"repo_states"`
	LastUserMsg       string    `json:"last_user_msg"`
	LastContextTokens int64     `json:"last_context_tokens"`
	SnapshotAt        time.Time `json:"snapshot_at"`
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

type Workspace struct {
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
}

type WorkspaceCost struct {
	ID           int64          `json:"id"`
	WorkspaceID  int64          `json:"workspace_id"`
	SessionID    sql.NullString `json:"session_id"`
	MessageID    sql.NullString `json:"message_id"`
	CostUsd      float64        `json:"cost_usd"`
	NumTurns     int64          `json:"num_turns"`
	DurationMs   int64          `json:"duration_ms"`
	HarnessRunID sql.NullInt64  `json:"harness_run_id"`
	CreatedAt    time.Time      `json:"created_at"`
}

type WorkspaceEnv struct {
	ID          int64     `json:"id"`
	WorkspaceID int64     `json:"workspace_id"`
	Key         string    `json:"key"`
	Value       string    `json:"value"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type WorkspaceKb struct {
	ID          int64     `json:"id"`
	WorkspaceID int64     `json:"workspace_id"`
	KbID        int64     `json:"kb_id"`
	DatasetPath string    `json:"dataset_path"`
	CreatedAt   time.Time `json:"created_at"`
}

type WorkspaceLocalRunner struct {
	WorkspaceID        int64     `json:"workspace_id"`
	LocalDir           string    `json:"local_dir"`
	PromptSnippet      string    `json:"prompt_snippet"`
	AllowedCommands    string    `json:"allowed_commands"`
	AlwaysAllowPersist int64     `json:"always_allow_persist"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type WorkspacePin struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	WorkspaceID int64     `json:"workspace_id"`
	PinnedAt    time.Time `json:"pinned_at"`
}

type WorkspaceQueue struct {
	ID          int64          `json:"id"`
	WorkspaceID int64          `json:"workspace_id"`
	Content     string         `json:"content"`
	Position    float64        `json:"position"`
	Source      string         `json:"source"`
	Attachments sql.NullString `json:"attachments"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type WorkspaceSceneLayer struct {
	ID             int64         `json:"id"`
	WorkspaceID    int64         `json:"workspace_id"`
	SceneID        sql.NullInt64 `json:"scene_id"`
	Position       int64         `json:"position"`
	IsBase         int64         `json:"is_base"`
	BaseDefinition string        `json:"base_definition"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

type WorkspaceSceneProjection struct {
	WorkspaceID         int64        `json:"workspace_id"`
	Digest              string       `json:"digest"`
	ProjectedDefinition string       `json:"projected_definition"`
	MissingCredentials  string       `json:"missing_credentials"`
	InstallFailures     string       `json:"install_failures"`
	HotAppliedAt        sql.NullTime `json:"hot_applied_at"`
	RestartRequired     int64        `json:"restart_required"`
	RecomputedAt        time.Time    `json:"recomputed_at"`
	DismissedPlugins    string       `json:"dismissed_plugins"`
}

type WorkspaceSchedule struct {
	ID             int64        `json:"id"`
	WorkspaceID    int64        `json:"workspace_id"`
	Name           string       `json:"name"`
	DefaultMessage string       `json:"default_message"`
	ScheduleType   string       `json:"schedule_type"`
	CronExpr       string       `json:"cron_expr"`
	RunAt          sql.NullTime `json:"run_at"`
	Enabled        int64        `json:"enabled"`
	FiredAt        sql.NullTime `json:"fired_at"`
	LastRunAt      sql.NullTime `json:"last_run_at"`
	ActionKind     string       `json:"action_kind"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

type WorkspaceShare struct {
	ID           int64        `json:"id"`
	WorkspaceID  int64        `json:"workspace_id"`
	TokenHash    string       `json:"token_hash"`
	PasswordHash string       `json:"password_hash"`
	ExpiresAt    time.Time    `json:"expires_at"`
	CreatedBy    int64        `json:"created_by"`
	RevokedAt    sql.NullTime `json:"revoked_at"`
	LastAccessAt sql.NullTime `json:"last_access_at"`
	AllowChat    int64        `json:"allow_chat"`
	CreatedAt    time.Time    `json:"created_at"`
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

type WorkspaceStat struct {
	WorkspaceID         int64        `json:"workspace_id"`
	OwnerType           string       `json:"owner_type"`
	OwnerID             int64        `json:"owner_id"`
	UserMessageCount    int64        `json:"user_message_count"`
	AiMessageCount      int64        `json:"ai_message_count"`
	InteractionCount    int64        `json:"interaction_count"`
	TotalTurns          int64        `json:"total_turns"`
	TotalDurationMs     int64        `json:"total_duration_ms"`
	InputTokens         int64        `json:"input_tokens"`
	OutputTokens        int64        `json:"output_tokens"`
	CacheCreationTokens int64        `json:"cache_creation_tokens"`
	CacheReadTokens     int64        `json:"cache_read_tokens"`
	LastActivityAt      sql.NullTime `json:"last_activity_at"`
	UpdatedAt           time.Time    `json:"updated_at"`
}

type WorkspaceTask struct {
	ID           int64         `json:"id"`
	WorkspaceID  int64         `json:"workspace_id"`
	AgentTaskID  string        `json:"agent_task_id"`
	Subject      string        `json:"subject"`
	Description  string        `json:"description"`
	ActiveForm   string        `json:"active_form"`
	Status       string        `json:"status"`
	Phase        string        `json:"phase"`
	MessageID    string        `json:"message_id"`
	BatchID      string        `json:"batch_id"`
	HarnessRunID sql.NullInt64 `json:"harness_run_id"`
	StartedAt    sql.NullTime  `json:"started_at"`
	CompletedAt  sql.NullTime  `json:"completed_at"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

type WorkspaceTokenHourly struct {
	WorkspaceID         int64     `json:"workspace_id"`
	BucketHour          time.Time `json:"bucket_hour"`
	InputTokens         int64     `json:"input_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	InteractionCount    int64     `json:"interaction_count"`
}

type Worktree struct {
	ID           int64     `json:"id"`
	WorkspaceID  int64     `json:"workspace_id"`
	RepositoryID int64     `json:"repository_id"`
	WorktreePath string    `json:"worktree_path"`
	Branch       string    `json:"branch"`
	BaseBranch   string    `json:"base_branch"`
	CreatedAt    time.Time `json:"created_at"`
}
