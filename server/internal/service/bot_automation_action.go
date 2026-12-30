package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Action-layer sentinel errors. Capability denials are recorded as blocked runs
// (not generic failures) so a permission problem is distinguishable from an
// execution error.
var (
	ErrBotAutomationCapabilityDenied     = errors.New("bot automation capability is not allowed")
	ErrBotAutomationNoIMTarget           = errors.New("no IM target available for bot automation")
	ErrBotAutomationIMUnavailable        = errors.New("IM service unavailable for bot automation")
	ErrBotAutomationMainChatUnavailable  = errors.New("bot main conversation unavailable for automation")
	ErrBotAutomationApprovalUnavailable  = errors.New("approval service unavailable for bot automation")
	ErrBotAutomationSkillNotFound        = errors.New("bot skill not found or inactive")
	ErrBotAutomationConnectorUnavailable = errors.New("connector service unavailable for bot automation")
	ErrBotAutomationAssetsUnavailable    = errors.New("bot asset service unavailable for automation")
	ErrBotAutomationApprovalPending      = errors.New("bot automation action requires approval before it can run")
	ErrBotAutomationDelivererUnavailable = errors.New("agent deliverer unavailable for bot automation task")
)

// BotAutomationIMTarget narrows an IM delivery to a channel and/or chat. Zero
// values mean "all active chats of the automation owner".
type BotAutomationIMTarget struct {
	ChannelID int64 `json:"channel_id,omitempty"`
	ChatID    int64 `json:"chat_id,omitempty"`
}

// BotAutomationIMDeliverer pushes a notification or approval card over the
// existing IM channel infrastructure. *IMBotService satisfies it.
type BotAutomationIMDeliverer interface {
	SendBotAutomationIM(ctx context.Context, owner OwnerRef, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error)
}

// botAutomationIMBotDeliverer is an optional capability of a deliverer that
// also knows how to route to a Bot's chat bindings (Phase 4).
type botAutomationIMBotDeliverer interface {
	SendBotAutomationIMForBot(ctx context.Context, owner OwnerRef, botID int64, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error)
}

func (s *BotAutomationService) sendAutomationIM(ctx context.Context, owner OwnerRef, botID int64, target BotAutomationIMTarget, text string, buttons []imbot.Button) (int, error) {
	if bd, ok := s.im.(botAutomationIMBotDeliverer); ok && botID > 0 {
		return bd.SendBotAutomationIMForBot(ctx, owner, botID, target, text, buttons)
	}
	return s.im.SendBotAutomationIM(ctx, owner, target, text, buttons)
}

// botAutomationIMBotMessageSender is the extended binding-aware proactive send
// capability implemented by *IMBotService (target selection, policy gate,
// rate limit, idempotency, audit). Fakes without it fall back to the legacy
// deliverer interface.
type botAutomationIMBotMessageSender interface {
	SendBotAutomationIMMessage(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput) (BotIMSendResult, error)
}

type botAutomationIMBindingButtonSender interface {
	SendBotIMMessageWithButtons(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput, text string, buttons []imbot.Button) (BotIMSendResult, error)
}

// botAutomationApprovalKindIMSend marks a run suspended because an external
// content triggered automation tried to send an IM message without approval.
const botAutomationApprovalKindIMSend = "im_send"

func botAutomationIMTargetKey(spec BotActionSpec) string {
	switch spec.Target {
	case BotIMSendTargetOrigin:
		return BotIMSendTargetOrigin
	case BotIMSendTargetBinding:
		return fmt.Sprintf("binding:%d", spec.BindingID)
	case BotIMSendTargetNotify, BotIMSendTargetPurpose:
		purpose := spec.Purpose
		if purpose == "" {
			purpose = BotChatBindingPurposeNotify
		}
		return fmt.Sprintf("purpose:%s", purpose)
	}
	if spec.BindingID > 0 {
		return fmt.Sprintf("binding:%d", spec.BindingID)
	}
	if spec.Purpose != "" {
		return fmt.Sprintf("purpose:%s", spec.Purpose)
	}
	return fmt.Sprintf("legacy:%d:%d", spec.ChannelID, spec.ChatID)
}

func botAutomationUsesBindingTarget(spec BotActionSpec) bool {
	return spec.Target != "" || spec.BindingID > 0 || spec.Purpose != ""
}

// BotAutomationConnectorInvocation is one authorized Bot connector call.
type BotAutomationConnectorInvocation struct {
	Owner          OwnerRef
	BotID          int64
	ProjectID      int64
	Connector      string
	Operation      string
	Input          map[string]any
	IdempotencyKey string
}

