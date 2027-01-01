package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

type mcpBotCreateTaskRequest struct {
	Title              string                    `json:"title" binding:"required"`
	TaskType           string                    `json:"task_type"`
	ProjectID          *int64                    `json:"project_id"`
	ProjectName        string                    `json:"project_name"`
	Description        string                    `json:"description"`
	Instructions       string                    `json:"instructions"`
	PromptTemplateKey  string                    `json:"prompt_template_key"`
	TemplateInput      map[string]any            `json:"template_input"`
	Sandbox            bool                      `json:"sandbox"`
	Metadata           json.RawMessage           `json:"metadata"`
	Goal               string                    `json:"goal"`
	ContextRefs        json.RawMessage           `json:"context_refs"`
	Constraints        service.BotTaskStringList `json:"constraints"`
	Acceptance         service.BotTaskStringList `json:"acceptance"`
	Artifacts          service.BotTaskStringList `json:"artifacts"`
	ParentSessionID    *int64                    `json:"parent_session_id"`
	DependsOn          []int64                   `json:"depends_on"`
	AutoStart          *bool                     `json:"auto_start"`
	SceneIDs           []int64                   `json:"scene_ids"`
	AutoSceneSelection *bool                     `json:"auto_scene_selection"`
}

func mcpWorkspaceMatchesToken(c *gin.Context, wsID int64) bool {
	tokWS := c.GetInt64("mcp_workspace_id")
	if tokWS <= 0 || tokWS != wsID {
		RespondError(c, http.StatusForbidden, "BOT_TASK_WORKSPACE_MISMATCH",
			"workspace does not match the authenticated MCP session")
		return false
	}
	return true
}

// buildMCPTaskMetadata merges the description/instructions fields with any raw
// metadata object supplied by the caller.
func buildMCPTaskMetadata(req mcpBotCreateTaskRequest) (string, error) {
	obj := map[string]any{}
	if raw := strings.TrimSpace(string(req.Metadata)); raw != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return "", service.ErrBotInvalidMetadata
		}
		if obj == nil {
			obj = map[string]any{}
		}
	}
	// IM origin metadata is server-recorded only. A model-supplied metadata
	// object must never be able to choose where task results are reported;
	// CreateBotTask derives it from the calling main workspace's pending origin.
	for _, key := range []string{
		"im_origin", "binding_id", "channel_id", "chat_ext_id", "thread_ext_id",
		"actor_ext_id", "sender_name", "external_message_id", "reply_policy",
	} {
		delete(obj, key)
	}
	if d := strings.TrimSpace(req.Description); d != "" {
		obj["description"] = d
	}
	if ins := strings.TrimSpace(req.Instructions); ins != "" {
		obj["instructions"] = ins
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", service.ErrBotInvalidMetadata
	}
	return string(b), nil
}

