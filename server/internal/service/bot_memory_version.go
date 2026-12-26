package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Per-operation memory version kinds. Every mutation of a Bot memory captures
// a full before/after snapshot (see bot_memory_upkeep.go) and records an
// append-only version row plus an audit event.
const (
	BotMemoryVersionKindWrite     = "write"
	BotMemoryVersionKindUpdate    = "update"
	BotMemoryVersionKindSupersede = "supersede"
	BotMemoryVersionKindDelete    = "delete"
	BotMemoryVersionKindRestore   = "restore"
	BotMemoryVersionKindExpire    = "expire"

	BotMemoryWriteSource     = "memory_write"
	BotMemoryUpdateSource    = "memory_update"
	BotMemorySupersedeSource = "memory_supersede"
	BotMemoryDeleteSource    = "memory_delete"
	BotMemoryRestoreSource   = "memory_restore"
	BotMemoryExpireSource    = "memory_expire"
)

type botMemoryVersionMeta struct {
	Kind           string
	Summary        string
	Author         string
	SourceType     string
	SourceRef      string
	AuditEventType string
	AuditDetails   map[string]any
}

func normalizeBotMemoryActor(actor string) (string, error) {
	switch strings.TrimSpace(actor) {
	case "", BotMemoryActorOwner:
		return BotMemoryActorOwner, nil
	case BotMemoryActorBot, BotAssetActorSystem:
		return strings.TrimSpace(actor), nil
	}
	return "", ErrBotMemoryActorInvalid
}

// inferBotMemoryActor derives the version/audit author from the explicit actor
// when supplied, otherwise from the memory source type. Manual/owner-driven
// sources map to Owner; reflection and task/automation outputs map to Bot.
func inferBotMemoryActor(explicit, sourceType string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return normalizeBotMemoryActor(explicit)
	}
	switch sourceType {
	case BotMemorySourceBotReflection, BotMemorySourceTaskResult, BotMemorySourceAutomationFeedback:
		return BotMemoryActorBot, nil
	case BotMemorySourceSystem:
		return BotAssetActorSystem, nil
	case BotMemorySourceUserCorrection, BotMemorySourceManual, "":
		return BotMemoryActorOwner, nil
	}
	return BotMemoryActorOwner, nil
}

func listBotMemoriesForVersion(ctx context.Context, q *store.Queries, botID int64, owner OwnerRef) ([]store.BotMemory, error) {
	return q.ListBotMemoriesByBotForOwner(ctx, store.ListBotMemoriesByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
}

func recordBotMemoryVersion(ctx context.Context, qtx *store.Queries, bot store.Bot, owner OwnerRef, beforeRows, afterRows []store.BotMemory, meta botMemoryVersionMeta) (store.BotMemoryVersion, store.BotAuditEvent, error) {
	before := botMemorySnapshots(beforeRows)
	after := botMemorySnapshots(afterRows)
	diff := renderBotMemoryDiff(before, after)

	latestVersion := int64(0)
	if latest, lerr := qtx.GetLatestBotMemoryVersion(ctx, store.GetLatestBotMemoryVersionParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	}); lerr == nil {
		latestVersion = latest.Version
	} else if !errors.Is(lerr, sql.ErrNoRows) {
		return store.BotMemoryVersion{}, store.BotAuditEvent{}, lerr
	}
	newVersion := latestVersion + 1
	sourceRef := meta.SourceRef
	if sourceRef == "" {
		sourceRef = fmt.Sprintf("memory:v%d", newVersion)
	}
	ver, err := qtx.CreateBotMemoryVersion(ctx, store.CreateBotMemoryVersionParams{
		BotID:          bot.ID,
		OwnerType:      owner.Type,
		OwnerID:        owner.ID,
		Version:        newVersion,
		Kind:           meta.Kind,
		Summary:        meta.Summary,
		Diff:           diff,
		BeforeSnapshot: encodeBotMemorySnapshot(before),
		AfterSnapshot:  encodeBotMemorySnapshot(after),
		Author:         meta.Author,
		SourceType:     meta.SourceType,
		SourceRef:      sourceRef,
		BaseVersion:    latestVersion,
		Status:         BotMemoryVersionStatusApplied,
	})
	if err != nil {
		return store.BotMemoryVersion{}, store.BotAuditEvent{}, err
	}
	details := map[string]any{}
	for k, v := range meta.AuditDetails {
		details[k] = v
	}
	details["memory_version_id"] = ver.ID
	details["memory_version"] = ver.Version
	details["diff"] = ver.Diff != ""
	eventType := meta.AuditEventType
	if eventType == "" {
		eventType = BotAuditEventMemoryUpdate
	}
	auditSourceRef := ver.SourceRef
	if v, ok := details["source_ref"].(string); ok && strings.TrimSpace(v) != "" {
		auditSourceRef = strings.TrimSpace(v)
	}
	ev, err := appendBotAuditEvent(ctx, qtx, bot, eventType, meta.Author,
		meta.SourceType, auditSourceRef, nil, "", "", ver.Version, BotAuditOutcomeAllowed, "", details)
	if err != nil {
		return store.BotMemoryVersion{}, store.BotAuditEvent{}, err
	}
	return ver, ev, nil
}