// BotAutomationConnectorResult carries the connector result surfaced in the
// automation run details. Usage (when reported by the connector, or embedded
// in Details/Output) is billed to the automation run.
type BotAutomationConnectorResult struct {
	Output  any                 `json:"output,omitempty"`
	Details map[string]any      `json:"details,omitempty"`
	Usage   *BotAutomationUsage `json:"usage,omitempty"`
}

// BotAutomationConnectorInvoker executes an allowed Connector operation.
// *ExternalProxyConnectorInvoker satisfies it.
type BotAutomationConnectorInvoker interface {
	InvokeBotConnector(ctx context.Context, in BotAutomationConnectorInvocation) (BotAutomationConnectorResult, error)
}

// ExternalProxyConnectorInvoker dispatches Bot connector actions to the
// existing ExternalProxyService so credential resolution, write gating, egress
// audit and SSRF protection all apply unchanged.
type ExternalProxyConnectorInvoker struct {
	Proxy *ExternalProxyService
}

const maxAutomationConnectorOutputBytes = 4 * 1024

func (i *ExternalProxyConnectorInvoker) InvokeBotConnector(ctx context.Context, in BotAutomationConnectorInvocation) (BotAutomationConnectorResult, error) {
	if i == nil || i.Proxy == nil {
		return BotAutomationConnectorResult{}, ErrBotAutomationConnectorUnavailable
	}
	userID := int64(0)
	if in.Owner.Type == "user" {
		userID = in.Owner.ID
	}
	out, err := i.Proxy.Call(ctx, ProxyInput{
		UserID:      userID,
		OwnerType:   in.Owner.Type,
		OwnerID:     in.Owner.ID,
		Provider:    in.Connector,
		Operation:   in.Operation,
		Params:      in.Input,
		WorkspaceID: 0,
	})
	if err != nil {
		return BotAutomationConnectorResult{}, err
	}
	details := map[string]any{
		"connector":   in.Connector,
		"operation":   in.Operation,
		"http_status": out.Status,
	}
	output := string(out.Body)
	if len(output) > maxAutomationConnectorOutputBytes {
		output = output[:maxAutomationConnectorOutputBytes]
	}
	if output != "" {
		details["output"] = output
	}
	usage := usageFromAny(out.Body)
	if usage.CostUSD == 0 {
		for _, k := range []string{"cost_usd", "actual_cost_usd", "total_cost_usd", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "usage", "tokens"} {
			if v, ok := details[k]; ok {
				usage = mergeUsage(usage, usageFromAny(map[string]any{k: v}))
			}
		}
	}
	var usagePtr *BotAutomationUsage
	if !usage.isZero() {
		u := usage
		usagePtr = &u
	}
	return BotAutomationConnectorResult{Output: json.RawMessage(out.Body), Details: details, Usage: usagePtr}, nil
}

const (
	botAutomationApprovalKindIM        = "im_approval"
	botAutomationApprovalKindConnector = "connector"

	BotApprovalKindAutomation = "bot_automation_approval"
)

// botAutomationSuspension means the workflow node must pause until an approval
// request is resolved. ActionSpec is the suspending node (including its
// on_approve / on_reject branches) snapshotted into resume_context.
type botAutomationSuspension struct {
	ApprovalRequestID int64
	ApprovalKind      string
	Details           map[string]any
	ActionSpec        *BotActionSpec
}

type botAutomationActionResult struct {
	Task        *store.BotTask
	Details     map[string]any
	Waiting     bool
	WorkflowRun *store.BotWorkflowRun
	Suspension  *botAutomationSuspension
	Usage       BotAutomationUsage
}

