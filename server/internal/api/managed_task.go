package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// ManagedTaskHandler backs the managed-task ("定时任务") provisioning path the
// conversational agent reaches through the create_managed_task MCP tool
// (POST /mcp/managed-tasks). A managed task is a recurring, no-repo workspace
// bound to a cron schedule. This handler owns the per-owner backing project
// that collects such tasks so they still show up on the kanban and the
// /schedules page.
//
// Issue+workspace provisioning is delegated to the shared
// project-parameterized routing core (service.DispatchService), which the
// IM-bot inbound pipeline and AI onboarding also reuse.
type ManagedTaskHandler struct {
	Kanban    *service.KanbanService
	Workspace *service.SessionService
	Project   *service.ProjectService
	Authz     *service.Authz
	Q         *store.Queries
	// Blueprint attaches the office-doc scene as the backing project's default,
	// so managed-task workspaces auto-mount the office skills + persona + the
	// deliverable-manifest guidance.
	Blueprint *service.ProjectBlueprintService
	// dispatch is the project-parameterized routing core. createPlan delegates
	// issue+workspace provisioning here so managed tasks and the IM inbound
	// pipeline share one code path (RouteInProject / CreatePlanInProject).
	dispatch *service.DispatchService
	// db is the raw connection used to stamp triggered_by on managed-task
	// schedules (the same field the schedule handler persists for membership
	// enforcement). Optional; best-effort when nil.
	db *sql.DB
	// scheduleChanged registers a freshly created managed-task schedule with the
	// running scheduler (wired in server.go to scheduler.OnScheduleChanged).
	scheduleChanged func(scheduleID int64, deleted bool)
}

// SetDB wires the raw DB connection used to stamp triggered_by on managed-task
// schedules.
func (h *ManagedTaskHandler) SetDB(db *sql.DB) { h.db = db }

// SetScheduleChanged registers the callback that hands a new managed-task
// schedule to the scheduler so it begins firing immediately.
func (h *ManagedTaskHandler) SetScheduleChanged(fn func(scheduleID int64, deleted bool)) {
	h.scheduleChanged = fn
}

func NewManagedTaskHandler(
	kanban *service.KanbanService,
	workspace *service.SessionService,
	project *service.ProjectService,
	authz *service.Authz,
	q *store.Queries,
	blueprint *service.ProjectBlueprintService,
) *ManagedTaskHandler {
	return &ManagedTaskHandler{
		Kanban:    kanban,
		Workspace: workspace,
		Project:   project,
		Authz:     authz,
		Q:         q,
		Blueprint: blueprint,
		// Managed-task provisioning always creates a fresh task (no
		// continue-vs-new classification), so the LLM classifier is unused here.
		dispatch: service.NewDispatchService(kanban, workspace, q, nil),
	}
}

// officeDocSceneSlug is the office scene auto-mounted on managed-task
// workspaces — it carries the document skills, the non-technical persona, and
// the deliverable-manifest (.niuniu/artifacts.json) instruction.
const officeDocSceneSlug = "office-doc"

// fileBatchSceneSlug is the scene-gated file-batch capability mounted
// by default so the agent can organize / rename / move local files on request
// (high-risk ops still pass a confirmation gate).
const fileBatchSceneSlug = "file-batch"

// managedTaskProjectName is the well-known display name of the per-owner project
// that backs managed tasks. All managed-task-created issues land here so the
// kanban view still shows the full truth.
const managedTaskProjectName = "定时任务"

// ManagedTaskPlanDTO is one plan (an issue + its no-repo workspace) in the
// backing project — the unit the managed-task path resolves and returns.
type ManagedTaskPlanDTO struct {
	SessionID       int64  `json:"session_id"`
	ProjectID       int64  `json:"project_id"`
	Title           string `json:"title"`
	Status          string `json:"status"`
	UpdatedAt       int64  `json:"updated_at"`
	ParentSessionID int64  `json:"parent_session_id"`
}

