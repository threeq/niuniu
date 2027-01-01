package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// NodeWorkloadResponse lists the Bots and sessions (tasks) assigned to a node,
// scoped to the caller's owner. Used by the node page / sidebar to show what a
// node is running.
type NodeWorkloadResponse struct {
	NodeID   int64             `json:"node_id"`
	Bots     []NodeWorkBot     `json:"bots"`
	Sessions []NodeWorkSession `json:"sessions"`
}

type NodeWorkBot struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	OwnerType string `json:"owner_type"`
	OwnerID   int64  `json:"owner_id"`
}

type NodeWorkSession struct {
	SessionID int64  `json:"session_id"`
	BotID     *int64 `json:"bot_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Kind      string `json:"kind"`
	ProjectID *int64 `json:"project_id"`
	NodeID    int64  `json:"node_id"`
}

// Workload — GET /api/nodes/:id/work
func (h *NodeHandler) Workload(c *gin.Context) {
	owner, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	nodeID, ok := parseNodeID(c)
	if !ok {
		return
	}
	if _, err := h.svc.GetNode(c.Request.Context(), owner, nodeID); err != nil {
		writeNodeError(c, err)
		return
	}
	resp := NodeWorkloadResponse{NodeID: nodeID, Bots: []NodeWorkBot{}, Sessions: []NodeWorkSession{}}
	ctx := c.Request.Context()
	uid := c.GetInt64("auth_user_id")
	canAccess := func(check func() error) bool {
		if uid <= 0 || h.authz == nil {
			return true
		}
		return check() == nil
	}
	if h.Bots != nil {
		if bots, err := h.Bots.ListBotsByNode(ctx, owner, nodeID); err == nil {
			for _, b := range bots {
				if !canAccess(func() error {
					return h.authz.CanAccessOwner(ctx, uid, service.OwnerRef{Type: b.OwnerType, ID: b.OwnerID})
				}) {
					continue
				}
				resp.Bots = append(resp.Bots, NodeWorkBot{
					ID: b.ID, Name: b.Name, Status: b.Status, OwnerType: b.OwnerType, OwnerID: b.OwnerID,
				})
			}
		}
		if sessions, err := h.Bots.ListSessionsByNode(ctx, owner, nodeID); err == nil {
			for _, s := range sessions {
				if !canAccess(func() error {
					_, aerr := h.authz.CanAccessWorkspace(ctx, uid, s.ID)
					return aerr
				}) {
					continue
				}
				row := NodeWorkSession{
					SessionID: s.ID, Title: s.Title, Status: s.Status, Kind: s.Kind, NodeID: nodeID,
				}
				if s.BotID.Valid {
					v := s.BotID.Int64
					row.BotID = &v
				}
				if s.ProjectID.Valid {
					v := s.ProjectID.Int64
					row.ProjectID = &v
				}
				resp.Sessions = append(resp.Sessions, row)
			}
		}
	}
	c.JSON(http.StatusOK, resp)
}
