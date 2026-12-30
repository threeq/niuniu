package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// botAutomationResumeContext is the persisted workflow context needed to
// continue a suspended run after its approval resolves: the original trigger
// input (for template rendering) and the suspending action node (including its
// on_approve / on_reject branches).
type botAutomationResumeContext struct {
	Trigger           TriggerBotAutomationInput `json:"trigger"`
	ActionSpec        *BotActionSpec            `json:"action_spec,omitempty"`
	ApprovalKind      string                    `json:"approval_kind,omitempty"`
	ApprovalRequestID int64                     `json:"approval_request_id,omitempty"`
}

func parseAutomationDetails(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func marshalAutomationDetails(details map[string]any) string {
	if details == nil {
		return "{}"
	}
	if b, err := json.Marshal(details); err == nil {
		return string(b)
	}
	return "{}"
}

// saveAutomationRunWaiting persists status=waiting_human with the pending
// approval request id and the resumable workflow context, and audits the
// suspension.
func (s *BotAutomationService) saveAutomationRunWaiting(
	ctx context.Context,
	auto store.BotAutomation,
	bot store.Bot,
	run store.BotAutomationRun,
	actionResult botAutomationActionResult,
	in TriggerBotAutomationInput,
	details map[string]any,
) (store.BotAutomationRun, error) {
	if actionResult.Suspension == nil {
		return store.BotAutomationRun{}, errors.New("bot automation: missing suspension")
	}
	susp := actionResult.Suspension
	if details == nil {
		details = map[string]any{}
	}
	details["approval_request_id"] = susp.ApprovalRequestID
	details["approval_kind"] = susp.ApprovalKind

	taskID := run.SessionID
	if actionResult.Task != nil {
		taskID = sql.NullInt64{Int64: actionResult.Task.ID, Valid: true}
		details["task_id"] = actionResult.Task.ID
		details["task_type"] = actionResult.Task.TaskType
		details["title"] = actionResult.Task.Title
		details["source_ref"] = actionResult.Task.SourceRef
	}

	spec := BotActionSpec{}
	if susp.ActionSpec != nil {
		spec = *susp.ActionSpec
	}
	rc := botAutomationResumeContext{
		Trigger:           in,
		ActionSpec:        &spec,
		ApprovalKind:      susp.ApprovalKind,
		ApprovalRequestID: susp.ApprovalRequestID,
	}
	resumeRaw, err := json.Marshal(rc)
	if err != nil {
		return store.BotAutomationRun{}, fmt.Errorf("bot automation: marshal resume context: %w", err)
	}
	waiting, err := s.q.UpdateBotAutomationRunWaiting(ctx, store.UpdateBotAutomationRunWaitingParams{
		Status:            BotAutomationRunWaitingHuman,
		SessionID:         taskID,
		ApprovalRequestID: sql.NullInt64{Int64: susp.ApprovalRequestID, Valid: susp.ApprovalRequestID > 0},
		ResumeContext:     string(resumeRaw),
		Details:           marshalAutomationDetails(details),
		ID:                run.ID,
	})
	if err != nil {
		return store.BotAutomationRun{}, err
	}
	s.auditRunApproval(ctx, waiting, bot, BotAuditEventAutomationApprovalRequested, BotAssetActorBot,
		BotAssetSourceAutomationFeedback, BotAuditOutcomePending, "workflow suspended awaiting approval",
		map[string]any{
			"automation_id":       auto.ID,
			"run_id":              run.ID,
			"approval_request_id": susp.ApprovalRequestID,
			"approval_kind":       susp.ApprovalKind,
			"action_type":         spec.Type,
		})
	return waiting, nil
}

// notifyConnectorApprovalCard pushes an approve/reject card for a connector
// approval request created by the policy engine. Delivery is best-effort: the
// run still waits and can be approved through the workspace UI if no IM chat is
// reachable.
func (s *BotAutomationService) notifyConnectorApprovalCard(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	spec BotActionSpec,
	reqID int64,
) {
	if s.im == nil {
		return
	}
	req, err := s.q.GetAskUserRequest(ctx, reqID)
	if err != nil {
		return
	}
	text := fmt.Sprintf("连接器 %s 的操作 %s 需要审批", spec.Connector, spec.Operation)
	var qs []event.AskUserQuestion
	if json.Unmarshal([]byte(req.QuestionsJson), &qs) == nil && len(qs) > 0 {
		if q := strings.TrimSpace(qs[0].Question); q != "" {
			text = q
		}
	}
	var buttons []imbot.Button
	if len(qs) > 0 {
		for idx, opt := range qs[0].Options {
			label := strings.TrimSpace(opt.Label)
			if label == "" {
				continue
			}
			buttons = append(buttons, imbot.Button{Label: label, Value: fmt.Sprintf("askuser:%d:%d", reqID, idx)})
		}
	}
	if len(buttons) == 0 {
		buttons = []imbot.Button{
			{Label: "批准", Value: fmt.Sprintf("askuser:%d:0", reqID)},
			{Label: "拒绝", Value: fmt.Sprintf("askuser:%d:1", reqID)},
		}
	}
	target := BotAutomationIMTarget{ChannelID: spec.ChannelID, ChatID: spec.ChatID}
	if _, serr := s.sendAutomationIM(ctx, owner, bot.ID, target, text, buttons); serr != nil {
		slog.Info("bot automation: connector approval card not delivered", "request_id", reqID, "error", serr)
	}
}

// handleAskUserResolution is the listener registered on AskUserService. It
// resumes or terminates the run suspended on the resolved request. Duplicate
// and late resolutions are ignored and audited.
func (s *BotAutomationService) handleAskUserResolution(ctx context.Context, res AskUserResolution) {
	if res.RequestID <= 0 {
		return
	}
	run, err := s.q.GetBotAutomationRunByApprovalRequestID(ctx, sql.NullInt64{Int64: res.RequestID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		slog.Warn("bot automation: lookup run by approval request failed", "request_id", res.RequestID, "error", err)
		return
	}
	s.resumeSuspendedRun(ctx, run, res)
}

func automationApprovalDecision(res AskUserResolution) string {
	switch res.Status {
	case "answered":
		if botApprovalAnswersApproved(sql.NullString{String: res.AnswersJSON, Valid: strings.TrimSpace(res.AnswersJSON) != ""}) {
			return "approved"
		}
		return "rejected"
	case "timeout":
		return "timeout"
	default:
		return "cancelled"
	}
}

// resumeSuspendedRun atomically claims a waiting run and drives it to the next
// state. The waiting_human -> running CAS makes repeated or concurrent
// resolutions idempotent.
func (s *BotAutomationService) resumeSuspendedRun(ctx context.Context, run store.BotAutomationRun, res AskUserResolution) {
	bot, _ := s.q.GetBot(ctx, run.BotID)
	if run.Status != BotAutomationRunWaitingHuman {
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalDuplicate, BotAssetActorExternal,
			"approval_resolution", BotAuditOutcomeDenied, "resolution for already-resolved run ignored",
			map[string]any{"run_id": run.ID, "approval_request_id": res.RequestID, "run_status": run.Status})
		return
	}
	claimed, err := s.q.ClaimBotAutomationRunResume(ctx, run.ID)
	if errors.Is(err, sql.ErrNoRows) {
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalDuplicate, BotAssetActorExternal,
			"approval_resolution", BotAuditOutcomeDenied, "duplicate approval resolution ignored",
			map[string]any{"run_id": run.ID, "approval_request_id": res.RequestID})
		return
	}
	if err != nil {
		slog.Warn("bot automation: claim waiting run failed", "run_id", run.ID, "error", err)
		return
	}

	auto, aerr := s.q.GetBotAutomation(ctx, claimed.AutomationID)
	if aerr != nil {
		hint := "automation unavailable while resuming approval"
		details := parseAutomationDetails(claimed.Details)
		details["error"] = aerr.Error()
		_, _ = s.finishAutomationRun(ctx, claimed, BotAutomationRunFailed, claimed.ProjectID, claimed.SessionID,
			aerr.Error(), hint, BotAutomationUsage{}, fmt.Sprintf("automation_run:%d", claimed.ID), details)
		return
	}

	decision := automationApprovalDecision(res)
	details := parseAutomationDetails(claimed.Details)
	details["approval_request_id"] = res.RequestID
	details["approval_status"] = res.Status
	details["approval_decision"] = decision
	details["approval_state"] = decision
	if res.DecisionSource != "" {
		details["approval_source"] = res.DecisionSource
	}

	var rc botAutomationResumeContext
	if strings.TrimSpace(claimed.ResumeContext) != "" {
		if uerr := json.Unmarshal([]byte(claimed.ResumeContext), &rc); uerr != nil {
			slog.Warn("bot automation: invalid resume context", "run_id", claimed.ID, "error", uerr)
		}
	}
	if rc.ActionSpec == nil {
		if parsed, perr := ParseBotActionSpec(auto.ActionSpec); perr == nil {
			rc.ActionSpec = &parsed
		}
	}
	if rc.ApprovalKind == "" {
		if v, ok := details["approval_kind"].(string); ok {
			rc.ApprovalKind = v
		}
	}
	if rc.Trigger.TriggerType == "" {
		rc.Trigger = TriggerBotAutomationInput{
			TriggerType:    claimed.TriggerType,
			TriggerRef:     claimed.TriggerRef,
			IdempotencyKey: claimed.IdempotencyKey,
			EventSourceRef: claimed.SourceRef,
		}
	}

	s.auditApprovalResolution(ctx, claimed, auto, bot, res, decision, details)

	owner := OwnerRef{Type: claimed.OwnerType, ID: claimed.OwnerID}
	projectID := int64(0)
	if claimed.ProjectID.Valid {
		projectID = claimed.ProjectID.Int64
	}

	var result botAutomationActionResult
	var execErr error
	switch decision {
	case "approved":
		switch rc.ApprovalKind {
		case botAutomationApprovalKindConnector:
			if rc.ActionSpec == nil {
				execErr = fmt.Errorf("%w: resume context missing connector action spec", ErrBotAutomationInvalidAction)
			} else {
				result, execErr = s.executeActionWithChain(ctx, auto, owner, bot, projectID, claimed,
					*rc.ActionSpec, rc.Trigger, res.RequestID)
			}
		case botAutomationApprovalKindIMSend:
			if rc.ActionSpec == nil {
				execErr = fmt.Errorf("%w: resume context missing im send action spec", ErrBotAutomationInvalidAction)
			} else {
				result, execErr = s.executeActionWithChain(ctx, auto, owner, bot, projectID, claimed,
					*rc.ActionSpec, rc.Trigger, res.RequestID)
			}
		default:
			if rc.ActionSpec != nil && rc.ActionSpec.OnApprove != nil {
				result, execErr = s.executeActionWithChain(ctx, auto, owner, bot, projectID, claimed,
					*rc.ActionSpec.OnApprove, rc.Trigger, 0)
			}
		}
	case "rejected":
		if rc.ActionSpec != nil && rc.ActionSpec.OnReject != nil {
			result, execErr = s.executeActionWithChain(ctx, auto, owner, bot, projectID, claimed,
				*rc.ActionSpec.OnReject, rc.Trigger, 0)
		} else {
			s.terminateSuspendedRun(ctx, auto, claimed, "approval rejected", decision, details)
			return
		}
	default:
		hint := "approval timed out"
		if decision == "cancelled" {
			hint = "approval cancelled"
		}
		s.terminateSuspendedRun(ctx, auto, claimed, hint, decision, details)
		return
	}

	if execErr != nil {
		s.finishSuspendedRunActionError(ctx, auto, claimed, execErr, details)
		return
	}
	merged := mergeAutomationDetails(details, result.Details)
	if result.Suspension != nil {
		if _, werr := s.saveAutomationRunWaiting(ctx, auto, bot, claimed, result, rc.Trigger, merged); werr != nil {
			slog.Warn("bot automation: re-suspend run failed", "run_id", claimed.ID, "error", werr)
			s.finishSuspendedRunActionError(ctx, auto, claimed, werr, merged)
		}
		return
	}

	taskID := claimed.SessionID
	if result.Task != nil {
		taskID = sql.NullInt64{Int64: result.Task.ID, Valid: true}
		merged["task_id"] = result.Task.ID
		merged["task_type"] = result.Task.TaskType
		merged["title"] = result.Task.Title
		merged["source_ref"] = result.Task.SourceRef
	}
	finished, ferr := s.finishAutomationRun(ctx, claimed, BotAutomationRunSuccess, claimed.ProjectID, taskID,
		"", "", BotAutomationUsage{}, fmt.Sprintf("automation_run:%d", claimed.ID), merged)
	if ferr != nil {
		slog.Warn("bot automation: finish resumed run failed", "run_id", claimed.ID, "error", ferr)
		return
	}
	if finished.Status == BotAutomationRunSuccess {
		slog.Info("bot automation: resumed run completed", "run_id", claimed.ID, "decision", decision)
	}
}