// MCPBotCreateTask POST /mcp/sessions/:id/bot/tasks
// Creates a formal Bot task from the Bot's main conversation. The Bot and its
// Owner are derived server-side from the authenticated workspace; the agent
// cannot impersonate another Bot or Owner. Agent tasks follow the Bot project
// resolution order (explicit project -> Bot default -> clarification).
func (h *BotHandler) MCPBotCreateTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	var req mcpBotCreateTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.ProjectID == nil {
		if name := strings.TrimSpace(req.ProjectName); name != "" {
			projectID, err := h.resolveBotProjectByName(c.Request.Context(), owner, bot.ID, name)
			if err != nil {
				writeBotError(c, err)
				return
			}
			req.ProjectID = &projectID
		}
	}
	metadata, err := buildMCPTaskMetadata(req)
	if err != nil {
		writeBotError(c, err)
		return
	}
	task, err := h.svc.CreateBotTask(c.Request.Context(), service.CreateBotTaskInput{
		Owner:              owner,
		BotID:              bot.ID,
		ProjectID:          req.ProjectID,
		TaskType:           req.TaskType,
		Title:              req.Title,
		Source:             service.BotTaskSourceBot,
		SourceRef:          fmt.Sprintf("workspace:%d", ws.ID),
		Metadata:           metadata,
		PromptTemplateKey:  req.PromptTemplateKey,
		TemplateInput:      req.TemplateInput,
		Sandbox:            req.Sandbox,
		Goal:               req.Goal,
		ContextRefs:        req.ContextRefs,
		Constraints:        req.Constraints,
		Acceptance:         req.Acceptance,
		Artifacts:          req.Artifacts,
		ParentTaskID:       req.ParentSessionID,
		DependsOn:          req.DependsOn,
		AutoStart:          req.AutoStart,
		SceneIDs:           req.SceneIDs,
		AutoSceneSelection: req.AutoSceneSelection,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	if task.ID > 0 && h.Assets != nil {
		src, ref := h.Assets.DeriveWorkspaceSource(c.Request.Context(), ws.ID)
		if src != "" {
			if rerr := h.Assets.RecordWorkspaceProvenance(c.Request.Context(), task.ID, src, ref); rerr != nil {
				writeBotError(c, rerr)
				return
			}
		}
	}
	c.JSON(http.StatusCreated, h.taskResponse(c.Request.Context(), task))
}

// resolveBotProjectByName maps a natural-language project name from the main
// conversation to one of the Bot's associated projects.
func (h *BotHandler) resolveBotProjectByName(ctx context.Context, owner service.OwnerRef, botID int64, name string) (int64, error) {
	links, err := h.svc.ListBotProjects(ctx, owner, botID)
	if err != nil {
		return 0, err
	}
	var matches []int64
	for _, l := range links {
		if strings.EqualFold(strings.TrimSpace(l.ProjectName), name) {
			matches = append(matches, l.ProjectID)
		}
	}
	if len(matches) != 1 {
		return 0, service.ErrBotInvalidProject
	}
	return matches[0], nil
}

// MCPBotListProjects GET /mcp/sessions/:id/bot/projects
// Exposes the Bot's associated projects so the main conversation can resolve
// "create a task for project X" to a concrete project id/name.
func (h *BotHandler) MCPBotListProjects(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, bot, _, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	links, err := h.svc.ListBotProjects(c.Request.Context(), owner, bot.ID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotProjectResponse, 0, len(links))
	for _, l := range links {
		resp = append(resp, toBotProjectRowResponse(l))
	}
	c.JSON(http.StatusOK, resp)
}

// BotSceneSummary is the compact scene shape exposed to the Bot main
// conversation so it can pass scene_ids to bot_task_create.
type BotSceneSummary struct {
	ID          int64    `json:"id"`
	Slug        string   `json:"slug"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Source      string   `json:"source"`
	Enabled     bool     `json:"enabled"`
}

// MCPBotListScenes GET /mcp/sessions/:id/bot/scenes
// Lists scenes accessible to the Bot's owner (read-only) so the main
// conversation can choose scene_ids when creating tasks.
func (h *BotHandler) MCPBotListScenes(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, _, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	userID := owner.ID
	if ws.CreatedBy.Valid && ws.CreatedBy.Int64 > 0 {
		userID = ws.CreatedBy.Int64
	}
	scenes, err := h.svc.ListBotAccessibleScenes(c.Request.Context(), owner, userID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	resp := make([]BotSceneSummary, 0, len(scenes))
	for _, sc := range scenes {
		var tags []string
		if strings.TrimSpace(sc.Tags) != "" {
			_ = json.Unmarshal([]byte(sc.Tags), &tags)
		}
		if tags == nil {
			tags = []string{}
		}
		resp = append(resp, BotSceneSummary{
			ID:          sc.ID,
			Slug:        sc.Slug,
			DisplayName: sc.DisplayName,
			Description: sc.Description,
			Tags:        tags,
			Source:      sc.Source,
			Enabled:     sc.Enabled != 0,
		})
	}
	c.JSON(http.StatusOK, resp)
}

// MCPBotListTasks GET /mcp/sessions/:id/bot/tasks
// Lets the Bot query its formal tasks (status/progress) from a conversation.
func (h *BotHandler) MCPBotListTasks(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	owner, bot, _, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	includeArchived := false
	if raw := strings.TrimSpace(c.Query("include_archived")); raw == "1" || strings.EqualFold(raw, "true") {
		includeArchived = true
	}
	tasks, err := h.svc.ListBotTasks(c.Request.Context(), owner, bot.ID, service.BotTaskListFilter{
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

// MCPBotGetTask GET /mcp/sessions/:id/bot/tasks/:taskId
func (h *BotHandler) MCPBotGetTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, _, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	task, err := h.svc.GetBotTask(c.Request.Context(), owner, bot.ID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.taskResponse(c.Request.Context(), task))
}

// BotTaskStartResponse is returned by task-start endpoints: the updated task
// (status running) plus the BotRun created for this execution.
type BotTaskStartResponse struct {
	Task BotTaskResponse `json:"task"`
	Run  BotRunResponse  `json:"run"`
}

// StartTask POST /api/bots/:id/sessions/:sessionId/start
// Starts an Agent task from the UI: creates a BotRun and launches the task
// workspace agent with the task's title/description/instructions.
func (h *BotHandler) StartTask(c *gin.Context) {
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
	task, run, err := h.svc.StartBotTask(c.Request.Context(), owner, botID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskStartResponse{
		Task: toBotTaskResponse(task),
		Run:  toBotRunResponse(run),
	})
}

// MCPBotStartTask POST /mcp/sessions/:id/bot/tasks/:taskId/start
// Starts an Agent task from the Bot main conversation. Bot and Owner are
// derived server-side from the authenticated workspace.
func (h *BotHandler) MCPBotStartTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	task, run, err := h.svc.StartBotTask(c.Request.Context(), owner, bot.ID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskStartResponse{
		Task: toBotTaskResponse(task),
		Run:  toBotRunResponse(run),
	})
}

// BotTaskContinueResponse is returned by the MCP continue endpoint: the
// re-activated task, the new run, and the persisted instruction message.
type BotTaskContinueResponse struct {
	Task    BotTaskResponse        `json:"task"`
	Run     BotRunResponse         `json:"run"`
	Message BotTaskMessageResponse `json:"message"`
}

type mcpContinueTaskRequest struct {
	Instruction string `json:"instruction"`
	Text        string `json:"text"`
}

// MCPBotContinueTask POST /mcp/sessions/:id/bot/tasks/:taskId/continue
// Continues a done/failed/cancelled Agent task with a new instruction from the
// Bot main conversation. Bot and Owner are derived server-side from the
// authenticated workspace.
func (h *BotHandler) MCPBotContinueTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	var req mcpContinueTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	instruction := req.Instruction
	if strings.TrimSpace(instruction) == "" {
		instruction = req.Text
	}
	task, run, msg, err := h.svc.ContinueBotTask(c.Request.Context(), owner, bot.ID, taskID, instruction)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskContinueResponse{
		Task:    toBotTaskResponse(task),
		Run:     toBotRunResponse(run),
		Message: toBotTaskMessageResponse(msg),
	})
}

// BotTaskStopResponse is returned by task-stop endpoints: the updated task
// (status cancelled when stopped) plus how many active runs were cancelled.
type BotTaskStopResponse struct {
	Task          BotTaskResponse `json:"task"`
	Stopped       bool            `json:"stopped"`
	CancelledRuns int             `json:"cancelled_runs"`
}

// BotTaskDeleteResponse is returned by the MCP delete endpoint.
type BotTaskDeleteResponse struct {
	SessionID int64 `json:"session_id"`
	Deleted   bool  `json:"deleted"`
}

// StopTask POST /api/bots/:id/sessions/:sessionId/stop
// Stops the current run of a task: cancels active BotRuns, stops the task
// workspace's live session, and moves the task to cancelled. Idempotent for
// tasks that are already terminal.
func (h *BotHandler) StopTask(c *gin.Context) {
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
	res, err := h.svc.StopBotTask(c.Request.Context(), owner, botID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskStopResponse{
		Task:          h.taskResponse(c.Request.Context(), res.Task),
		Stopped:       res.Stopped,
		CancelledRuns: res.CancelledRuns,
	})
}

// MCPBotStopTask POST /mcp/sessions/:id/bot/tasks/:taskId/stop
// Stops a task from the Bot main conversation. Bot and Owner are derived
// server-side from the authenticated workspace; only tasks owned by this Bot
// can be stopped.
func (h *BotHandler) MCPBotStopTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	res, err := h.svc.StopBotTask(c.Request.Context(), owner, bot.ID, taskID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskStopResponse{
		Task:          h.taskResponse(c.Request.Context(), res.Task),
		Stopped:       res.Stopped,
		CancelledRuns: res.CancelledRuns,
	})
}

// MCPBotDeleteTask DELETE /mcp/sessions/:id/bot/tasks/:taskId
// Deletes a task from the Bot main conversation. If the task is still running
// it is stopped first (same flow as MCPBotStopTask). Bot and Owner are derived
// server-side from the authenticated workspace.
func (h *BotHandler) MCPBotDeleteTask(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	if err := h.svc.DeleteBotTask(c.Request.Context(), owner, bot.ID, taskID); err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, BotTaskDeleteResponse{SessionID: taskID, Deleted: true})
}
