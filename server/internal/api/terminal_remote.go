package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/terminal"
)

// terminalRemote bridges a browser terminal WebSocket to a PTY running on the
// remote execution node hosting workspaceID. All frames travel through the
// node job channel; the browser never talks to the node directly.
func (h *AgentHandler) terminalRemote(c *gin.Context, workspaceID int64) {
	ctx := c.Request.Context()
	termID, output, done, closeFn, err := h.NodeExec.OpenRemoteTerminal(ctx, workspaceID, 30, 120)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNodeOfflineDispatch), errors.Is(err, service.ErrNodeOffline):
			RespondError(c, http.StatusConflict, "NODE_OFFLINE", err.Error())
		case errors.Is(err, service.ErrRemoteExecutionUnavailable):
			RespondError(c, http.StatusServiceUnavailable, "REMOTE_EXECUTION_UNAVAILABLE", err.Error())
		default:
			InternalError(c, err)
		}
		return
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		closeFn()
		InternalError(c, err)
		return
	}
	defer func() {
		closeFn()
		_ = conn.Close()
	}()
	if h.BotSvc != nil {
		h.BotSvc.NoteTerminalConnection(ctx, workspaceID, true)
		defer h.BotSvc.NoteTerminalConnection(ctx, workspaceID, false)
	}

	var writeMu sync.Mutex
	writeWS := func(msgType int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(msgType, data)
	}

	go func() {
		for {
			select {
			case data := <-output:
				if werr := writeWS(websocket.BinaryMessage, data); werr != nil {
					_ = conn.Close()
					return
				}
			case <-done:
				_ = conn.Close()
				return
			}
		}
	}()

	for {
		msgType, data, rerr := conn.ReadMessage()
		if rerr != nil {
			break
		}
		if msgType == websocket.TextMessage {
			var msg terminal.ResizeMessage
			if json.Unmarshal(data, &msg) == nil && msg.Type == "resize" {
				if msg.Rows > 0 && msg.Cols > 0 {
					_ = h.NodeExec.ResizeRemoteTerminal(termID, msg.Rows, msg.Cols)
				}
				continue
			}
		}
		if serr := h.NodeExec.SendRemoteTerminalInput(termID, data); serr != nil {
			slog.Debug("remote terminal input failed", "term_id", termID, "error", serr)
			break
		}
	}
}
