package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Owner-facing group messaging (W3-2): the authenticated owner posts into a
// discussion group as sender_type=user. Explicit targets (to_bot_id / mentions)
// wake those member Bots; an untargeted message is a persisted broadcast.

// BotGroupOwnerSendInput is the owner send request. Sender identity is always
// derived from the authenticated caller; clients cannot set sender fields.
type BotGroupOwnerSendInput struct {
	GroupID  int64
	Content  string
	ToBotID  *int64
	Mentions []int64
}

// BotGroupOwnerSendResult is returned to the owner send API.
type BotGroupOwnerSendResult struct {
	Message    store.BotGroupMessage
	Broadcast  bool
	ToBotIDs   []int64
	Deliveries []BotGroupMessageDelivery
}

func (s *BotGroupService) auditOwnerComm(ctx context.Context, owner OwnerRef, groupID, userID int64, eventType, outcome, reason string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if userID > 0 {
		details["user_id"] = userID
	}
	if groupID > 0 {
		details["group_id"] = groupID
	}
	var uid *int64
	if userID > 0 {
		v := userID
		uid = &v
	}
	_ = s.appendAudit(ctx, s.q, owner, groupID, "owner", uid, nil, nil, eventType, outcome, reason, details)
}

func (s *BotGroupService) ownerSenderLabel(ctx context.Context, userID int64) string {
	if userID <= 0 {
		return "Owner"
	}
	if u, err := s.q.GetUserBasic(ctx, userID); err == nil {
		name := strings.TrimSpace(u.DisplayName)
		if name == "" {
			name = strings.TrimSpace(u.Username)
		}
		if name != "" {
			return fmt.Sprintf("Owner #%d %s", userID, name)
		}
	}
	return fmt.Sprintf("Owner #%d", userID)
}

func (s *BotGroupService) normalizeOwnerTargets(ctx context.Context, owner OwnerRef, group store.BotGroup, senderUserID int64, in BotGroupOwnerSendInput) ([]store.Bot, []int64, bool, error) {
	if in.ToBotID != nil && *in.ToBotID <= 0 {
		s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "invalid_target", map[string]any{"action": "send"})
		return nil, nil, false, ErrBotGroupMessageInvalidTarget
	}
	rawTargets := make([]int64, 0, len(in.Mentions)+1)
	if in.ToBotID != nil && *in.ToBotID > 0 {
		rawTargets = append(rawTargets, *in.ToBotID)
	}
	for _, id := range in.Mentions {
		if id <= 0 {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "invalid_target", map[string]any{"action": "send"})
			return nil, nil, false, ErrBotGroupMessageInvalidTarget
		}
		rawTargets = append(rawTargets, id)
	}
	if len(rawTargets) == 0 {
		return nil, []int64{}, true, nil
	}
	seen := map[int64]bool{}
	targetIDs := make([]int64, 0, len(rawTargets))
	for _, id := range rawTargets {
		if seen[id] {
			continue
		}
		seen[id] = true
		targetIDs = append(targetIDs, id)
	}
	targets := make([]store.Bot, 0, len(targetIDs))
	for _, id := range targetIDs {
		_, member, err := s.isActiveMember(ctx, group.ID, id)
		if err != nil {
			return nil, nil, false, err
		}
		if !member {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "target_not_member", map[string]any{"target_bot_id": id, "action": "send"})
			return nil, nil, false, ErrBotGroupTargetNotMember
		}
		b, err := s.q.GetBot(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "target_not_found", map[string]any{"target_bot_id": id, "action": "send"})
			return nil, nil, false, ErrBotGroupBotNotFound
		}
		if err != nil {
			return nil, nil, false, err
		}
		if b.OwnerType != group.OwnerType || b.OwnerID != group.OwnerID {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "target_owner_mismatch", map[string]any{"target_bot_id": id, "action": "send"})
			return nil, nil, false, ErrBotGroupOwnerMismatch
		}
		if b.Status == BotStatusArchived {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "target_archived", map[string]any{"target_bot_id": id, "action": "send"})
			return nil, nil, false, ErrBotGroupBotArchived
		}
		targets = append(targets, b)
	}
	return targets, targetIDs, false, nil
}

