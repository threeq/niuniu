package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// SessionResponse is the canonical unified Session representation
// (docs/architecture/session-model-unification.md section 2.5).
type SessionResponse struct {
	ID                  int64                `json:"id"`
	Kind                string               `json:"kind"`
	Title               string               `json:"title"`
	ProjectID           *int64               `json:"project_id"`
	BotID               *int64               `json:"bot_id"`
	ParentSessionID     *int64               `json:"parent_session_id"`
	Status              string               `json:"status"`
	StatusReason        string               `json:"status_reason"`
	Source              string               `json:"source"`
	SourceRef           string               `json:"source_ref"`
	GoalCondition       string               `json:"goal_condition"`
	Contract            json.RawMessage      `json:"contract,omitempty"`
	WorkspaceOwned      int64                `json:"workspace_owned"`
	AutoStart           int64                `json:"auto_start"`
	Path                string               `json:"path"`
	CliType             string               `json:"cli_type"`
	Language            string               `json:"language"`
	IsTemporary         int64                `json:"is_temporary"`
	IsStudio            int64                `json:"is_studio"`
	Metadata            json.RawMessage      `json:"metadata"`
	NodeID              *int64               `json:"node_id,omitempty"`
	ExecutionNode       json.RawMessage      `json:"execution_node,omitempty"`
	Runtime             SessionRuntimeDTO    `json:"runtime"`
	Owner               OwnerDTO             `json:"owner"`
	CreatedBy           *int64               `json:"created_by,omitempty"`
	LastActivityAt      time.Time            `json:"last_activity_at"`
	ArchivedAt          *time.Time           `json:"archived_at,omitempty"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
	RepositoryWorktrees []WorktreeSidebarDTO `json:"repository_worktrees,omitempty"`
}

type SessionRuntimeDTO struct {
	AgentStatus    string `json:"agent_status"`
	AgentSessionID string `json:"agent_session_id"`
	RuntimeStatus  string `json:"runtime_status"`
}

func toSessionResponse(s store.Session) SessionResponse {
	resp := SessionResponse{
		ID:              s.ID,
		Kind:            s.Kind,
		Title:           s.Title,
		ProjectID:       nullableInt64(s.ProjectID),
		BotID:           nullableInt64(s.BotID),
		ParentSessionID: nullableInt64(s.ParentSessionID),
		Status:          s.Status,
		StatusReason:    s.StatusReason,
		Source:          s.Source,
		SourceRef:       s.SourceRef,
		GoalCondition:   s.GoalCondition,
		WorkspaceOwned:  s.WorkspaceOwned,
		AutoStart:       s.AutoStart,
		Path:            s.Path,
		CliType:         normalizeCliType(s.CliType),
		Language:        s.Language,
		IsTemporary:     s.IsTemporary,
		IsStudio:        s.IsStudio,
		Metadata:        rawJSONOrEmpty(s.Metadata),
		Owner:           ownerDTOFromRef(s.OwnerType, s.OwnerID),
		LastActivityAt:  s.LastActivityAt,
		ArchivedAt:      nullableTime(s.ArchivedAt),
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
	}
	if s.ContractJson != "" {
		resp.Contract = rawJSONOrEmpty(s.ContractJson)
	}
	if s.CreatedBy.Valid {
		v := s.CreatedBy.Int64
		resp.CreatedBy = &v
	}
	if s.AgentStatus.Valid {
		resp.Runtime.AgentStatus = s.AgentStatus.String
	}
	if s.AgentSessionID.Valid {
		resp.Runtime.AgentSessionID = s.AgentSessionID.String
	}
	if s.AgentRuntimeStatus.Valid {
		resp.Runtime.RuntimeStatus = s.AgentRuntimeStatus.String
	}
	if execNode := executionNodeRawFromMetadata(s.Metadata); len(execNode) > 0 {
		resp.ExecutionNode = execNode
		var meta struct {
			NodeID int64 `json:"node_id"`
		}
		if json.Unmarshal(execNode, &meta) == nil && meta.NodeID > 0 {
			id := meta.NodeID
			resp.NodeID = &id
		}
	}
	return resp
}

func (h *SessionHandler) loadSessionForRequest(c *gin.Context, id int64) (store.Session, bool) {
	userID := c.GetInt64("auth_user_id")
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return store.Session{}, false
		}
	}
	q := h.Q
	if q == nil {
		q = h.Svc.Query()
	}
	sess, err := q.GetSession(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "SESSION")
			return store.Session{}, false
		}
		InternalError(c, err)
		return store.Session{}, false
	}
	return sess, true
}

// ListByProject GET /api/projects/:id/sessions
// Lists the project's sessions grouped by Bot (bot_id non-null → Bot name
// group; bot_id null → no-Bot group). kind=main sessions are never listed.
func (h *SessionHandler) ListByProject(c *gin.Context) {
	projectID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessProject(ctx, userID, projectID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	q := h.Q
	if q == nil {
		q = h.Svc.Query()
	}
	project, err := q.GetProject(ctx, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "PROJECT")
			return
		}
		InternalError(c, err)
		return
	}
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, ferr := ParseOwnerFilter(c, h.DB)
		if ferr != nil {
			BadRequest(c, ferr.Error())
			return
		}
		if f.Type != project.OwnerType || f.ID != project.OwnerID {
			writeAuthzError(c, service.ErrForbidden)
			return
		}
	}
	rows, err := q.ListSessionsByProject(ctx, projectID)
	if err != nil {
		InternalError(c, err)
		return
	}
	if len(rows) == 0 {
		c.JSON(http.StatusOK, gin.H{"groups": []gin.H{}})
		return
	}
	type group struct {
		BotID    *int64            `json:"bot_id"`
		BotName  *string           `json:"bot_name"`
		Sessions []SessionResponse `json:"sessions"`
	}
	groups := []*group{}
	byBot := map[int64]*group{}
	var noBot *group
	botNames := map[int64]string{}
	for _, s := range rows {
		if s.Kind == service.SessionKindMain {
			continue
		}
		if s.Status == service.SessionStatusArchived && c.Query("include_archived") != "1" {
			continue
		}
		if s.BotID.Valid {
			g, ok := byBot[s.BotID.Int64]
			if !ok {
				name, found := botNames[s.BotID.Int64]
				if !found {
					if b, berr := q.GetBot(ctx, s.BotID.Int64); berr == nil {
						name = b.Name
					}
					botNames[s.BotID.Int64] = name
				}
				bid := s.BotID.Int64
				var namePtr *string
				if name != "" {
					namePtr = &name
				}
				g = &group{BotID: &bid, BotName: namePtr}
				byBot[bid] = g
				groups = append(groups, g)
			}
			g.Sessions = append(g.Sessions, toSessionResponse(s))
		} else {
			if noBot == nil {
				noBot = &group{}
				groups = append(groups, noBot)
			}
			noBot.Sessions = append(noBot.Sessions, toSessionResponse(s))
		}
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// ListByBot GET /api/bots/:id/sessions — Bot sessions (kind=agent|terminal),
// main conversation excluded.
func (h *SessionHandler) ListByBot(c *gin.Context) {
	botID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	q := h.Q
	if q == nil {
		q = h.Svc.Query()
	}
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "BOT")
			return
		}
		InternalError(c, err)
		return
	}
	userID := c.GetInt64("auth_user_id")
	ownerType, ownerID := "user", userID
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, ferr := ParseOwnerFilter(c, h.DB)
		if ferr != nil {
			BadRequest(c, ferr.Error())
			return
		}
		ownerType, ownerID = f.Type, f.ID
	}
	if bot.OwnerType != ownerType || bot.OwnerID != ownerID {
		NotFound(c, "BOT")
		return
	}
	if userID > 0 && h.Authz != nil {
		owners, aerr := h.Authz.Accessible(ctx, userID)
		if aerr != nil {
			InternalError(c, aerr)
			return
		}
		if !ownerAccessible(bot.OwnerType, bot.OwnerID, owners) {
			writeAuthzError(c, service.ErrForbidden)
			return
		}
	}
	rows, err := q.ListSessionsByBot(ctx, botID)
	if err != nil {
		InternalError(c, err)
		return
	}
	kindFilter := strings.TrimSpace(c.Query("kind"))
	if kindFilter == "" {
		kindFilter = strings.TrimSpace(c.Query("task_type"))
	}
	statusFilter := strings.TrimSpace(c.Query("status"))
	out := make([]SessionResponse, 0, len(rows))
	for _, s := range rows {
		if s.Kind == service.SessionKindMain {
			continue
		}
		includeArchived := strings.TrimSpace(c.Query("include_archived"))
		if includeArchived != "1" && !strings.EqualFold(includeArchived, "true") && s.Status == service.SessionStatusArchived {
			continue
		}
		if kindFilter != "" && s.Kind != kindFilter {
			continue
		}
		if statusFilter != "" && s.Status != statusFilter {
			continue
		}
		out = append(out, toSessionResponse(s))
	}
	c.JSON(http.StatusOK, out)
}

func ownerAccessible(ownerType string, ownerID int64, accessible *service.AccessibleOwners) bool {
	if ownerType == "user" {
		return ownerID == accessible.UserID
	}
	for _, id := range accessible.OrgIDs {
		if id == ownerID {
			return true
		}
	}
	return false
}

// Update PATCH /api/sessions/:id — update mutable session fields.
func (h *SessionHandler) Update(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	if _, ok := h.loadSessionForRequest(c, id); !ok {
		return
	}
	var req struct {
		Title           *string          `json:"title"`
		GoalCondition   *string          `json:"goal_condition"`
		Contract        *json.RawMessage `json:"contract"`
		ContractJSON    *string          `json:"contract_json"`
		Metadata        *map[string]any  `json:"metadata"`
		ParentSessionID *json.RawMessage `json:"parent_session_id"`
		AutoStart       *bool            `json:"auto_start"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	in := service.UpdateSessionInput{
		Title:         req.Title,
		GoalCondition: req.GoalCondition,
		Metadata:      req.Metadata,
		AutoStart:     req.AutoStart,
	}
	if req.ContractJSON != nil {
		in.ContractJSON = req.ContractJSON
	} else if req.Contract != nil {
		s := string(*req.Contract)
		in.ContractJSON = &s
	}
	if req.ParentSessionID != nil {
		raw := strings.TrimSpace(string(*req.ParentSessionID))
		if raw == "null" || raw == "" {
			var nilPtr *int64
			in.ParentSessionID = &nilPtr
		} else {
			var pid int64
			if err := json.Unmarshal(*req.ParentSessionID, &pid); err != nil {
				BadRequest(c, "invalid parent_session_id")
				return
			}
			ptr := &pid
			in.ParentSessionID = &ptr
		}
	}
	updated, err := h.Svc.UpdateSession(c.Request.Context(), id, in)
	if err != nil {
		if errors.Is(err, service.ErrSessionNotFound) {
			NotFound(c, "SESSION")
			return
		}
		BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, toSessionResponse(updated))
}

