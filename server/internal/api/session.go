package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

type SessionHandler struct {
	Svc      *service.SessionService
	Proxy    *agentproxy.AgentProxy
	AgentMgr *service.AgentManager
	Q        *store.Queries
	DB       *sql.DB // used for batch owner-name lookup on list endpoints
	Authz    *service.Authz
	// RepoSvc + Perm power the studio "from local directory" flow (issues
	// #232/#235): auto-init/bind the directory as a repo and preset the git Bash
	// allowlist. Optional; nil makes CreateFromDirectory 500 (mis-wired server).
	RepoSvc *service.RepositoryService
	Perm    *service.PermissionService
	// Kanban creates the issue that backs a directly-created workspace. A
	// workspace is ALWAYS bound to an issue: when the caller creates from a
	// project without picking one, the handler creates it here and then runs
	// the exact same creation path.
	Kanban *service.KanbanService
	// Bots handles Bot task lifecycle (start/stop/retry/DAG) for /api/sessions/:id/*.
	Bots *service.BotService
}

func NewSessionHandler(svc *service.SessionService) *SessionHandler {
	return &SessionHandler{Svc: svc}
}

type CreateWorkspaceOwnerRequest struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

type CreateWorkspaceRequest struct {
	// IssueID is deprecated (Issue domain removed); ignored when empty.
	IssueID *int64 `json:"issue_id"`
	// Canonical Session fields.
	Kind            string          `json:"kind,omitempty"`
	BotID           *int64          `json:"bot_id,omitempty"`
	ParentSessionID *int64          `json:"parent_session_id,omitempty"`
	Title           string          `json:"title,omitempty"`
	GoalCondition   string          `json:"goal_condition,omitempty"`
	Contract        json.RawMessage `json:"contract,omitempty"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	Source          string          `json:"source,omitempty"`
	SourceRef       string          `json:"source_ref,omitempty"`
	AutoStart       bool            `json:"auto_start,omitempty"`
	IsTemporary     bool            `json:"is_temporary,omitempty"`
	// ProjectID lets the SPA create a project-scoped workspace without binding
	// it to a specific issue. When set, used to prefill any project-default
	// scenes (see SessionService.Create scene-layer prefill). Ignored if
	// IssueID is also set — issue's project takes precedence.
	ProjectID  *int64                       `json:"project_id,omitempty"`
	Name       string                       `json:"name"`
	Repos      []RepoBranchRequest          `json:"repos"`
	Owner      *CreateWorkspaceOwnerRequest `json:"owner"`
	MCPServers []string                     `json:"mcp_servers,omitempty"` // workspace-scoped MCP server names
	// CliType picks the agent CLI for the workspace. "claude" (default) or
	// "codex". Empty string normalizes to "claude" in the SQL layer.
	// Immutable after create: PATCH /api/workspaces/:id rejects this field.
	CliType string `json:"cli_type,omitempty"`
	// NoRepo creates a plain owner-isolated directory with no git worktrees
	// (office / non-code tasks). When true, Repos must be empty; when false,
	// at least one repo is required. See docs/architecture/workspace-model.md.
	NoRepo bool `json:"no_repo,omitempty"`
}

type RepoBranchRequest struct {
	RepoID int64 `json:"repo_id" binding:"required"` // int64
	// Branch is the base branch the new worktree forks from. Required so the
	// server never silently falls back to a guessed default (e.g. "main") that
	// may not exist in the repo — that fallback used to leave the workspace
	// shell in place with no worktree on disk and the failure swallowed.
	Branch string `json:"branch" binding:"required"`
}

// List returns all workspaces
// @Summary      List workspaces
// @Description  Get all workspaces
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Success      200  {array}   WorkspaceResponse
// @Failure      500  {object}  Error
// @Router       /workspaces [get]
func (h *SessionHandler) List(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()
	// Optional ?owner=user:<id>|org:<slug> filter — used by the org detail
	// "资源" tab to count workspaces belonging to a specific org.
	ownerF, err := ParseOwnerFilter(c, h.DB)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	creatorID, err := parseCreatorParam(c, userID)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	var metas []service.SessionSidebarMeta
	if userID > 0 {
		metas, err = h.Svc.ListWithSidebarMetaForUser(ctx, userID, service.SessionListFilter{
			CreatorID: creatorID,
		})
	} else {
		metas, err = h.Svc.ListWithSidebarMeta(ctx)
	}
	if err != nil {
		InternalError(c, err)
		return
	}
	if ownerF.Type != "" {
		filtered := metas[:0]
		for _, m := range metas {
			if ownerF.Match(m.Workspace.OwnerType, m.Workspace.OwnerID) {
				filtered = append(filtered, m)
			}
		}
		metas = filtered
	}

	// Build owner lookup once for the whole page (two batch queries max).
	// Include workspace owners, project owners, and workspace creators
	// (always users); newOwnerLookup deduplicates.
	var lk *ownerLookup
	if h.DB != nil {
		refs := make([]ownerRef, 0, len(metas)*3)
		for _, m := range metas {
			refs = append(refs, ownerRef{m.Workspace.OwnerType, m.Workspace.OwnerID})
			if m.ProjectOwnerType != "" {
				refs = append(refs, ownerRef{m.ProjectOwnerType, m.ProjectOwnerID})
			}
			if m.Workspace.CreatedBy.Valid {
				refs = append(refs, ownerRef{"user", m.Workspace.CreatedBy.Int64})
			}
		}
		lk, _ = newOwnerLookup(ctx, h.DB, refs)
	}

	responses := make([]WorkspaceResponse, len(metas))
	for i, m := range metas {
		var projName *string
		if m.ProjectName != "" {
			projName = &m.ProjectName
		}
		var lcStatus *string
		if m.LifecycleStatus != "" {
			lcStatus = &m.LifecycleStatus
		}
		// Only surface issue_type for Epics; regular tasks stay omitted so the
		// JSON contract matches the SPA's "render marker only when 'epic'" gate.
		var issueType *string
		if m.IssueType == "epic" {
			it := m.IssueType
			issueType = &it
		}
		// Surface parent_issue_id only for sub-issues (linked issue has a parent)
		// so the SPA renders the sub-issue marker; top-level issues stay omitted.
		var parentIssueID *int64
		if m.ParentIssueID != 0 {
			pid := m.ParentIssueID
			parentIssueID = &pid
		}
		var taskStats *TaskStatsDTO
		if m.TaskTotal > 0 {
			ts := TaskStatsDTO{
				Total:     m.TaskTotal,
				Completed: m.TaskDone,
			}
			if m.TaskCurrent != "" {
				ts.CurrentTask = &m.TaskCurrent
			}
			taskStats = &ts
		}
		var wtDTOs []WorktreeSidebarDTO
		for _, wt := range m.Worktrees {
			wtDTOs = append(wtDTOs, WorktreeSidebarDTO{
				Name:         wt.Name,
				RepoName:     wt.RepoName,
				Branch:       wt.Branch,
				BaseBranch:   wt.BaseBranch,
				ChangesCount: wt.ChangesCount,
				AheadCount:   wt.AheadCount,
			})
		}
		var schedCount *int
		if m.ScheduleCount > 0 {
			schedCount = &m.ScheduleCount
		}
		var bgAgg *BgTaskAggregateDTO
		hasAny := m.BgAgentBusy ||
			m.BgBashCount > 0 || m.BgWakeupCount > 0 || m.BgSubagentCount > 0 ||
			m.EnabledCronCount > 0
		if hasAny {
			bgAgg = &BgTaskAggregateDTO{
				AgentBusy:     m.BgAgentBusy,
				BashCount:     m.BgBashCount,
				WakeupCount:   m.BgWakeupCount,
				SubagentCount: m.BgSubagentCount,
				CronCount:     m.EnabledCronCount,
			}
			if m.BgHighlight != nil {
				h := &BgTaskHighlight{
					Kind:  m.BgHighlight.Kind,
					Title: m.BgHighlight.Title,
				}
				if !m.BgHighlight.StartedAt.IsZero() {
					h.StartedAt = m.BgHighlight.StartedAt.Format(time.RFC3339)
				}
				if !m.BgHighlight.ScheduledFor.IsZero() {
					h.ScheduledFor = m.BgHighlight.ScheduledFor.Format(time.RFC3339)
				}
				bgAgg.Highlight = h
			}
		}
		var projOwnerType *string
		var projOwnerID *int64
		var projOwnerName *string
		if m.ProjectOwnerType != "" {
			pt := m.ProjectOwnerType
			pid := m.ProjectOwnerID
			projOwnerType = &pt
			projOwnerID = &pid
			if lk != nil {
				name := lk.Build(m.ProjectOwnerType, m.ProjectOwnerID).Name
				if name != nil && *name != "" {
					projOwnerName = name
				}
			}
		}
		metaDTO := SidebarMeta{
			ChangesCount:    m.ChangesCount,
			AheadCount:      m.AheadCount,
			MessageCount:    &m.MessageCount,
			LastMessageAt:   m.LastMessageAt,
			ProjectName:     projName,
			LifecycleStatus: lcStatus,
			IssueType:       issueType,
			ParentIssueID:   parentIssueID,
			TaskStats:       taskStats,
			Worktrees:       wtDTOs,
			ScheduleCount:   schedCount,
			BgTasks:         bgAgg,
			BotTaskType:     m.BotTaskType,
			BotTaskStatus:   m.BotTaskStatus,
		}
		if m.BotID > 0 {
			bid := m.BotID
			metaDTO.BotID = &bid
		}
		if m.BotTaskID > 0 {
			tid := m.BotTaskID
			metaDTO.BotTaskID = &tid
		}
		if m.BotTaskProjectID > 0 {
			pid := m.BotTaskProjectID
			metaDTO.BotTaskProjectID = &pid
		}
		resp := toWorkspaceResponseWithMeta(m.Workspace, metaDTO)
		if lk != nil {
			resp.Owner = lk.Build(m.Workspace.OwnerType, m.Workspace.OwnerID)
			if m.Workspace.CreatedBy.Valid {
				co := lk.Build("user", m.Workspace.CreatedBy.Int64)
				resp.CreatorOwner = &co
			}
		} else if m.Workspace.CreatedBy.Valid {
			co := OwnerDTO{Type: "user", ID: m.Workspace.CreatedBy.Int64}
			resp.CreatorOwner = &co
		}
		resp.ProjectOwnerType = projOwnerType
		resp.ProjectOwnerID = projOwnerID
		resp.ProjectOwnerName = projOwnerName
		responses[i] = resp
	}
	c.JSON(http.StatusOK, responses)
}

// WorktreeGitStatusDTO is the lazily-loaded git badge for one worktree.
type WorktreeGitStatusDTO struct {
	Name         string `json:"name"`
	ChangesCount int    `json:"changes_count"`
	AheadCount   int    `json:"ahead_count"`
}

// WorkspaceGitStatusDTO is the lazily-loaded git badge for one workspace,
// returned by GET /api/workspaces/sidebar-git. workspace_id is a string to
// match WorkspaceResponse.id so the SPA can merge it into the list cache.
type WorkspaceGitStatusDTO struct {
	WorkspaceID  string                 `json:"session_id"`
	ChangesCount int                    `json:"changes_count"`
	AheadCount   int                    `json:"ahead_count"`
	Worktrees    []WorktreeGitStatusDTO `json:"worktrees,omitempty"`
}

// SidebarGitStatus godoc
// @Summary      Sidebar git status (lazy)
// @Description  Per-workspace git change/ahead counts for the caller's accessible
// @Description  workspaces. The sidebar list (GET /workspaces) returns instantly
// @Description  without git; the SPA calls this afterwards and merges the badges.
// @Tags         Workspaces
// @Produce      json
// @Param        created_by  query     string  false  "me | all | <user id>"
// @Success      200  {array}   WorkspaceGitStatusDTO
// @Failure      500  {object}  Error
// @Router       /workspaces/sidebar-git [get]
func (h *SessionHandler) SidebarGitStatus(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()
	creatorID, err := parseCreatorParam(c, userID)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	var statuses []service.SessionGitStatus
	if userID > 0 {
		statuses, err = h.Svc.SidebarGitStatusForUser(ctx, userID, service.SessionListFilter{
			CreatorID: creatorID,
		})
	} else {
		statuses, err = h.Svc.SidebarGitStatus(ctx)
	}
	if err != nil {
		InternalError(c, err)
		return
	}
	out := make([]WorkspaceGitStatusDTO, 0, len(statuses))
	for _, st := range statuses {
		dto := WorkspaceGitStatusDTO{
			WorkspaceID:  strconv.FormatInt(st.WorkspaceID, 10),
			ChangesCount: st.ChangesCount,
			AheadCount:   st.AheadCount,
		}
		for _, wt := range st.Worktrees {
			dto.Worktrees = append(dto.Worktrees, WorktreeGitStatusDTO{
				Name:         wt.Name,
				ChangesCount: wt.ChangesCount,
				AheadCount:   wt.AheadCount,
			})
		}
		out = append(out, dto)
	}
	c.JSON(http.StatusOK, out)
}

// SearchContent returns the IDs of workspaces accessible to the caller whose
// user-authored chat messages match the keyword q. The sidebar uses these IDs
// to extend its instant name/id filter with conversation-content matching.
// @Summary      Search workspaces by conversation content
// @Description  Workspace IDs whose user-sent chat messages contain the keyword.
// @Tags         Workspaces
// @Produce      json
// @Param        q  query  string  true  "search keyword"
// @Success      200  {object}  map[string][]int64
// @Failure      500  {object}  Error
// @Router       /workspaces/search [get]
func (h *SessionHandler) SearchContent(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	q := c.Query("q")
	if userID <= 0 || strings.TrimSpace(q) == "" {
		c.JSON(http.StatusOK, gin.H{"workspace_ids": []int64{}})
		return
	}
	ids, err := h.Svc.SearchWorkspaceIDsByUserContent(c.Request.Context(), userID, q)
	if err != nil {
		InternalError(c, err)
		return
	}
	if ids == nil {
		ids = []int64{}
	}
	c.JSON(http.StatusOK, gin.H{"workspace_ids": ids})
}

// Overview returns the cross-workspace dashboard payload (cost roll-ups,
// stuck-detection, activity timestamps) restricted to the caller's accessible
// owners. Optional ?owner=user:<id>|org:<slug> narrows further.
// @Summary      Cross-workspace overview
// @Description  Aggregated cost / activity / stuck-detection across workspaces accessible to the caller.
// @Tags         Workspaces
// @Produce      json
// @Param        owner  query  string  false  "owner filter (user:<id> or org:<slug>)"
// @Success      200    {object}  service.WorkspaceOverview
// @Failure      400    {object}  Error
// @Failure      500    {object}  Error
// @Router       /workspaces/overview [get]
func (h *SessionHandler) Overview(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()
	ownerF, err := ParseOwnerFilter(c, h.DB)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	creatorID, err := parseCreatorParam(c, userID)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}
	var metas []service.SessionSidebarMeta
	if userID > 0 {
		metas, err = h.Svc.ListWithSidebarMetaForUser(ctx, userID, service.SessionListFilter{
			CreatorID: creatorID,
		})
	} else {
		metas, err = h.Svc.ListWithSidebarMeta(ctx)
	}
	if err != nil {
		InternalError(c, err)
		return
	}
	if ownerF.Type != "" {
		filtered := metas[:0]
		for _, m := range metas {
			if ownerF.Match(m.Workspace.OwnerType, m.Workspace.OwnerID) {
				filtered = append(filtered, m)
			}
		}
		metas = filtered
	}
	overview, err := h.Svc.BuildOverview(ctx, metas)
	if err != nil {
		InternalError(c, err)
		return
	}
	// Always wrap items into a DTO that includes `owner` — the SPA's
	// WorkspaceOverviewItem type marks owner as required, and OwnerBadge
	// would crash on undefined. When the lookup fails or DB is nil, fill
	// with a synthetic OwnerDTO carrying type+id only (no display name).
	// Build the workspace owner lookup AND a creator lookup. Creators are
	// always users, so we extend the same ownerLookup with user refs.
	var lk *ownerLookup
	if h.DB != nil && len(overview.Workspaces) > 0 {
		refs := make([]ownerRef, 0, len(overview.Workspaces)*2)
		for _, item := range overview.Workspaces {
			refs = append(refs, ownerRef{item.OwnerType, item.OwnerID})
			if item.CreatedBy != nil {
				refs = append(refs, ownerRef{"user", *item.CreatedBy})
			}
		}
		lk, _ = newOwnerLookup(ctx, h.DB, refs)
	}
	enriched := make([]workspaceOverviewItemDTO, len(overview.Workspaces))
	for i, it := range overview.Workspaces {
		var owner OwnerDTO
		if lk != nil {
			owner = lk.Build(it.OwnerType, it.OwnerID)
		} else {
			owner = OwnerDTO{Type: it.OwnerType, ID: it.OwnerID}
		}
		dto := workspaceOverviewItemDTO{
			WorkspaceOverviewItem: it,
			Owner:                 owner,
		}
		if it.CreatedBy != nil {
			var co OwnerDTO
			if lk != nil {
				co = lk.Build("user", *it.CreatedBy)
			} else {
				co = OwnerDTO{Type: "user", ID: *it.CreatedBy}
			}
			dto.CreatorOwner = &co
		}
		enriched[i] = dto
	}
	c.JSON(http.StatusOK, gin.H{
		"summary":    overview.Summary,
		"workspaces": enriched,
	})
}

// workspaceOverviewItemDTO embeds the service item and adds owner display
// info (mirrors the OwnerDTO pattern used by WorkspaceResponse).
type workspaceOverviewItemDTO struct {
	service.WorkspaceOverviewItem
	Owner        OwnerDTO  `json:"owner"`
	CreatorOwner *OwnerDTO `json:"creator_owner,omitempty"`
}

// Get retrieves a workspace by ID
// @Summary      Get a workspace
// @Description  Get a workspace by ID
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {object}  WorkspaceResponse
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id} [get]
func (h *SessionHandler) Get(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	meta, err := h.Svc.GetWithSidebarMeta(c.Request.Context(), id)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("GetSession failed", "id", id, "error", err)
		}
		NotFound(c, "WORKSPACE")
		return
	}
	var projName *string
	if meta.ProjectName != "" {
		pn := meta.ProjectName
		projName = &pn
	}
	var lcStatus *string
	if meta.LifecycleStatus != "" {
		ls := meta.LifecycleStatus
		lcStatus = &ls
	}
	metaDTO := SidebarMeta{
		ChangesCount:    meta.ChangesCount,
		AheadCount:      meta.AheadCount,
		ProjectName:     projName,
		LifecycleStatus: lcStatus,
		BotTaskType:     meta.BotTaskType,
		BotTaskStatus:   meta.BotTaskStatus,
	}
	if meta.BotID > 0 {
		bid := meta.BotID
		metaDTO.BotID = &bid
	}
	if meta.BotTaskID > 0 {
		tid := meta.BotTaskID
		metaDTO.BotTaskID = &tid
	}
	if meta.BotTaskProjectID > 0 {
		pid := meta.BotTaskProjectID
		metaDTO.BotTaskProjectID = &pid
	}
	resp := toWorkspaceResponseWithMeta(meta.Workspace, metaDTO)
	if meta.ProjectOwnerType != "" {
		pt := meta.ProjectOwnerType
		pid := meta.ProjectOwnerID
		resp.ProjectOwnerType = &pt
		resp.ProjectOwnerID = &pid
	}
	c.JSON(http.StatusOK, resp)
}

// Create creates a new workspace
// @Summary      Create a workspace
// @Description  Create a new workspace with repositories
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        request  body      CreateWorkspaceRequest  true  "Workspace details"
// @Success      201     {object}  CreateWorkspaceResponse
// @Failure      400     {object}  Error
// @Failure      500     {object}  Error
// @Router       /workspaces [post]
func (h *SessionHandler) Create(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req CreateWorkspaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	ctx := c.Request.Context()

	if req.NoRepo && len(req.Repos) > 0 {
		BadRequest(c, "no_repo sessions cannot have repositories")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Name)
	}
	if title == "" {
		BadRequest(c, "title is required")
		return
	}
	if req.ProjectID == nil && req.BotID == nil {
		BadRequest(c, "project_id or bot_id is required: a session must be bound to a project or a Bot")
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = service.SessionKindAgent
	}
	if !service.IsValidSessionKind(kind) {
		BadRequest(c, "invalid kind")
		return
	}

	// Resolve owner from the referenced project or Bot.
	var owner service.OwnerRef
	if req.ProjectID != nil && *req.ProjectID > 0 {
		proj, err := h.Svc.Query().GetProject(ctx, *req.ProjectID)
		if err != nil {
			BadRequest(c, "project not found")
			return
		}
		owner = service.OwnerRef{Type: proj.OwnerType, ID: proj.OwnerID}
		if userID > 0 && h.Authz != nil {
			if _, err := h.Authz.CanAccessProject(ctx, userID, *req.ProjectID); err != nil {
				writeAuthzError(c, err)
				return
			}
		}
	}
	if req.BotID != nil && *req.BotID > 0 {
		bot, err := h.Svc.Query().GetBot(ctx, *req.BotID)
		if err != nil {
			BadRequest(c, "bot not found")
			return
		}
		botOwner := service.OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}
		if owner.Type != "" && (owner.Type != botOwner.Type || owner.ID != botOwner.ID) {
			BadRequest(c, "bot and project must share the same owner")
			return
		}
		owner = botOwner
	}
	if owner.Type == "" {
		owner = service.OwnerRef{Type: "user", ID: userID}
		if req.Owner != nil && req.Owner.Type != "" {
			owner = service.OwnerRef{Type: req.Owner.Type, ID: req.Owner.ID}
		}
	}
	if req.Owner != nil && req.Owner.Type != "" && !(req.Owner.Type == "user" && req.Owner.ID == 0) {
		if owner.Type != "" && owner.ID != 0 && (owner.Type != req.Owner.Type || owner.ID != req.Owner.ID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf(
				"session owner must match the project/bot owner (type=%s id=%d)", owner.Type, owner.ID)})
			return
		}
		owner = service.OwnerRef{Type: req.Owner.Type, ID: req.Owner.ID}
	}
	if userID > 0 && h.Authz != nil {
		if err := h.Authz.EnsureOwnerWritable(ctx, userID, owner); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	// Project sessions inherit the project's default repositories unless the
	// caller passed explicit repos or asked for a no-repo session.
	if !req.NoRepo && len(req.Repos) == 0 && req.ProjectID != nil && *req.ProjectID > 0 {
		defaults, err := h.Svc.GetProjectDefaultRepos(ctx, *req.ProjectID)
		if err != nil {
			InternalError(c, err)
			return
		}
		for _, d := range defaults {
			if d.Repository.ID > 0 && d.PreferredBranch != "" {
				req.Repos = append(req.Repos, RepoBranchRequest{RepoID: d.Repository.ID, Branch: d.PreferredBranch})
			}
		}
	}

	repos := make([]service.RepoBranch, len(req.Repos))
	for i, r := range req.Repos {
		repos[i] = service.RepoBranch{RepoID: r.RepoID, Branch: r.Branch}
	}
	var createdByPtr *int64
	if userID > 0 {
		createdByPtr = &userID
	}
	metadata := strings.TrimSpace(string(req.Metadata))
	if metadata == "null" {
		metadata = ""
	}
	result, err := h.Svc.Create(ctx, service.CreateSessionInput{
		ProjectID:       req.ProjectID,
		BotID:           req.BotID,
		Kind:            kind,
		Name:            title,
		GoalCondition:   req.GoalCondition,
		ContractJSON:    strings.TrimSpace(string(req.Contract)),
		Source:          req.Source,
		SourceRef:       req.SourceRef,
		AutoStart:       req.AutoStart,
		ParentSessionID: req.ParentSessionID,
		IsTemporary:     req.IsTemporary,
		Metadata:        metadata,
		Repos:           repos,
		OwnerType:       owner.Type,
		OwnerID:         owner.ID,
		CreatedBy:       createdByPtr,
		MCPServers:      req.MCPServers,
		CliType:         req.CliType,
		NoRepo:          req.NoRepo,
		Language:        c.GetHeader("X-Niuniu-Language"),
	})
	if err != nil {
		if errors.Is(err, service.ErrInvalidCliType) || errors.Is(err, service.ErrSessionBotProjectACL) ||
			errors.Is(err, service.ErrSessionInvalidKind) || errors.Is(err, service.ErrSessionMainKindRule) ||
			errors.Is(err, service.ErrSessionProjectRequired) || errors.Is(err, service.ErrSessionInvalidMetadata) {
			BadRequest(c, err.Error())
			return
		}
		InternalError(c, err)
		return
	}
	successRepos := make([]CreateWorkspaceSuccessRepo, len(result.Repos))
	for i, r := range result.Repos {
		successRepos[i] = CreateWorkspaceSuccessRepo{
			ID:           fmt.Sprintf("%d-repo-%d", result.Workspace.ID, r.RepositoryID),
			RepositoryID: strconv.FormatInt(r.RepositoryID, 10),
			WorktreePath: r.WorktreePath,
			Branch:       r.Branch,
		}
	}
	errs := make([]CreateWorkspaceErrorEntry, len(result.Errors))
	for i, e := range result.Errors {
		errs[i] = CreateWorkspaceErrorEntry{RepositoryID: e.RepositoryID, Error: e.Error}
	}
	c.JSON(http.StatusCreated, gin.H{
		"session":  toSessionResponse(result.Workspace),
		"repos":    successRepos,
		"errors":   errs,
		"warnings": []string{},
	})
}

// CreateFromDirectoryRequest is the body for POST /api/workspaces/from-directory.
type CreateFromDirectoryRequest struct {
	// Dir is the local directory the user picked. Already a git repo => bound
	// in place; otherwise auto-init'd (with default .gitignore + Git LFS, #233).
	Dir       string                       `json:"dir" binding:"required"`
	Owner     *CreateWorkspaceOwnerRequest `json:"owner"`
	Name      string                       `json:"name"`
	ProjectID *int64                       `json:"project_id,omitempty"`
	// CliType picks the agent CLI ("claude" default / "codex").
	CliType string `json:"cli_type,omitempty"`
	// WorkflowTemplateID optionally pre-selects a workflow (project_templates).
	// Reserved for the create wizard (#236); not yet consumed server-side.
	WorkflowTemplateID *int64 `json:"workflow_template_id,omitempty"`
}

// CreateFromDirectory builds a studio workspace from a local directory in one
// step (issue #232). Orchestration reuses existing services end to end:
//  1. RepositoryService.Create (AutoInit) — auto-init a plain folder (with
//     .gitignore + Git LFS, #233) or bind an existing repo in place (plan A:
//     the user's directory stays the main working tree, untouched).
//  2. SessionService.Create — one worktree forked off the repo's base branch
//     onto ws-<id>/<branch>; the workspace is flagged is_studio.
//  3. PermissionService.PresetGitBashAllowlist (#235) — so save/deliver quick
//     actions run git unattended.
//
// @Summary      Create a workspace from a local directory
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        request  body      CreateFromDirectoryRequest  true  "Directory + owner"
// @Success      201     {object}  CreateWorkspaceResponse
// @Failure      400     {object}  Error
// @Failure      500     {object}  Error
// @Router       /workspaces/from-directory [post]
func (h *SessionHandler) CreateFromDirectory(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req CreateFromDirectoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if h.RepoSvc == nil {
		InternalError(c, fmt.Errorf("repository service not configured"))
		return
	}

	// Resolve owner: explicit body wins, nil / {user,0} default to caller.
	owner := service.OwnerRef{Type: "user", ID: userID}
	if req.Owner != nil && req.Owner.Type != "" && !(req.Owner.Type == "user" && req.Owner.ID == 0) {
		owner = service.OwnerRef{Type: req.Owner.Type, ID: req.Owner.ID}
	}
	if userID > 0 && h.Authz != nil {
		if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), userID, owner); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	// 1) Register the directory as a repository (auto-init if it is not yet a
	//    git repo). finishCreate preserves the dirCreated invariant: a
	//    pre-existing user directory is never relocated.
	//
	//    First reuse an already-registered repository when the selected
	//    directory is one we already track for this owner. Without this,
	//    re-selecting a directory that is already a repo fails the whole studio
	//    create with REPO_NAME_EXISTS (the base name collides on
	//    RepositoryService.Create) — the user just wants a new workspace on the
	//    existing repo.
	var (
		repo         store.Repository
		repoWarnings []string
		err          error
	)
	if existing, ok, ferr := h.RepoSvc.FindByOwnerPath(c.Request.Context(), owner.Type, owner.ID, req.Dir); ferr != nil {
		InternalError(c, ferr)
		return
	} else if ok {
		repo = existing
	} else {
		repo, repoWarnings, err = h.RepoSvc.Create(c.Request.Context(), service.CreateRepositoryInput{
			Path:      req.Dir,
			AutoInit:  true,
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
		if err != nil {
			writeRepoCreateError(c, err)
			return
		}
	}

	// 2) Create the studio workspace. Branch:"" lets resolveBaseBranch pick the
	//    repo's current/default branch (e.g. the branch produced by git init).
	// Under the unified Session model a session must belong to a project or a
	// Bot; studio sessions without an explicit project are bound to a
	// per-owner "Studio" project created on demand.
	studioProjectID := req.ProjectID
	if studioProjectID == nil {
		pid, perr := h.ensureStudioProject(c.Request.Context(), owner)
		if perr != nil {
			InternalError(c, perr)
			return
		}
		studioProjectID = &pid
	}
	var createdByPtr *int64
	if userID > 0 {
		createdByPtr = &userID
	}
	result, err := h.Svc.Create(c.Request.Context(), service.CreateSessionInput{
		ProjectID: studioProjectID,
		Name:      req.Name,
		Repos:     []service.RepoBranch{{RepoID: repo.ID, Branch: ""}},
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		CreatedBy: createdByPtr,
		CliType:   req.CliType,
		IsStudio:  true,
		Language:  c.GetHeader("X-Niuniu-Language"),
	})
	if err != nil {
		if errors.Is(err, service.ErrInvalidCliType) {
			BadRequest(c, err.Error())
			return
		}
		InternalError(c, err)
		return
	}

	// 3) Preset the git Bash allowlist (#235). Best-effort: a failure here only
	//    means the user sees permission cards on git; it must not fail the build.
	if h.Perm != nil {
		if err := h.Perm.PresetGitBashAllowlist(c.Request.Context(), result.Workspace.ID, userID); err != nil {
			slog.Warn("workspace.CreateFromDirectory: preset git allowlist failed",
				"workspace_id", result.Workspace.ID, "error", err)
		}
	}

	// Build response: surface repo warnings (e.g. WARN_GIT_LFS_MISSING) + the
	// per-repo worktree result.
	successRepos := make([]CreateWorkspaceSuccessRepo, len(result.Repos))
	for i, r := range result.Repos {
		successRepos[i] = CreateWorkspaceSuccessRepo{
			ID:           fmt.Sprintf("%d-repo-%d", result.Workspace.ID, r.RepositoryID),
			RepositoryID: strconv.FormatInt(r.RepositoryID, 10),
			WorktreePath: r.WorktreePath,
			Branch:       r.Branch,
		}
	}
	repoErrors := make([]CreateWorkspaceErrorEntry, len(result.Errors))
	for i, e := range result.Errors {
		repoErrors[i] = CreateWorkspaceErrorEntry{RepositoryID: e.RepositoryID, Error: e.Error}
	}

	c.JSON(http.StatusCreated, CreateWorkspaceResponse{
		ID:           strconv.FormatInt(result.Workspace.ID, 10),
		Path:         result.Workspace.Path,
		Status:       result.Workspace.Status,
		Repos:        successRepos,
		Errors:       repoErrors,
		Warnings:     repoWarnings,
		RepositoryID: strconv.FormatInt(repo.ID, 10),
		IsStudio:     true,
	})
}

// ensureStudioProject returns the owner's "Studio" project, creating it on
// first use. Studio sessions have no explicit project in the request.
func (h *SessionHandler) ensureStudioProject(ctx context.Context, owner service.OwnerRef) (int64, error) {
	q := h.Svc.Query()
	if proj, err := q.GetProjectByOwnerAndName(ctx, store.GetProjectByOwnerAndNameParams{
		OwnerType: owner.Type, OwnerID: owner.ID, Name: "Studio",
	}); err == nil {
		return proj.ID, nil
	}
	created, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "Studio", Description: sql.NullString{String: "Local directory sessions", Valid: true},
		OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return 0, err
	}
	return created.ID, nil
}

// writeRepoCreateError maps the prefixed error codes from
// RepositoryService.Create to HTTP responses (mirrors RepositoryHandler.Create).
func writeRepoCreateError(c *gin.Context, err error) {
	msg := err.Error()
	switch {
	case containsPrefix(msg, "CLONE_FAILED"),
		containsPrefix(msg, "PATH_CREATION_FAILED"),
		containsPrefix(msg, "PATH_DOES_NOT_EXIST"),
		containsPrefix(msg, "PATH_ACCESS_ERROR"),
		containsPrefix(msg, "NOT_A_DIRECTORY"),
		containsPrefix(msg, "NOT_A_GIT_REPO"):
		BadRequest(c, msg)
	case containsPrefix(msg, "REPO_NAME_EXISTS"):
		RespondError(c, http.StatusConflict, "REPO_NAME_EXISTS", msg[len("REPO_NAME_EXISTS:"):])
	case containsPrefix(msg, "GIT_IDENTITY_MISSING"):
		RespondError(c, http.StatusBadRequest, "GIT_IDENTITY_MISSING", msg)
	default:
		InternalError(c, err)
	}
}

// CreateForIssue creates a new workspace for an issue
// @Summary      Create a workspace for an issue
// @Description  Create a new workspace for a specific issue
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "Issue ID"
// @Param        request  body      CreateWorkspaceRequest  true  "Workspace details"
// @Success      201     {object}  CreateWorkspaceResponse
// @Failure      400     {object}  Error
// @Failure      500     {object}  Error
// @Router       /issues/{id}/workspace [post]
func (h *SessionHandler) CreateForIssue(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req CreateWorkspaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	// Override issue_id with URL param (convert string to int64 pointer)
	issueID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid issue ID")
		return
	}

	// Resolve owner from the issue's project (issues inherit owner from their project).
	// Falls back to caller's personal space when h.Q is unavailable (test wiring).
	owner := service.OwnerRef{Type: "user", ID: userID}
	if h.Q != nil {
		issue, err := h.Q.GetIssue(c.Request.Context(), issueID)
		if err != nil {
			BadRequest(c, "issue not found")
			return
		}
		col, err := h.Q.GetColumn(c.Request.Context(), issue.ColumnID)
		if err != nil {
			BadRequest(c, "issue column not found")
			return
		}
		proj, err := h.Q.GetProject(c.Request.Context(), col.ProjectID)
		if err != nil {
			BadRequest(c, "issue project not found")
			return
		}
		owner = service.OwnerRef{Type: proj.OwnerType, ID: proj.OwnerID}
	}

	if userID > 0 && h.Authz != nil {
		if err := h.Authz.EnsureOwnerWritable(c.Request.Context(), userID, owner); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	// Convert request repos to service format
	repos := make([]service.RepoBranch, len(req.Repos))
	for i, r := range req.Repos {
		repos[i] = service.RepoBranch{
			RepoID: r.RepoID,
			Branch: r.Branch,
		}
	}

	var createdByPtrForIssue *int64
	if userID > 0 {
		createdByPtrForIssue = &userID
	}
	result, err := h.Svc.Create(c.Request.Context(), service.CreateSessionInput{
		IssueID:    &issueID,
		Name:       req.Name,
		Repos:      repos,
		OwnerType:  owner.Type,
		OwnerID:    owner.ID,
		CreatedBy:  createdByPtrForIssue,
		MCPServers: req.MCPServers,
		CliType:    req.CliType,
		Language:   c.GetHeader("X-Niuniu-Language"),
	})
	if err != nil {
		if errors.Is(err, service.ErrInvalidCliType) {
			BadRequest(c, err.Error())
			return
		}
		InternalError(c, err)
		return
	}

	// Build response
	successRepos := make([]CreateWorkspaceSuccessRepo, len(result.Repos))
	for i, r := range result.Repos {
		successRepos[i] = CreateWorkspaceSuccessRepo{
			ID:           fmt.Sprintf("%d-repo-%d", result.Workspace.ID, r.RepositoryID),
			RepositoryID: strconv.FormatInt(r.RepositoryID, 10),
			WorktreePath: r.WorktreePath,
			Branch:       r.Branch,
		}
	}
	errors := make([]CreateWorkspaceErrorEntry, len(result.Errors))
	for i, e := range result.Errors {
		errors[i] = CreateWorkspaceErrorEntry{
			RepositoryID: e.RepositoryID,
			Error:        e.Error,
		}
	}

	var respIssueID *string
	if result.Workspace.ProjectID.Valid {
		idStr := strconv.FormatInt(result.Workspace.ProjectID.Int64, 10)
		respIssueID = &idStr
	}

	c.JSON(http.StatusCreated, CreateWorkspaceResponse{
		ID:      strconv.FormatInt(result.Workspace.ID, 10),
		IssueID: respIssueID,
		Path:    result.Workspace.Path,
		Status:  result.Workspace.Status,
		Repos:   successRepos,
		Errors:  errors,
	})
}

// @Summary      Delete a workspace
// @Description  Delete a workspace and all its worktrees. Use ?force=true to skip change checks.
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id     path      string  true   "Workspace ID"
// @Param        force  query     bool    false  "Force delete without change check"
// @Success      204
// @Failure      404  {object}  Error
// @Failure      409  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id} [delete]
func (h *SessionHandler) Delete(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	ctx := c.Request.Context()

	force := c.Query("force") == "true"

	// If not forced, check for uncommitted changes first
	if !force {
		changes, err := h.Svc.CheckWorkspaceChanges(ctx, id)
		if err != nil {
			InternalError(c, err)
			return
		}
		if len(changes) > 0 {
			RespondErrorWithDetails(c, http.StatusConflict, "WORKSPACE_HAS_CHANGES",
				"工作空间有未提交或未合并的变更", changes)
			return
		}
	}

	// Stop PTY terminal process (shell) before deleting
	if h.AgentMgr != nil {
		_ = h.AgentMgr.Stop(ctx, id)
	}

	// Stop agent proxy session and clean up hub resources
	if h.Proxy != nil {
		h.Proxy.RemoveSession(ctx, id)
	}

	if err := h.Svc.Delete(ctx, id); err != nil {
		slog.Warn("DeleteSession failed", "id", id, "error", err)
		if errors.Is(err, service.ErrWorkspaceBotMainBoundary) {
			RespondError(c, http.StatusConflict, "BOT_MAIN_WORKSPACE_BOUNDARY", err.Error())
			return
		}
		NotFound(c, "WORKSPACE")
		return
	}
	c.Status(http.StatusNoContent)
}

type batchDeleteWorkspacesRequest struct {
	SessionIDs []int64 `json:"session_ids" binding:"required"`
	// Force skips the per-workspace uncommitted/unmerged change check. When
	// false, a workspace with changes is reported in `skipped` (reason
	// "has_changes") instead of being destroyed.
	Force bool `json:"force"`
}

// BatchDelete asynchronously deletes multiple workspaces. Each accepted
// workspace is marked 'deleting' and cleaned up in a background goroutine; the
// response returns immediately with the accepted ids and a per-id skip list.
// The 'deleting' marker is also the dedup gate, so re-submitting an id that is
// already being deleted is skipped (reason "already_deleting"), never run twice.
// @Summary      Batch delete workspaces (async)
// @Description  Mark workspaces 'deleting' and clean them up in the background. Idempotent: ids already deleting are skipped.
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        body  body      batchDeleteWorkspacesRequest  true  "workspace ids + force"
// @Success      200   {object}  service.BatchDeleteResult
// @Failure      400   {object}  Error
// @Router       /workspaces/batch-delete [post]
func (h *SessionHandler) BatchDelete(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	var req batchDeleteWorkspacesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, "invalid request body")
		return
	}
	ctx := c.Request.Context()

	// Authorize each id up front; unauthorized (or non-existent for this caller)
	// ids are reported as skipped without leaking which case it was. Dedup the
	// input so a repeated id can't spawn two cleanup attempts.
	authorized := make([]int64, 0, len(req.SessionIDs))
	skipped := make([]service.BatchSkippedItem, 0)
	seen := make(map[int64]bool, len(req.SessionIDs))
	for _, id := range req.SessionIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if userID > 0 && h.Authz != nil {
			if _, err := h.Authz.CanAccessWorkspace(ctx, userID, id); err != nil {
				skipped = append(skipped, service.BatchSkippedItem{ID: id, Reason: "forbidden"})
				continue
			}
		}
		authorized = append(authorized, id)
	}

	// stop terminates the PTY agent + proxy session before the on-disk cleanup
	// runs. Invoked inside the cleanup goroutine, so it uses the passed ctx.
	stop := func(ctx context.Context, id int64) {
		if h.AgentMgr != nil {
			_ = h.AgentMgr.Stop(ctx, id)
		}
		if h.Proxy != nil {
			h.Proxy.RemoveSession(ctx, id)
		}
	}

	result := h.Svc.BatchDelete(ctx, authorized, req.Force, stop)
	result.Skipped = append(result.Skipped, skipped...)
	c.JSON(http.StatusOK, result)
}

// GetTree retrieves the directory tree of a workspace
// @Summary      Get workspace directory tree
// @Description  Get the directory tree structure of a workspace
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {object}  interface{}
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/tree [get]
func (h *SessionHandler) GetTree(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	tree, err := h.Svc.GetTree(c.Request.Context(), id)
	if err != nil {
		slog.Warn("GetTree failed", "id", id, "error", err)
		NotFound(c, "WORKSPACE")
		return
	}
	c.JSON(http.StatusOK, tree)
}

// GetMainTree returns the main workspace tree (excluding worktrees/)
func (h *SessionHandler) GetMainTree(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	subPath := c.Query("path")

	tree, err := h.Svc.GetMainTree(c.Request.Context(), id, subPath)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, tree)
}

// GetWorktreeTree returns the tree for a specific worktree group
func (h *SessionHandler) GetWorktreeTree(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	name := c.Param("name")
	subPath := c.Query("path")
	treeType := c.Query("type")

	// If type=git-status, return git status instead of file tree
	if treeType == "git-status" {
		status, err := h.Svc.GetWorktreeGitStatus(c.Request.Context(), id, name)
		if err != nil {
			slog.Warn("GetWorktreeTree(git-status) failed", "id", id, "name", name, "error", err)
			NotFound(c, "WORKTREE")
			return
		}
		c.JSON(http.StatusOK, status)
		return
	}

	tree, err := h.Svc.GetWorktreeTree(c.Request.Context(), id, name, subPath)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, tree)
}

// ListWorktreeGroups returns the list of worktree subdirectory names
func (h *SessionHandler) ListWorktreeGroups(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	dirs, err := h.Svc.ListWorktreeGroups(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "WORKSPACE")
			return
		}
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, dirs)
}

// GetWorktreeGitStatus returns the git status for a worktree
func (h *SessionHandler) GetWorktreeGitStatus(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	name := c.Param("name")

	status, err := h.Svc.GetWorktreeGitStatus(c.Request.Context(), id, name)
	if err != nil {
		slog.Warn("GetWorktreeGitStatus failed", "id", id, "name", name, "error", err)
		NotFound(c, "WORKTREE")
		return
	}
	c.JSON(http.StatusOK, status)
}

// ListRepositories returns all repositories bound to a workspace
// @Summary      List workspace repositories
// @Description  Get all repositories bound to a workspace
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {array}   interface{}
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/repositories [get]
func (h *SessionHandler) ListRepositories(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	repos, err := h.Svc.ListWorkspaceRepositories(c.Request.Context(), id)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, repos)
}

// AddRepositoryRequest is the request body for adding a repository to a workspace
type AddRepositoryRequest struct {
	RepositoryID string `json:"repository_id" binding:"required"`
	Branch       string `json:"branch"`
}

// AddRepository adds a repository to a workspace by creating a worktree
// @Summary      Add repository to workspace
// @Description  Add a repository to a workspace by creating a git worktree
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string               true  "Workspace ID"
// @Param        request  body    AddRepositoryRequest true  "Repository details"
// @Success      201  {object}  interface{}
// @Failure      400  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/repositories [post]
func (h *SessionHandler) AddRepository(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	if err := h.Svc.CheckNotArchived(c.Request.Context(), id); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}

	var req AddRepositoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	repoID, err := strconv.ParseInt(req.RepositoryID, 10, 64)
	if err != nil {
		BadRequest(c, "invalid repository_id")
		return
	}

	wsRepo, err := h.Svc.AddRepositoryToWorkspace(c.Request.Context(), id, repoID, req.Branch)
	if err != nil {
		slog.Warn("AddRepositoryToWorkspace failed", "workspace_id", id, "repo_id", repoID, "error", err)
		if errors.Is(err, service.ErrWorkspaceBotMainBoundary) {
			RespondError(c, http.StatusConflict, "BOT_MAIN_WORKSPACE_BOUNDARY", err.Error())
			return
		}
		BadRequest(c, err.Error())
		return
	}

	c.JSON(http.StatusCreated, wsRepo)
}

// UpdateName renames a workspace
func (h *SessionHandler) UpdateName(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	if err := h.Svc.CheckNotArchived(c.Request.Context(), id); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}

	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	if err := h.Svc.Rename(c.Request.Context(), id, req.Name); err != nil {
		InternalError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"name": req.Name})
}

// GetEnv returns the environment variables for a workspace
// @Summary      Get workspace env vars
// @Description  Get all environment variables for a workspace
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {object}  map[string]string
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/env [get]
func (h *SessionHandler) GetEnv(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	env, err := h.Svc.GetSessionEnv(c.Request.Context(), id)
	if err != nil {
		InternalError(c, err)
		return
	}
	// explicit_env is the raw workspace_env table (what the settings dialogs
	// may safely PUT back). env is the resolved effective view (provider +
	// scene + explicit + account substitution) for read-only consumers such as
	// /model. Editing dialogs MUST start from explicit_env — writing resolved
	// keys back materializes provider config into workspace_env so it outlives
	// provider unbind/cleanup.
	explicit, err := h.Svc.GetWorkspaceExplicitEnv(c.Request.Context(), id)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"env": env, "explicit_env": explicit})
}

// SetEnvRequest is the request body for setting workspace env vars
type SetEnvRequest struct {
	Env map[string]string `json:"env"`
}

// SetEnv updates the environment variables for a workspace
// @Summary      Set workspace env vars
// @Description  Replace all environment variables for a workspace
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string       true  "Workspace ID"
// @Param        request  body    SetEnvRequest true  "Environment variables"
// @Success      200  {object}  map[string]string
// @Failure      400  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/env [put]
func (h *SessionHandler) SetEnv(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	var req SetEnvRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	if err := h.Svc.CheckNotArchived(c.Request.Context(), id); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}

	if err := h.Svc.SetWorkspaceEnvVars(c.Request.Context(), id, req.Env); err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"env": req.Env})
}

// SetEnvProvider binds the workspace to a subscription-platform provider
// directly (env_provider_id), or to a provider GROUP (env_provider_group), so
// its base_url/models/account reach the agent at spawn without mounting a
// scene. The two are mutually exclusive; sending neither unbinds.
func (h *SessionHandler) SetEnvProvider(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	var req struct {
		EnvProviderID    *int64  `json:"env_provider_id"`
		EnvProviderGroup *string `json:"env_provider_group"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.EnvProviderGroup != nil && *req.EnvProviderGroup != "" {
		if err := h.Svc.SetEnvProviderGroup(c.Request.Context(), id, *req.EnvProviderGroup); err != nil {
			InternalError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"env_provider_id": nil, "env_provider_group": *req.EnvProviderGroup})
		return
	}
	var pid int64
	if req.EnvProviderID != nil {
		pid = *req.EnvProviderID
	}
	if err := h.Svc.SetEnvProvider(c.Request.Context(), id, pid); err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"env_provider_id": pid, "env_provider_group": ""})
}