func (s *BotAutomationService) auditRunApproval(
	ctx context.Context,
	run store.BotAutomationRun,
	bot store.Bot,
	eventType, actor, sourceType, outcome, reason string,
	details map[string]any,
) {
	if bot.ID == 0 {
		loaded, err := s.q.GetBot(ctx, run.BotID)
		if err != nil {
			return
		}
		bot = loaded
	}
	if details == nil {
		details = map[string]any{}
	}
	if _, ok := details["run_id"]; !ok {
		details["run_id"] = run.ID
	}
	if _, ok := details["automation_id"]; !ok {
		details["automation_id"] = run.AutomationID
	}
	reqID := int64(0)
	if run.ApprovalRequestID.Valid {
		reqID = run.ApprovalRequestID.Int64
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, eventType, actor, sourceType,
		fmt.Sprintf("automation_run:%d", run.ID), nil, "automation_approval",
		fmt.Sprintf("request:%d", reqID), 0, outcome, reason, details)
}

func (s *BotAutomationService) auditApprovalResolution(
	ctx context.Context,
	run store.BotAutomationRun,
	auto store.BotAutomation,
	bot store.Bot,
	res AskUserResolution,
	decision string,
	details map[string]any,
) {
	auditDetails := map[string]any{
		"automation_id":       auto.ID,
		"run_id":              run.ID,
		"approval_request_id": res.RequestID,
		"approval_kind":       details["approval_kind"],
		"approval_decision":   decision,
		"approval_status":     res.Status,
		"decision_source":     res.DecisionSource,
	}
	switch decision {
	case "approved":
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalDecided, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, BotAuditOutcomeAllowed, "approval approved", auditDetails)
	case "rejected":
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalDecided, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, BotAuditOutcomeDenied, "approval rejected", auditDetails)
	case "timeout":
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalTimeout, BotAssetActorSystem,
			"approval_timer", BotAuditOutcomeDenied, "approval timed out", auditDetails)
	default:
		source := res.DecisionSource
		if source == "" {
			source = "system"
		}
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalCancelled, BotAssetActorSystem,
			source, BotAuditOutcomeDenied, "approval cancelled", auditDetails)
	}
}

