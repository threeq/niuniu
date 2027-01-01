package agentproxy

import (
	"context"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// PersistenceSink mirrors durable session-message writes so an out-of-process
// node runtime can forward them to the control plane (the single source of
// truth). The local SQLite row is still written so the local runtime remains
// functional; the sink receives the identical params for remote persistence.
//
// Live streaming events are not routed through the sink; a node runtime taps
// the local SessionHub subscription for those, and status/outcome hooks are
// wired through the normal StatusTransitioner / event.Bus seams.
type PersistenceSink interface {
	CreateSessionMessage(ctx context.Context, sessionID int64, params store.CreateSessionMessageParams) error
	UpdateSessionMessageContent(ctx context.Context, sessionID int64, params store.UpdateSessionMessageContentParams) error
}

func (s *WorkspaceSession) forwardMessageCreated(ctx context.Context, params store.CreateSessionMessageParams) {
	if s.parent == nil || s.parent.persistSink == nil {
		return
	}
	if err := s.parent.persistSink.CreateSessionMessage(ctx, s.workspaceID, params); err != nil {
		slog.Warn("agentproxy: forward session message to sink failed",
			"workspaceID", s.workspaceID, "messageID", params.ID, "error", err)
	}
}

func (s *WorkspaceSession) forwardMessageContentUpdated(ctx context.Context, params store.UpdateSessionMessageContentParams) {
	if s.parent == nil || s.parent.persistSink == nil {
		return
	}
	if err := s.parent.persistSink.UpdateSessionMessageContent(ctx, s.workspaceID, params); err != nil {
		slog.Warn("agentproxy: forward message content update to sink failed",
			"workspaceID", s.workspaceID, "messageID", params.ID, "error", err)
	}
}
