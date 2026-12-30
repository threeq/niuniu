package agentproxy

import (
	"context"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// sessionProjectID returns the session's project id, or 0 when the session has
// no project (unbound Bot task / main conversation) or does not exist.
func sessionProjectID(ctx context.Context, q *store.Queries, sessionID int64) int64 {
	pid, err := q.GetSessionProjectID(ctx, sessionID)
	if err != nil {
		return 0
	}
	return pid.Int64
}