func (s *BotAutomationService) terminateSuspendedRun(
	ctx context.Context,
	auto store.BotAutomation,
	run store.BotAutomationRun,
	hint string,
	decision string,
	details map[string]any,
) store.BotAutomationRun {
	if details == nil {
		details = map[string]any{}
	}
	details["approval_decision"] = decision
	details["hint"] = hint
	finished, err := s.finishAutomationRun(ctx, run, BotAutomationRunBlocked, run.ProjectID, run.SessionID,
		"", hint, BotAutomationUsage{}, fmt.Sprintf("automation_run:%d", run.ID), details)
	if err != nil {
		slog.Warn("bot automation: terminate suspended run failed", "run_id", run.ID, "error", err)
		return run
	}
	s.publishBlockedEvent(auto, finished, hint)
	return finished
}

func (s *BotAutomationService) finishSuspendedRunActionError(
	ctx context.Context,
	auto store.BotAutomation,
	run store.BotAutomationRun,
	execErr error,
	details map[string]any,
) {
	status := BotAutomationRunFailed
	hint := ""
	if errors.Is(execErr, ErrBotAutomationCapabilityDenied) || errors.Is(execErr, ErrBotPolicyApprovalInvalid) {
		status = BotAutomationRunBlocked
		hint = execErr.Error()
		details["hint"] = hint
	}
	details["error"] = execErr.Error()
	finished, err := s.finishAutomationRun(ctx, run, status, run.ProjectID, run.SessionID,
		execErr.Error(), hint, BotAutomationUsage{}, fmt.Sprintf("automation_run:%d", run.ID), details)
	if err != nil {
		slog.Warn("bot automation: finish resumed run error failed", "run_id", run.ID, "error", err)
		return
	}
	if status == BotAutomationRunBlocked {
		s.publishBlockedEvent(auto, finished, hint)
	}
}