// Restore POST /api/sessions/:id/restore
func (h *SessionHandler) Restore(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	if _, ok := h.loadSessionForRequest(c, id); !ok {
		return
	}
	sess, err := h.Svc.RestoreSession(c.Request.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrSessionMainBoundary):
			RespondError(c, http.StatusForbidden, "SESSION_MAIN_BOUNDARY", err.Error())
		case errors.Is(err, service.ErrSessionNotRestorable):
			RespondError(c, http.StatusConflict, "SESSION_NOT_RESTORABLE", err.Error())
		case errors.Is(err, service.ErrSessionInvalidTransition):
			RespondError(c, http.StatusConflict, "INVALID_TRANSITION", err.Error())
		default:
			BadRequest(c, err.Error())
		}
		return
	}
	c.JSON(http.StatusOK, toSessionResponse(sess))
}

// ListEvents GET /api/sessions/:id/events?since_id=&limit=
func (h *SessionHandler) ListEvents(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	if _, ok := h.loadSessionForRequest(c, id); !ok {
		return
	}
	q := h.Q
	if q == nil {
		q = h.Svc.Query()
	}
	sinceID, ok := parseSinceIDQuery(c)
	if !ok {
		return
	}
	limit, _ := strconv.ParseInt(strings.TrimSpace(c.DefaultQuery("limit", "200")), 10, 64)
	var (
		events []store.SessionEvent
		err    error
	)
	if sinceID > 0 {
		events, err = q.ListSessionEventsSinceForSession(c.Request.Context(), id, sinceID, limit)
	} else {
		events, err = q.ListSessionEventsForSession(c.Request.Context(), id, limit)
	}
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"events": toSessionEventResponses(events)})
}