// createPlan provisions one managed-task session in the backing project:
// a no-repo agent session carrying goal_condition (autohost self-completion).
func (h *ManagedTaskHandler) createPlan(ctx context.Context, userID int64, owner service.OwnerRef, description, titleHint string, parentSessionID int64, language string) (ManagedTaskPlanDTO, error) {
	projectID, err := h.ensureProject(ctx, userID, owner)
	if err != nil {
		return ManagedTaskPlanDTO{}, err
	}
	title := strings.TrimSpace(titleHint)
	if title == "" {
		title = firstLineText(description)
	}
	if title == "" {
		title = managedTaskProjectName
	}
	var createdBy *int64
	if userID > 0 {
		createdBy = &userID
	}
	var parent *int64
	if parentSessionID > 0 {
		pid := parentSessionID
		parent = &pid
	}
	input := service.CreateSessionInput{
		ProjectID:       &projectID,
		Kind:            service.SessionKindAgent,
		Name:            title,
		GoalCondition:   strings.TrimSpace(description),
		ParentSessionID: parent,
		OwnerType:       owner.Type,
		OwnerID:         owner.ID,
		CreatedBy:       createdBy,
		NoRepo:          true,
		Language:        language,
	}
	result, err := h.Workspace.Create(ctx, input)
	if err != nil {
		return ManagedTaskPlanDTO{}, err
	}
	return ManagedTaskPlanDTO{
		SessionID:       result.Workspace.ID,
		ProjectID:       projectID,
		Title:           title,
		Status:          result.Workspace.Status,
		ParentSessionID: parentSessionID,
	}, nil
}

// firstLineText returns a compact single-line title from description.
func firstLineText(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60])
	}
	return s
}

// ensureProject returns the owner's backing managed-task project, creating it
// on first use and attaching the default office scenes (best-effort).
func (h *ManagedTaskHandler) ensureProject(ctx context.Context, userID int64, owner service.OwnerRef) (int64, error) {
	projectID, err := h.resolveProject(ctx, userID, owner)
	if err != nil {
		return 0, err
	}
	if h.Blueprint != nil {
		if aerr := h.Blueprint.AttachScenesToProject(ctx, projectID, owner,
			[]service.BlueprintScene{{Slug: officeDocSceneSlug}, {Slug: fileBatchSceneSlug}}); aerr != nil {
			slog.Warn("assistant: attach default scenes failed", "project", projectID, "err", aerr)
		}
	}
	return projectID, nil
}

// resolveProject find-or-creates the owner's backing project.
func (h *ManagedTaskHandler) resolveProject(ctx context.Context, userID int64, owner service.OwnerRef) (int64, error) {
	if projectID, found, err := h.findProject(ctx, userID, owner); err != nil {
		return 0, err
	} else if found {
		return projectID, nil
	}
	project, err := h.Kanban.CreateProjectWithDefaults(ctx,
		managedTaskProjectName, "定时任务自动创建的看板", owner.Type, owner.ID)
	if err != nil {
		if errors.Is(err, service.ErrProjectNameExists) && h.Q != nil {
			existing, gerr := h.Q.GetProjectByOwnerAndName(ctx, store.GetProjectByOwnerAndNameParams{
				OwnerType: owner.Type,
				OwnerID:   owner.ID,
				Name:      managedTaskProjectName,
			})
			if gerr == nil {
				return existing.ID, nil
			}
		}
		return 0, err
	}
	return project.ID, nil
}

// findProject locates the owner's backing project without creating it.
func (h *ManagedTaskHandler) findProject(ctx context.Context, userID int64, owner service.OwnerRef) (projectID int64, found bool, err error) {
	if h.Project == nil || userID <= 0 {
		return 0, false, nil
	}
	projects, err := h.Project.ListForUser(ctx, userID)
	if err != nil {
		return 0, false, err
	}
	for _, p := range projects {
		if p.OwnerType == owner.Type && p.OwnerID == owner.ID && p.Name == managedTaskProjectName {
			return p.ID, true, nil
		}
	}
	return 0, false, nil
}

// resolveOwner derives the effective owner from the request, falling
// back to the caller's personal space, and enforces write access.
func (h *ManagedTaskHandler) resolveOwner(c *gin.Context, userID int64, reqOwner *CreateWorkspaceOwnerRequest) (service.OwnerRef, bool) {
	owner := service.OwnerRef{Type: "user", ID: userID}
	if reqOwner != nil && reqOwner.Type != "" {
		owner = service.OwnerRef{Type: reqOwner.Type, ID: reqOwner.ID}
	}
	if userID > 0 && h.Authz != nil {
		if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), userID, owner); err != nil {
			writeAuthzError(c, err)
			return owner, false
		}
	}
	return owner, true
}