// SweepApprovals expires overdue pending approvals and reconciles every
// waiting_human run with the persisted ask-user request. Safe to call
// repeatedly: the per-run claim CAS keeps resume single-shot.
func (s *BotAutomationService) SweepApprovals(ctx context.Context) error {
	if s.approvals != nil {
		if _, err := s.approvals.ExpirePendingRequests(ctx, s.now()); err != nil {
			return err
		}
	}
	runs, err := s.q.ListBotAutomationRunsByStatus(ctx, store.ListBotAutomationRunsByStatusParams{
		Status: BotAutomationRunWaitingHuman,
		Limit:  200,
	})
	if err != nil {
		return err
	}
	for _, run := range runs {
		if !run.ApprovalRequestID.Valid || run.ApprovalRequestID.Int64 <= 0 {
			s.resumeSuspendedRun(ctx, run, AskUserResolution{Status: "cancelled", DecisionSource: "missing_request"})
			continue
		}
		req, rerr := s.q.GetAskUserRequest(ctx, run.ApprovalRequestID.Int64)
		if errors.Is(rerr, sql.ErrNoRows) {
			s.resumeSuspendedRun(ctx, run, AskUserResolution{
				RequestID: run.ApprovalRequestID.Int64, Status: "cancelled", DecisionSource: "missing_request",
			})
			continue
		}
		if rerr != nil {
			slog.Warn("bot automation: load approval request failed", "run_id", run.ID, "error", rerr)
			continue
		}
		if req.Status == "pending" {
			continue
		}
		s.resumeSuspendedRun(ctx, run, resolutionFromRequest(req, req.Status,
			req.DecisionSource.String, req.AnswersJson.String, req.DecidedBy.Int64))
	}
	return nil
}