// GetByIssue returns the workspace linked to an issue
// @Summary      Get workspace by issue
// @Description  Get workspace linked to a specific issue
// @Tags         Workspaces
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Issue ID"
// @Success      200  {object}  WorkspaceResponse
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /issues/{id}/workspace [get]
func (h *SessionHandler) GetByIssue(c *gin.Context) {
	issueID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid issue ID")
		return
	}
	workspaces, err := h.Svc.GetWorkspacesByIssue(c.Request.Context(), issueID)
	if err != nil {
		slog.Warn("GetByIssue failed", "issueID", issueID, "error", err)
		InternalError(c, err)
		return
	}
	if len(workspaces) == 0 {
		c.JSON(http.StatusOK, nil)
		return
	}
	responses := toWorkspaceResponses(workspaces)
	// Enrich archived workspaces with worktree info from DB
	for i, ws := range workspaces {
		if ws.Status == service.SessionStatusArchived {
			wts, err := h.Svc.ListSessionSessionWorktreesWithRepository(c.Request.Context(), ws.ID)
			if err == nil {
				dtos := make([]WorktreeSidebarDTO, len(wts))
				for j, wt := range wts {
					dtos[j] = WorktreeSidebarDTO{
						Name:       wt.RName,
						RepoName:   wt.RName,
						Branch:     wt.Branch,
						BaseBranch: wt.BaseBranch,
					}
				}
				responses[i].Worktrees = dtos
			}
		}
	}
	c.JSON(http.StatusOK, responses)
}

