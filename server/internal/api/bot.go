package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type BotHandler struct {
	svc   *service.BotService
	Authz *service.Authz
	DB    *sql.DB
	// Memories and Context are optional services for four-scope Bot memory and
	// the Context Assembler REST surface.
	Memories *service.BotMemoryService
	Context  *service.BotContextService
	// MemoryAuto imports Claude auto-memory files for Bot main conversations
	// and captures session outcomes. Optional.
	MemoryAuto *service.BotMemoryAutoCapture
	// Unified is the cross-store memory layer (scope mapping, promotion,
	// demotion, native sync, observability).
	Unified *service.UnifiedMemoryService
	// Layers aggregates every memory layer for the Bot sidebar panel and owns
	// confirmed reset of file-backed session/native memory.
	Layers *service.BotMemoryLayersService
	// Hub backs the layered memory center (issue #20): aggregate overview,
	// workspace session memory, niuniu-agent native memory and other local
	// sources.
	Hub *service.BotMemoryHubService
	// Assets is the operational-layer asset, version, audit and policy-gate
	// service (Phase 2).
	Assets *service.BotAssetService
	// Automations is the schedule/event automation service (Phase 3).
	Automations *service.BotAutomationService
	// Connectors, Skills and Policy are the Phase 4 connector binding, skill
	// lifecycle and server-side policy engine services.
	Connectors *service.BotConnectorService
	Skills     *service.BotSkillService
	Policy     *service.BotPolicyService
	// Observability and Safety back the Phase 5 stats, evaluation, security
	// audit and emergency control endpoints.
	Observability *service.BotObservabilityService
	Safety        *service.BotSafetyService
	// IM backs proactive Bot IM sending (MCP tool + REST API).
	IM *service.IMBotService
	// Groups lists the discussion groups a Bot belongs to (owner-scoped).
	Groups *service.BotGroupService
	// Proxy is optional; when wired, ResetMain also tears down the live
	// agentproxy session for the main workspace before clearing the DB state.
	Proxy *agentproxy.AgentProxy
}

func NewBotHandler(svc *service.BotService, authz *service.Authz) *BotHandler {
	return &BotHandler{svc: svc, Authz: authz}
}

type botOwnerSpec struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