type SessionEventResponse struct {
	ID              int64           `json:"id"`
	BotID           *int64          `json:"bot_id"`
	SessionID       int64           `json:"session_id"`
	RunID           *int64          `json:"run_id"`
	Kind            string          `json:"kind"`
	SenderRole      string          `json:"sender_role"`
	Content         string          `json:"content"`
	Payload         json.RawMessage `json:"payload"`
	MessageID       *string         `json:"message_id"`
	ThreadID        *string         `json:"thread_id"`
	ParentMessageID *string         `json:"parent_message_id"`
	IdempotencyKey  string          `json:"idempotency_key"`
	DeliveredAt     *time.Time      `json:"delivered_at"`
	ReadAt          *time.Time      `json:"read_at"`
	CreatedAt       time.Time       `json:"created_at"`
}

func toSessionEventResponses(events []store.SessionEvent) []SessionEventResponse {
	out := make([]SessionEventResponse, 0, len(events))
	for _, e := range events {
		out = append(out, SessionEventResponse{
			ID:              e.ID,
			BotID:           nullableInt64(e.BotID),
			SessionID:       e.SessionID,
			RunID:           nullableInt64(e.RunID),
			Kind:            e.Kind,
			SenderRole:      e.SenderRole,
			Content:         e.Content,
			Payload:         rawJSONOrEmpty(e.Payload),
			MessageID:       nullableString(e.MessageID),
			ThreadID:        nullableString(e.ThreadID),
			ParentMessageID: nullableString(e.ParentMessageID),
			IdempotencyKey:  e.IdempotencyKey,
			DeliveredAt:     nullableTime(e.DeliveredAt),
			ReadAt:          nullableTime(e.ReadAt),
			CreatedAt:       e.CreatedAt,
		})
	}
	return out
}

