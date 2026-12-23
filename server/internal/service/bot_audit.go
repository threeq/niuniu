package service

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// appendBotAuditEvent writes one append-only audit row. The table has no
// update/delete path in the store layer, and the schemas enforce append-only
// semantics with triggers, so every event is immutable once written.
func appendBotAuditEvent(ctx context.Context, q *store.Queries, bot store.Bot, eventType, actor, sourceType, sourceRef string, assetID *int64, kind, key string, version int64, outcome, reason string, details map[string]any) (store.BotAuditEvent, error) {
	var assetIDNull sql.NullInt64
	if assetID != nil && *assetID > 0 {
		assetIDNull = sql.NullInt64{Int64: *assetID, Valid: true}
	}
	if details == nil {
		details = map[string]any{}
	}
	rawDetails, err := json.Marshal(details)
	if err != nil {
		rawDetails = []byte("{}")
	}
	if len(sourceRef) > maxBotAssetSourceRefLen {
		sourceRef = sourceRef[:maxBotAssetSourceRefLen]
	}
	return q.CreateBotAuditEvent(ctx, store.CreateBotAuditEventParams{
		BotID:      bot.ID,
		OwnerType:  bot.OwnerType,
		OwnerID:    bot.OwnerID,
		EventType:  eventType,
		Actor:      actor,
		SourceType: sourceType,
		SourceRef:  sourceRef,
		AssetID:    assetIDNull,
		AssetKind:  kind,
		AssetKey:   key,
		Version:    version,
		Outcome:    outcome,
		Reason:     reason,
		Details:    string(rawDetails),
	})
}
