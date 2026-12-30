package store

import (
	"context"
	"fmt"
)

type UpdateSessionMessageContentParams struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// UpdateSessionMessageContent patches the streamed content of a persisted
// session_messages row (streaming assistant/thinking blocks are rewritten in
// place while they accumulate).
func (q *Queries) UpdateSessionMessageContent(ctx context.Context, arg UpdateSessionMessageContentParams) error {
	_, err := q.db.ExecContext(ctx, `
UPDATE session_messages
SET content = ?
WHERE id = ?`, arg.Content, arg.ID)
	if err != nil {
		return fmt.Errorf("update session message content: %w", err)
	}
	return nil
}