// ListRuns GET /api/sessions/:id/runs
func (h *SessionHandler) ListRuns(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	if _, ok := h.loadSessionForRequest(c, id); !ok {
		return
	}
	q := h.Q
	if q == nil {
		q = h.Svc.Query()
	}
	runs, err := q.ListSessionRunsBySession(c.Request.Context(), id)
	if err != nil {
		InternalError(c, err)
		return
	}
	out := make([]BotRunResponse, 0, len(runs))
	for _, r := range runs {
		out = append(out, toBotRunResponse(r))
	}
	c.JSON(http.StatusOK, gin.H{"runs": out})
}

func (h *SessionHandler) botForSession(c *gin.Context, sess store.Session) (service.OwnerRef, int64, bool) {
	owner := service.OwnerRef{Type: sess.OwnerType, ID: sess.OwnerID}
	if !sess.BotID.Valid {
		RespondError(c, http.StatusBadRequest, "SESSION_NOT_BOT_TASK", "session is not bound to a Bot")
		return owner, 0, false
	}
	if h.Bots == nil {
		InternalError(c, errors.New("bot service not wired"))
		return owner, 0, false
	}
	return owner, sess.BotID.Int64, true
}

func (h *SessionHandler) writeSessionLifecycleError(c *gin.Context, err error) {
	writeBotError(c, err)
}

// Start POST /api/sessions/:id/start
func (h *SessionHandler) Start(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	sess, run, err := h.Bots.StartBotTask(c.Request.Context(), owner, botID, id)
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"session": toSessionResponse(sess), "run": toBotRunResponse(run)})
}

// Stop POST /api/sessions/:id/stop
func (h *SessionHandler) Stop(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	res, err := h.Bots.StopBotTask(c.Request.Context(), owner, botID, id)
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"session":        toSessionResponse(res.Task),
		"stopped":        res.Stopped,
		"cancelled_runs": res.CancelledRuns,
	})
}

// Retry POST /api/sessions/:id/retry
func (h *SessionHandler) Retry(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	updated, run, err := h.Bots.RetryBotTask(c.Request.Context(), owner, botID, id)
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	resp := gin.H{"session": toSessionResponse(updated)}
	if run != nil {
		resp["run"] = toBotRunResponse(*run)
	}
	c.JSON(http.StatusOK, resp)
}

