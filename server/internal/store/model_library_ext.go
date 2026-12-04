package store

import (
	"context"
	"database/sql"
)

// SetModelSpecParams carries the optional DSH-facing model fields. A NULL
// value clears the field; callers omit a field by not calling SetModelSpec.
type SetModelSpecParams struct {
	ID              int64
	ContextWindow   sql.NullInt64
	MaxOutputTokens sql.NullInt64
	API             sql.NullString
}

// SetModelSpec updates the optional context window / max output / protocol
// columns added for DeepSeek Harness custom providers.
func (q *Queries) SetModelSpec(ctx context.Context, arg SetModelSpecParams) error {
	_, err := q.db.ExecContext(ctx, `
UPDATE models
SET context_window = ?, max_output_tokens = ?, api = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?`,
		arg.ContextWindow, arg.MaxOutputTokens, arg.API, arg.ID)
	return err
}
