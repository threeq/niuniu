package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/service"
)

// SpillHandler exposes the workspace-scoped spill cache to niuniu-mcp. Large
// tool results are stored here so the agent gets a short preview plus a
// spill:// locator instead of a context-flooding payload; spill_read pages the
// full content back in.
//
// Both routes take the workspace from the MCP bearer token
// (mcp_workspace_id), never from the request body, so one workspace can never
// read another's spilled content even if it guesses the id.
type SpillHandler struct {
	svc *service.SpillService
}

func NewSpillHandler(svc *service.SpillService) *SpillHandler {
	return &SpillHandler{svc: svc}
}

type spillStoreRequest struct {
	Content string `json:"content"`
}

func (h *SpillHandler) workspaceID(c *gin.Context) (int64, bool) {
	wsID := c.GetInt64("mcp_workspace_id")
	if wsID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no workspace bound to this session"})
		return 0, false
	}
	return wsID, true
}

// MCPStore — POST /mcp/spill {content}
func (h *SpillHandler) MCPStore(c *gin.Context) {
	wsID, ok := h.workspaceID(c)
	if !ok {
		return
	}
	// Guard the JSON body before decoding: spill payloads are bounded, and a
	// runaway request must not be buffered into memory unbounded.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.SpillMaxBytes+1<<20)
	var req spillStoreRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ref, err := h.svc.Save(wsID, []byte(req.Content))
	switch {
	case errors.Is(err, service.ErrSpillTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": err.Error()})
	case err != nil:
		InternalError(c, err)
	default:
		c.JSON(http.StatusOK, ref)
	}
}

// MCPRead — GET /mcp/spill/:id?offset=&limit=
func (h *SpillHandler) MCPRead(c *gin.Context) {
	wsID, ok := h.workspaceID(c)
	if !ok {
		return
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	limit, _ := strconv.Atoi(c.Query("limit"))
	chunk, err := h.svc.Read(wsID, c.Param("id"), offset, limit)
	switch {
	case errors.Is(err, service.ErrSpillInvalidID):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrSpillNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case err != nil:
		InternalError(c, err)
	default:
		c.JSON(http.StatusOK, chunk)
	}
}
