package service

import (
	"context"
	"database/sql"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// latestSessionRunID returns the newest session_runs row id for a session as a
// nullable ref (0/valid=false when the session has never run).
func latestSessionRunID(ctx context.Context, q *store.Queries, sessionID int64) sql.NullInt64 {
	if q == nil || sessionID <= 0 {
		return sql.NullInt64{}
	}
	runs, err := q.ListSessionRunsBySession(ctx, sessionID)
	if err != nil || len(runs) == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: runs[0].ID, Valid: true}
}

func int64PtrOrNil(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}
