package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/nodegateway"
	"github.com/niuniu-dev/niuniu/internal/nodejoin"
)

// NodeJoinController is the local node-join runtime surface exposed by the
// server. *nodejoin.Manager implements it.
type NodeJoinController interface {
	Status() nodejoin.Status
	StartJoin(ctx context.Context, req nodejoin.StartRequest) (*nodejoin.Status, error)
	Disconnect() (*nodejoin.Status, error)
	Leave() (*nodejoin.Status, error)
	Resume(ctx context.Context) (*nodejoin.Status, error)
	Discover(ctx context.Context, timeout time.Duration) ([]nodejoin.ControlPlane, error)
}

// NodeJoinHandler exposes the local-only API the desktop UI uses to join
// another desktop control plane as an execution node.
type NodeJoinHandler struct {
	Mgr NodeJoinController
}

func NewNodeJoinHandler(mgr NodeJoinController) *NodeJoinHandler {
	return &NodeJoinHandler{Mgr: mgr}
}

func writeNodeJoinError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, nodejoin.ErrInvalidServerURL):
		RespondError(c, http.StatusBadRequest, "INVALID_SERVER_URL", err.Error())
	case errors.Is(err, nodejoin.ErrNoControlPlaneFound):
		RespondError(c, http.StatusNotFound, "NO_CONTROL_PLANE_FOUND", err.Error())
	case errors.Is(err, nodejoin.ErrJoinClosed):
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_CLOSED", err.Error())
	default:
		InternalError(c, err)
	}
}

// Status — GET /api/node-join/status
func (h *NodeJoinHandler) Status(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	c.JSON(http.StatusOK, h.Mgr.Status())
}

// Start — POST /api/node-join/start
func (h *NodeJoinHandler) Start(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	var req nodejoin.StartRequest
	if c.Request.Body != nil {
		dec := json.NewDecoder(c.Request.Body)
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, "invalid request body: "+err.Error())
			return
		}
	}
	st, err := h.Mgr.StartJoin(c.Request.Context(), req)
	if err != nil {
		writeNodeJoinError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

// Disconnect — POST /api/node-join/disconnect
func (h *NodeJoinHandler) Disconnect(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	st, err := h.Mgr.Disconnect()
	if err != nil {
		writeNodeJoinError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

// Leave — POST /api/node-join/leave
func (h *NodeJoinHandler) Leave(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	st, err := h.Mgr.Leave()
	if err != nil {
		writeNodeJoinError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

// Resume — POST /api/node-join/resume
func (h *NodeJoinHandler) Resume(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	st, err := h.Mgr.Resume(c.Request.Context())
	if err != nil {
		writeNodeJoinError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

// Discover — GET /api/node-join/discover?timeout_ms=1500
func (h *NodeJoinHandler) Discover(c *gin.Context) {
	if h.Mgr == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_JOIN_UNAVAILABLE", "node join manager unavailable")
		return
	}
	timeout := 1500 * time.Millisecond
	if raw := c.Query("timeout_ms"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			timeout = time.Duration(ms) * time.Millisecond
			if timeout > 10*time.Second {
				timeout = 10 * time.Second
			}
		}
	}
	planes, err := h.Mgr.Discover(c.Request.Context(), timeout)
	if err != nil && len(planes) == 0 {
		// Discovery transport failures are not fatal for a UI list; return an
		// empty list plus the error message for diagnostics.
		c.JSON(http.StatusOK, gin.H{"control_planes": []nodejoin.ControlPlane{}, "error": err.Error()})
		return
	}
	if planes == nil {
		planes = []nodejoin.ControlPlane{}
	}
	c.JSON(http.StatusOK, gin.H{"control_planes": planes})
}

// NodeGatewayController is the control-plane LAN gateway management surface
// exposed by the server.
type NodeGatewayController interface {
	EnableNodeGateway(ctx context.Context, localBaseURL string, waiting bool) (nodegateway.Status, error)
	DisableNodeGateway(ctx context.Context) error
	SetNodeGatewayWaiting(waiting bool)
	NodeGatewayStatus() nodegateway.Status
}

// NodeGatewayHandler exposes local-only APIs for the control plane's
// node-dedicated LAN gateway ("add node" flow).
type NodeGatewayHandler struct {
	Ctrl NodeGatewayController
}

func NewNodeGatewayHandler(ctrl NodeGatewayController) *NodeGatewayHandler {
	return &NodeGatewayHandler{Ctrl: ctrl}
}

// Status — GET /api/nodes/gateway/status
func (h *NodeGatewayHandler) Status(c *gin.Context) {
	if h.Ctrl == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_GATEWAY_UNAVAILABLE", "node gateway unavailable")
		return
	}
	c.JSON(http.StatusOK, h.Ctrl.NodeGatewayStatus())
}

type nodeGatewayStartRequest struct {
	Waiting *bool `json:"waiting"`
}

// Start — POST /api/nodes/gateway/start
// Starts the node-dedicated LAN listener and (by default) marks this control
// plane as waiting for a node to join so it is discoverable via mDNS.
func (h *NodeGatewayHandler) Start(c *gin.Context) {
	if h.Ctrl == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_GATEWAY_UNAVAILABLE", "node gateway unavailable")
		return
	}
	var req nodeGatewayStartRequest
	if c.Request.Body != nil {
		dec := json.NewDecoder(c.Request.Body)
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, "invalid request body: "+err.Error())
			return
		}
	}
	waiting := true
	if req.Waiting != nil {
		waiting = *req.Waiting
	}
	st, err := h.Ctrl.EnableNodeGateway(c.Request.Context(), "", waiting)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "NODE_GATEWAY_START_FAILED", err.Error())
		return
	}
	c.JSON(http.StatusOK, st)
}

// Stop — POST /api/nodes/gateway/stop
func (h *NodeGatewayHandler) Stop(c *gin.Context) {
	if h.Ctrl == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_GATEWAY_UNAVAILABLE", "node gateway unavailable")
		return
	}
	if err := h.Ctrl.DisableNodeGateway(c.Request.Context()); err != nil {
		RespondError(c, http.StatusInternalServerError, "NODE_GATEWAY_STOP_FAILED", err.Error())
		return
	}
	c.JSON(http.StatusOK, h.Ctrl.NodeGatewayStatus())
}

type nodeGatewayWaitingRequest struct {
	Waiting bool `json:"waiting"`
}

// Waiting — POST /api/nodes/gateway/waiting
func (h *NodeGatewayHandler) Waiting(c *gin.Context) {
	if h.Ctrl == nil {
		RespondError(c, http.StatusServiceUnavailable, "NODE_GATEWAY_UNAVAILABLE", "node gateway unavailable")
		return
	}
	var req nodeGatewayWaitingRequest
	if c.Request.Body != nil {
		dec := json.NewDecoder(c.Request.Body)
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			BadRequest(c, "invalid request body: "+err.Error())
			return
		}
	}
	h.Ctrl.SetNodeGatewayWaiting(req.Waiting)
	c.JSON(http.StatusOK, h.Ctrl.NodeGatewayStatus())
}