func mergeAutomationDetails(base, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// executeActionWithChain runs one action, following on_approve after a
// successful node, until the workflow finishes or suspends on an approval.
func (s *BotAutomationService) executeActionWithChain(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
	approvalRequestID int64,
) (botAutomationActionResult, error) {
	aggregated := botAutomationActionResult{}
	current := &spec
	currentApprovalID := approvalRequestID
	for current != nil {
		res, err := s.executeAutomationAction(ctx, auto, owner, bot, projectID, run, *current, in, currentApprovalID)
		if err != nil {
			if aggregated.Task == nil {
				aggregated.Task = res.Task
			}
			aggregated.Details = mergeAutomationDetails(aggregated.Details, res.Details)
			return aggregated, err
		}
		if res.Task != nil {
			aggregated.Task = res.Task
		}
		if res.Waiting {
			aggregated.Waiting = true
		}
		if res.WorkflowRun != nil {
			aggregated.WorkflowRun = res.WorkflowRun
		}
		if res.Usage.CostUSD != 0 || res.Usage.totalTokens() > 0 {
			aggregated.Usage = res.Usage
		}
		aggregated.Details = mergeAutomationDetails(aggregated.Details, res.Details)
		if res.Suspension != nil {
			cp := *current
			res.Suspension.ActionSpec = &cp
			res.Details = mergeAutomationDetails(aggregated.Details, res.Suspension.Details)
			res.Suspension.Details = res.Details
			res.Task = aggregated.Task
			return res, nil
		}
		current = current.OnApprove
		currentApprovalID = 0
	}
	return aggregated, nil
}

func (s *BotAutomationService) executeAutomationAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
	approvalRequestID int64,
) (botAutomationActionResult, error) {
	switch spec.Type {
	case BotAutomationActionCreateTask:
		task, details, err := s.executeCreateTaskAction(ctx, auto, owner, bot, projectID, run, spec, in)
		return botAutomationActionResult{Task: task, Details: details}, err
	case BotAutomationActionSendMainMessage:
		return s.executeSendMainMessageAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionSendIMMessage, BotAutomationActionSendIMNotification:
		return s.executeSendIMNotificationAction(ctx, auto, owner, bot, projectID, run, spec, in, approvalRequestID)
	case BotAutomationActionSendIMApproval:
		return s.executeSendIMApprovalAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionCallSkill:
		return s.executeCallSkillAction(ctx, auto, owner, bot, run, spec, in)
	case BotAutomationActionCallSOP:
		return s.executeCallSOPAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionCallConnector:
		return s.executeCallConnectorAction(ctx, auto, owner, bot, projectID, run, spec, in, approvalRequestID)
	case BotAutomationActionUpdateOpsDraft:
		return s.executeUpdateOpsDraftAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionWorkflow:
		return s.executeWorkflowAction(ctx, auto, owner, bot, projectID, run, spec, in)
	default:
		return botAutomationActionResult{}, fmt.Errorf("%w: unsupported action type %q", ErrBotAutomationInvalidAction, spec.Type)
	}
}

// renderAutomationPromptTemplate resolves and renders an optional
// prompt_template asset referenced by an automation action spec. Supported
// placeholders cover automation/event/trigger/payload/input plus bot and
// project context.
func (s *BotAutomationService) renderAutomationPromptTemplate(
	ctx context.Context,
	auto store.BotAutomation,
	bot store.Bot,
	projectID int64,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
	extraVars map[string]string,
) (string, *store.BotAsset, error) {
	if strings.TrimSpace(spec.PromptTemplateKey) == "" {
		return "", nil, nil
	}
	asset, err := resolveBotPromptTemplate(ctx, s.q, bot, spec.PromptTemplateKey, projectID)
	if err != nil {
		return "", nil, err
	}
	vars := s.renderAutomationVars(ctx, auto, bot, projectID, in, spec.Input, extraVars)
	rendered := strings.TrimSpace(renderBotRuntimeTemplate(asset.Content, vars))
	if rendered == "" {
		return "", &asset, ErrBotPromptTemplateInvalid
	}
	return rendered, &asset, nil
}

func (s *BotAutomationService) renderAutomationVars(
	ctx context.Context,
	auto store.BotAutomation,
	bot store.Bot,
	projectID int64,
	in TriggerBotAutomationInput,
	input map[string]any,
	extra map[string]string,
) map[string]string {
	vars := botAutomationTemplateVars(auto, in, input)
	vars["bot.id"] = fmt.Sprintf("%d", bot.ID)
	vars["bot.name"] = strings.TrimSpace(bot.Name)
	if projectID > 0 {
		vars["project.id"] = fmt.Sprintf("%d", projectID)
		if p, err := s.q.GetProject(ctx, projectID); err == nil {
			vars["project.name"] = p.Name
		}
	}
	for k, v := range extra {
		vars[k] = v
	}
	return vars
}

// applyAutomationTemplateField renders a spec field with the optional rendered
// prompt template: {{template}} is substituted; an empty field falls back to
// the whole rendered template.
func applyAutomationTemplateField(field, template string) string {
	field = strings.TrimSpace(field)
	if template == "" {
		return field
	}
	if strings.Contains(field, "{{template}}") {
		return strings.TrimSpace(strings.ReplaceAll(field, "{{template}}", template))
	}
	if field == "" {
		return template
	}
	return field
}

func templateDetailFields(tmpl *store.BotAsset) map[string]any {
	if tmpl == nil {
		return nil
	}
	return map[string]any{
		"prompt_template_key":     tmpl.Key,
		"prompt_template_version": tmpl.CurrentVersion,
	}
}

func automationTriggerProvenance(run store.BotAutomationRun, in TriggerBotAutomationInput) (string, string) {
	sourceType := BotAssetSourceFromAutomationTrigger(in.TriggerType, in.EventKind)
	ref := strings.TrimSpace(in.EventSourceRef)
	if ref == "" {
		ref = strings.TrimSpace(in.TriggerRef)
	}
	if ref == "" {
		ref = fmt.Sprintf("automation_run:%d", run.ID)
	}
	return sourceType, ref
}

