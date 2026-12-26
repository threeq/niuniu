package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotIMSendPolicyRequest is the server-side policy input for a proactive Bot IM
// send. SourceType is derived server-side (workspace provenance, automation
// trigger, or owner action) — never a raw model-supplied trust claim.
type BotIMSendPolicyRequest struct {
	SourceType        string
	Target            string
	Operation         string
	TriggerRef        string
	ApprovalRequestID int64
	RunID             int64
	TaskID            int64
	Actor             string
}

// AuthorizeIMSend evaluates the policy gate for a proactive IM send from an
// owner/bot pair. External content sources require a single-use owner approval.
func (s *BotPolicyService) AuthorizeIMSend(ctx context.Context, owner OwnerRef, botID int64, req BotIMSendPolicyRequest) (BotPolicyDecision, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: err.Error()}, err
	}
	if bot.OwnerType != owner.Type || bot.OwnerID != owner.ID {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: ErrBotPolicyInvalidRequest.Error()}, ErrBotPolicyInvalidRequest
	}
	sourceType := strings.TrimSpace(req.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceOwnerEdit
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: ErrBotAssetInvalidSource.Error()}, ErrBotAssetInvalidSource
	}
	req.SourceType = sourceType
	return s.authorizeIMSendForBot(ctx, owner, bot, req)
}

func (s *BotPolicyService) authorizeIMSendForBot(ctx context.Context, owner OwnerRef, bot store.Bot, req BotIMSendPolicyRequest) (BotPolicyDecision, error) {
	actor := normalizeBotPolicyActor(req.Actor)
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "im"
	}
	operation := strings.TrimSpace(req.Operation)
	if operation == "" {
		operation = botIMSendApprovalOperation
	}
	triggerRef := strings.TrimSpace(req.TriggerRef)
	if triggerRef == "" {
		triggerRef = "im_send"
	}
	sourceType := strings.TrimSpace(req.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceOwnerEdit
	}
	untrusted := botPolicySourceUntrusted(sourceType)
	decision := BotPolicyDecision{Status: BotPolicyStatusDenied, SourceType: sourceType, UntrustedData: untrusted}
	deny := func(eventType string, e error, extra map[string]any) (BotPolicyDecision, error) {
		details := map[string]any{
			"target": target, "operation": operation, "untrusted_data": untrusted,
			"run_id": req.RunID, "task_id": req.TaskID,
		}
		for k, v := range extra {
			details[k] = v
		}
		ev, _ := s.audit(ctx, bot, eventType, actor, sourceType, triggerRef, target, BotAuditOutcomeDenied, e.Error(), details)
		decision.Reason = e.Error()
		decision.AuditEventID = ev.ID
		return decision, e
	}
	if bot.OwnerType != owner.Type || bot.OwnerID != owner.ID {
		return deny(BotAuditEventIMSendDenied, ErrBotPolicyInvalidRequest, nil)
	}
	if bot.Status != BotStatusActive {
		return deny(BotAuditEventIMSendDenied, ErrBotPolicyBotInactive, map[string]any{"bot_status": bot.Status})
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, owner); kerr != nil {
		return deny(BotAuditEventIMSendDenied, kerr, nil)
	} else if enabled {
		return deny(BotAuditEventIMSendDenied, ErrBotKillSwitchEnabled, map[string]any{"kill_switch_enabled": true})
	}
	if untrusted {
		spec := botApprovalSpec{
			Kind: BotApprovalKindIMSend, Bot: bot, Target: target, Operation: operation,
			ActionType: botIMSendApprovalActionType, ApprovalRequestID: req.ApprovalRequestID,
			TriggerRef: triggerRef, RunID: req.RunID, SourceType: sourceType,
			SubjectLabel: fmt.Sprintf(botIMSendApprovalSubjectFmt, target),
		}
		status, reqID, aerr := s.resolveBotApproval(ctx, spec)
		if aerr != nil {
			ev, _ := s.audit(ctx, bot, BotAuditEventApprovalBypass, actor, sourceType, triggerRef, target,
				BotAuditOutcomeDenied, aerr.Error(), map[string]any{
					"target": target, "operation": operation, "approval_request_id": req.ApprovalRequestID,
					"untrusted_data": true, "run_id": req.RunID, "task_id": req.TaskID,
				})
			decision.Reason = aerr.Error()
			decision.AuditEventID = ev.ID
			return decision, aerr
		}
		switch status {
		case "pending":
			decision.Status = BotPolicyStatusPendingApproval
			decision.RequiresApproval = true
			decision.ApprovalRequestID = reqID
			decision.Reason = "external content triggered an im send; owner approval required"
			ev, _ := s.audit(ctx, bot, BotAuditEventIMSendPending, actor, sourceType, triggerRef, target,
				BotAuditOutcomePending, decision.Reason, map[string]any{
					"target": target, "operation": operation, "approval_request_id": reqID,
					"untrusted_data": true, "run_id": req.RunID, "task_id": req.TaskID,
				})
			decision.AuditEventID = ev.ID
			return decision, nil
		case "denied":
			return deny(BotAuditEventApprovalBypass, ErrBotIMSendApprovalDenied, map[string]any{
				"approval_request_id": reqID,
			})
		case "approved":
			if s.botApprovalConsumed(ctx, bot, reqID) {
				return deny(BotAuditEventIMSendDenied, fmt.Errorf("%w: approval already used", ErrBotPolicyApprovalInvalid), map[string]any{
					"approval_request_id": reqID,
				})
			}
			decision.ApprovalRequestID = reqID
		}
	}
	ev, err := s.audit(ctx, bot, BotAuditEventIMSendAuthorized, actor, sourceType, triggerRef, target,
		BotAuditOutcomeAllowed, "", map[string]any{
			"target": target, "operation": operation, "untrusted_data": untrusted,
			"approval_request_id": decision.ApprovalRequestID, "run_id": req.RunID, "task_id": req.TaskID,
		})
	if err != nil {
		return decision, err
	}
	decision.Status = BotPolicyStatusAllowed
	decision.Allowed = true
	decision.AuditEventID = ev.ID
	return decision, nil
}
