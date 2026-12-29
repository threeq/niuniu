package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot discussion group delivery retry + visibility (task #58). Messages are
// persisted before delivery; a failed or skipped delivery target is recorded
// in metadata.deliveries and can be re-delivered explicitly. Already delivered
// targets are never re-delivered, and each target is capped at a bounded
// number of retries (group setting delivery_max_retries, default 3).

func (s *BotGroupService) auditRetry(ctx context.Context, in BotGroupRetryDeliveryInput, groupID int64, eventType, outcome, reason string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if _, ok := details["action"]; !ok {
		details["action"] = "retry"
	}
	if groupID > 0 {
		details["group_id"] = groupID
	}
	if in.ActorUserID > 0 {
		s.auditOwnerComm(ctx, in.Owner, groupID, in.ActorUserID, eventType, outcome, reason, details)
		return
	}
	if in.ActorBotID > 0 {
		bot, err := s.q.GetBot(ctx, in.ActorBotID)
		if err != nil {
			bot = store.Bot{ID: in.ActorBotID}
		}
		s.auditComm(ctx, in.Owner, groupID, bot, eventType, outcome, reason, details)
		return
	}
	s.auditOwnerComm(ctx, in.Owner, groupID, 0, eventType, outcome, reason, details)
}

func (s *BotGroupService) botGroupRetrySenderLabel(ctx context.Context, msg store.BotGroupMessage) (string, string) {
	switch msg.SenderType {
	case BotGroupSenderTypeBot:
		if msg.SenderBotID.Valid && msg.SenderBotID.Int64 > 0 {
			if b, err := s.q.GetBot(ctx, msg.SenderBotID.Int64); err == nil {
				return BotGroupSenderTypeBot, fmt.Sprintf("Bot #%d %s", b.ID, b.Name)
			}
			return BotGroupSenderTypeBot, fmt.Sprintf("Bot #%d", msg.SenderBotID.Int64)
		}
		return BotGroupSenderTypeBot, "Bot"
	case BotGroupSenderTypeUser:
		uid := int64(0)
		if msg.SenderUserID.Valid {
			uid = msg.SenderUserID.Int64
		}
		return BotGroupSenderTypeUser, s.ownerSenderLabel(ctx, uid)
	default:
		return BotGroupSenderTypeSystem, "System"
	}
}

// RetryBotGroupDelivery re-runs delivery for one persisted group message.
// Only failed/skipped targets are retried; delivered targets are never
// re-delivered. When TargetBotID is set only that target is considered, else
// every non-delivered target with remaining retry budget is attempted.
func (s *BotGroupService) RetryBotGroupDelivery(ctx context.Context, in BotGroupRetryDeliveryInput) (BotGroupRetryDeliveryResult, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return BotGroupRetryDeliveryResult{}, err
	}
	if in.GroupID <= 0 {
		return BotGroupRetryDeliveryResult{}, ErrBotGroupNotFound
	}
	if in.MessageID <= 0 {
		return BotGroupRetryDeliveryResult{}, ErrBotGroupMessageNotFound
	}
	if in.TargetBotID != nil && *in.TargetBotID <= 0 {
		s.auditRetry(ctx, in, in.GroupID, BotGroupAuditMessageDenied, "denied", "invalid_target", map[string]any{"message_id": in.MessageID})
		return BotGroupRetryDeliveryResult{}, ErrBotGroupMessageInvalidTarget
	}

	s.commMu.Lock()
	defer s.commMu.Unlock()

	group, err := s.getGroupForOwner(ctx, s.q, in.Owner, in.GroupID)
	if err != nil {
		if errors.Is(err, ErrBotGroupNotFound) {
			s.auditRetry(ctx, in, in.GroupID, BotGroupAuditMessageDenied, "denied", "group_not_found", map[string]any{"message_id": in.MessageID})
		}
		return BotGroupRetryDeliveryResult{}, err
	}
	if group.Status != BotGroupStatusActive {
		s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "group_not_active", map[string]any{
			"message_id": in.MessageID, "status": group.Status,
		})
		return BotGroupRetryDeliveryResult{}, ErrBotGroupNotFound
	}

	msg, err := s.q.GetBotGroupMessage(ctx, in.MessageID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && msg.GroupID != group.ID) {
		s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "message_not_found", map[string]any{"message_id": in.MessageID})
		return BotGroupRetryDeliveryResult{}, ErrBotGroupMessageNotFound
	}
	if err != nil {
		return BotGroupRetryDeliveryResult{}, err
	}

	metaObj := botGroupMessageMetadataMap(msg.Metadata)
	deliveries := botGroupMetaDeliveryList(msg.Metadata)
	if len(deliveries) == 0 {
		s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "nothing_to_retry", map[string]any{"message_id": msg.ID})
		return BotGroupRetryDeliveryResult{}, ErrBotGroupNothingToRetry
	}

	deliveryIdx := make(map[int64]int, len(deliveries))
	for i, d := range deliveries {
		deliveryIdx[d.BotID] = i
	}

	targetIdx := make([]int, 0, len(deliveries))
	if in.TargetBotID != nil {
		i, ok := deliveryIdx[*in.TargetBotID]
		if !ok {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_not_addressed", map[string]any{
				"message_id": msg.ID, "target_bot_id": *in.TargetBotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupMessageInvalidTarget
		}
		if deliveries[i].Status == BotGroupDeliveryStatusDelivered {
			return BotGroupRetryDeliveryResult{
				MessageID:     msg.ID,
				GroupID:       group.ID,
				Deliveries:    deliveries,
				Retried:       []BotGroupMessageDelivery{},
				SkippedBotIDs: []int64{deliveries[i].BotID},
			}, nil
		}
		targetIdx = append(targetIdx, i)
	} else {
		for i, d := range deliveries {
			if d.Status == BotGroupDeliveryStatusDelivered {
				continue
			}
			targetIdx = append(targetIdx, i)
		}
		if len(targetIdx) == 0 {
			return BotGroupRetryDeliveryResult{
				MessageID:  msg.ID,
				GroupID:    group.ID,
				Deliveries: deliveries,
				Retried:    []BotGroupMessageDelivery{},
			}, nil
		}
	}

	cfg := botGroupCommConfigFromSettings(group.Settings)
	maxRetries := cfg.DeliveryMaxRetries

	type retryPlan struct {
		idx    int
		target store.Bot
	}
	plans := make([]retryPlan, 0, len(targetIdx))
	skipped := make([]int64, 0)
	for _, i := range targetIdx {
		d := deliveries[i]
		if d.RetryCount >= maxRetries {
			if in.TargetBotID != nil {
				s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "retry_limit_reached", map[string]any{
					"message_id": msg.ID, "target_bot_id": d.BotID,
					"retry_count": d.RetryCount, "max_retries": maxRetries,
				})
				return BotGroupRetryDeliveryResult{}, ErrBotGroupDeliveryRetryLimit
			}
			skipped = append(skipped, d.BotID)
			continue
		}
		_, member, merr := s.isActiveMember(ctx, group.ID, d.BotID)
		if merr != nil {
			return BotGroupRetryDeliveryResult{}, merr
		}
		if !member {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_not_member", map[string]any{
				"message_id": msg.ID, "target_bot_id": d.BotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupTargetNotMember
		}
		target, berr := s.q.GetBot(ctx, d.BotID)
		if errors.Is(berr, sql.ErrNoRows) {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_not_found", map[string]any{
				"message_id": msg.ID, "target_bot_id": d.BotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupBotNotFound
		}
		if berr != nil {
			return BotGroupRetryDeliveryResult{}, berr
		}
		if target.OwnerType != group.OwnerType || target.OwnerID != group.OwnerID {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_owner_mismatch", map[string]any{
				"message_id": msg.ID, "target_bot_id": d.BotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupOwnerMismatch
		}
		if target.Status == BotStatusPaused {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_paused", map[string]any{
				"message_id": msg.ID, "target_bot_id": d.BotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupBotPaused
		}
		if target.Status == BotStatusArchived {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "target_archived", map[string]any{
				"message_id": msg.ID, "target_bot_id": d.BotID,
			})
			return BotGroupRetryDeliveryResult{}, ErrBotGroupBotArchived
		}
		plans = append(plans, retryPlan{idx: i, target: target})
	}
	if len(plans) == 0 {
		s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDenied, "denied", "retry_limit_reached", map[string]any{
			"message_id": msg.ID, "max_retries": maxRetries, "target_bot_ids": skipped,
		})
		return BotGroupRetryDeliveryResult{}, ErrBotGroupDeliveryRetryLimit
	}

	senderType, senderLabel := s.botGroupRetrySenderLabel(ctx, msg)
	threadID := botGroupMetaThreadID(msg.Metadata)
	nowStr := s.commNowTime().UTC().Format(time.RFC3339)

	retried := make([]BotGroupMessageDelivery, 0, len(plans))
	for _, plan := range plans {
		prev := deliveries[plan.idx]
		delivery := s.deliverGroupMessageToBot(ctx, in.Owner, group, senderType, senderLabel, plan.target, msg, threadID)
		delivery.RetryCount = prev.RetryCount + 1
		delivery.LastRetryAt = nowStr
		delivery.At = nowStr
		deliveries[plan.idx] = delivery
		retried = append(retried, delivery)
		if delivery.Status == BotGroupDeliveryStatusDelivered {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDeliveryRetried, "allowed", "", map[string]any{
				"message_id": msg.ID, "thread_id": threadID, "target_bot_id": plan.target.ID,
				"workspace_id": delivery.WorkspaceID, "retry_count": delivery.RetryCount,
			})
		} else {
			s.auditRetry(ctx, in, group.ID, BotGroupAuditMessageDeliveryRetryFailed, "denied", delivery.Reason, map[string]any{
				"message_id": msg.ID, "thread_id": threadID, "target_bot_id": plan.target.ID,
				"status": delivery.Status, "workspace_id": delivery.WorkspaceID,
				"retry_count": delivery.RetryCount,
			})
		}
	}
	s.persistMessageDeliveries(ctx, msg.ID, metaObj, deliveries)

	res := BotGroupRetryDeliveryResult{
		MessageID:  msg.ID,
		GroupID:    group.ID,
		Deliveries: deliveries,
		Retried:    retried,
	}
	if len(skipped) > 0 {
		res.SkippedBotIDs = skipped
	}
	return res, nil
}

