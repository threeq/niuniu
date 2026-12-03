package store

import (
	"context"
	"time"
)

// ModelUsageHasEstimated reports whether any usage row in the window was
// recorded as estimated (a floor rather than a measurement). The model usage
// summary surfaces this so the UI can mark the window as not precisely
// attributed.
func (q *Queries) ModelUsageHasEstimated(
	ctx context.Context,
	ownerType string,
	ownerID int64,
	from, to time.Time,
) (bool, error) {
	var n int64
	err := q.db.QueryRowContext(ctx, `
SELECT CASE WHEN EXISTS (
    SELECT 1 FROM model_usage_hourly
    WHERE owner_type = ? AND owner_id = ? AND bucket_hour >= ? AND bucket_hour < ?
      AND estimated = 1
) THEN 1 ELSE 0 END`,
		ownerType, ownerID, from, to,
	).Scan(&n)
	if err != nil {
		return false, err
	}
	return n != 0, nil
}
