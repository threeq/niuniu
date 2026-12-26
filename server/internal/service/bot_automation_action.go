package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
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
// automation run details.
type BotAutomationConnectorResult struct {
	Output  any            `json:"output,omitempty"`
	Details map[string]any `json:"details,omitempty"`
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
	return BotAutomationConnectorResult{Output: json.RawMessage(out.Body), Details: details}, nil
}

type botAutomationActionResult struct {
	Task    *store.BotTask
	Details map[string]any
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
) (botAutomationActionResult, error) {
	switch spec.Type {
	case BotAutomationActionCreateTask:
		task, details, err := s.executeCreateTaskAction(ctx, auto, owner, bot, projectID, run, spec, in)
		return botAutomationActionResult{Task: task, Details: details}, err
	case BotAutomationActionSendMainMessage:
		return s.executeSendMainMessageAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionSendIMNotification:
		return s.executeSendIMNotificationAction(ctx, auto, owner, bot, projectID, spec, in)
	case BotAutomationActionSendIMApproval:
		return s.executeSendIMApprovalAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionCallSkill:
		return s.executeCallSkillAction(ctx, auto, owner, bot, run, spec, in)
	case BotAutomationActionCallSOP:
		return s.executeCallSOPAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionCallConnector:
		return s.executeCallConnectorAction(ctx, auto, owner, bot, projectID, run, spec, in)
	case BotAutomationActionUpdateOpsDraft:
		return s.executeUpdateOpsDraftAction(ctx, auto, owner, bot, projectID, run, spec, in)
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

func (s *BotAutomationService) deliverToMainConversation(ctx context.Context, owner OwnerRef, botID int64, message string) (int64, bool, int64, error) {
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
	wsID, queued, queueID, err := s.deliverToMainConversation(ctx, owner, bot.ID, message)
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
	spec BotActionSpec,
	in TriggerBotAutomationInput,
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
	target := BotAutomationIMTarget{ChannelID: spec.ChannelID, ChatID: spec.ChatID}
	sent, err := s.sendAutomationIM(ctx, owner, auto.BotID, target, text, nil)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"channel_id":    target.ChannelID,
		"chat_id":       target.ChatID,
		"sent":          sent,
		"message_bytes": len(text),
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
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
		fmt.Sprintf("automation_run:%d", run.ID), "bot_automation_approval", metadata, questions)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	buttons := []imbot.Button{
		{Label: "批准", Value: fmt.Sprintf("askuser:%d:0", reqID)},
		{Label: "拒绝", Value: fmt.Sprintf("askuser:%d:1", reqID)},
	}
	target := BotAutomationIMTarget{ChannelID: spec.ChannelID, ChatID: spec.ChatID}
	sent, sendErr := s.sendAutomationIM(ctx, owner, bot.ID, target, message, buttons)
	if sendErr != nil {
		_, _ = s.q.MarkAskUserRequestCancelled(ctx, store.MarkAskUserRequestCancelledParams{
			ID:             reqID,
			DecisionSource: sql.NullString{String: "automation_send_failed", Valid: true},
		})
		return botAutomationActionResult{}, sendErr
	}
	details := map[string]any{
		"approval_request_id": reqID,
		"main_workspace_id":   mainWS.ID,
		"channel_id":          target.ChannelID,
		"chat_id":             target.ChatID,
		"sent":                sent,
		"message_bytes":       len(message),
	}
	for k, v := range templateDetailFields(tmplAsset) {
		details[k] = v
	}
	return botAutomationActionResult{Details: details}, nil
}

func (s *BotAutomationService) executeCallSkillAction(
	ctx context.Context,
	auto store.BotAutomation,
	owner OwnerRef,
	bot store.Bot,
	run store.BotAutomationRun,
	spec BotActionSpec,
	in TriggerBotAutomationInput,
) (botAutomationActionResult, error) {
	if s.policy != nil {
		projectID := run.ProjectID
		if !projectID.Valid {
			projectID = sql.NullInt64{}
		}
		decision, perr := s.policy.EvaluateSkillCall(ctx, BotSkillCallRequest{
			Owner: owner, BotID: bot.ID, ProjectID: projectID.Int64, SkillKey: spec.SkillKey,
			Input: spec.Input, SourceType: BotAssetSourceAutomationFeedback,
			TriggerRef: fmt.Sprintf("automation_run:%d", run.ID), RunID: run.ID, Actor: BotAssetActorBot,
		})
		if perr != nil {
			switch {
			case errors.Is(perr, ErrBotSkillNotGranted), errors.Is(perr, ErrBotSkillScopeDenied):
				s.recordAutomationCapabilityDenied(ctx, bot, run, "skill", spec.SkillKey, perr.Error())
				return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, perr.Error())
			case errors.Is(perr, ErrBotSkillNotFound), errors.Is(perr, ErrBotSkillDisabled):
				return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, perr.Error())
			default:
				return botAutomationActionResult{}, perr
			}
		}
		if !decision.Allowed {
			return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationCapabilityDenied, decision.Reason)
		}
		rendered := decision.Rendered
		if strings.TrimSpace(rendered) == "" {
			rendered = renderBotAutomationTemplate(skillContentFromDecision(decision), auto, in, spec.Input)
		}
		if strings.TrimSpace(rendered) == "" {
			return botAutomationActionResult{}, fmt.Errorf("%w: skill %q has empty content", ErrBotAutomationInvalidAction, spec.SkillKey)
		}
		wsID, queued, queueID, derr := s.deliverToMainConversation(ctx, owner, bot.ID, rendered)
		if derr != nil {
			return botAutomationActionResult{}, derr
		}
		details := map[string]any{
			"skill_key":         spec.SkillKey,
			"skill_version":     decision.SkillVersion,
			"main_workspace_id": wsID,
			"queued":            queued,
			"message_bytes":     len(rendered),
			"audit_event_id":    decision.AuditEventID,
		}
		if decision.Skill != nil {
			details["skill_asset_id"] = decision.Skill.ID
		}
		if queueID > 0 {
			details["queue_id"] = queueID
		}
		return botAutomationActionResult{Details: details}, nil
	}
	if !botCapabilityAllowed(botAllowedCapabilities(bot.Settings, "allowed_tools"), "skill", spec.SkillKey, "") {
		err := fmt.Errorf("%w: skill %q is not allowed for this bot (add skill:%s to allowed_tools)",
			ErrBotAutomationCapabilityDenied, spec.SkillKey, spec.SkillKey)
		s.recordAutomationCapabilityDenied(ctx, bot, run, "skill", spec.SkillKey, err.Error())
		return botAutomationActionResult{}, err
	}
	asset, err := s.q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: BotAssetKindSkill, Key: spec.SkillKey,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, spec.SkillKey)
		}
		return botAutomationActionResult{}, err
	}
	if asset.OwnerType != owner.Type || asset.OwnerID != owner.ID {
		return botAutomationActionResult{}, fmt.Errorf("%w: %s", ErrBotAutomationSkillNotFound, spec.SkillKey)
	}
	if asset.Status != "active" {
		return botAutomationActionResult{}, fmt.Errorf("%w: %s is %s", ErrBotAutomationSkillNotFound, spec.SkillKey, asset.Status)
	}
	rendered := renderBotAutomationTemplate(asset.Content, auto, in, spec.Input)
	if strings.TrimSpace(rendered) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: skill %q has empty content", ErrBotAutomationInvalidAction, spec.SkillKey)
	}
	wsID, queued, queueID, err := s.deliverToMainConversation(ctx, owner, bot.ID, rendered)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	details := map[string]any{
		"skill_key":         spec.SkillKey,
		"skill_asset_id":    asset.ID,
		"skill_version":     asset.CurrentVersion,
		"main_workspace_id": wsID,
		"queued":            queued,
		"message_bytes":     len(rendered),
	}
	if queueID > 0 {
		details["queue_id"] = queueID
	}
	return botAutomationActionResult{Details: details}, nil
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
	sop, err := resolveBotSOP(ctx, s.q, bot, spec.SOPKey, projectID)
	if err != nil {
		return botAutomationActionResult{}, err
	}
	rendered := renderBotRuntimeTemplate(sop.Content, s.renderAutomationVars(ctx, auto, bot, projectID, in, spec.Input, nil))
	if strings.TrimSpace(rendered) == "" {
		return botAutomationActionResult{}, fmt.Errorf("%w: SOP %q has empty content", ErrBotAutomationInvalidAction, spec.SOPKey)
	}
	wsID, queued, queueID, err := s.deliverToMainConversation(ctx, owner, bot.ID, rendered)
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
) (botAutomationActionResult, error) {
	if s.policy != nil {
		res, perr := s.policy.InvokeConnector(ctx, BotConnectorCallRequest{
			Owner: owner, BotID: bot.ID, ProjectID: projectID, Connector: spec.Connector,
			Operation: spec.Operation, Input: spec.Input, SourceType: BotAssetSourceAutomationFeedback,
			TriggerRef: fmt.Sprintf("automation_run:%d", run.ID), RunID: run.ID,
			IdempotencyKey: in.IdempotencyKey, Actor: BotAssetActorBot,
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
			return botAutomationActionResult{}, fmt.Errorf("%w: approval request %d", ErrBotAutomationApprovalPending, res.Decision.ApprovalRequestID)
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
		return botAutomationActionResult{Details: details}, nil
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
	return botAutomationActionResult{Details: details}, nil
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
	res, err := s.assets.SelfModify(ctx, SelfModifyBotAssetInput{
		Context: BotAssetModifyContext{
			Owner:       owner,
			BotID:       auto.BotID,
			RunID:       run.ID,
			TriggerType: in.TriggerType,
			TriggerRef:  triggerRef,
			SourceType:  BotAssetSourceAutomationFeedback,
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

var botAutomationTemplateVarRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)

func renderBotAutomationTemplate(tmpl string, auto store.BotAutomation, in TriggerBotAutomationInput, input map[string]any) string {
	return botAutomationTemplateVarRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		key := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}"))
		if value, ok := resolveBotAutomationTemplateVar(key, auto, in, input); ok {
			return value
		}
		return match
	})
}

func resolveBotAutomationTemplateVar(key string, auto store.BotAutomation, in TriggerBotAutomationInput, input map[string]any) (string, bool) {
	switch key {
	case "automation.id":
		return strconv.FormatInt(auto.ID, 10), true
	case "automation.name":
		return auto.Name, true
	case "event.kind":
		return in.EventKind, true
	case "event.source_ref":
		return in.EventSourceRef, true
	case "trigger.type":
		return in.TriggerType, true
	case "trigger.ref":
		return in.TriggerRef, true
	}
	if rest, ok := strings.CutPrefix(key, "payload."); ok {
		if value, found := lookupAutomationTemplateMap(in.EventPayload, rest); found {
			return value, true
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(key, "input."); ok {
		if value, found := lookupAutomationTemplateMap(input, rest); found {
			return value, true
		}
		return "", false
	}
	return "", false
}

func lookupAutomationTemplateMap(values map[string]any, path string) (string, bool) {
	if len(values) == 0 || path == "" {
		return "", false
	}
	if v, ok := values[path]; ok {
		return stringifyAutomationInputValue(v), true
	}
	var current any = values
	for _, part := range strings.Split(path, ".") {
		obj, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		v, ok := obj[part]
		if !ok {
			return "", false
		}
		current = v
	}
	return stringifyAutomationInputValue(current), true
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