type BotResponse struct {
	ID                int64           `json:"id"`
	OwnerType         string          `json:"owner_type"`
	OwnerID           int64           `json:"owner_id"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	Avatar            string          `json:"avatar"`
	DefaultProjectID  *int64          `json:"default_project_id"`
	MainSessionID     *int64          `json:"main_session_id"`
	MainSessionStatus *string         `json:"main_session_status"`
	AgentStatus       *string         `json:"agent_status"`
	Status            string          `json:"status"`
	Settings          json.RawMessage `json:"settings"`
	NodeID            *int64          `json:"node_id"`
	Node              *service.BotNodeInfo `json:"node,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

type BotProjectResponse struct {
	BotID              int64     `json:"bot_id"`
	ProjectID          int64     `json:"project_id"`
	IsDefault          bool      `json:"is_default"`
	Role               string    `json:"role"`
	CreatedAt          time.Time `json:"created_at"`
	ProjectName        string    `json:"project_name,omitempty"`
	ProjectDescription string    `json:"project_description,omitempty"`
	ProjectStatus      string    `json:"project_status,omitempty"`
}

type BotTaskResponse struct {
	ID             int64           `json:"id"`
	BotID          int64           `json:"bot_id"`
	OwnerType      string          `json:"owner_type"`
	OwnerID        int64           `json:"owner_id"`
	ProjectID      *int64          `json:"project_id"`
	WorkspaceID    *int64          `json:"session_id"`
	TaskType       string          `json:"task_type"`
	Title          string          `json:"title"`
	Status         string          `json:"status"`
	Source         string          `json:"source"`
	SourceRef      string          `json:"source_ref"`
	CreatedBy      *int64          `json:"created_by"`
	BotRunID       *int64          `json:"bot_run_id"`
	LastActivityAt time.Time       `json:"last_activity_at"`
	ArchivedAt     *time.Time      `json:"archived_at"`
	Metadata       json.RawMessage `json:"metadata"`
	// Aggregated across all worktrees of the task workspace (one task-level
	// code-change indicator instead of per-project/per-repo breakdowns).
	ChangesCount int `json:"changes_count"`
	AheadCount   int `json:"ahead_count"`
	// Structured Task Contract (metadata.task_contract), terminal result
	// summary (metadata.task_result) and newest progress/question/result
	// message are exposed for the main conversation and task page (task #52).
	Contract        json.RawMessage        `json:"contract,omitempty"`
	Result          json.RawMessage        `json:"result,omitempty"`
	LatestProgress  *BotTaskMessageSummary `json:"latest_progress,omitempty"`
	AutoStart       bool                   `json:"auto_start"`
	ParentSessionID *int64                 `json:"parent_session_id,omitempty"`
	NodeID          *int64                 `json:"node_id"`
	ExecutionNode   json.RawMessage        `json:"execution_node,omitempty"`
	CreatedAt       time.Time              `json:"created_at"`
	UpdatedAt       time.Time              `json:"updated_at"`
}

type BotRunResponse struct {
	ID                  int64      `json:"id"`
	BotID               int64      `json:"bot_id"`
	TaskID              *int64     `json:"session_id"`
	ProjectID           int64      `json:"project_id"`
	TriggerType         string     `json:"trigger_type"`
	TriggerRef          string     `json:"trigger_ref"`
	Status              string     `json:"status"`
	StartedAt           *time.Time `json:"started_at"`
	FinishedAt          *time.Time `json:"finished_at"`
	InputSummary        string     `json:"input_summary"`
	OutputSummary       string     `json:"output_summary"`
	Error               string     `json:"error"`
	CostUSD             float64    `json:"cost_usd"`
	InputTokens         int64      `json:"input_tokens"`
	OutputTokens        int64      `json:"output_tokens"`
	CacheCreationTokens int64      `json:"cache_creation_tokens"`
	CacheReadTokens     int64      `json:"cache_read_tokens"`
	AssetVersionDigest  string     `json:"asset_version_digest"`
	TraceID             string     `json:"trace_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

func nullableInt64(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func nullableTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func rawJSONOrEmpty(raw string) json.RawMessage {
	if strings.TrimSpace(raw) == "" || !json.Valid([]byte(raw)) {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(raw)
}

func toBotResponse(b store.Bot) BotResponse {
	return BotResponse{
		ID:                b.ID,
		OwnerType:         b.OwnerType,
		OwnerID:           b.OwnerID,
		Name:              b.Name,
		Description:       b.Description,
		Avatar:            b.Avatar,
		DefaultProjectID:  nullableInt64(b.DefaultProjectID),
		MainSessionID:     nullableInt64(b.MainSessionID),
		MainSessionStatus: nullableString(b.MainSessionStatus),
		AgentStatus:       nullableString(b.MainSessionAgentStatus),
		Status:            b.Status,
		Settings:          rawJSONOrEmpty(b.Settings),
		CreatedAt:         b.CreatedAt,
		UpdatedAt:         b.UpdatedAt,
	}
}

// botResponseFor adds runtime node info (node_id / node summary) to a BotResponse.
func (h *BotHandler) botResponseFor(ctx context.Context, b store.Bot) BotResponse {
	r := toBotResponse(b)
	if h.svc == nil {
		return r
	}
	owner := service.OwnerRef{Type: b.OwnerType, ID: b.OwnerID}
	if info := h.svc.BotNodeSummary(ctx, owner, b.ID); info != nil {
		id := info.ID
		r.NodeID = &id
		r.Node = info
	}
	return r
}

func executionNodeRawFromMetadata(metadata string) json.RawMessage {
	if strings.TrimSpace(metadata) == "" {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(metadata), &obj) != nil {
		return nil
	}
	if v, ok := obj["execution_node"]; ok && len(v) > 0 {
		return v
	}
	return nil
}

func toBotProjectResponse(bp store.BotProject) BotProjectResponse {
	return BotProjectResponse{
		BotID:     bp.BotID,
		ProjectID: bp.ProjectID,
		IsDefault: bp.IsDefault == 1,
		Role:      bp.Role,
		CreatedAt: bp.CreatedAt,
	}
}

func toBotProjectRowResponse(bp store.ListBotProjectsRow) BotProjectResponse {
	return BotProjectResponse{
		BotID:              bp.BotID,
		ProjectID:          bp.ProjectID,
		IsDefault:          bp.IsDefault == 1,
		Role:               bp.Role,
		CreatedAt:          bp.CreatedAt,
		ProjectName:        bp.ProjectName,
		ProjectDescription: bp.ProjectDescription,
		ProjectStatus:      bp.ProjectStatus,
	}
}

func toBotTaskResponse(t store.Session) BotTaskResponse {
	return BotTaskResponse{
		ID:              t.ID,
		BotID:           nullInt64Int(t.BotID),
		OwnerType:       t.OwnerType,
		OwnerID:         t.OwnerID,
		ProjectID:       nullableInt64(t.ProjectID),
		WorkspaceID:     nullableInt64(sql.NullInt64{Int64: t.ID, Valid: t.ID > 0}),
		TaskType:        t.Kind,
		Title:           t.Title,
		Status:          t.Status,
		Source:          t.Source,
		SourceRef:       t.SourceRef,
		CreatedBy:       nullableInt64(t.CreatedBy),
		BotRunID:        nil,
		LastActivityAt:  t.LastActivityAt,
		ArchivedAt:      nullableTime(t.ArchivedAt),
		Metadata:        rawJSONOrEmpty(t.Metadata),
		Contract:        taskContractRaw(t.Metadata),
		Result:          service.TaskResultFromMetadata(t.Metadata),
		AutoStart:       t.AutoStart != 0,
		ParentSessionID: nullableInt64(t.ParentSessionID),
		CreatedAt:       t.CreatedAt,
		UpdatedAt:       t.UpdatedAt,
	}
}

func taskContractRaw(metadata string) json.RawMessage {
	c := service.TaskContractFromMetadata(metadata)
	if c == nil {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	return b
}

// taskResponse enriches a single task response with the aggregated git
// change/ahead counts of its workspace.
func (h *BotHandler) taskResponse(ctx context.Context, t store.Session) BotTaskResponse {
	responses := h.taskResponses(ctx, []store.Session{t})
	if len(responses) == 0 {
		return toBotTaskResponse(t)
	}
	return responses[0]
}

// taskResponses converts tasks to responses and batch-computes the aggregated
// workspace git counts once for the whole list.
func (h *BotHandler) taskResponses(ctx context.Context, tasks []store.Session) []BotTaskResponse {
	resp := make([]BotTaskResponse, 0, len(tasks))
	if len(tasks) == 0 {
		return resp
	}
	var git map[int64]service.BotTaskWorkspaceGit
	if h.svc != nil {
		ids := make([]int64, 0, len(tasks))
		for _, t := range tasks {
			if t.ID > 0 {
				ids = append(ids, t.ID)
			}
		}
		git = h.svc.WorkspaceGitSummaries(ctx, ids)
	}
	for _, t := range tasks {
		row := toBotTaskResponse(t)
		if t.ID > 0 {
			if g, ok := git[t.ID]; ok {
				row.ChangesCount = g.ChangesCount
				row.AheadCount = g.AheadCount
			}
			if h.svc != nil {
				if nid := h.svc.SessionExecutionNodeID(ctx, t.ID); nid > 0 {
					row.NodeID = &nid
				}
			}
			row.ExecutionNode = executionNodeRawFromMetadata(t.Metadata)
		}
		if h.svc != nil {
			if msg := h.svc.LatestTaskProgress(ctx, t); msg != nil {
				summary := BotTaskMessageSummary{
					ID:         msg.ID,
					Kind:       msg.Kind,
					SenderRole: msg.SenderRole,
					Content:    msg.Content,
					CreatedAt:  msg.CreatedAt,
				}
				row.LatestProgress = &summary
			}
		}
		resp = append(resp, row)
	}
	return resp
}

func toBotRunResponse(r store.SessionRun) BotRunResponse {
	return BotRunResponse{
		ID:                  r.ID,
		BotID:               nullInt64Int(r.BotID),
		TaskID:              nullableInt64(r.SessionID),
		ProjectID:           nullInt64Int(r.ProjectID),
		TriggerType:         r.TriggerType,
		TriggerRef:          r.TriggerRef,
		Status:              r.Status,
		StartedAt:           nullableTime(r.StartedAt),
		FinishedAt:          nullableTime(r.FinishedAt),
		InputSummary:        r.InputSummary,
		OutputSummary:       r.OutputSummary,
		Error:               r.Error,
		CostUSD:             r.CostUsd,
		InputTokens:         r.InputTokens,
		OutputTokens:        r.OutputTokens,
		CacheCreationTokens: r.CacheCreationTokens,
		CacheReadTokens:     r.CacheReadTokens,
		AssetVersionDigest:  r.AssetVersionDigest,
		TraceID:             r.TraceID,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}
}

func lookupBotOwner(ctx context.Context, db *sql.DB, botID int64) (service.OwnerRef, bool) {
	if db == nil || botID <= 0 {
		return service.OwnerRef{}, false
	}
	bot, err := store.Wrap(db).Queries().GetBot(ctx, botID)
	if err != nil || bot.OwnerType == "" {
		return service.OwnerRef{}, false
	}
	return service.OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}, true
}

func (h *BotHandler) resolveOwner(c *gin.Context, forWrite bool) (service.OwnerRef, int64, bool) {
	uid := c.GetInt64("auth_user_id")
	owner := service.OwnerRef{Type: "user", ID: uid}
	autoResolved := false
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, err := ParseOwnerFilter(c, h.DB)
		if err != nil {
			BadRequest(c, err.Error())
			return service.OwnerRef{}, 0, false
		}
		owner = service.OwnerRef{Type: f.Type, ID: f.ID}
	} else if uid > 0 && strings.HasPrefix(c.Request.URL.Path, "/api/bots/") {
		if id, err := strconv.ParseInt(c.Param("id"), 10, 64); err == nil && id > 0 {
			// No explicit owner scope: resolve the Bot's actual owner from its id so
			// every /api/bots/:id* subresource works for shared org Bots without the
			// caller having to repeat ?owner=. Authz still runs against that owner.
			// Auth-disabled (single-user, uid=0) keeps the legacy personal default.
			if botOwner, ok := lookupBotOwner(c.Request.Context(), h.DB, id); ok {
				owner = botOwner
				autoResolved = true
			}
		}
	}
	if uid > 0 && h.Authz != nil {
		var err error
		if forWrite {
			err = h.Authz.EnsureOwnerWritable(c.Request.Context(), uid, owner)
		} else {
			err = h.Authz.CanAccessOwner(c.Request.Context(), uid, owner)
		}
		if err != nil {
			// An auto-resolved owner must not reveal that a foreign Bot exists.
			if autoResolved && errors.Is(err, service.ErrForbidden) {
				RespondError(c, http.StatusNotFound, "BOT_NOT_FOUND", "bot not found")
				return service.OwnerRef{}, 0, false
			}
			writeAuthzError(c, err)
			return service.OwnerRef{}, 0, false
		}
	}
	return owner, uid, true
}

func (h *BotHandler) resolveCreateOwner(c *gin.Context, spec *botOwnerSpec) (service.OwnerRef, int64, bool) {
	if spec != nil && spec.Type != "" && !(spec.Type == "user" && spec.ID == 0) {
		uid := c.GetInt64("auth_user_id")
		owner := service.OwnerRef{Type: spec.Type, ID: spec.ID}
		if uid > 0 && h.Authz != nil {
			if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), uid, owner); err != nil {
				writeAuthzError(c, err)
				return service.OwnerRef{}, 0, false
			}
		}
		return owner, uid, true
	}
	return h.resolveOwner(c, true)
}

func parseBotIDParam(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		BadRequest(c, "invalid "+name)
		return 0, false
	}
	return id, true
}

func writeBotError(c *gin.Context, err error) {
	var clar *service.ProjectClarificationError
	if errors.As(err, &clar) {
		RespondErrorWithDetails(c, http.StatusConflict, "PROJECT_CLARIFICATION_REQUIRED",
			"project resolution required", clar.Resolution)
		return
	}
	switch {
	case errors.Is(err, service.ErrBotNotFound):
		RespondError(c, http.StatusNotFound, "BOT_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrNodeNotFound):
		RespondError(c, http.StatusNotFound, "NODE_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrNodeForbidden):
		RespondError(c, http.StatusForbidden, "NODE_FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrNodeRemoved):
		RespondError(c, http.StatusConflict, "NODE_REMOVED", err.Error())
	case errors.Is(err, service.ErrNodeOffline), errors.Is(err, service.ErrNodeOfflineDispatch):
		RespondError(c, http.StatusConflict, "NODE_OFFLINE", err.Error())
	case errors.Is(err, service.ErrNoEligibleExecutionNode):
		RespondError(c, http.StatusConflict, "NO_ELIGIBLE_EXECUTION_NODE", err.Error())
	case errors.Is(err, service.ErrBotTaskNotFound):
		RespondError(c, http.StatusNotFound, "BOT_TASK_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotRunNotFound):
		RespondError(c, http.StatusNotFound, "BOT_RUN_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotMemoryNotFound):
		RespondError(c, http.StatusNotFound, "BOT_MEMORY_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrMemoryNotFound):
		RespondError(c, http.StatusNotFound, "MEMORY_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotMemoryVersionNotFound):
		RespondError(c, http.StatusNotFound, "BOT_MEMORY_VERSION_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotMemoryVersionConflict):
		RespondError(c, http.StatusConflict, "BOT_MEMORY_VERSION_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotMemoryUpkeepLocked):
		RespondError(c, http.StatusConflict, "BOT_MEMORY_UPKEEP_LOCKED", err.Error())
	case errors.Is(err, service.ErrBotMemoryActorInvalid):
		RespondError(c, http.StatusBadRequest, "BOT_MEMORY_INVALID_ACTOR", err.Error())
	case errors.Is(err, service.ErrBotAssetNotFound):
		RespondError(c, http.StatusNotFound, "BOT_ASSET_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAssetVersionNotFound):
		RespondError(c, http.StatusNotFound, "BOT_ASSET_VERSION_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAssetAuditNotFound):
		RespondError(c, http.StatusNotFound, "BOT_AUDIT_EVENT_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAssetLocked), errors.Is(err, service.ErrBotAssetOwnerOnly), errors.Is(err, service.ErrBotAssetTargetLocked):
		RespondError(c, http.StatusForbidden, "BOT_ASSET_LOCKED", err.Error())
	case errors.Is(err, service.ErrBotAssetPrivilegeEscalation):
		RespondError(c, http.StatusForbidden, "BOT_ASSET_PRIVILEGE_ESCALATION", err.Error())
	case errors.Is(err, service.ErrBotAssetUnverifiedContext), errors.Is(err, service.ErrBotAssetInvalidContext):
		RespondError(c, http.StatusForbidden, "BOT_ASSET_INTERNAL_CONTEXT_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotProjectNotFound):
		RespondError(c, http.StatusNotFound, "BOT_PROJECT_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotChatBindingNotFound):
		RespondError(c, http.StatusNotFound, "BOT_CHAT_BINDING_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotChatBindingChannelMissing):
		RespondError(c, http.StatusNotFound, "BOT_CHAT_BINDING_CHANNEL_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotChatBindingDuplicate):
		RespondError(c, http.StatusConflict, "BOT_CHAT_BINDING_DUPLICATE", err.Error())
	case errors.Is(err, service.ErrBotChatBindingUnauthorized):
		RespondError(c, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrBotIMSendEmptyContent), errors.Is(err, service.ErrBotIMSendInvalidRequest),
		errors.Is(err, service.ErrBotIMSendInvalidTarget):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, service.ErrBotIMSendContentTooLong):
		RespondError(c, http.StatusBadRequest, "BOT_IM_SEND_CONTENT_TOO_LONG", err.Error())
	case errors.Is(err, service.ErrBotIMSendBindingNotFound):
		RespondError(c, http.StatusNotFound, "BOT_CHAT_BINDING_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotIMSendBindingDisabled), errors.Is(err, service.ErrBotIMSendOriginUnavailable),
		errors.Is(err, service.ErrBotIMSendChannelUnavailable), errors.Is(err, service.ErrBotIMSendApprovalDenied),
		errors.Is(err, service.ErrBotIMSendUntrustedDenied):
		RespondError(c, http.StatusForbidden, "BOT_IM_SEND_DENIED", err.Error())
	case errors.Is(err, service.ErrBotIMSendNoTarget):
		RespondError(c, http.StatusConflict, "BOT_IM_SEND_NO_TARGET", err.Error())
	case errors.Is(err, service.ErrBotIMSendRateLimited):
		RespondError(c, http.StatusTooManyRequests, "BOT_IM_SEND_RATE_LIMITED", err.Error())
	case errors.Is(err, service.ErrBotIMSendIdempotencyConflict):
		RespondError(c, http.StatusConflict, "BOT_IM_SEND_IDEMPOTENCY_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotIMSendPolicyUnavailable):
		RespondError(c, http.StatusServiceUnavailable, "BOT_IM_SEND_POLICY_UNAVAILABLE", err.Error())
	case errors.Is(err, service.ErrBotObserveConfigInvalid):
		RespondError(c, http.StatusBadRequest, "BOT_OBSERVE_CONFIG_INVALID", err.Error())
	case errors.Is(err, service.ErrBotObserveConfigRequiresObserve):
		RespondError(c, http.StatusBadRequest, "BOT_OBSERVE_CONFIG_REQUIRES_OBSERVE_BINDING", err.Error())
	case errors.Is(err, service.ErrBotObserveMessageNotFound):
		RespondError(c, http.StatusNotFound, "BOT_OBSERVE_MESSAGE_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrChannelCapabilityUnsupported):
		RespondError(c, http.StatusBadRequest, "CHANNEL_CAPABILITY_UNSUPPORTED", err.Error())
	case errors.Is(err, service.ErrBotConnectorNotFound):
		RespondError(c, http.StatusNotFound, "BOT_CONNECTOR_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotConnectorDuplicate):
		RespondError(c, http.StatusConflict, "BOT_CONNECTOR_DUPLICATE", err.Error())
	case errors.Is(err, service.ErrBotConnectorTargetNotFound):
		RespondError(c, http.StatusBadRequest, "BOT_CONNECTOR_TARGET_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotConnectorTargetDisabled):
		RespondError(c, http.StatusBadRequest, "BOT_CONNECTOR_TARGET_DISABLED", err.Error())
	case errors.Is(err, service.ErrBotConnectorCredentialDenied):
		RespondError(c, http.StatusForbidden, "BOT_CONNECTOR_CREDENTIAL_DENIED", err.Error())
	case errors.Is(err, service.ErrBotConnectorCredentialNotFound):
		RespondError(c, http.StatusBadRequest, "BOT_CONNECTOR_CREDENTIAL_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotConnectorCredentialMismatch):
		RespondError(c, http.StatusBadRequest, "BOT_CONNECTOR_CREDENTIAL_MISMATCH", err.Error())
	case errors.Is(err, service.ErrBotConnectorSensitiveMetadata):
		RespondError(c, http.StatusBadRequest, "BOT_CONNECTOR_SENSITIVE", err.Error())
	case errors.Is(err, service.ErrBotConnectorDisabled),
		errors.Is(err, service.ErrBotConnectorNotGranted),
		errors.Is(err, service.ErrBotConnectorOperationDenied),
		errors.Is(err, service.ErrBotConnectorUntrustedDenied),
		errors.Is(err, service.ErrBotConnectorApprovalDenied),
		errors.Is(err, service.ErrBotToolNotGranted),
		errors.Is(err, service.ErrBotToolDenied),
		errors.Is(err, service.ErrBotToolUntrustedDenied),
		errors.Is(err, service.ErrBotSkillNotGranted),
		errors.Is(err, service.ErrBotSkillDisabled),
		errors.Is(err, service.ErrBotSkillScopeDenied),
		errors.Is(err, service.ErrBotPolicyBotInactive):
		RespondError(c, http.StatusForbidden, "BOT_POLICY_DENIED", err.Error())
	case errors.Is(err, service.ErrBotKillSwitchEnabled):
		RespondError(c, http.StatusForbidden, "BOT_KILL_SWITCH_ENABLED", err.Error())
	case errors.Is(err, service.ErrBotEmergencyNothingToRevert):
		RespondError(c, http.StatusConflict, "BOT_EMERGENCY_NOTHING_TO_ROLLBACK", err.Error())
	case errors.Is(err, service.ErrBotConnectorApprovalRequired):
		RespondError(c, http.StatusConflict, "BOT_APPROVAL_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotPolicyApprovalInvalid):
		RespondError(c, http.StatusForbidden, "BOT_APPROVAL_INVALID", err.Error())
	case errors.Is(err, service.ErrBotPolicyApprovalUnavailable),
		errors.Is(err, service.ErrBotConnectorInvokeUnavailable):
		RespondError(c, http.StatusServiceUnavailable, "BOT_POLICY_UNAVAILABLE", err.Error())
	case errors.Is(err, service.ErrBotSkillNotFound):
		RespondError(c, http.StatusNotFound, "BOT_SKILL_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotSkillInvalid):
		RespondError(c, http.StatusBadRequest, "BOT_SKILL_INVALID", err.Error())
	case errors.Is(err, service.ErrBotSkillInvalidScope),
		errors.Is(err, service.ErrBotSkillProjectNotLinked),
		errors.Is(err, service.ErrBotPolicyInvalidRequest),
		errors.Is(err, service.ErrBotConnectorInvalidKind),
		errors.Is(err, service.ErrBotConnectorInvalidKey),
		errors.Is(err, service.ErrBotConnectorInvalidTarget),
		errors.Is(err, service.ErrBotConnectorInvalidCredRef),
		errors.Is(err, service.ErrBotConnectorInvalidOperations),
		errors.Is(err, service.ErrBotConnectorInvalidOperation),
		errors.Is(err, service.ErrBotConnectorInvalidApproval),
		errors.Is(err, service.ErrBotConnectorInvalidMetadata):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, service.ErrBotSkillInvalidState):
		RespondError(c, http.StatusConflict, "BOT_SKILL_INVALID_STATE", err.Error())
	case errors.Is(err, service.ErrBotChatBindingPurposeInvalid),
		errors.Is(err, service.ErrBotChatBindingInvalidTarget),
		errors.Is(err, service.ErrBotChatBindingAllowlist),
		errors.Is(err, service.ErrBotChatBindingStatusInvalid),
		errors.Is(err, service.ErrBotChatBindingTriggerInvalid),
		errors.Is(err, service.ErrBotChatBindingReplyInvalid),
		errors.Is(err, service.ErrBotChatBindingChatTypeInvalid),
		errors.Is(err, service.ErrBotChatRequestInvalid),
		errors.Is(err, service.ErrBotChatRequestStatusInvalid):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, service.ErrBotChatBindingMultiBotAlways):
		RespondError(c, http.StatusConflict, "BOT_CHAT_BINDING_MULTI_BOT_ALWAYS", err.Error())
	case errors.Is(err, service.ErrBotChatRequestNotFound):
		RespondError(c, http.StatusNotFound, "BOT_CHAT_REQUEST_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotChatRequestAlreadyDecided):
		RespondError(c, http.StatusConflict, "BOT_CHAT_REQUEST_ALREADY_DECIDED", err.Error())
	case errors.Is(err, service.ErrOnboardingTokenNotFound):
		RespondError(c, http.StatusNotFound, "IMBOT_ONBOARDING_TOKEN_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrOnboardingTokenInvalid):
		RespondError(c, http.StatusGone, "IMBOT_ONBOARDING_TOKEN_INVALID", err.Error())
	case errors.Is(err, service.ErrForbidden), errors.Is(err, service.ErrBotOwnerMismatch), errors.Is(err, service.ErrBotInvalidOwner):
		RespondError(c, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, service.ErrBotInvalidProject):
		RespondError(c, http.StatusBadRequest, "INVALID_PROJECT", err.Error())
	case errors.Is(err, service.ErrTaskSceneNotAccessible):
		RespondError(c, http.StatusBadRequest, "INVALID_SCENE", err.Error())
	case errors.Is(err, service.ErrBotInvalidWorkspace):
		RespondError(c, http.StatusBadRequest, "INVALID_WORKSPACE", err.Error())
	case errors.Is(err, service.ErrBotWorkspaceInUse):
		RespondError(c, http.StatusConflict, "WORKSPACE_IN_USE", err.Error())
	case errors.Is(err, service.ErrBotMainWorkspaceUsed):
		RespondError(c, http.StatusConflict, "MAIN_WORKSPACE_NOT_ALLOWED", err.Error())
	case errors.Is(err, service.ErrBotTaskMainChatOnly):
		RespondError(c, http.StatusForbidden, "BOT_TASK_MAIN_CHAT_ONLY", err.Error())
	case errors.Is(err, service.ErrBotTaskAlreadyRunning):
		RespondError(c, http.StatusConflict, "BOT_TASK_ALREADY_RUNNING", err.Error())
	case errors.Is(err, service.ErrBotTaskArchived):
		RespondError(c, http.StatusConflict, "BOT_TASK_ARCHIVED", err.Error())
	case errors.Is(err, service.ErrBotTaskNotContinuable):
		RespondError(c, http.StatusConflict, "BOT_TASK_NOT_CONTINUABLE", err.Error())
	case errors.Is(err, service.ErrBotTaskInstructionRequired):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_INSTRUCTION_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotTaskStartUnavailable):
		RespondError(c, http.StatusServiceUnavailable, "BOT_TASK_START_UNAVAILABLE", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencySelf):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_DEPENDENCY_SELF", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencyNotFound):
		RespondError(c, http.StatusNotFound, "BOT_TASK_DEPENDENCY_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencyCrossBot):
		RespondError(c, http.StatusForbidden, "BOT_TASK_DEPENDENCY_CROSS_BOT", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencyCycle):
		RespondError(c, http.StatusConflict, "BOT_TASK_DEPENDENCY_CYCLE", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencyTooMany):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_DEPENDENCY_TOO_MANY", err.Error())
	case errors.Is(err, service.ErrBotTaskDependencyLocked):
		RespondError(c, http.StatusConflict, "BOT_TASK_DEPENDENCY_LOCKED", err.Error())
	case errors.Is(err, service.ErrBotTaskInvalidOnFailure):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_INVALID_ON_FAILURE", err.Error())
	case errors.Is(err, service.ErrBotTaskDependenciesUnsatisfied):
		RespondError(c, http.StatusConflict, "BOT_TASK_DEPENDENCIES_UNSATISFIED", err.Error())
	case errors.Is(err, service.ErrBotTaskNotRetryable):
		RespondError(c, http.StatusConflict, "BOT_TASK_NOT_RETRYABLE", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageEmpty):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_MESSAGE_EMPTY", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageTooLong):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_MESSAGE_TOO_LONG", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageInvalidKind):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_MESSAGE_INVALID_KIND", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageInvalidPayload):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_MESSAGE_INVALID_PAYLOAD", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageInvalidStatus):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_MESSAGE_INVALID_STATUS", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageInvalidContextRefs):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_CONTRACT_INVALID_CONTEXT_REFS", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageInvalidParent):
		RespondError(c, http.StatusBadRequest, "BOT_TASK_CONTRACT_INVALID_PARENT", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageTaskClosed):
		RespondError(c, http.StatusConflict, "BOT_TASK_MESSAGE_TASK_CLOSED", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageRateLimited):
		RespondError(c, http.StatusTooManyRequests, "BOT_TASK_MESSAGE_RATE_LIMITED", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageUnavailable):
		RespondError(c, http.StatusServiceUnavailable, "BOT_TASK_MESSAGE_UNAVAILABLE", err.Error())
	case errors.Is(err, service.ErrBotTaskTaskWorkspaceOnly):
		RespondError(c, http.StatusForbidden, "BOT_TASK_TASK_WORKSPACE_ONLY", err.Error())
	case errors.Is(err, service.ErrBotTaskMessageNoWorkspace):
		RespondError(c, http.StatusConflict, "BOT_TASK_MESSAGE_NO_WORKSPACE", err.Error())
	case errors.Is(err, service.ErrBotManagementMainChatOnly):
		RespondError(c, http.StatusForbidden, "BOT_MANAGEMENT_MAIN_CHAT_ONLY", err.Error())
	case errors.Is(err, service.ErrBotManagementUntrustedDenied), errors.Is(err, service.ErrBotManagementApprovalDenied):
		RespondError(c, http.StatusForbidden, "BOT_MANAGEMENT_APPROVAL_DENIED", err.Error())
	case errors.Is(err, service.ErrBotWorkspacePathNotAllowed):
		RespondError(c, http.StatusBadRequest, "WORKSPACE_PATH_NOT_ALLOWED", err.Error())
	case errors.Is(err, service.ErrBotWorkspaceProjectMismatch):
		RespondError(c, http.StatusBadRequest, "WORKSPACE_PROJECT_MISMATCH", err.Error())
	case errors.Is(err, service.ErrBotTerminalAgentDisabled):
		RespondError(c, http.StatusForbidden, "TERMINAL_TASK_AGENT_DISABLED", err.Error())
	case errors.Is(err, service.ErrBotSensitiveSetting):
		RespondError(c, http.StatusBadRequest, "SENSITIVE_SETTING_NOT_ALLOWED", err.Error())
	case errors.Is(err, service.ErrBotMemoryProtected):
		RespondError(c, http.StatusForbidden, "BOT_MEMORY_PROTECTED", err.Error())
	case errors.Is(err, service.ErrBotMemoryDeleteConfirm),
		errors.Is(err, service.ErrBotMemoryHubConfirmRequired):
		RespondError(c, http.StatusConflict, "BOT_MEMORY_CONFIRM_REQUIRED", err.Error())
	case errors.Is(err, service.ErrBotMemoryHubEntryNotFound):
		RespondError(c, http.StatusNotFound, "BOT_MEMORY_ENTRY_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotMemoryHubInvalidTarget):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, service.ErrBotMemorySensitive):
		RespondError(c, http.StatusBadRequest, "BOT_MEMORY_SENSITIVE", err.Error())
	case errors.Is(err, service.ErrBotMemoryInjection):
		RespondError(c, http.StatusBadRequest, "BOT_MEMORY_REJECTED", err.Error())
	case errors.Is(err, service.ErrBotMemoryPrivilegeEscalation):
		RespondError(c, http.StatusForbidden, "BOT_MEMORY_PRIVILEGE_ESCALATION", err.Error())
	case errors.Is(err, service.ErrBotMemoryDuplicate):
		RespondError(c, http.StatusConflict, "BOT_MEMORY_DUPLICATE", err.Error())
	case errors.Is(err, service.ErrBotPromptTemplateNotFound):
		RespondError(c, http.StatusNotFound, "BOT_PROMPT_TEMPLATE_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotPromptTemplateScopeDenied):
		RespondError(c, http.StatusForbidden, "BOT_PROMPT_TEMPLATE_SCOPE_DENIED", err.Error())
	case errors.Is(err, service.ErrBotPromptTemplateInvalid):
		RespondError(c, http.StatusBadRequest, "BOT_PROMPT_TEMPLATE_INVALID", err.Error())
	case errors.Is(err, service.ErrBotAutomationDraftKind):
		RespondError(c, http.StatusBadRequest, "BOT_ASSET_NOT_AUTOMATION_DRAFT", err.Error())
	case errors.Is(err, service.ErrBotAutomationDraftInactive):
		RespondError(c, http.StatusConflict, "BOT_AUTOMATION_DRAFT_INACTIVE", err.Error())
	case errors.Is(err, service.ErrBotAutomationDraftInvalid):
		RespondError(c, http.StatusBadRequest, "BOT_AUTOMATION_DRAFT_INVALID", err.Error())
	case errors.Is(err, service.ErrBotAutomationSOPNotFound):
		RespondError(c, http.StatusNotFound, "BOT_SOP_NOT_FOUND", err.Error())
	case errors.Is(err, service.ErrBotAutomationSOPScopeDenied):
		RespondError(c, http.StatusForbidden, "BOT_SOP_SCOPE_DENIED", err.Error())
	case errors.Is(err, service.ErrBotAssetVersionConflict):
		RespondError(c, http.StatusConflict, "BOT_ASSET_VERSION_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotAssetVersionNotPending), errors.Is(err, service.ErrBotAssetVersionNotApplied):
		RespondError(c, http.StatusConflict, "BOT_ASSET_VERSION_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotAssetEvalFailed):
		RespondError(c, http.StatusUnprocessableEntity, "BOT_ASSET_EVAL_FAILED", err.Error())
	case errors.Is(err, service.ErrBotAssetRateLimited):
		RespondError(c, http.StatusTooManyRequests, "BOT_ASSET_RATE_LIMITED", err.Error())
	case errors.Is(err, service.ErrBotAssetSensitive):
		RespondError(c, http.StatusBadRequest, "BOT_ASSET_SENSITIVE", err.Error())
	case errors.Is(err, service.ErrBotMemoryInvalidSupersede),
		errors.Is(err, service.ErrBotMemorySupersedeMismatch),
		errors.Is(err, service.ErrBotMemorySupersedeInactive),
		errors.Is(err, service.ErrBotMemoryInvalidState):
		RespondError(c, http.StatusConflict, "BOT_MEMORY_CONFLICT", err.Error())
	case errors.Is(err, service.ErrBotNameRequired),
		errors.Is(err, service.ErrBotInvalidStatus),
		errors.Is(err, service.ErrBotInvalidSettings),
		errors.Is(err, service.ErrBotInvalidTaskType),
		errors.Is(err, service.ErrBotTaskTitleRequired),
		errors.Is(err, service.ErrBotInvalidTaskStatus),
		errors.Is(err, service.ErrBotInvalidSource),
		errors.Is(err, service.ErrBotInvalidMetadata),
		errors.Is(err, service.ErrBotInvalidTrigger),
		errors.Is(err, service.ErrBotInvalidRunStatus),
		errors.Is(err, service.ErrBotMainWorkspaceManaged),
		errors.Is(err, service.ErrBotMemoryInvalidScope),
		errors.Is(err, service.ErrBotMemoryInvalidScopeID),
		errors.Is(err, service.ErrBotMemoryContentRequired),
		errors.Is(err, service.ErrBotMemoryContentTooLong),
		errors.Is(err, service.ErrBotMemoryInvalidSource),
		errors.Is(err, service.ErrBotMemoryInvalidConfidence),
		errors.Is(err, service.ErrBotMemoryInvalidKind),
		errors.Is(err, service.ErrBotMemoryInvalidCredential),
		errors.Is(err, service.ErrBotMemoryInvalidSourceRef),
		errors.Is(err, service.ErrBotMemoryInvalidExpiry),
		errors.Is(err, service.ErrBotContextInvalidSurface),
		errors.Is(err, service.ErrBotContextRunRequired),
		errors.Is(err, service.ErrBotContextProjectMismatch),
		errors.Is(err, service.ErrBotContextInvalidBudget),
		errors.Is(err, service.ErrBotContextInvalidTask),
		errors.Is(err, service.ErrBotContextScopeNotLinked),
		errors.Is(err, service.ErrUnifiedInvalidOrigin),
		errors.Is(err, service.ErrUnifiedInvalidScope),
		errors.Is(err, service.ErrUnifiedInvalidPromotion),
		errors.Is(err, service.ErrUnifiedInvalidDemotion),
		errors.Is(err, service.ErrUnifiedLowConfidence),
		errors.Is(err, service.ErrUnifiedProjectRequired),
		errors.Is(err, service.ErrUnifiedWorkspaceRequired),
		errors.Is(err, service.ErrUnifiedBotRequired),
		errors.Is(err, service.ErrUnifiedMemoryTitleRequire),
		errors.Is(err, service.ErrBotAssetInvalidKind),
		errors.Is(err, service.ErrBotAssetInvalidKey),
		errors.Is(err, service.ErrBotAssetContentRequired),
		errors.Is(err, service.ErrBotAssetContentTooLong),
		errors.Is(err, service.ErrBotAssetFieldNotAllowed),
		errors.Is(err, service.ErrBotAssetInvalidSource),
		errors.Is(err, service.ErrBotAssetInvalidAuthor),
		errors.Is(err, service.ErrBotAssetInvalidEvalCases):
		RespondError(c, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, service.ErrBotMainWorkspaceUnavailable):
		InternalError(c, err)
	default:
		InternalError(c, err)
	}
}

type createBotRequest struct {
	Name             string          `json:"name" binding:"required"`
	Description      string          `json:"description"`
	Avatar           string          `json:"avatar"`
	DefaultProjectID *int64          `json:"default_project_id"`
	MainSessionID    *int64          `json:"main_session_id"`
	Status           string          `json:"status"`
	Settings         json.RawMessage `json:"settings"`
	ProjectIDs       []int64         `json:"project_ids"`
	NodeID           *int64          `json:"node_id"`
	Owner            *botOwnerSpec   `json:"owner,omitempty"`
}

func (h *BotHandler) List(c *gin.Context) {
	var bots []store.Bot
	if strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all") && strings.TrimSpace(c.Query("owner")) == "" {
		uid := c.GetInt64("auth_user_id")
		var err error
		bots, err = h.svc.ListAccessibleBots(c.Request.Context(), uid, service.BotListFilter{Status: c.Query("status")})
		if err != nil {
			writeBotError(c, err)
			return
		}
	} else {
		owner, _, ok := h.resolveOwner(c, false)
		if !ok {
			return
		}
		var err error
		bots, err = h.svc.ListBots(c.Request.Context(), owner, service.BotListFilter{Status: c.Query("status")})
		if err != nil {
			writeBotError(c, err)
			return
		}
	}
	resp := make([]BotResponse, 0, len(bots))
	for _, b := range bots {
		resp = append(resp, h.botResponseFor(c.Request.Context(), b))
	}
	c.JSON(http.StatusOK, resp)
}

func (h *BotHandler) Create(c *gin.Context) {
	var req createBotRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	owner, uid, ok := h.resolveCreateOwner(c, req.Owner)
	if !ok {
		return
	}
	var createdBy *int64
	if uid > 0 {
		createdBy = &uid
	}
	bot, err := h.svc.CreateBot(c.Request.Context(), service.CreateBotInput{
		Owner:            owner,
		Name:             req.Name,
		Description:      req.Description,
		Avatar:           req.Avatar,
		DefaultProjectID: req.DefaultProjectID,
		MainSessionID:    req.MainSessionID,
		Status:           req.Status,
		Settings:         string(req.Settings),
		ProjectIDs:       req.ProjectIDs,
		CreatedBy:        createdBy,
		Language:         c.GetHeader("X-Niuniu-Language"),
		NodeID:           req.NodeID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, h.botResponseFor(c.Request.Context(), bot))
}

func (h *BotHandler) Get(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bot, err := h.svc.GetBot(c.Request.Context(), owner, id)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.botResponseFor(c.Request.Context(), bot))
}

func parseOptionalNullableInt64(raw json.RawMessage) (present bool, value *int64, clear bool, err error) {
	if len(raw) == 0 {
		return false, nil, false, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return true, nil, true, nil
	}
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, nil, false, err
	}
	return true, &v, false, nil
}

type updateBotRequest struct {
	Name             *string         `json:"name"`
	Description      *string         `json:"description"`
	Avatar           *string         `json:"avatar"`
	Status           *string         `json:"status"`
	Settings         json.RawMessage `json:"settings"`
	DefaultProjectID json.RawMessage `json:"default_project_id"`
	MainSessionID    json.RawMessage `json:"main_session_id"`
	NodeID           json.RawMessage `json:"node_id"`
}

func (h *BotHandler) Update(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req updateBotRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotInput{
		Name:        req.Name,
		Description: req.Description,
		Avatar:      req.Avatar,
		Status:      req.Status,
	}
	if len(req.Settings) > 0 {
		s := string(req.Settings)
		in.Settings = &s
	}
	if present, val, clear, err := parseOptionalNullableInt64(req.DefaultProjectID); err != nil {
		BadRequest(c, "invalid default_project_id")
		return
	} else if present {
		if clear {
			in.ClearDefaultProject = true
		} else {
			in.DefaultProjectID = val
		}
	}
	if present, val, clear, err := parseOptionalNullableInt64(req.MainSessionID); err != nil {
		BadRequest(c, "invalid main_session_id")
		return
	} else if present {
		if clear {
			in.ClearMainWorkspace = true
		} else {
			in.MainSessionID = val
		}
	}
	if present, val, clear, err := parseOptionalNullableInt64(req.NodeID); err != nil {
		BadRequest(c, "invalid node_id")
		return
	} else if present {
		if clear {
			in.ClearNode = true
		} else {
			in.NodeID = val
		}
	}
	bot, err := h.svc.UpdateBot(c.Request.Context(), owner, id, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.botResponseFor(c.Request.Context(), bot))
}

func (h *BotHandler) Delete(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	id, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteBot(c.Request.Context(), owner, id); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) ListProjects(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	rows, err := h.svc.ListBotProjects(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotProjectResponse, 0, len(rows))
	for _, r := range rows {
		resp = append(resp, toBotProjectRowResponse(r))
	}
	c.JSON(http.StatusOK, resp)
}

type addBotProjectRequest struct {
	ProjectID int64  `json:"project_id" binding:"required"`
	IsDefault bool   `json:"is_default"`
	Role      string `json:"role"`
}

func (h *BotHandler) AddProject(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req addBotProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	bp, err := h.svc.AddBotProject(c.Request.Context(), owner, botID, service.AddBotProjectInput{
		ProjectID: req.ProjectID,
		IsDefault: req.IsDefault,
		Role:      req.Role,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotProjectResponse(bp))
}

func (h *BotHandler) RemoveProject(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	projectID, ok := parseBotIDParam(c, "projectId")
	if !ok {
		return
	}
	if err := h.svc.RemoveBotProject(c.Request.Context(), owner, botID, projectID); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) SetDefaultProject(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	projectID, ok := parseBotIDParam(c, "projectId")
	if !ok {
		return
	}
	bot, err := h.svc.SetBotProjectDefault(c.Request.Context(), owner, botID, projectID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.botResponseFor(c.Request.Context(), bot))
}

type createBotTaskRequest struct {
	TaskType              string          `json:"task_type"`
	Title                 string          `json:"title" binding:"required"`
	ProjectID             *int64          `json:"project_id"`
	BoundDefaultProjectID *int64          `json:"bound_default_project_id"`
	SessionID             *int64          `json:"session_id"`
	Source                string          `json:"source"`
	SourceRef             string          `json:"source_ref"`
	CreatedBy             *int64          `json:"created_by"`
	BotRunID              *int64          `json:"bot_run_id"`
	Metadata              json.RawMessage `json:"metadata"`
	PromptTemplateKey     string          `json:"prompt_template_key"`
	TemplateInput         map[string]any  `json:"template_input"`
	Sandbox               bool            `json:"sandbox"`
	// Structured Task Contract (task #52); optional and backward compatible.
	Goal            string                    `json:"goal"`
	ContextRefs     json.RawMessage           `json:"context_refs"`
	Constraints     service.BotTaskStringList `json:"constraints"`
	Acceptance      service.BotTaskStringList `json:"acceptance"`
	Artifacts       service.BotTaskStringList `json:"artifacts"`
	ParentSessionID *int64                    `json:"parent_session_id"`
	DependsOn       []int64                   `json:"depends_on"`
	AutoStart       *bool                     `json:"auto_start"`
	// Optional scene selection overrides (task #145).
	SceneIDs           []int64 `json:"scene_ids"`
	AutoSceneSelection *bool   `json:"auto_scene_selection"`
	// Host paths are never accepted for task workspaces. Terminal tasks are
	// either provisioned in an owner-controlled workspace (project worktree or
	// Bot sandbox) or linked by workspace_id to an already validated workspace.
	Path          string `json:"path"`
	WorkspacePath string `json:"workspace_path"`
	Cwd           string `json:"cwd"`
	WorkDir       string `json:"work_dir"`
	WorkingDir    string `json:"working_dir"`
	SandboxPath   string `json:"sandbox_path"`
}

func (r createBotTaskRequest) hasHostPath() bool {
	return strings.TrimSpace(r.Path) != "" ||
		strings.TrimSpace(r.WorkspacePath) != "" ||
		strings.TrimSpace(r.Cwd) != "" ||
		strings.TrimSpace(r.WorkDir) != "" ||
		strings.TrimSpace(r.WorkingDir) != "" ||
		strings.TrimSpace(r.SandboxPath) != ""
}

func (h *BotHandler) ListTasks(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	includeArchived := false
	if raw := strings.TrimSpace(c.Query("include_archived")); raw == "1" || strings.EqualFold(raw, "true") {
		includeArchived = true
	}
	tasks, err := h.svc.ListBotTasks(c.Request.Context(), owner, botID, service.BotTaskListFilter{
		TaskType:        c.Query("task_type"),
		Status:          c.Query("status"),
		IncludeArchived: includeArchived,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponses(c.Request.Context(), tasks))
}

func (h *BotHandler) CreateTask(c *gin.Context) {
	owner, uid, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req createBotTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.hasHostPath() {
		RespondError(c, http.StatusBadRequest, "WORKSPACE_PATH_NOT_ALLOWED",
			service.ErrBotWorkspacePathNotAllowed.Error())
		return
	}
	createdBy := req.CreatedBy
	if createdBy == nil && uid > 0 {
		createdBy = &uid
	}
	task, err := h.svc.CreateBotTask(c.Request.Context(), service.CreateBotTaskInput{
		Owner:                 owner,
		BotID:                 botID,
		ProjectID:             req.ProjectID,
		BoundDefaultProjectID: req.BoundDefaultProjectID,
		WorkspaceID:           req.SessionID,
		TaskType:              req.TaskType,
		Title:                 req.Title,
		Source:                req.Source,
		SourceRef:             req.SourceRef,
		CreatedBy:             createdBy,
		BotRunID:              req.BotRunID,
		Metadata:              string(req.Metadata),
		PromptTemplateKey:     req.PromptTemplateKey,
		TemplateInput:         req.TemplateInput,
		Sandbox:               req.Sandbox,
		Goal:                  req.Goal,
		ContextRefs:           req.ContextRefs,
		Constraints:           req.Constraints,
		Acceptance:            req.Acceptance,
		Artifacts:             req.Artifacts,
		ParentTaskID:          req.ParentSessionID,
		DependsOn:             req.DependsOn,
		AutoStart:             req.AutoStart,
		SceneIDs:              req.SceneIDs,
		AutoSceneSelection:    req.AutoSceneSelection,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, h.taskResponse(c.Request.Context(), task))
}

type previewTaskSceneSelectionRequest struct {
	Title              string  `json:"title"`
	Description        string  `json:"description"`
	TaskType           string  `json:"task_type"`
	ProjectID          *int64  `json:"project_id"`
	SceneIDs           []int64 `json:"scene_ids"`
	AutoSceneSelection *bool   `json:"auto_scene_selection"`
}

// PreviewTaskSceneSelection POST /api/bots/:id/tasks/scene-selection/preview
// Computes the scene selection (default baseline + explicit + rule/LLM auto)
// without creating a task or writing any rows.
func (h *BotHandler) PreviewTaskSceneSelection(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req previewTaskSceneSelectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	sel, err := h.svc.PreviewTaskSceneSelection(c.Request.Context(), owner, botID, service.TaskSceneSelectionInput{
		Title:              req.Title,
		Description:        req.Description,
		TaskType:           req.TaskType,
		ProjectID:          req.ProjectID,
		SceneIDs:           req.SceneIDs,
		AutoSceneSelection: req.AutoSceneSelection,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, sel)
}

func (h *BotHandler) GetTask(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	task, err := h.svc.GetBotTask(c.Request.Context(), owner, botID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponse(c.Request.Context(), task))
}

type updateBotTaskRequest struct {
	Title     *string         `json:"title"`
	ProjectID *int64          `json:"project_id"`
	Status    *string         `json:"status"`
	Metadata  json.RawMessage `json:"metadata"`
}

func (h *BotHandler) UpdateTask(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	var req updateBotTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateBotTaskInput{
		Title:     req.Title,
		ProjectID: req.ProjectID,
		Status:    req.Status,
	}
	if len(req.Metadata) > 0 {
		m := string(req.Metadata)
		in.Metadata = &m
	}
	task, err := h.svc.UpdateBotTask(c.Request.Context(), owner, botID, taskID, in)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponse(c.Request.Context(), task))
}

func (h *BotHandler) DeleteTask(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	if err := h.svc.DeleteBotTask(c.Request.Context(), owner, botID, taskID); err != nil {
		writeBotError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BotHandler) setTaskStatus(c *gin.Context, status string) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	task, err := h.svc.UpdateBotTask(c.Request.Context(), owner, botID, taskID, service.UpdateBotTaskInput{Status: &status})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponse(c.Request.Context(), task))
}

// ArchiveTask archives a task on behalf of the user, preserving its runs.
func (h *BotHandler) ArchiveTask(c *gin.Context) {
	h.setTaskStatus(c, service.BotTaskStatusArchived)
}

// RestoreTask restores an archived task to the queued state.
func (h *BotHandler) RestoreTask(c *gin.Context) {
	h.setTaskStatus(c, service.BotTaskStatusQueued)
}

func (h *BotHandler) ListProjectTasks(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	projectID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	tasks, err := h.svc.ListBotTasksByProject(c.Request.Context(), owner, projectID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	includeArchived := false
	if raw := strings.TrimSpace(c.Query("include_archived")); raw == "1" || strings.EqualFold(raw, "true") {
		includeArchived = true
	}
	filtered := make([]store.Session, 0, len(tasks))
	for _, t := range tasks {
		if !includeArchived && t.Status == service.BotTaskStatusArchived {
			continue
		}
		filtered = append(filtered, t)
	}
	c.JSON(http.StatusOK, h.taskResponses(c.Request.Context(), filtered))
}

func (h *BotHandler) ListTaskRuns(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	runs, err := h.svc.ListBotRuns(c.Request.Context(), owner, botID, service.BotRunListFilter{
		TaskID: &taskID,
		Status: c.Query("status"),
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotRunResponse, 0, len(runs))
	for _, r := range runs {
		resp = append(resp, toBotRunResponse(r))
	}
	c.JSON(http.StatusOK, resp)
}

func (h *BotHandler) CreateTaskRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	var req createBotRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.AssetVersionDigest == "" && h.Assets != nil {
		if digest, derr := h.Assets.BotAssetDigest(c.Request.Context(), owner, botID); derr == nil {
			req.AssetVersionDigest = digest
		}
	}
	run, err := h.svc.CreateSessionRun(c.Request.Context(), service.CreateBotRunInput{
		Owner:                 owner,
		BotID:                 botID,
		TaskID:                &taskID,
		ExplicitProjectID:     req.ProjectID,
		BoundDefaultProjectID: req.BoundDefaultProjectID,
		TriggerType:           req.TriggerType,
		TriggerRef:            req.TriggerRef,
		InputSummary:          req.InputSummary,
		AssetVersionDigest:    req.AssetVersionDigest,
		TraceID:               req.TraceID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotRunResponse(run))
}

type setBotTaskWorkspaceRequest struct {
	SessionID *int64 `json:"session_id"`
}

func (h *BotHandler) SetTaskWorkspace(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	var req setBotTaskWorkspaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	task, err := h.svc.SetBotTaskWorkspace(c.Request.Context(), owner, botID, taskID, req.SessionID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponse(c.Request.Context(), task))
}

func (h *BotHandler) ListRuns(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var filter service.BotRunListFilter
	if raw := strings.TrimSpace(c.Query("session_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid session_id")
			return
		}
		filter.TaskID = &id
	}
	filter.Status = c.Query("status")
	runs, err := h.svc.ListBotRuns(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotRunResponse, 0, len(runs))
	for _, r := range runs {
		resp = append(resp, toBotRunResponse(r))
	}
	c.JSON(http.StatusOK, resp)
}

type createBotRunRequest struct {
	TaskID                *int64 `json:"session_id"`
	ProjectID             *int64 `json:"project_id"`
	BoundDefaultProjectID *int64 `json:"bound_default_project_id"`
	TriggerType           string `json:"trigger_type"`
	TriggerRef            string `json:"trigger_ref"`
	InputSummary          string `json:"input_summary"`
	AssetVersionDigest    string `json:"asset_version_digest"`
	TraceID               string `json:"trace_id"`
}

func (h *BotHandler) CreateRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var req createBotRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.AssetVersionDigest == "" && h.Assets != nil {
		if digest, derr := h.Assets.BotAssetDigest(c.Request.Context(), owner, botID); derr == nil {
			req.AssetVersionDigest = digest
		}
	}
	run, err := h.svc.CreateSessionRun(c.Request.Context(), service.CreateBotRunInput{
		Owner:                 owner,
		BotID:                 botID,
		TaskID:                req.TaskID,
		ExplicitProjectID:     req.ProjectID,
		BoundDefaultProjectID: req.BoundDefaultProjectID,
		TriggerType:           req.TriggerType,
		TriggerRef:            req.TriggerRef,
		InputSummary:          req.InputSummary,
		AssetVersionDigest:    req.AssetVersionDigest,
		TraceID:               req.TraceID,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotRunResponse(run))
}

func (h *BotHandler) GetRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	runID, ok := parseBotIDParam(c, "runId")
	if !ok {
		return
	}
	run, err := h.svc.GetSessionRun(c.Request.Context(), owner, botID, runID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotRunResponse(run))
}

type updateBotRunRequest struct {
	Status              string   `json:"status" binding:"required"`
	OutputSummary       *string  `json:"output_summary"`
	Error               *string  `json:"error"`
	CostUSD             *float64 `json:"cost_usd"`
	InputTokens         *int64   `json:"input_tokens"`
	OutputTokens        *int64   `json:"output_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
}

func (h *BotHandler) UpdateRun(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	runID, ok := parseBotIDParam(c, "runId")
	if !ok {
		return
	}
	var req updateBotRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	run, err := h.svc.UpdateBotRunStatus(c.Request.Context(), owner, botID, runID, service.UpdateBotRunInput{
		Status:              req.Status,
		OutputSummary:       req.OutputSummary,
		Error:               req.Error,
		CostUSD:             req.CostUSD,
		InputTokens:         req.InputTokens,
		OutputTokens:        req.OutputTokens,
		CacheCreationTokens: req.CacheCreationTokens,
		CacheReadTokens:     req.CacheReadTokens,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotRunResponse(run))
}

// BotMainOpenResponse is returned by POST /api/bots/:id/main/open. It exposes
// the Bot and its fixed hidden main-conversation workspace so clients can open
// the existing workspace chat UI (messages/approvals/session endpoints).
type BotMainOpenResponse struct {
	Bot           BotResponse       `json:"bot"`
	Workspace     WorkspaceResponse `json:"workspace"`
	MainSessionID int64             `json:"main_session_id"`
}

func (h *BotHandler) OpenMain(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bot, ws, err := h.svc.OpenMainWorkspace(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotMainOpenResponse{
		Bot:           h.botResponseFor(c.Request.Context(), bot),
		Workspace:     toWorkspaceResponse(ws),
		MainSessionID: ws.ID,
	})
}

type botMainResetResponse struct {
	Bot               BotResponse       `json:"bot"`
	Workspace         WorkspaceResponse `json:"workspace"`
	MainSessionID     int64             `json:"main_session_id"`
	PreviousSessionID string            `json:"previous_session_id,omitempty"`
	SessionReset      bool              `json:"session_reset"`
	HistoryPreserved  bool              `json:"history_preserved"`
}

// ResetMain clears the active main-conversation session (starting a fresh
// internal session on the next message) while keeping all message history.
func (h *BotHandler) ResetMain(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.ResetMainConversation(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if h.Proxy != nil {
		if sess := h.Proxy.GetSession(res.Workspace.ID); sess != nil {
			sess.ClearSession(c.Request.Context())
		}
	}
	c.JSON(http.StatusOK, botMainResetResponse{
		Bot:               h.botResponseFor(c.Request.Context(), res.Bot),
		Workspace:         toWorkspaceResponse(res.Workspace),
		MainSessionID:     res.Workspace.ID,
		PreviousSessionID: res.PreviousSessionID,
		SessionReset:      true,
		HistoryPreserved:  true,
	})
}

func nullInt64Int(n sql.NullInt64) int64 {
	if !n.Valid {
		return 0
	}
	return n.Int64
}

// GetMain GET /api/bots/:id/main — resolves (lazily provisions) the Bot's main
// conversation session and returns it in the canonical Session shape.
func (h *BotHandler) GetMain(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	bot, ws, err := h.svc.OpenMainWorkspace(c.Request.Context(), owner, botID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"bot":             h.botResponseFor(c.Request.Context(), bot),
		"session":         toSessionResponse(ws),
		"main_session_id": ws.ID,
	})
}