func (s *BotAutomationService) deliverToMainConversation(ctx context.Context, owner OwnerRef, botID int64, message, sourceType, sourceRef string) (int64, bool, int64, error) {
	if s.bots == nil || s.mainChat == nil {
		return 0, false, 0, ErrBotAutomationMainChatUnavailable
	}
	_, ws, err := s.bots.OpenMainWorkspace(ctx, owner, botID)
	if err != nil {
		return 0, false, 0, err
	}
	queued, queueID, err := s.mainChat.Deliver(ctx, ws.ID, ws.Path, message, "")
	if err != nil {
		return 0, false, 0, err
	}
	if rerr := recordBotWorkspaceProvenance(ctx, s.db, ws.ID, sourceType, sourceRef); rerr != nil {
		slog.Warn("bot automation: record main workspace provenance failed", "workspace_id", ws.ID, "error", rerr)
	}
	MarkWorkspaceInputSource(ws.ID, WorkspaceInputSourceAutomation)
	return ws.ID, queued, queueID, nil
}

func (s *BotAutomationService) executeSendMainMessageAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	templateText, tmplAsset, terr := s.renderAutomationPromptTemplate(ctx, auto, bot, projectID, spec, in, nil)
	if terr != nil {
		return botAutomationActionResult{}, terr
	}
	message := renderBotAutomationTemplate(spec.Message, auto, in, nil)
	message = applyAutomationTemplateField(message, templateText)
	if strings.TrimSpace(message) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: rendered message is empty", ErrBotAutomationInvalidAction)
	}
	sourceType, sourceRef := automationTriggerProvenance(run, in)
	wsID, queued, queueID, err := s.deliverToMainConversation(ctx, owner, bot.ID, message, sourceType, sourceRef)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"main_workspace_id": wsID,
		"queued":            queued,
		"message_bytes":     len(message),
		"message_preview":   truncateAutomationText(message, 2000),
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
	if queueID > 0 {
		details["queue_id"] = queueID
	}
	return botAutomationActionResult{Details: details}, nil
}

func (s *BotAutomationService) executeSendIMNotificationAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
	approvalRequestID int64,
) (botAutomationActionResult, error) {
	if s.im == nil {
		return botAutomationActionResult{}, ErrBotAutomationIMUnavailable
	}
	templateText, tmplAsset, terr := s.renderAutomationPromptTemplate(ctx, auto, bot, projectID, spec, in, nil)
	if terr != nil {
		return botAutomationActionResult{}, terr
	}
	text := renderBotAutomationTemplate(spec.Message, auto, in, nil)
	text = applyAutomationTemplateField(text, templateText)
	if strings.TrimSpace(text) == "" {
		text = renderBotAutomationTemplate(spec.Title, auto, in, nil)
	}
	if strings.TrimSpace(text) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: rendered message is empty", ErrBotAutomationInvalidAction)
	}
	sourceType, sourceRef := automationTriggerProvenance(run, in)
	details := map[string]any{
		"source_type":   sourceType,
		"target":        botAutomationIMTargetKey(spec),
		"message_bytes": len(text),
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
	if sender, ok := s.im.(botAutomationIMBotMessageSender); ok {
		originWSID := int64(0)
		if bot.MainWorkspaceID.Valid {
			originWSID = bot.MainWorkspaceID.Int64
		}
		if run.SessionID.Valid {
			if task, terr := s.q.GetBotTask(ctx, run.SessionID.Int64); terr == nil && task.WorkspaceID.Valid {
				originWSID = task.WorkspaceID.Int64
			}
		}
		res, err := sender.SendBotAutomationIMMessage(ctx, owner, bot.ID, BotIMSendInput{
			WorkspaceID: originWSID,
			Content:     text, Target: spec.Target, BindingID: spec.BindingID, Purpose: spec.Purpose,
			ChannelID: spec.ChannelID, ChatID: spec.ChatID,
			ThreadID: spec.ThreadID, ReplyToMessageID: spec.ReplyToMessageID,
			IdempotencyKey: run.IdempotencyKey,
			SourceType:     sourceType, TriggerRef: sourceRef, RunID: run.ID,
			ApprovalRequestID: approvalRequestID, Actor: BotAssetActorBot,
		})
		if err != nil {
			if errors.Is(err, ErrBotIMSendNoTarget) || errors.Is(err, ErrBotChatBindingNoTarget) || errors.Is(err, ErrBotAutomationNoIMTarget) {
				return botAutomationActionResult{Details: details}, ErrBotAutomationNoIMTarget
			}
			if isBotIMSendPermissionError(err) {
				s.recordAutomationCapabilityDenied(ctx, bot, run, "im_send", botAutomationIMTargetKey(spec), err.Error())
				return botAutomationActionResult{Details: details}, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, err.Error())
			}
			return botAutomationActionResult{Details: details}, err
		}
		if res.Status == BotIMSendStatusPendingApproval {
			details["approval_request_id"] = res.ApprovalRequestID
			details["approval_kind"] = botAutomationApprovalKindIMSend
			details["approval_state"] = BotPolicyStatusPendingApproval
			details["untrusted_data"] = true
			details["binding_ids"] = res.BindingIDs
			if res.AuditEventID > 0 {
				details["policy_audit_event_id"] = res.AuditEventID
			}
			return botAutomationActionResult{
				Details: details,
				Suspension: &botAutomationSuspension{
					ApprovalRequestID: res.ApprovalRequestID,
					ApprovalKind:      botAutomationApprovalKindIMSend,
					Details:           details,
				},
			}, nil
		}
		details["sent"] = res.Sent
		details["failed"] = res.Failed
		details["binding_ids"] = res.BindingIDs
		details["targets"] = res.Targets
		details["message_bytes"] = res.MessageBytes
		if res.UntrustedData {
			details["untrusted_data"] = true
		}
		if res.Deduplicated {
			details["deduplicated"] = true
		}
		if res.AuditEventID > 0 {
			details["audit_event_id"] = res.AuditEventID
		}
		return botAutomationActionResult{Details: details}, nil
	}
	if botAutomationUsesBindingTarget(spec) {
		return botAutomationActionResult{Details: details}, ErrBotAutomationIMUnavailable
	}
	// Legacy deliverer fallback (fakes / pre-binding targets).
	target := BotAutomationIMTarget{ChannelID: spec.ChannelID, ChatID: spec.ChatID}
	sent, err := s.sendAutomationIM(ctx, owner, auto.BotID, target, text, nil)
	if err != nil {
		return botAutomationActionResult{Details: details}, err
	}
	details["channel_id"] = target.ChannelID
	details["chat_id"] = target.ChatID
	details["sent"] = sent
	details["message_bytes"] = len(text)
	return botAutomationActionResult{Details: details}, nil
}

