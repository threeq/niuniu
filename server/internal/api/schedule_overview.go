package api

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// ScheduleOverviewHandler serves the unified "定时任务" sidebar read model
// (Bot automations + workspace schedules + managed tasks + Agent-native files
// + project/system schedules) for a Bot or a workspace.
type ScheduleOverviewHandler struct {
	Svc   *service.ScheduleOverviewService
	Q     *store.Queries
	Authz *service.Authz
	DB    *sql.DB
}

func NewScheduleOverviewHandler(svc *service.ScheduleOverviewService, q *store.Queries, authz *service.Authz, db *sql.DB) *ScheduleOverviewHandler {
	return &ScheduleOverviewHandler{Svc: svc, Q: q, Authz: authz, DB: db}
}

func (h *ScheduleOverviewHandler) resolveOwner(c *gin.Context, forWrite bool) (service.OwnerRef, int64, bool) {
	uid := c.GetInt64("auth_user_id")
	owner := service.OwnerRef{Type: "user", ID: uid}
	if raw := strings.TrimSpace(c.Query("owner")); raw != "" {
		f, err := ParseOwnerFilter(c, h.DB)
		if err != nil {
			BadRequest(c, err.Error())
			return service.OwnerRef{}, 0, false
		}
		owner = service.OwnerRef{Type: f.Type, ID: f.ID}
	}
	if uid > 0 && h.Authz != nil {
		var err error
		if forWrite {
			err = h.Authz.EnsureOwnerWritable(c.Request.Context(), uid, owner)
		} else {
			err = h.Authz.CanAccessOwner(c.Request.Context(), uid, owner)
		}
		if err != nil {
			writeAuthzError(c, err)
			return service.OwnerRef{}, 0, false
		}
	}
	return owner, uid, true
}

// GlobalOverview GET /api/schedules/overview
// Aggregates all scheduling sources visible to the caller. With ?owner= the
// scope is that single authz-checked owner; otherwise it spans the caller's
// personal space plus every org they belong to.
func (h *ScheduleOverviewHandler) GlobalOverview(c *gin.Context) {
	if h.Svc == nil {
		InternalError(c, errors.New("schedule overview service unavailable"))
		return
	}
	ctx := c.Request.Context()
	if strings.TrimSpace(c.Query("owner")) != "" {
		owner, _, ok := h.resolveOwner(c, false)
		if !ok {
			return
		}
		overview, err := h.Svc.OverviewForOwner(ctx, owner)
		if err != nil {
			writeAuthzOrInternal(c, err)
			return
		}
		c.JSON(http.StatusOK, overview)
		return
	}

	uid := c.GetInt64("auth_user_id")
	owners := []service.OwnerRef{{Type: "user", ID: uid}}
	if uid > 0 {
		var orgIDs []int64
		if h.Authz != nil {
			acc, err := h.Authz.Accessible(ctx, uid)
			if err != nil {
				InternalError(c, err)
				return
			}
			orgIDs = acc.OrgIDs
		} else if h.Q != nil {
			ids, err := h.Q.ListOrgIDsForUser(ctx, uid)
			if err != nil {
				InternalError(c, err)
				return
			}
			orgIDs = ids
		}
		sort.Slice(orgIDs, func(i, j int) bool { return orgIDs[i] < orgIDs[j] })
		for _, id := range orgIDs {
			owners = append(owners, service.OwnerRef{Type: "org", ID: id})
		}
	}
	overview, err := h.Svc.OverviewForOwners(ctx, owners)
	if err != nil {
		writeAuthzOrInternal(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

func writeAuthzOrInternal(c *gin.Context, err error) {
	if errors.Is(err, service.ErrForbidden) {
		writeAuthzError(c, err)
		return
	}
	InternalError(c, err)
}

// BotOverview GET /api/bots/:id/schedules/overview
func (h *ScheduleOverviewHandler) BotOverview(c *gin.Context) {
	if h.Svc == nil {
		InternalError(c, errors.New("schedule overview service unavailable"))
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	var owner service.OwnerRef
	if uid := c.GetInt64("auth_user_id"); uid > 0 && strings.TrimSpace(c.Query("owner")) == "" {
		if botOwner, found := lookupBotOwner(c.Request.Context(), h.DB, botID); found {
			if h.Authz != nil {
				if err := h.Authz.CanAccessOwner(c.Request.Context(), uid, botOwner); err != nil {
					if errors.Is(err, service.ErrForbidden) {
						RespondError(c, http.StatusNotFound, "BOT_NOT_FOUND", "bot not found")
						return
					}
					writeAuthzError(c, err)
					return
				}
			}
			owner = botOwner
		}
	}
	if owner.Type == "" {
		var ok bool
		owner, _, ok = h.resolveOwner(c, false)
		if !ok {
			return
		}
	}
	overview, err := h.Svc.OverviewForBot(c.Request.Context(), owner, botID)
	if err != nil {
		if errors.Is(err, service.ErrBotNotFound) {
			RespondError(c, http.StatusNotFound, "BOT_NOT_FOUND", err.Error())
			return
		}
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}

// WorkspaceOverview GET /api/sessions/:id/schedules/overview
func (h *ScheduleOverviewHandler) WorkspaceOverview(c *gin.Context) {
	if h.Svc == nil {
		InternalError(c, errors.New("schedule overview service unavailable"))
		return
	}
	owner, uid, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	wsID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || wsID <= 0 {
		BadRequest(c, "invalid session_id")
		return
	}
	ctx := c.Request.Context()
	ws, err := h.Q.GetSession(ctx, wsID)
	if errors.Is(err, sql.ErrNoRows) {
		RespondError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "workspace not found")
		return
	}
	if err != nil {
		InternalError(c, err)
		return
	}

	wsOwner := service.OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}
	explicitOwner := strings.TrimSpace(c.Query("owner")) != ""
	switch {
	case uid > 0 && h.Authz != nil:
		resolvedOwner, aerr := h.Authz.CanAccessWorkspace(ctx, uid, wsID)
		if aerr != nil {
			writeAuthzError(c, aerr)
			return
		}
		if explicitOwner && resolvedOwner != owner {
			RespondError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "workspace not found")
			return
		}
		owner = resolvedOwner
	case explicitOwner:
		if wsOwner != owner {
			RespondError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "workspace not found")
			return
		}
	default:
		// Personal / auth-disabled single-user mode: the workspace itself
		// defines the effective owner (mirrors ScheduleHandler.List).
		owner = wsOwner
	}

	overview, err := h.Svc.OverviewForWorkspace(ctx, owner, wsID)
	if err != nil {
		if errors.Is(err, service.ErrScheduleOverviewWorkspaceNotFound) {
			RespondError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "workspace not found")
			return
		}
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, overview)
}
