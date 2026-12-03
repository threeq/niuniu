package dsh

import "encoding/json"

// This file holds the ACP wire types for DSH's `dsh --profile acp` mode.
//
// DSH speaks the STANDARD ACP surface (design §3.1), which is the same family
// the cursor backend speaks — deliberately NOT the Goose-flavored variant:
//
//   - `session/update` is a flat, discriminated update (`update.sessionUpdate`).
//   - `session/request_permission` is a REQUEST carrying an id; the client must
//     answer with a JSON-RPC *response* selecting an option.
//   - a turn ends via the `session/prompt` RESPONSE (`stopReason`), not a status
//     field inside an update.
//
// DSH additionally reports `usage_update` (context pressure, NOT billable
// tokens — design §3.3), `config_option_update`, and supports
// `session/list` / `session/resume` / `session/close`.

// --- JSON-RPC envelopes ---

type rpcResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// --- Host→agent requests ---

// initializeParams is the ACP handshake. ACP v1 is the NUMBER 1.
type initializeParams struct {
	ProtocolVersion    int        `json:"protocolVersion"`
	ClientCapabilities clientCaps `json:"clientCapabilities"`
	ClientInfo         clientInfo `json:"clientInfo"`
}

type clientCaps struct {
	FS       fsCaps `json:"fs"`
	Terminal bool   `json:"terminal"`
}

// fsCaps declares whether the CLIENT proxies filesystem operations. niuniu
// declares false for both: DSH runs inside the worktree and uses its own tools.
// (DSH also rejects client-side fs/terminal operations — design §3.3.)
type fsCaps struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// authenticateParams selects an ACP auth method. DSH's `authenticate` is a
// no-op; credentials travel via the NIUNIU_DSH_KEY_P<id> env vars.
type authenticateParams struct {
	MethodID string `json:"methodId"`
}

// newSessionParams creates a fresh session rooted at an absolute cwd.
type newSessionParams struct {
	Cwd        string `json:"cwd"`
	McpServers []any  `json:"mcpServers"`
}

// resumeSessionParams reopens a persisted session. DSH requires the cwd to
// match the original session (design §3.3).
type resumeSessionParams struct {
	SessionID  string `json:"sessionId"`
	Cwd        string `json:"cwd"`
	McpServers []any  `json:"mcpServers"`
}

// listSessionsParams lists resumable sessions, optionally filtered by cwd.
type listSessionsParams struct {
	Cwd string `json:"cwd,omitempty"`
}

type closeSessionParams struct {
	SessionID string `json:"sessionId"`
}

// setConfigOptionParams updates one session config option (`model` today).
// The value is the opaque string DSH itself offered in `configOptions`.
type setConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type setConfigOptionResult struct {
	ConfigOptions json.RawMessage `json:"configOptions"`
}

// promptParams delivers one user turn as ACP content blocks.
type promptParams struct {
	SessionID string `json:"sessionId"`
	Prompt    []any  `json:"prompt"`
}

// cancelParams asks the agent to abort the in-flight turn (notification).
type cancelParams struct {
	SessionID string `json:"sessionId"`
}

// --- Agent→host notifications ---

type sessionUpdateNotification struct {
	SessionID string        `json:"sessionId"`
	Update    sessionUpdate `json:"update"`
}

// sessionUpdate is the standard ACP discriminated update. Only the fields that
// belong to the named variant are populated.
type sessionUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`

	// agent_message_chunk / agent_thought_chunk / user_message_chunk
	Content *contentBlock `json:"content"`

	// tool_call / tool_call_update
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`

	// usage_update: context pressure only (used/size), not billable tokens.
	Used int64 `json:"used"`
	Size int64 `json:"size"`

	// config_option_update: the full refreshed option list.
	ConfigOptions json.RawMessage `json:"configOptions"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// requestPermissionParams is the `session/request_permission` payload. It is a
// REQUEST (carries an id) that the client answers with a response selecting an
// option.
type requestPermissionParams struct {
	SessionID string              `json:"sessionId"`
	ToolCall  *permissionToolCall `json:"toolCall"`
	Options   []permissionOption  `json:"options"`
}

type permissionToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	RawInput   json.RawMessage `json:"rawInput"`
}

// permissionOption is one offered decision. DSH only offers allow-once /
// reject-once (design §3.3); `kind` is the spec's machine-readable classifier.
type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// permissionOutcome is the client's answer. "selected" carries the chosen
// optionId; "cancelled" aborts the request.
type permissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type permissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}

// promptResult is the `session/prompt` response; stopReason terminates the turn.
type promptResult struct {
	StopReason string `json:"stopReason"`
}

// sessionInfo is one entry of a `session/list` response.
type sessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type listSessionsResult struct {
	Sessions []sessionInfo `json:"sessions"`
}

// configOptionUpdateNotification is the top-level `config_option_update`
// notification DSH may emit after the model changes.
type configOptionUpdateNotification struct {
	SessionID     string          `json:"sessionId"`
	ConfigOptions json.RawMessage `json:"configOptions"`
}

// newSessionResult is the `session/new` response. configOptions is kept raw so
// the model-config mapping (a separate concern) can consume it without this
// backend pinning DSH's opaque option shape.
type newSessionResult struct {
	SessionID     string          `json:"sessionId"`
	ConfigOptions json.RawMessage `json:"configOptions"`
}