func (s *BotAutomationService) executeSendIMApprovalAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	if s.im == nil {
		return botAutomationActionResult{}, ErrBotAutomationIMUnavailable
	}
	if s.approvals == nil || s.bots == nil {
		return botAutomationActionResult{}, ErrBotAutomationApprovalUnavailable
	}
	templateText, tmplAsset, terr := s.renderAutomationPromptTemplate(ctx, auto, bot, projectID, spec, in, nil)
	if terr != nil {
		return botAutomationActionResult{}, terr
	}
	_, mainWS, err := s.bots.OpenMainWorkspace(ctx, owner, bot.ID)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	message := renderBotAutomationTemplate(spec.Message, auto, in, nil)
	message = applyAutomationTemplateField(message, templateText)
	if strings.TrimSpace(message) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: rendered message is empty", ErrBotAutomationInvalidAction)
	}
	header := renderBotAutomationTemplate(spec.Title, auto, in, nil)
	if header == "" {
		header = "审批"
	}
	questions := []event.AskUserQuestion{{
		Header:   header,
		Question: message,
		Options: []event.AskUserQuestionOption{
			{Label: "批准"},
			{Label: "拒绝"},
		},
	}}
	metadata := map[string]any{
		"automation_id":     auto.ID,
		"automation_run_id": run.ID,
		"bot_id":            bot.ID,
	}
	reqID, err := s.approvals.CreatePendingRequest(ctx, mainWS.ID, owner.Type, owner.ID,
		fmt.Sprintf("automation_run:%d", run.ID), BotApprovalKindAutomation, metadata, questions)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	buttons := []imbot.Button{
		{Label: "批准", Value: fmt.Sprintf("askuser:%d:0", reqID)},
		{Label: "拒绝", Value: fmt.Sprintf("askuser:%d:1", reqID)},
	}
	sourceType, sourceRef := automationTriggerProvenance(run, in)
	useBindingDelivery := botAutomationUsesBindingTarget(spec) || (spec.ChannelID == 0 && spec.ChatID == 0)
	details := map[string]any{
		"approval_request_id": reqID,
		"approval_kind":       botAutomationApprovalKindIM,
		"main_workspace_id":   mainWS.ID,
		"target":              botAutomationIMTargetKey(spec),
		"message_bytes":       len(message),
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
	var sent int
	var sendErr error
	if btnSender, ok := s.im.(botAutomationIMBindingButtonSender); ok && useBindingDelivery {
		originWSID := mainWS.ID
		if run.SessionID.Valid {
			if task, terr := s.q.GetBotTask(ctx, run.SessionID.Int64); terr == nil && task.WorkspaceID.Valid {
				originWSID = task.WorkspaceID.Int64
			}
		}
		res, derr := btnSender.SendBotIMMessageWithButtons(ctx, owner, bot.ID, BotIMSendInput{
			WorkspaceID: originWSID,
			Target:      spec.Target, BindingID: spec.BindingID, Purpose: spec.Purpose,
			ThreadID: spec.ThreadID, ReplyToMessageID: spec.ReplyToMessageID,
			SourceType: sourceType, TriggerRef: sourceRef, RunID: run.ID, Actor: BotAssetActorBot,
		}, message, buttons)
		sent = res.Sent
		sendErr = derr
		details["binding_ids"] = res.BindingIDs
		details["targets"] = res.Targets
		if res.AuditEventID > 0 {
			details["audit_event_id"] = res.AuditEventID
		}
	} else if !botAutomationUsesBindingTarget(spec) || spec.ChannelID > 0 || spec.ChatID > 0 {
		target := BotAutomationIMTarget{ChannelID: spec.ChannelID, ChatID: spec.ChatID}
		sent, sendErr = s.sendAutomationIM(ctx, owner, bot.ID, target, message, buttons)
		details["channel_id"] = target.ChannelID
		details["chat_id"] = target.ChatID
	} else {
		sendErr = ErrBotAutomationIMUnavailable
	}
	if sendErr != nil || sent == 0 {
		if sendErr == nil {
			sendErr = ErrBotAutomationNoIMTarget
		}
		// Never cancel the approval request or fail the run here: keep the run
		// waiting_human with its resume context so the owner can still answer via
		// the UI (or the request can time out) without losing workflow state.
		details["delivery_failed"] = true
		details["delivery_error"] = sendErr.Error()
		details["sent"] = sent
		s.auditRunApproval(ctx, run, bot, BotAuditEventAutomationApprovalDeliveryFailed, BotAssetActorSystem,
			"im_delivery", BotAuditOutcomeDenied, "approval card delivery failed",
			map[string]any{
				"automation_id": auto.ID, "run_id": run.ID, "approval_request_id": reqID,
				"target": botAutomationIMTargetKey(spec), "error": sendErr.Error(), "sent": sent,
			})
		return botAutomationActionResult{
			Details: details,
			Suspension: &botAutomationSuspension{
				ApprovalRequestID: reqID,
				ApprovalKind:      botAutomationApprovalKindIM,
				Details:           details,
			},
		}, nil
	}
	details["sent"] = sent
	details["message_bytes"] = len(message)
	return botAutomationActionResult{
		Details: details,
		Suspension: &botAutomationSuspension{
			ApprovalRequestID: reqID,
			ApprovalKind:      botAutomationApprovalKindIM,
			Details:           details,
		},
	}, nil
}

