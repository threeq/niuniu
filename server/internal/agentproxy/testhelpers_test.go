package agentproxy

import (
	"context"
	"database/sql"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// createTestSession fills the minimal required canonical Session fields the
// adapter unit tests omitted under the old workspace schema.
func createTestSession(ctx context.Context, q *store.Queries, p store.CreateSessionParams) (store.Session, error) {
	if p.Kind == "" {
		p.Kind = "agent"
	}
	if p.OwnerType == "" {
		p.OwnerType = "user"
	}
	switch p.Status {
	case "":
		p.Status = "queued"
	case "created":
		p.Status = "queued"
	case "completed":
		p.Status = "done"
	case "stopped":
		p.Status = "cancelled"
	}
	if p.Source == "" {
		p.Source = "user"
	}
	if !p.ProjectID.Valid && !p.BotID.Valid {
		p.ProjectID = sql.NullInt64{Int64: 1, Valid: true}
	}
	if p.Path == "" {
		p.Path = "/tmp/test-session"
	}
	return q.CreateSession(ctx, p)
}