// GET /api/workspaces/project-defaults?project_id=N
// Repositories (and their preferred branch) a new workspace in this project
// inherits. The dialog uses it to show what will be carried over; the create
// handler resolves the same list server-side, so the client's copy is
// informational only.
func (h *SessionHandler) GetProjectDefaults(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	projectID, err := strconv.ParseInt(c.Query("project_id"), 10, 64)
	if err != nil || projectID == 0 {
		BadRequest(c, "invalid project_id")
		return
	}
	if userID > 0 {
		if h.Authz == nil {
			InternalError(c, errors.New("authz service not wired"))
			return
		}
		if _, err := h.Authz.CanAccessProject(c.Request.Context(), userID, projectID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	repos, err := h.Svc.GetProjectDefaultRepos(c.Request.Context(), projectID)
	if err != nil {
		slog.Warn("GetProjectDefaults failed", "projectID", projectID, "error", err)
		InternalError(c, err)
		return
	}
	// Agent default travels with the repo defaults so the plain create dialog
	// can preselect the project's engine (including dsh) the same way the
	// issue-side picker does.
	defaultCliType := "claude"
	if project, err := h.Q.GetProject(c.Request.Context(), projectID); err == nil {
		if _, ok := service.ValidCliTypes[project.DefaultCliType]; ok && project.DefaultCliType != "" {
			defaultCliType = project.DefaultCliType
		}
	}
	c.JSON(http.StatusOK, gin.H{"repos": repos, "default_cli_type": defaultCliType})
}

// GetChangesSummary returns aggregated git change counts across all worktrees
func (h *SessionHandler) GetChangesSummary(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	summary, err := h.Svc.GetChangesSummary(c.Request.Context(), id)
	if err != nil {
		slog.Warn("GetChangesSummary failed", "id", id, "error", err)
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": summary})
}

// GetWorktreeCommits returns commits not yet merged into the base branch
func (h *SessionHandler) GetWorktreeCommits(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	name := c.Param("name")

	commits, err := h.Svc.GetWorktreeCommits(c.Request.Context(), id, name)
	if err != nil {
		slog.Warn("GetWorktreeCommits failed", "id", id, "name", name, "error", err)
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, commits)
}

// GetWorktreeCommitDetail returns detail info for a single commit in a worktree
func (h *SessionHandler) GetWorktreeCommitDetail(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	name := c.Param("name")
	hash := c.Param("hash")

	// Validate hash is a hex string to prevent argument injection
	for _, ch := range hash {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			BadRequest(c, "invalid commit hash")
			return
		}
	}

	detail, err := h.Svc.GetWorktreeCommitDetail(c.Request.Context(), id, name, hash)
	if err != nil {
		slog.Warn("GetWorktreeCommitDetail failed", "id", id, "name", name, "hash", hash, "error", err)
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

// GetWorktreeCommitDiff returns the structured diff a single commit introduced
// in a worktree, file by file — what the commit history view renders.
func (h *SessionHandler) GetWorktreeCommitDiff(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	name := c.Param("name")
	hash := c.Param("hash")

	// Validate hash is a hex string to prevent argument injection
	for _, ch := range hash {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			BadRequest(c, "invalid commit hash")
			return
		}
	}

	diff, err := h.Svc.GetWorktreeCommitDiff(c.Request.Context(), id, name, hash)
	if err != nil {
		slog.Warn("GetWorktreeCommitDiff failed", "id", id, "name", name, "hash", hash, "error", err)
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, diff)
}

func (h *SessionHandler) Archive(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	// Stop PTY terminal process before archiving
	if h.AgentMgr != nil {
		_ = h.AgentMgr.Stop(c.Request.Context(), id)
	}

	// Stop agent proxy session
	if h.Proxy != nil {
		h.Proxy.RemoveSession(c.Request.Context(), id)
	}

	if err := h.Svc.Archive(c.Request.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "WORKSPACE")
			return
		}
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusConflict, "WORKSPACE_ALREADY_ARCHIVED", "工作空间已归档", nil)
			return
		}
		if errors.Is(err, service.ErrWorkspaceBotMainBoundary) {
			RespondError(c, http.StatusConflict, "BOT_MAIN_WORKSPACE_BOUNDARY", err.Error())
			return
		}
		InternalError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ListPins returns the caller's pinned workspace ids, most-recently-pinned
// first. Drives the sidebar pinned zone (per-user, server-backed).
// @Summary      List pinned workspaces
// @Tags         Workspaces
// @Produce      json
// @Success      200  {object}  map[string][]int64
// @Router       /workspaces/pins [get]
func (h *SessionHandler) ListPins(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ids, err := h.Svc.ListPinnedWorkspaceIDs(c.Request.Context(), userID)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"workspace_ids": ids})
}