// AuditDuplicateBotApprovalCallback records a repeated IM callback tap for an
// approval request. It resolves the Bot from the suspended/finished automation
// run (when one exists) or from the request metadata, and never mutates state.
func AuditDuplicateBotApprovalCallback(ctx context.Context, q *store.Queries, req store.AgentAskUserRequest, sourceRef string) {
	if q == nil || req.ID <= 0 {
		return
	}
	if fresh, ferr := q.GetAskUserRequest(ctx, req.ID); ferr == nil {
		req = fresh
	}
	run, err := q.GetBotAutomationRunByApprovalRequestID(ctx, sql.NullInt64{Int64: req.ID, Valid: true})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	botID := int64(0)
	runID := int64(0)
	if err == nil {
		botID = run.BotID
		runID = run.ID
	}
	if botID == 0 {
		var meta map[string]any
		if json.Unmarshal([]byte(req.MetadataJson), &meta) == nil {
			if v, ok := meta["bot_id"].(float64); ok {
				botID = int64(v)
			}
		}
	}
	if botID == 0 {
		return
	}
	bot, berr := q.GetBot(ctx, botID)
	if berr != nil {
		return
	}
	details := map[string]any{
		"request_id": req.ID,
		"kind":       req.Kind,
		"status":     req.Status,
	}
	if runID > 0 {
		details["run_id"] = runID
	}
	_, _ = appendBotAuditEvent(ctx, q, bot, BotAuditEventAutomationApprovalDuplicate, BotAssetActorExternal,
		BotAssetSourceExternalIM, sourceRef, nil, "automation_approval",
		fmt.Sprintf("request:%d", req.ID), 0, BotAuditOutcomeDenied,
		"duplicate approval callback ignored", details)
}