// SendOwnerBotGroupMessage posts one owner-authored (sender_type=user) group
// message. Explicit targets are delivered into each target Bot's main
// conversation using the same anti-loop and permission rules as the bot send
// path; untargeted messages persist history only and wake nobody.
func (s *BotGroupService) SendOwnerBotGroupMessage(ctx context.Context, owner OwnerRef, senderUserID int64, in BotGroupOwnerSendInput) (BotGroupOwnerSendResult, error) {
	if err := normalizeOwner(owner); err != nil {
		return BotGroupOwnerSendResult{}, err
	}
	if in.GroupID <= 0 {
		return BotGroupOwnerSendResult{}, ErrBotGroupNotFound
	}
	s.commMu.Lock()
	defer s.commMu.Unlock()

	group, err := s.getGroupForOwner(ctx, s.q, owner, in.GroupID)
	if err != nil {
		if errors.Is(err, ErrBotGroupNotFound) {
			s.auditOwnerComm(ctx, owner, in.GroupID, senderUserID, BotGroupAuditMessageDenied, "denied", "group_not_found", map[string]any{"action": "send"})
		}
		return BotGroupOwnerSendResult{}, err
	}
	if group.Status != BotGroupStatusActive {
		s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "group_not_active", map[string]any{"status": group.Status, "action": "send"})
		return BotGroupOwnerSendResult{}, ErrBotGroupNotFound
	}

	content := strings.TrimSpace(in.Content)
	if content == "" {
		s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "message_empty", map[string]any{"action": "send"})
		return BotGroupOwnerSendResult{}, ErrBotGroupMessageEmpty
	}
	if len(in.Content) > maxBotGroupMessageBytes {
		s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "message_too_long", map[string]any{"action": "send"})
		return BotGroupOwnerSendResult{}, ErrBotGroupMessageTooLong
	}

	targets, targetIDs, broadcast, err := s.normalizeOwnerTargets(ctx, owner, group, senderUserID, in)
	if err != nil {
		return BotGroupOwnerSendResult{}, err
	}

	cfg := botGroupCommConfigFromSettings(group.Settings)
	now := s.commNowTime()
	rateKeys := []struct {
		key   string
		limit int
	}{
		{key: fmt.Sprintf("group:%d:msg", group.ID), limit: cfg.MessagesPerMinute},
	}
	if !broadcast {
		rateKeys = append(rateKeys, struct {
			key   string
			limit int
		}{key: fmt.Sprintf("group:%d:deliver", group.ID), limit: cfg.DeliveriesPerMinute})
	}
	for _, rk := range rateKeys {
		if rerr := s.checkCommRateLocked(rk.key, rk.limit, now); rerr != nil {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", "rate_limited", map[string]any{
				"bucket": rk.key, "target_bot_ids": targetIDs, "action": "send",
			})
			return BotGroupOwnerSendResult{}, rerr
		}
	}

	threadID := uuid.NewString()
	metaObj := map[string]any{
		"thread_id": threadID,
		"hop":       0,
		"broadcast": broadcast,
		"sender":    BotGroupSenderTypeUser,
	}
	if len(targetIDs) > 0 {
		metaObj["to_bot_ids"] = targetIDs
		if in.ToBotID != nil && *in.ToBotID > 0 {
			metaObj["primary_to_bot_id"] = *in.ToBotID
		}
	}
	if len(in.Mentions) > 0 {
		mentions := make([]int64, 0, len(in.Mentions))
		for _, id := range in.Mentions {
			if id > 0 {
				mentions = append(mentions, id)
			}
		}
		if len(mentions) > 0 {
			metaObj["mentions"] = mentions
		}
	}
	metaBytes, err := json.Marshal(metaObj)
	if err != nil {
		return BotGroupOwnerSendResult{}, err
	}

	var primaryTo *int64
	if len(targetIDs) > 0 {
		primaryTo = &targetIDs[0]
	}
	var senderUser *int64
	if senderUserID > 0 {
		uid := senderUserID
		senderUser = &uid
	}
	msg, _, err := s.PostBotGroupMessage(ctx, BotGroupMessageInput{
		Owner:        owner,
		GroupID:      group.ID,
		SenderType:   BotGroupSenderTypeUser,
		SenderUserID: senderUser,
		ToBotID:      primaryTo,
		Kind:         BotGroupMessageKindMessage,
		Content:      in.Content,
		Metadata:     string(metaBytes),
	})
	if err != nil {
		s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDenied, "denied", botGroupDenyReason(err), map[string]any{
			"target_bot_ids": targetIDs, "action": "send",
		})
		return BotGroupOwnerSendResult{}, err
	}

	for _, rk := range rateKeys {
		s.recordCommHitLocked(rk.key, now)
	}
	s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageSent, "allowed", "", map[string]any{
		"message_id": msg.ID, "thread_id": threadID, "hop": 0,
		"broadcast": broadcast, "target_bot_ids": targetIDs, "action": "send",
	})

	res := BotGroupOwnerSendResult{
		Message:    msg,
		Broadcast:  broadcast,
		ToBotIDs:   targetIDs,
		Deliveries: []BotGroupMessageDelivery{},
	}
	if broadcast {
		return res, nil
	}

	senderLabel := s.ownerSenderLabel(ctx, senderUserID)
	deliveries := make([]BotGroupMessageDelivery, 0, len(targets))
	for _, target := range targets {
		delivery := s.deliverGroupMessageToBot(ctx, owner, group, BotGroupSenderTypeUser, senderLabel, target, msg, threadID)
		deliveries = append(deliveries, delivery)
		if delivery.Status == BotGroupDeliveryStatusDelivered {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDelivered, "allowed", "", map[string]any{
				"message_id": msg.ID, "thread_id": threadID,
				"target_bot_id": target.ID, "workspace_id": delivery.WorkspaceID, "action": "deliver",
			})
		} else {
			s.auditOwnerComm(ctx, owner, group.ID, senderUserID, BotGroupAuditMessageDeliveryFailed, "denied", delivery.Reason, map[string]any{
				"message_id": msg.ID, "thread_id": threadID,
				"target_bot_id": target.ID, "status": delivery.Status,
				"workspace_id": delivery.WorkspaceID, "action": "deliver",
			})
		}
	}
	res.Deliveries = deliveries
	s.persistMessageDeliveries(ctx, msg.ID, metaObj, deliveries)
	return res, nil
}