// Pin pins a workspace to the top of the caller's sidebar list (per-user).
// Idempotent. Requires workspace access.
// @Summary      Pin a workspace
// @Tags         Workspaces
// @Param        id   path  string  true  "Workspace ID"
// @Success      204
// @Failure      400  {object}  Error
// @Failure      403  {object}  Error
// @Router       /workspaces/{id}/pin [put]
func (h *SessionHandler) Pin(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	// Pins are per-user; without an authenticated user there is nothing to
	// scope the pin to. Treat as an inert no-op (keeps no-auth / test paths sane).
	if userID <= 0 {
		c.Status(http.StatusNoContent)
		return
	}
	if h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	if err := h.Svc.PinSession(c.Request.Context(), userID, id); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Unpin removes the caller's pin for a workspace. Idempotent.
// @Summary      Unpin a workspace
// @Tags         Workspaces
// @Param        id   path  string  true  "Workspace ID"
// @Success      204
// @Failure      400  {object}  Error
// @Failure      403  {object}  Error
// @Router       /workspaces/{id}/pin [delete]
func (h *SessionHandler) Unpin(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if userID <= 0 {
		c.Status(http.StatusNoContent)
		return
	}
	if h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, id); err != nil {
			writeAuthzError(c, err)
			return
		}
	}
	if err := h.Svc.UnpinSession(c.Request.Context(), userID, id); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *SessionHandler) ListArchived(c *gin.Context) {
	results, err := h.Svc.ListArchivedWorkspaces(c.Request.Context())
	if err != nil {
		InternalError(c, err)
		return
	}

	out := make([]ArchivedWorkspaceResponse, len(results))
	for i, r := range results {
		row := r.Row
		resp := ArchivedWorkspaceResponse{
			ID:        strconv.FormatInt(row.ID, 10),
			Name:      row.Title,
			Status:    row.Status,
			CreatedAt: row.CreatedAt,
		}
		if row.ProjectID.Valid {
			idStr := strconv.FormatInt(row.ProjectID.Int64, 10)
			resp.IssueID = &idStr
		}
		if row.ProjectName != "" {
			resp.ProjectName = &row.ProjectName
		}
		if row.ArchivedAt.Valid {
			t := row.ArchivedAt.Time
			resp.ArchivedAt = &t
		}

		wts := make([]ArchivedWorktreeDTO, len(r.Worktrees))
		for j, wt := range r.Worktrees {
			wts[j] = ArchivedWorktreeDTO{
				RepoName:   wt.RepoName,
				Branch:     wt.Branch,
				BaseBranch: wt.BaseBranch,
			}
		}
		resp.Worktrees = wts
		out[i] = resp
	}
	c.JSON(http.StatusOK, out)
}

