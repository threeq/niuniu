package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// ManagedTaskRequest is the one-call payload the conversational
// assistant agent posts (via the create_managed_task MCP tool) to stand up a
// recurring "managed task". The agent translates the user's natural-language
// timing into a standard 5-field cron expression itself, so the user never
// fills in a technical field (goal_condition GC1).
type ManagedTaskRequest struct {
	// Description is the imperative recurring instruction delivered to the
	// agent on every tick (e.g. "整理下载文件夹中的文件并生成整理报告").
	Description string `json:"description" binding:"required"`
	// CronExpr is the standard 5-field cron (min hour dom month dow) the agent
	// derived from the user's wording (e.g. "0 9 * * 1" = every Monday 09:00).
	CronExpr string `json:"cron_expr" binding:"required"`
	// Name is a short human-readable task name; derived from Description when omitted.
	Name string `json:"name,omitempty"`
	// GoalCondition is the per-run completion criterion driving autohost
	// self-completion ([AUTOHOST_DONE]); defaults to Description.
	GoalCondition string `json:"goal_condition,omitempty"`
	// AttachToCurrent binds the schedule to the agent's CURRENT task (workspace)
	// instead of provisioning a new task. The agent decides from the user's
	// intent + the current task's content. When false (default) a new task is
	// created — nested as a subtask of the current conversation when there is one.
	AttachToCurrent bool                         `json:"attach_to_current,omitempty"`
	Owner           *CreateWorkspaceOwnerRequest `json:"owner,omitempty"`
}

// ManagedTaskResponse hands back the ids the SPA / agent need to
// reference the new managed task (its backing plan + the bound cron schedule).
type ManagedTaskResponse struct {
	ScheduleID int64      `json:"schedule_id"`
	SessionID  int64      `json:"session_id"`
	ProjectID  int64      `json:"project_id"`
	Name       string     `json:"name"`
	CronExpr   string     `json:"cron_expr"`
	NextRunAt  *time.Time `json:"next_run_at"`
}

// CreateManagedTask: POST /mcp/managed-tasks
//
// One call provisions a complete recurring managed task: a backing issue (with
// goal_condition for autohost self-completion) + a no-repo workspace bound to
// it + a cron workspace_schedule that delivers the recurring instruction to that
// workspace's agent on every tick. Reuses the backing-project plumbing so the
// task also shows up as a plan in the 定时任务 project and a row on the
// /schedules page (GC2 + GC5). When the schedule fires the agent runs to
// completion and emits
// agent_done, which fans out to both the in-app notify hub and (in the personal
// edition) the OS notification (GC3/GC4/GC6).
func (h *ManagedTaskHandler) CreateManagedTask(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()

	var req ManagedTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	description := strings.TrimSpace(req.Description)
	cronExpr := strings.TrimSpace(req.CronExpr)
	if description == "" {
		BadRequest(c, "description is required")
		return
	}
	if err := validateCronExpr(cronExpr); err != nil {
		BadRequest(c, "invalid cron expression: "+err.Error())
		return
	}

	owner, ok := h.resolveOwner(c, userID, req.Owner)
	if !ok {
		return
	}

	// The issue's goal_condition (used by autohost to self-judge a run's
	// completion) defaults to the recurring instruction when the agent doesn't
	// supply a distinct criterion.
	goalCondition := strings.TrimSpace(req.GoalCondition)
	if goalCondition == "" {
		goalCondition = description
	}

	// Resolve the target task. The agent chooses (from the user's intent + the
	// current task's content) whether to make the CURRENT task recurring or to
	// spin off a new one. The current workspace comes from the agent's own MCP
	// token (mcp_workspace_id), so it's never user-supplied.
	currentWsID := c.GetInt64("mcp_workspace_id")
	plan, err := h.resolveManagedTaskTarget(ctx, userID, owner, goalCondition, strings.TrimSpace(req.Name), req.AttachToCurrent, currentWsID, c.GetHeader("X-Niuniu-Language"))
	if err != nil {
		InternalError(c, err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = plan.Title
	}

	// Bind a cron schedule to the target workspace; its default_message is the
	// recurring instruction delivered to the agent on every tick.
	schedule, err := h.Q.CreateSessionSchedule(ctx, store.CreateSessionScheduleParams{
		SessionID:      plan.SessionID,
		Name:           name,
		DefaultMessage: description,
		ScheduleType:   "cron",
		CronExpr:       cronExpr,
		ActionKind:     "agent_message",
	})
	if err != nil {
		InternalError(c, err)
		return
	}

	// Stamp the creating user for membership enforcement (mirrors schedule.go).
	if userID != 0 && h.db != nil {
		if _, err := h.db.ExecContext(ctx,
			store.ConvertPlaceholders(`UPDATE session_schedules SET triggered_by = ? WHERE id = ?`),
			userID, schedule.ID); err != nil {
			slog.Warn("managed-task: failed to set triggered_by", "scheduleID", schedule.ID, "err", err)
		}
	}

	// Register with the running scheduler so it begins firing without a restart.
	if h.scheduleChanged != nil {
		h.scheduleChanged(schedule.ID, false)
	}

	c.JSON(http.StatusCreated, ManagedTaskResponse{
		ScheduleID: schedule.ID,
		SessionID:  plan.SessionID,
		ProjectID:  plan.ProjectID,
		Name:       name,
		CronExpr:   cronExpr,
		NextRunAt:  computeNextRunAt("cron", cronExpr, nil, nil, true),
	})
}

// resolveManagedTaskTarget picks the session the schedule binds to: the
// current session when attachToCurrent is set (updating its goal_condition in
// place), otherwise a freshly provisioned no-repo managed-task session nested
// under the current conversation's top-level ancestor when present.
func (h *ManagedTaskHandler) resolveManagedTaskTarget(ctx context.Context, userID int64, owner service.OwnerRef, goalCondition, nameHint string, attachToCurrent bool, currentWsID int64, language string) (ManagedTaskPlanDTO, error) {
	current, hasCurrent := h.currentTaskSession(ctx, currentWsID)
	if attachToCurrent && hasCurrent {
		if err := h.Workspace.SetSessionGoalCondition(ctx, current.ID, goalCondition); err != nil {
			return ManagedTaskPlanDTO{}, err
		}
		title := current.Title
		if title == "" {
			title = strings.TrimSpace(nameHint)
		}
		var projectID int64
		if current.ProjectID.Valid {
			projectID = current.ProjectID.Int64
		}
		return ManagedTaskPlanDTO{
			SessionID: current.ID,
			ProjectID: projectID,
			Title:     title,
		}, nil
	}
	parent := int64(0)
	if hasCurrent {
		if current.ParentSessionID.Valid && current.ParentSessionID.Int64 > 0 {
			parent = current.ParentSessionID.Int64
		} else {
			parent = current.ID
		}
	}
	return h.createPlan(ctx, userID, owner, goalCondition, nameHint, parent, language)
}

// currentTaskSession resolves the session context of the calling agent.
// hasCurrent is false when there is no usable current session.
func (h *ManagedTaskHandler) currentTaskSession(ctx context.Context, currentWsID int64) (store.Session, bool) {
	if currentWsID <= 0 || h.Workspace == nil {
		return store.Session{}, false
	}
	ws, err := h.Workspace.Get(ctx, currentWsID)
	if err != nil {
		return store.Session{}, false
	}
	return ws, true
}
