package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/terminal"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: checkWSOrigin,
}

type AgentHandler struct {
	agentMgr     *service.AgentManager
	sessionSvc *service.SessionService
	Authz        *service.Authz
	BotSvc       *service.BotService
	NodeExec     *service.NodeExecutionService
}

func NewAgentHandler(agentMgr *service.AgentManager, sessionSvc *service.SessionService) *AgentHandler {
	return &AgentHandler{
		agentMgr:     agentMgr,
		sessionSvc: sessionSvc,
	}
}

func (h *AgentHandler) rejectTerminalTaskAgent(c *gin.Context, workspaceID int64) bool {
	if h.BotSvc == nil {
		return false
	}
	if err := h.BotSvc.EnsureAgentAllowedOnWorkspace(c.Request.Context(), workspaceID); err != nil {
		if errors.Is(err, service.ErrBotTerminalAgentDisabled) {
			RespondError(c, http.StatusForbidden, "TERMINAL_TASK_AGENT_DISABLED", err.Error())
			return true
		}
		InternalError(c, err)
		return true
	}
	return false
}

type StartAgentRequest struct {
	Prompt string `json:"prompt"`
}

type SendInputRequest struct {
	Input string `json:"input" binding:"required"`
}

// Start starts an agent for a session
// @Summary      Start an agent
// @Description  Start an agent for a session with optional prompt
// @Tags         Agents
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Session ID"
// @Param        request  body      StartAgentRequest  false  "Agent start request"
// @Success      204
// @Failure      404     {object}  Error
// @Failure      500     {object}  Error
// @Router       /sessions/{id}/agent/start [post]
func (h *AgentHandler) Start(c *gin.Context) {
	workspaceIDStr := c.Param("id")
	workspaceID, err := strconv.ParseInt(workspaceIDStr, 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	if err := h.sessionSvc.CheckNotArchived(c.Request.Context(), workspaceID); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}
	if h.rejectTerminalTaskAgent(c, workspaceID) {
		return
	}

	var req StartAgentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// Prompt is optional, ignore error
		req.Prompt = ""
	}

	// Get session to get workDir
	workspace, err := h.sessionSvc.Get(c.Request.Context(), workspaceID)
	if err != nil {
		slog.Warn("StartAgent failed to get workspace", "workspaceID", workspaceID, "error", err)
		NotFound(c, "WORKSPACE")
		return
	}

	// Start agent
	userID := c.GetInt64("auth_user_id")
	if err := h.agentMgr.Start(c.Request.Context(), workspaceID, workspace.Path, req.Prompt, userID); err != nil {
		if errors.Is(err, service.ErrAgentPTYUnsupported) {
			RespondError(c, http.StatusBadRequest, "AGENT_PTY_UNSUPPORTED", err.Error())
			return
		}
		InternalError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Stop stops an agent for a session
// @Summary      Stop an agent
// @Description  Stop an agent for a session
// @Tags         Agents
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Session ID"
// @Success      204
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /sessions/{id}/agent/stop [post]
func (h *AgentHandler) Stop(c *gin.Context) {
	workspaceIDStr := c.Param("id")
	workspaceID, err := strconv.ParseInt(workspaceIDStr, 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	if err := h.sessionSvc.CheckNotArchived(c.Request.Context(), workspaceID); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}

	if err := h.agentMgr.Stop(c.Request.Context(), workspaceID); err != nil {
		InternalError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Send sends input to a running agent
// @Summary      Send input to an agent
// @Description  Send input to a running agent
// @Tags         Agents
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Session ID"
// @Param        request  body      SendInputRequest  true  "Input to send"
// @Success      204
// @Failure      400     {object}  Error
// @Failure      404     {object}  Error
// @Failure      500     {object}  Error
// @Router       /sessions/{id}/agent/send [post]
func (h *AgentHandler) Send(c *gin.Context) {
	workspaceIDStr := c.Param("id")
	workspaceID, err := strconv.ParseInt(workspaceIDStr, 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	var req SendInputRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	if err := h.agentMgr.Send(workspaceID, req.Input); err != nil {
		if errors.Is(err, service.ErrBotTerminalAgentDisabled) {
			RespondError(c, http.StatusForbidden, "TERMINAL_TASK_AGENT_DISABLED", err.Error())
			return
		}
		InternalError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Status returns the status of an agent
// @Summary      Get agent status
// @Description  Get the current status of an agent
// @Tags         Agents
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Session ID"
// @Success      200  {object}  map[string]string
// @Failure      500  {object}  Error
// @Router       /sessions/{id}/agent/status [get]
func (h *AgentHandler) Status(c *gin.Context) {
	workspaceIDStr := c.Param("id")
	workspaceID, err := strconv.ParseInt(workspaceIDStr, 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	status := h.agentMgr.Status(workspaceID)
	c.JSON(http.StatusOK, gin.H{"status": status})
}

// Terminal provides a WebSocket connection to the agent's terminal
// @Summary      Agent terminal WebSocket
// @Description  Establish a WebSocket connection to the agent's terminal
// @Tags         Agents
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Session ID"
// @Success      101
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /ws/sessions/{id}/terminal [get]
func (h *AgentHandler) Terminal(c *gin.Context) {
	workspaceIDStr := c.Param("id")
	workspaceID, err := strconv.ParseInt(workspaceIDStr, 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	// Authz subscribe-time gate: reject the upgrade if the caller cannot access
	// this session. Must happen before wsUpgrade so we can still send HTTP 403.
	if h.Authz != nil {
		userID := c.GetInt64("auth_user_id")
		if userID != 0 {
			if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}
	}

	isTerminalTask := false
	if h.BotSvc != nil {
		if err := h.BotSvc.ValidateTerminalWorkspaceByID(c.Request.Context(), workspaceID); err != nil {
			switch {
			case errors.Is(err, service.ErrBotWorkspacePathNotAllowed), errors.Is(err, service.ErrBotOwnerMismatch):
				RespondError(c, http.StatusForbidden, "WORKSPACE_PATH_NOT_ALLOWED", err.Error())
			case errors.Is(err, service.ErrBotInvalidWorkspace):
				NotFound(c, "WORKSPACE")
			default:
				InternalError(c, err)
			}
			return
		}
		terminalTask, terr := h.BotSvc.IsTerminalTaskWorkspace(c.Request.Context(), workspaceID)
		if terr != nil {
			InternalError(c, terr)
			return
		}
		isTerminalTask = terminalTask
	}

	// Bot main-conversation sessions are chat-only: a raw terminal would let
	// project work bypass task creation and project resolution.
	if h.sessionSvc != nil {
		if isMain, err := h.sessionSvc.IsBotMainWorkspace(c.Request.Context(), workspaceID); err != nil {
			InternalError(c, err)
			return
		} else if isMain {
			RespondError(c, http.StatusForbidden, "BOT_MAIN_WORKSPACE_BOUNDARY",
				"bot main workspace does not support a terminal; create a Terminal task instead")
			return
		}
	}

	// Remote execution node terminal: proxy the WebSocket to a PTY on the node.
	if h.NodeExec != nil && h.NodeExec.IsRemoteWorkspace(c.Request.Context(), workspaceID) {
		h.terminalRemote(c, workspaceID)
		return
	}

	var proc *terminal.PTYProcess
	var cleanup func()

	// Terminal tasks always use the manual shell; other sessions attach to a
	// running agent PTY when one exists.
	if !isTerminalTask {
		proc, _ = h.agentMgr.GetProcess(workspaceID)
	}
	if proc != nil {
		// Agent is running, register a terminal connection for it
		cleanup = h.agentMgr.RegisterTerminalConnection(workspaceID)
	} else {
		// No agent running - start a terminal shell for the session instead
		// StartTerminal already registers a connection and returns cleanup
		proc, cleanup, err = h.agentMgr.StartTerminal(c.Request.Context(), workspaceID)
		if err != nil {
			slog.Warn("StartTerminal failed", "workspace_id", workspaceID, "error", err)
			if errors.Is(err, service.ErrBotWorkspacePathNotAllowed) {
				RespondError(c, http.StatusForbidden, "WORKSPACE_PATH_NOT_ALLOWED", err.Error())
				return
			}
			RespondError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", fmt.Sprintf("Workspace not found: %v", err))
			return
		}
	}

	// Upgrade HTTP to WebSocket
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		cleanup()
		InternalError(c, err)
		return
	}

	if h.BotSvc != nil {
		h.BotSvc.NoteTerminalConnection(context.Background(), workspaceID, true)
		defer h.BotSvc.NoteTerminalConnection(context.Background(), workspaceID, false)
	}

	// Bridge WebSocket and PTY process with connection tracking
	// cleanup will be called by onClose when the WebSocket disconnects
	if err := terminal.Bridge(conn, proc, func() bool {
		cleanup()
		return false // Bridge already called cleanup via onClose
	}); err != nil {
		slog.Warn("terminal bridge error", "error", err)
	}
}

// RestartTerminal restarts the manual shell for a session while keeping the
// session directory and files intact.
func (h *AgentHandler) RestartTerminal(c *gin.Context) {
	h.handleTerminalControl(c, func(workspaceID int64) error {
		return h.agentMgr.RestartTerminal(c.Request.Context(), workspaceID)
	})
}

// StopTerminal stops the manual shell for a session.
func (h *AgentHandler) StopTerminal(c *gin.Context) {
	h.handleTerminalControl(c, func(workspaceID int64) error {
		return h.agentMgr.StopTerminal(c.Request.Context(), workspaceID)
	})
}

func (h *AgentHandler) handleTerminalControl(c *gin.Context, fn func(int64) error) {
	workspaceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	if h.Authz != nil {
		userID := c.GetInt64("auth_user_id")
		if userID != 0 {
			if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}
	}
	if h.BotSvc != nil {
		if err := h.BotSvc.ValidateTerminalWorkspaceByID(c.Request.Context(), workspaceID); err != nil {
			switch {
			case errors.Is(err, service.ErrBotWorkspacePathNotAllowed), errors.Is(err, service.ErrBotOwnerMismatch):
				RespondError(c, http.StatusForbidden, "WORKSPACE_PATH_NOT_ALLOWED", err.Error())
			case errors.Is(err, service.ErrBotInvalidWorkspace):
				NotFound(c, "WORKSPACE")
			default:
				InternalError(c, err)
			}
			return
		}
	}
	if err := fn(workspaceID); err != nil {
		InternalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