// OverviewCreators returns the distinct list of users who created at
// least one workspace inside the requested ?owner= scope (defaulting
// to the caller's full Authz set). Powers the creator-picker dropdown
// on the workspace overview page.
//
// Returns 403 when ?owner= references an org/user outside the caller's
// access -- this prevents cross-org name leakage in the picker.
//
// @Summary      Overview creator list
// @Description  Distinct creators of workspaces inside the requested owner scope.
// @Tags         Workspaces
// @Produce      json
// @Param        owner  query  string  false  "owner filter (user:<id> or org:<slug>)"
// @Success      200    {object}  overviewCreatorsResponse
// @Failure      400    {object}  Error
// @Failure      403    {object}  Error
// @Failure      500    {object}  Error
// @Router       /workspaces/overview/creators [get]
func (h *SessionHandler) OverviewCreators(c *gin.Context) {
	userID := c.GetInt64("auth_user_id")
	ctx := c.Request.Context()

	ownerF, err := ParseOwnerFilter(c, h.DB)
	if err != nil {
		BadRequest(c, err.Error())
		return
	}

	creators, err := h.Svc.ListOverviewCreators(ctx, userID, service.OwnerScope{
		Type: ownerF.Type,
		ID:   ownerF.ID,
	})
	if err != nil {
		if errors.Is(err, service.ErrForbiddenOwnerScope) {
			c.JSON(http.StatusForbidden, gin.H{"error": "forbidden owner scope"})
			return
		}
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": creators})
}

type overviewCreatorsResponse struct {
	Data []service.CreatorBrief `json:"data"`
}