// CancelSubtree POST /api/sessions/:id/cancel-subtree
func (h *SessionHandler) CancelSubtree(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	res, err := h.Bots.CancelBotTaskSubtree(c.Request.Context(), owner, botID, id)
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// UpdateDependencies POST /api/sessions/:id/dependencies
func (h *SessionHandler) UpdateDependencies(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	var req struct {
		DependsOn *[]int64 `json:"depends_on"`
		OnFailure *string  `json:"on_failure"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	deps := []int64{}
	if req.DependsOn != nil {
		deps = *req.DependsOn
	}
	updated, dependencyRows, err := h.Bots.UpdateBotTaskDependencies(c.Request.Context(), owner, botID, id, service.UpdateBotTaskDependenciesInput{
		DependsOn:    deps,
		SetDependsOn: req.DependsOn != nil,
		OnFailure:    req.OnFailure,
	})
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"session":    toSessionResponse(updated),
		"depends_on": toBotTaskDependencyViews(dependencyRows),
	})
}

// PlanStatus GET /api/sessions/:id/plan
func (h *SessionHandler) PlanStatus(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	owner, botID, ok := h.botForSession(c, sess)
	if !ok {
		return
	}
	focus := id
	plan, err := h.Bots.GetBotTaskPlanStatus(c.Request.Context(), owner, botID, &focus)
	if err != nil {
		h.writeSessionLifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, plan)
}

// GetGoalCondition GET /api/sessions/:id/goal-condition
func (h *SessionHandler) GetGoalCondition(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"goal_condition": sess.GoalCondition})
}

// SetGoalCondition PUT /api/sessions/:id/goal-condition
func (h *SessionHandler) SetGoalCondition(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	if _, ok := h.loadSessionForRequest(c, id); !ok {
		return
	}
	var req struct {
		GoalCondition string `json:"goal_condition"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if err := h.Svc.SetSessionGoalCondition(c.Request.Context(), id, req.GoalCondition); err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"goal_condition": strings.TrimSpace(req.GoalCondition)})
}

// SuggestGoalCondition POST /api/sessions/:id/suggest-goal-condition
func (h *SessionHandler) SuggestGoalCondition(c *gin.Context) {
	id, ok := parseSessionIDParam(c)
	if !ok {
		return
	}
	sess, ok := h.loadSessionForRequest(c, id)
	if !ok {
		return
	}
	description := ""
	var meta struct {
		Description string `json:"description"`
	}
	if raw := strings.TrimSpace(sess.Metadata); raw != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
		description = strings.TrimSpace(meta.Description)
	}
	sessionEnv := h.resolveGoalSuggestSessionEnv(c.Request.Context(), id)
	suggestion, err := agentproxy.SuggestGoalConditionWithEnv(c.Request.Context(), sess.Title, description, "", sessionEnv)
	if err != nil {
		if errors.Is(err, agentproxy.ErrOneShotNotConfigured) {
			slog.Warn("suggest goal condition: model provider not configured", "session_id", id, "error", err)
			RespondError(c, http.StatusUnprocessableEntity, "GOAL_SUGGEST_NOT_CONFIGURED",
				"No model provider is configured for this session. Configure and bind a model provider in Settings → Subscription Platform, then try again.")
			return
		}
		// Keep the raw CLI stderr/stack in the server log only; the client gets
		// a stable, actionable error instead of internal process output.
		slog.Error("suggest goal condition failed", "session_id", id, "error", err)
		RespondError(c, http.StatusBadGateway, "GOAL_SUGGEST_FAILED",
			"Failed to generate an AI suggestion. Check the session's model provider configuration and try again.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"suggestion": suggestion})
}

// resolveGoalSuggestSessionEnv resolves the session's effective env (bound
// provider, scene env, explicit workspace env, with ${ACCOUNT:...} substituted)
// into KEY=VALUE entries for the one-shot niuniu-agent call. Resolution failures
// are logged and fall back to the host/global one-shot preset.
func (h *SessionHandler) resolveGoalSuggestSessionEnv(ctx context.Context, sessionID int64) []string {
	if h.Svc == nil {
		return nil
	}
	envMap, err := h.Svc.GetSessionEnv(ctx, sessionID)
	if err != nil {
		slog.Warn("suggest goal condition: resolve session env failed", "session_id", sessionID, "error", err)
		return nil
	}
	if len(envMap) == 0 {
		return nil
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		if strings.TrimSpace(k) == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func parseSessionIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		BadRequest(c, "invalid session ID")
		return 0, false
	}
	return id, true
}
