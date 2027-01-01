package node

import "github.com/niuniu-dev/niuniu/internal/event"

// Cross-node job protocol frames (task #148). The protocol is shared by the
// personal-edition owner nodes and the team-edition org worker pool: the
// control plane addresses a node by its owner-scoped node id and this one
// frame set carries task dispatch, messages, cancellation, streaming events,
// persistence forwarding and outcome reporting.
const (
	// Server -> node commands.
	FrameJobStart   = "job_start"
	FrameJobMessage = "job_message"
	FrameJobCancel  = "job_cancel"
	FrameJobClear   = "job_clear"

	// Node -> server frames.
	FrameJobAck           = "job_ack"
	FrameJobEvent         = "job_event"
	FrameJobBroadcast     = "job_broadcast"
	FrameJobSessionStatus = "job_session_status"
	FrameJobOutcome       = "job_outcome"
	FrameJobReconcile     = "job_reconcile"
	FrameJobState         = "job_state"

	// Remote terminal proxy frames (control plane <-> node), used for Terminal
	// tasks assigned to a remote execution node.
	FrameTermOpen   = "term_open"
	FrameTermInput  = "term_input"
	FrameTermResize = "term_resize"
	FrameTermClose  = "term_close"
	FrameTermOutput = "term_output"
	FrameTermExit   = "term_exit"
)

// ServerCommandFrame is the server -> node envelope for job commands. It is
// sent over the authenticated node WebSocket; it deliberately uses a plain
// envelope (not SignedFrame) because server->node frames are not signed by the
// node identity.
type ServerCommandFrame struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
}

// JobRepoSpec describes one project repository the node must materialize as a
// worktree inside the job workspace.
type JobRepoSpec struct {
	RepositoryID   int64  `json:"repository_id"`
	Name           string `json:"name"`
	RemoteURL      string `json:"remote_url,omitempty"`
	Branch         string `json:"branch,omitempty"`
	BaseBranch     string `json:"base_branch,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
	WorktreePath   string `json:"worktree_path,omitempty"`
}

// JobFileSpec is one projected workspace file (instructions, .mcp.json,
// sub-agent/skill materialization, etc.).
type JobFileSpec struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    string `json:"mode,omitempty"`
}

// JobStartPayload is the full execution snapshot the control plane dispatches
// to a node. It is self-contained: the node can provision its local workspace,
// write projected scene files, inject ephemeral env and start the agent CLI
// without reading the control-plane database.
type JobStartPayload struct {
	JobID           string            `json:"job_id"`
	SessionID       int64             `json:"session_id"`
	RunID           int64             `json:"run_id,omitempty"`
	OwnerType       string            `json:"owner_type"`
	OwnerID         int64             `json:"owner_id"`
	Kind            string            `json:"kind"` // main | agent
	Title           string            `json:"title,omitempty"`
	Prompt          string            `json:"prompt"`
	Attachments     string            `json:"attachments,omitempty"`
	CliType         string            `json:"cli_type,omitempty"`
	PermissionMode  string            `json:"permission_mode,omitempty"`
	Language        string            `json:"language,omitempty"`
	WorkspaceDir    string            `json:"workspace_dir,omitempty"`
	Repos           []JobRepoSpec     `json:"repos,omitempty"`
	Files           []JobFileSpec     `json:"files,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	MCPServers      string            `json:"mcp_servers,omitempty"`
	// MCP generation inputs for the node runtime (the control-plane-issued
	// workspace MCP token + scene-projected tool-group flags and inline scene
	// MCP server configs).
	MCPSessionToken      string                    `json:"mcp_session_token,omitempty"`
	MCPDisableToolGroups []string                  `json:"mcp_disable_tool_groups,omitempty"`
	MCPEnableToolGroups  []string                  `json:"mcp_enable_tool_groups,omitempty"`
	MCPExtraServers      map[string]map[string]any `json:"mcp_extra_servers,omitempty"`
	ControlPlaneURL      string                    `json:"control_plane_url,omitempty"`
	SceneIDs        []int64           `json:"scene_ids,omitempty"`
	SceneSelection  string            `json:"scene_selection,omitempty"`
	SnapshotDigest  string            `json:"snapshot_digest,omitempty"`
	ProjectID       int64             `json:"project_id,omitempty"`
	BotID           int64             `json:"bot_id,omitempty"`
}

// JobMessagePayload delivers a follow-up instruction/answer to a running job.
type JobMessagePayload struct {
	JobID          string `json:"job_id"`
	SessionID      int64  `json:"session_id"`
	Content        string `json:"content"`
	Attachments    string `json:"attachments,omitempty"`
	System         bool   `json:"system,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Env refreshes the task-scoped in-memory env overlay (e.g. Provider
	// credentials) for this turn. Optional; never persisted by the node.
	Env map[string]string `json:"env,omitempty"`
}

// JobCancelPayload stops a running job on the node.
type JobCancelPayload struct {
	JobID     string `json:"job_id"`
	SessionID int64  `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
}

// JobClearPayload detaches the agent session (new conversation) for a job.
type JobClearPayload struct {
	JobID     string `json:"job_id"`
	SessionID int64  `json:"session_id"`
}

// JobAckPayload acknowledges a start/message/cancel command.
type JobAckPayload struct {
	JobID     string `json:"job_id"`
	SessionID int64  `json:"session_id"`
	Action    string `json:"action"` // start | message | cancel | clear
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
	QueueID   int64  `json:"queue_id,omitempty"`
}