// executeCallSOPAction resolves an active SOP asset (bot-scoped or matching
// project), renders its body with the automation trigger variables and delivers
// it to the Bot main conversation as executable instructions.
func (s *BotAutomationService) executeCallSOPAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	sourceType, sourceRef := automationTriggerProvenance(run, in)
	sop, err := resolveBotSOP(ctx, s.q, bot, spec.SOPKey, projectID)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	rendered := renderBotRuntimeTemplate(sop.Content, s.renderAutomationVars(ctx, auto, bot, projectID, in, spec.Input, nil))
	if strings.TrimSpace(rendered) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: SOP %q has empty content", ErrBotAutomationInvalidAction, spec.SOPKey)
	}
	wsID, queued, queueID, err := s.deliverToMainConversation(ctx, owner, bot.ID, rendered, sourceType, sourceRef)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"sop_key":           sop.Key,
		"sop_asset_id":      sop.ID,
		"sop_version":       sop.CurrentVersion,
		"main_workspace_id": wsID,
		"queued":            queued,
		"message_bytes":     len(rendered),
	}
	if queueID > 0 {
		details["queue_id"] = queueID
	}
	return botAutomationActionResult{Details: details}, nil
}

func (s *BotAutomationService) executeCallConnectorAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
	approvalRequestID int64,
) (botAutomationActionResult, error) {
	sourceType, _ := automationTriggerProvenance(run, in)
	if s.policy != nil {
		res, perr := s.policy.InvokeConnector(ctx, BotConnectorCallRequest{
			Owner: owner, BotID: bot.ID, ProjectID: projectID, Connector: spec.Connector,
			Operation: spec.Operation, Input: spec.Input, SourceType: sourceType,
			TriggerRef: fmt.Sprintf("automation_run:%d", run.ID), RunID: run.ID,
			IdempotencyKey: in.IdempotencyKey, Actor: BotAssetActorBot,
			ApprovalRequestID: approvalRequestID,
		})
		if perr != nil {
			if errors.Is(perr, ErrBotConnectorNotGranted) || errors.Is(perr, ErrBotConnectorOperationDenied) ||
				errors.Is(perr, ErrBotConnectorDisabled) || errors.Is(perr, ErrBotConnectorUntrustedDenied) ||
				errors.Is(perr, ErrBotConnectorApprovalDenied) {
				s.recordAutomationCapabilityDenied(ctx, bot, run, "connector", spec.Connector+":"+spec.Operation, perr.Error())
				return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, perr.Error())
			}
			return botAutomationActionResult{}, perr
		}
		if res.Status == BotPolicyStatusPendingApproval || res.Decision.RequiresApproval {
			reqID := res.Decision.ApprovalRequestID
			if reqID <= 0 {
				return botAutomationActionResult{}, fmt.Errorf("%w: missing approval request id", ErrBotAutomationApprovalPending)
			}
			details := map[string]any{
				"connector":           spec.Connector,
				"operation":           spec.Operation,
				"connector_kind":      res.Decision.binding.Kind,
				"audit_event_id":      res.Decision.AuditEventID,
				"approval_request_id": reqID,
				"approval_kind":       botAutomationApprovalKindConnector,
				"approval_state":      BotPolicyStatusPendingApproval,
			}
			s.notifyConnectorApprovalCard(ctx, auto, owner, bot, spec, reqID)
			return botAutomationActionResult{
				Details: details,
				Suspension: &botAutomationSuspension{
					ApprovalRequestID: reqID,
					ApprovalKind:      botAutomationApprovalKindConnector,
					Details:           details,
				},
			}, nil
		}
		details := map[string]any{
			"connector":           spec.Connector,
			"operation":           spec.Operation,
			"connector_kind":      res.Decision.binding.Kind,
			"audit_event_id":      res.Decision.AuditEventID,
			"approval_request_id": res.Decision.ApprovalRequestID,
		}
		if res.Output != nil {
			details["output"] = truncateAutomationValue(res.Output.Data, maxAutomationConnectorOutputBytes)
			details["result_trust"] = res.Output.Trust
			details["result_kind"] = res.Output.Kind
			if res.Output.Redacted {
				details["result_redacted"] = true
			}
		}
		usage := connectorResultUsage(nil, details, res.Output)
		return botAutomationActionResult{Details: details, Usage: usage}, nil
	}
	if !botCapabilityAllowed(botAllowedCapabilities(bot.Settings, "allowed_connectors"), "connector", spec.Connector, spec.Operation) {
		err := fmt.Errorf("%w: connector %q operation %q is not allowed for this bot (add %s:%s to allowed_connectors)",
			ErrBotAutomationCapabilityDenied, spec.Connector, spec.Operation, spec.Connector, spec.Operation)
		s.recordAutomationCapabilityDenied(ctx, bot, run, "connector", spec.Connector+":"+spec.Operation, err.Error())
		return botAutomationActionResult{}, err
	}
	if s.connectors == nil {
		return botAutomationActionResult{}, ErrBotAutomationConnectorUnavailable
	}
	res, err := s.connectors.InvokeBotConnector(ctx, BotAutomationConnectorInvocation{
		Owner:          owner,
		BotID:          bot.ID,
		ProjectID:      projectID,
		Connector:      spec.Connector,
		Operation:      spec.Operation,
		Input:          spec.Input,
		IdempotencyKey: in.IdempotencyKey,
	})
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"connector": spec.Connector,
		"operation": spec.Operation,
	}
	for k, v := range res.Details {
		if _, exists := details[k]; !exists {
			details[k] = v
		}
	}
	if res.Output != nil {
		details["output"] = truncateAutomationValue(res.Output, maxAutomationConnectorOutputBytes)
	}
	usage := connectorResultUsage(&res, details, nil)
	return botAutomationActionResult{Details: details, Usage: usage}, nil
}