// RetryBotGroupDeliveryForWorkspace is the Bot-facing retry path (MCP). Bot
// and Owner are resolved from the authenticated workspace; the calling Bot
// must be an enabled member of the group.
func (s *BotGroupService) RetryBotGroupDeliveryForWorkspace(ctx context.Context, workspaceID, groupID, messageID int64, targetBotID *int64) (OwnerRef, store.Bot, BotGroupRetryDeliveryResult, error) {
	owner, bot, _, err := s.resolveWorkspaceBot(ctx, workspaceID)
	if err != nil {
		return OwnerRef{}, store.Bot{}, BotGroupRetryDeliveryResult{}, err
	}
	if groupID <= 0 {
		return owner, bot, BotGroupRetryDeliveryResult{}, ErrBotGroupNotFound
	}
	if targetBotID != nil && *targetBotID <= 0 {
		return owner, bot, BotGroupRetryDeliveryResult{}, ErrBotGroupMessageInvalidTarget
	}
	group, err := s.getGroupForOwner(ctx, s.q, owner, groupID)
	if err != nil {
		if errors.Is(err, ErrBotGroupNotFound) {
			s.auditComm(ctx, owner, groupID, bot, BotGroupAuditMessageDenied, "denied", "group_not_found", map[string]any{
				"action": "retry", "message_id": messageID,
			})
		}
		return owner, bot, BotGroupRetryDeliveryResult{}, err
	}
	_, member, err := s.isActiveMember(ctx, group.ID, bot.ID)
	if err != nil {
		return owner, bot, BotGroupRetryDeliveryResult{}, err
	}
	if !member {
		s.auditComm(ctx, owner, group.ID, bot, BotGroupAuditMessageDenied, "denied", "sender_not_member", map[string]any{
			"action": "retry", "message_id": messageID,
		})
		return owner, bot, BotGroupRetryDeliveryResult{}, ErrBotGroupSenderNotMember
	}
	res, rerr := s.RetryBotGroupDelivery(ctx, BotGroupRetryDeliveryInput{
		Owner:       owner,
		GroupID:     group.ID,
		MessageID:   messageID,
		TargetBotID: targetBotID,
		ActorBotID:  bot.ID,
	})
	return owner, bot, res, rerr
}