// JobMessageRow mirrors one durable session_messages insertion/update forwarded
// from the node runtime to the control plane.
type JobMessageRow struct {
	ID           string   `json:"id"`
	SessionID    int64    `json:"session_id"`
	AgentID      int64    `json:"agent_id,omitempty"`
	Role         string   `json:"role"`
	Content      string   `json:"content"`
	MessageID    string   `json:"message_id,omitempty"`
	EventType    string   `json:"event_type,omitempty"`
	ToolName     string   `json:"tool_name,omitempty"`
	ToolInput    string   `json:"tool_input,omitempty"`
	ToolUseID    string   `json:"tool_use_id,omitempty"`
	IsError      bool     `json:"is_error,omitempty"`
	CostUsd      *float64 `json:"cost_usd,omitempty"`
	NumTurns     *int64   `json:"num_turns,omitempty"`
	DurationMs   *int64   `json:"duration_ms,omitempty"`
	InputTokens  *int64   `json:"input_tokens,omitempty"`
	OutputTokens *int64   `json:"output_tokens,omitempty"`
	Attachments  string   `json:"attachments,omitempty"`
}

// JobEventPayload carries a durable message create or content update.
type JobEventPayload struct {
	JobID     string         `json:"job_id"`
	SessionID int64          `json:"session_id"`
	Action    string         `json:"action"` // create | update_content
	Row       *JobMessageRow `json:"row,omitempty"`
	UpdateID  string         `json:"update_id,omitempty"`
	Content   string         `json:"content,omitempty"`
}

// JobBroadcastPayload carries a live streaming OutputEvent for the control
// plane's SSE hub (deltas, tool progress, queue updates, idle markers).
type JobBroadcastPayload struct {
	JobID     string            `json:"job_id"`
	SessionID int64             `json:"session_id"`
	Event     event.OutputEvent `json:"event"`
}

// JobSessionStatusPayload reports a workspace status transition produced by the
// node-side agent runtime (running / needs_review / attention / error).
type JobSessionStatusPayload struct {
	JobID     string `json:"job_id"`
	SessionID int64  `json:"session_id"`
	Status    string `json:"status"`
}

// JobOutcomePayload reports a finished agent turn (agent_done / agent_failed)
// with usage/cost metadata, mirroring the local agentproxy eventBus publish.
type JobOutcomePayload struct {
	JobID               string  `json:"job_id"`
	SessionID           int64   `json:"session_id"`
	Type                string  `json:"type"` // agent_done | agent_failed
	Content             string  `json:"content,omitempty"`
	SystemTurn          bool    `json:"system_turn,omitempty"`
	TurnUserMsgID       string  `json:"turn_user_msg_id,omitempty"`
	CostUsd             float64 `json:"cost_usd,omitempty"`
	InputTokens         int     `json:"input_tokens,omitempty"`
	OutputTokens        int     `json:"output_tokens,omitempty"`
	CacheCreationTokens int     `json:"cache_creation_tokens,omitempty"`
	CacheReadTokens     int     `json:"cache_read_tokens,omitempty"`
}

// JobState is the node's view of one job's liveness for reconnect
// reconciliation.
type JobState struct {
	JobID        string `json:"job_id"`
	SessionID    int64  `json:"session_id"`
	Active       bool   `json:"active"`
	Status       string `json:"status,omitempty"`
	WorkspaceDir string `json:"workspace_dir,omitempty"`
}

// JobStatePayload is both the control-plane reconcile request and the node's
// reply listing the jobs it currently owns.
type JobStatePayload struct {
	JobID     string     `json:"job_id,omitempty"`
	SessionID int64      `json:"session_id,omitempty"`
	Active    bool       `json:"active,omitempty"`
	Status    string     `json:"status,omitempty"`
	Jobs      []JobState `json:"jobs,omitempty"`
}

// TermOpenPayload asks the node to start a PTY shell for a remote terminal
// session. Env is ephemeral (never persisted on the node).
type TermOpenPayload struct {
	TermID       string            `json:"term_id"`
	SessionID    int64             `json:"session_id"`
	OwnerType    string            `json:"owner_type"`
	OwnerID      int64             `json:"owner_id"`
	WorkspaceDir string            `json:"workspace_dir,omitempty"`
	Rows         uint16            `json:"rows,omitempty"`
	Cols         uint16            `json:"cols,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
}

// TermInputPayload carries base64 terminal input bytes.
type TermInputPayload struct {
	TermID string `json:"term_id"`
	Data   string `json:"data"`
}

// TermResizePayload resizes the remote PTY.
type TermResizePayload struct {
	TermID string `json:"term_id"`
	Rows   uint16 `json:"rows"`
	Cols   uint16 `json:"cols"`
}

// TermClosePayload closes the remote PTY.
type TermClosePayload struct {
	TermID string `json:"term_id"`
}

// TermOutputPayload carries base64 PTY output bytes.
type TermOutputPayload struct {
	TermID string `json:"term_id"`
	Data   string `json:"data"`
}

// TermExitPayload reports PTY termination.
type TermExitPayload struct {
	TermID string `json:"term_id"`
	Code   int    `json:"code,omitempty"`
	Error  string `json:"error,omitempty"`
}