// connectorResultUsage resolves real usage reported by a connector through an
// explicit Usage field, its Details map, or its Output payload.
func connectorResultUsage(res *BotAutomationConnectorResult, details map[string]any, output any) BotAutomationUsage {
	var usage BotAutomationUsage
	if res != nil && res.Usage != nil {
		usage = mergeUsage(usage, *res.Usage)
	}
	if len(details) > 0 {
		usage = mergeUsage(usage, usageFromMap(details))
	}
	if res != nil {
		usage = mergeUsage(usage, usageFromAny(res.Output))
	}
	if output != nil {
		usage = mergeUsage(usage, usageFromAny(output))
	}
	return usage
}

func (s *BotAutomationService) executeUpdateOpsDraftAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	projectID int64,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	if s.assets == nil {
		return botAutomationActionResult{}, ErrBotAutomationAssetsUnavailable
	}
	templateText, tmplAsset, terr := s.renderAutomationPromptTemplate(ctx, auto, bot, projectID, spec, in, nil)
	if terr != nil {
		return botAutomationActionResult{}, terr
	}
	content := renderBotAutomationTemplate(spec.Content, auto, in, spec.Input)
	content = applyAutomationTemplateField(content, templateText)
	summary := renderBotAutomationTemplate(spec.Summary, auto, in, spec.Input)
	if strings.TrimSpace(summary) == "" && tmplAsset != nil {
		summary = "rendered from prompt_template " + tmplAsset.Key
	}
	if strings.TrimSpace(content) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: rendered draft content is empty", ErrBotAutomationInvalidAction)
	}
	triggerRef := in.TriggerRef
	if triggerRef == "" {
		triggerRef = in.EventSourceRef
	}
	if triggerRef == "" {
		triggerRef = fmt.Sprintf("automation_run:%d", run.ID)
	}
	patch := map[string]any{"content": content}
	if summary != "" {
		patch["summary"] = summary
	}
	sourceType := BotAssetSourceFromAutomationTrigger(in.TriggerType, in.EventKind)
	res, err := s.assets.SelfModify(ctx, SelfModifyBotAssetInput{
		Context: BotAssetModifyContext{
			Owner:       owner,
			BotID:       auto.BotID,
			RunID:       run.ID,
			TriggerType: in.TriggerType,
			TriggerRef:  triggerRef,
			SourceType:  sourceType,
			Verified:    true,
		},
		Kind:        spec.AssetKind,
		Key:         spec.AssetKey,
		Patch:       patch,
		BaseVersion: spec.BaseVersion,
	})
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"asset_kind":     spec.AssetKind,
		"asset_key":      spec.AssetKey,
		"version":        res.Version.Version,
		"version_id":     res.Version.ID,
		"pending":        res.Pending,
		"audit_event_id": res.AuditEvent.ID,
	}
	if res.Asset != nil {
		details["asset_id"] = res.Asset.ID
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
	return botAutomationActionResult{Details: details}, nil
}

