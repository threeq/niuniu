package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/service"
)

// Connection pipeline HTTP surface.
//
//	/mcp/connections/start       agent: propose a connection (card data + link)
//	/api/me/connections/...      user: catalog, state, approve, manage
//
// Approve has no MCP route at all: an agent may propose, but wiring a token to
// a project is the user's authorization act. That is the same boundary the
// draft pipeline enforces with ErrAgentCannotAuthorize.
type connectionStartBody struct {
	WorkspaceID int64  `json:"workspace_id"`
	ProjectID   int64  `json:"project_id"`
	Service     string `json:"service"`
	AuthMode    string `json:"auth_mode"`
	Name        string `json:"name"`
	// Provider is the custom-HTTP payload (same shape as draft_integration's
	// `provider`), used when service is "custom" or an ad-hoc service name.
	Provider *service.ProviderDraftPayload `json:"provider,omitempty"`

	RotateCredentialID int64 `json:"rotate_credential_id,omitempty"`
}

type connectionApproveBody struct {
	WorkspaceID int64  `json:"workspace_id"`
	ProjectID   int64  `json:"project_id"`
	Provider    string `json:"provider"`
	Alias       string `json:"alias"`
	DraftID     int64  `json:"draft_id"`
	SourceKey   string `json:"source_key"`
}

func (s *Server) connectionStartAgent(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	if uid == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHENTICATED", "message": "not authenticated"}})
		return
	}
	wsID := c.GetInt64("mcp_workspace_id")
	if wsID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "no workspace in the MCP session"}})
		return
	}
	var body connectionStartBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	res, err := s.connectionSvc.Start(c.Request.Context(), service.ConnectionStartInput{
		UserID:        uid,
		WorkspaceID:   wsID,
		Service:       body.Service,
		AuthMode:      body.AuthMode,
		Custom:        body.Provider,
		CustomName:    body.Name,
		AgentAuthored: true,
	})
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

func (s *Server) connectionStart(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	if uid == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHENTICATED", "message": "not authenticated"}})
		return
	}
	var body connectionStartBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	res, err := s.connectionSvc.Start(c.Request.Context(), service.ConnectionStartInput{
		UserID:             uid,
		WorkspaceID:        body.WorkspaceID,
		ProjectID:          body.ProjectID,
		Service:            body.Service,
		AuthMode:           body.AuthMode,
		Custom:             body.Provider,
		CustomName:         body.Name,
		AgentAuthored:      false,
		RotateCredentialID: body.RotateCredentialID,
	})
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

func (s *Server) connectionCatalog(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": s.connectionSvc.Catalog()})
}

func (s *Server) connectionState(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	state, err := s.connectionSvc.State(c.Request.Context(), uid,
		queryInt64(c, "workspace_id"), queryInt64(c, "project_id"),
		c.Query("provider"), c.Query("alias"))
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": state})
}

// connectionStateAgent is the agent's poll target. The workspace comes from the
// MCP session, never from a query parameter.
func (s *Server) connectionStateAgent(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	wsID := c.GetInt64("mcp_workspace_id")
	if wsID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "no workspace in the MCP session"}})
		return
	}
	state, err := s.connectionSvc.State(c.Request.Context(), uid, wsID, 0,
		c.Query("provider"), c.Query("alias"))
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": state})
}

func (s *Server) connectionApprove(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	if uid == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHENTICATED", "message": "not authenticated"}})
		return
	}
	var body connectionApproveBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}
	res, err := s.connectionSvc.Approve(c.Request.Context(), service.ConnectionApproveInput{
		UserID:      uid,
		WorkspaceID: body.WorkspaceID,
		ProjectID:   body.ProjectID,
		Provider:    body.Provider,
		Alias:       body.Alias,
		DraftID:     body.DraftID,
		SourceKey:   body.SourceKey,
	})
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

func (s *Server) connectionList(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	ownerType := c.Query("owner_type")
	ownerID := queryInt64(c, "owner_id")
	if ownerType == "" {
		ownerType = "user"
		ownerID = uid
	}
	items, err := s.connectionSvc.List(c.Request.Context(), uid, ownerType, ownerID)
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items})
}

func (s *Server) connectionRotate(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	var body struct {
		CredentialID int64 `json:"credential_id"`
		ProjectID    int64 `json:"project_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.CredentialID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "credential_id is required"}})
		return
	}
	res, err := s.connectionSvc.Rotate(c.Request.Context(), uid, body.CredentialID, body.ProjectID)
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

func (s *Server) connectionBind(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	var body struct {
		CredentialID int64 `json:"credential_id"`
		ProjectID    int64 `json:"project_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.CredentialID <= 0 || body.ProjectID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "credential_id and project_id are required"}})
		return
	}
	dto, err := s.connectionSvc.Bind(c.Request.Context(), uid, body.CredentialID, body.ProjectID)
	if err != nil {
		writeConnectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": dto})
}

func (s *Server) connectionUnbind(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	var body struct {
		ProjectID int64 `json:"project_id"`
		SourceID  int64 `json:"source_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.ProjectID <= 0 || body.SourceID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "project_id and source_id are required"}})
		return
	}
	if err := s.connectionSvc.Unbind(c.Request.Context(), uid, body.ProjectID, body.SourceID); err != nil {
		writeConnectionError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) connectionDelete(c *gin.Context) {
	uid := c.GetInt64("auth_user_id")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "invalid connection id"}})
		return
	}
	if err := s.connectionSvc.Delete(c.Request.Context(), uid, id); err != nil {
		writeConnectionError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func writeConnectionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrConnectionNeedsAdmin):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"code": "NEEDS_ADMIN", "message": err.Error(),
		}})
	case errors.Is(err, service.ErrConnectionAgentCannotApprove):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"code": "AGENT_CANNOT_AUTHORIZE", "message": err.Error(),
		}})
	case errors.Is(err, service.ErrConnectionNotFound),
		errors.Is(err, service.ErrDraftNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND", "message": err.Error()}})
	case errors.Is(err, service.ErrConnectionInvalid),
		errors.Is(err, service.ErrConnectionCredentialMissing),
		errors.Is(err, service.ErrDraftInvalid),
		errors.Is(err, service.ErrDraftNotConfirmed),
		errors.Is(err, service.ErrDraftAckIncomplete):
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
	case errors.Is(err, service.ErrCredentialNotGranted):
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"code": "NEEDS_ADMIN", "message": service.ErrConnectionNeedsAdmin.Error(),
		}})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": err.Error()}})
	}
}