// botAllowedCapabilities reads a locked capability list from Bot settings.
func botAllowedCapabilities(settings, key string) []string {
	var raw map[string]any
	if err := json.Unmarshal([]byte(settings), &raw); err != nil {
		return nil
	}
	return settingsStringList(raw, key)
}

// botCapabilityAllowed enforces the explicit allowlist in Bot settings. Lists
// are fail-closed: an empty list allows nothing.
func botCapabilityAllowed(allowed []string, kind, name, operation string) bool {
	if len(allowed) == 0 {
		return false
	}
	name = strings.ToLower(strings.TrimSpace(name))
	operation = strings.ToLower(strings.TrimSpace(operation))
	for _, raw := range allowed {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if kind == "skill" {
			switch entry {
			case "skill", "skill:*":
				return true
			}
			if strings.HasPrefix(entry, "skill:") {
				target := strings.TrimPrefix(entry, "skill:")
				if target == "*" || target == name {
					return true
				}
			}
			continue
		}
		// connector entries: "<name>", "<name>:*", "<name>:<operation>"
		switch entry {
		case "connector", "connector:*":
			return true
		}
		if strings.HasPrefix(entry, "connector:") {
			entry = strings.TrimPrefix(entry, "connector:")
		}
		target := entry
		op := ""
		if idx := strings.Index(entry, ":"); idx > 0 {
			target = entry[:idx]
			op = entry[idx+1:]
		}
		if target != name {
			continue
		}
		if op == "" || op == "*" || (operation != "" && op == operation) {
			return true
		}
	}
	return false
}

func skillContentFromDecision(decision BotSkillCallDecision) string {
	if decision.Skill == nil {
		return ""
	}
	return decision.Skill.Content
}

func renderBotAutomationTemplate(tmpl string, auto store.BotAutomation, in TriggerBotAutomationInput, input map[string]any) string {
	ctx := &botWorkflowRenderContext{auto: auto, in: in, input: input}
	return renderBotWorkflowTemplateString(tmpl, ctx)
}

func stringifyAutomationInputValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	default:
		if b, err := json.Marshal(t); err == nil {
			return string(b)
		}
		return fmt.Sprint(t)
	}
}

func truncateAutomationText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func truncateAutomationValue(v any, max int) any {
	if b, err := json.Marshal(v); err == nil {
		if len(b) <= max {
			return json.RawMessage(b)
		}
		return string(b[:max])
	}
	return truncateAutomationText(fmt.Sprint(v), max)
}

func (s *BotAutomationService) recordAutomationCapabilityDenied(ctx context.Context, bot store.Bot, run store.BotAutomationRun, kind, key, reason string) {
	if s.q == nil {
		return
	}
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventCapabilityDenied, BotAssetActorBot,
		BotAssetSourceAutomationFeedback, fmt.Sprintf("automation_run:%d", run.ID), nil,
		kind, key, 0, BotAuditOutcomeDenied, reason,
		map[string]any{"run_id": run.ID, "action": kind})
}
