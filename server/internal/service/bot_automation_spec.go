package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	BotAutomationTriggerManual   = "manual"
	BotAutomationTriggerSchedule = "schedule"
	BotAutomationTriggerEvent    = "event"
	BotAutomationTriggerWebhook  = "webhook"

	BotAutomationEventCategoryIssue       = "issue"
	BotAutomationEventCategoryWorkspace   = "workspace"
	BotAutomationEventCategoryGit         = "git"
	BotAutomationEventCategorySchedule    = "schedule"
	BotAutomationEventCategoryWebhook     = "webhook"
	BotAutomationEventCategoryIM          = "im"
	BotAutomationEventCategoryIntegration = "integration"

	BotAutomationActionCreateTask         = "create_task"
	BotAutomationActionSendMainMessage    = "send_main_message"
	BotAutomationActionSendIMMessage      = "send_im_message"
	BotAutomationActionSendIMNotification = "send_im_notification"
	BotAutomationActionSendIMApproval     = "send_im_approval"
	BotAutomationActionCallSkill          = "call_skill"
	BotAutomationActionCallSOP            = "call_sop"
	BotAutomationActionCallConnector      = "call_connector"
	BotAutomationActionUpdateOpsDraft     = "update_ops_draft"
	BotAutomationActionWorkflow           = "workflow"
)

var (
	ErrBotAutomationInvalidTrigger = errors.New("invalid bot automation trigger spec")
	ErrBotAutomationInvalidAction  = errors.New("invalid bot automation action spec")
	ErrBotAutomationInvalidLimits  = errors.New("invalid bot automation limits")
)

var botAutomationEventCategories = map[string]bool{
	BotAutomationEventCategoryIssue:       true,
	BotAutomationEventCategoryWorkspace:   true,
	BotAutomationEventCategoryGit:         true,
	BotAutomationEventCategorySchedule:    true,
	BotAutomationEventCategoryWebhook:     true,
	BotAutomationEventCategoryIM:          true,
	BotAutomationEventCategoryIntegration: true,
}

// botAutomationEventCategory returns the category prefix of an event kind
// (e.g. "issue.created" -> "issue").
func botAutomationEventCategory(kind string) string {
	if idx := strings.Index(kind, "."); idx > 0 {
		return kind[:idx]
	}
	return kind
}

// BotTriggerSpec is the parsed trigger_spec JSON. Type may be "event",
// "webhook", "manual" or "all"; an empty spec disables event triggering.
type BotTriggerSpec struct {
	Type        string   `json:"type,omitempty"`
	Events      []string `json:"events,omitempty"`
	EventTypes  []string `json:"event_types,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	ProjectID   int64    `json:"project_id,omitempty"`
	WorkspaceID int64    `json:"workspace_id,omitempty"`
}

// ParseBotTriggerSpec validates and normalizes a trigger_spec JSON value.
func ParseBotTriggerSpec(raw string) (BotTriggerSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return BotTriggerSpec{}, nil
	}
	var spec BotTriggerSpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return BotTriggerSpec{}, fmt.Errorf("%w: %v", ErrBotAutomationInvalidTrigger, err)
	}
	spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
	switch spec.Type {
	case "", "event", "webhook", "manual", "all":
	default:
		return BotTriggerSpec{}, fmt.Errorf("%w: unsupported trigger type %q", ErrBotAutomationInvalidTrigger, spec.Type)
	}
	spec.Events = append(spec.Events, spec.EventTypes...)
	spec.EventTypes = nil
	seen := map[string]bool{}
	events := make([]string, 0, len(spec.Events))
	for _, ev := range spec.Events {
		ev = strings.ToLower(strings.TrimSpace(ev))
		if ev == "" {
			continue
		}
		if err := validateBotEventPattern(ev); err != nil {
			return BotTriggerSpec{}, err
		}
		if !seen[ev] {
			seen[ev] = true
			events = append(events, ev)
		}
	}
	spec.Events = events
	cats := make([]string, 0, len(spec.Categories))
	seenCat := map[string]bool{}
	for _, cat := range spec.Categories {
		cat = strings.ToLower(strings.TrimSpace(cat))
		if cat == "" {
			continue
		}
		if !botAutomationEventCategories[cat] {
			return BotTriggerSpec{}, fmt.Errorf("%w: unsupported event category %q", ErrBotAutomationInvalidTrigger, cat)
		}
		if !seenCat[cat] {
			seenCat[cat] = true
			cats = append(cats, cat)
		}
	}
	spec.Categories = cats
	if spec.ProjectID < 0 || spec.WorkspaceID < 0 {
		return BotTriggerSpec{}, fmt.Errorf("%w: filter ids must be positive", ErrBotAutomationInvalidTrigger)
	}
	return spec, nil
}

func validateBotEventPattern(pattern string) error {
	if pattern == "*" {
		return nil
	}
	if strings.HasSuffix(pattern, ".*") {
		prefix := strings.TrimSuffix(pattern, ".*")
		if !botAutomationEventCategories[prefix] {
			return fmt.Errorf("%w: unsupported event wildcard %q", ErrBotAutomationInvalidTrigger, pattern)
		}
		return nil
	}
	cat := botAutomationEventCategory(pattern)
	if !strings.Contains(pattern, ".") || !botAutomationEventCategories[cat] {
		return fmt.Errorf("%w: unsupported event %q", ErrBotAutomationInvalidTrigger, pattern)
	}
	suffix := strings.TrimPrefix(pattern, cat+".")
	if suffix == "" || strings.ContainsAny(suffix, " \t\n*") {
		return fmt.Errorf("%w: unsupported event %q", ErrBotAutomationInvalidTrigger, pattern)
	}
	return nil
}

// MarshalJSON returns a compact canonical representation.
func (s BotTriggerSpec) MarshalJSON() ([]byte, error) {
	if s.Type == "" && len(s.Events) == 0 && len(s.Categories) == 0 && s.ProjectID == 0 && s.WorkspaceID == 0 {
		return []byte("{}"), nil
	}
	type alias BotTriggerSpec
	return json.Marshal(alias(s))
}

// HasEventTrigger reports whether the spec responds to bus events.
func (s BotTriggerSpec) HasEventTrigger() bool {
	if s.Type == "manual" {
		return false
	}
	return s.Type == "event" || s.Type == "webhook" || s.Type == "all" ||
		len(s.Events) > 0 || len(s.Categories) > 0
}

// Matches reports whether a domain event kind satisfies the trigger filters.
func (s BotTriggerSpec) Matches(kind string, projectID, workspaceID int64) bool {
	if !s.HasEventTrigger() {
		return false
	}
	category := botAutomationEventCategory(kind)
	if s.Type == "webhook" && category != BotAutomationEventCategoryWebhook {
		return false
	}
	if s.ProjectID != 0 && projectID != s.ProjectID {
		return false
	}
	if s.WorkspaceID != 0 && workspaceID != s.WorkspaceID {
		return false
	}
	hasFilter := len(s.Events) > 0 || len(s.Categories) > 0
	if !hasFilter {
		return s.Type == "event" || s.Type == "webhook" || s.Type == "all"
	}
	for _, cat := range s.Categories {
		if cat == category {
			return true
		}
	}
	for _, ev := range s.Events {
		if ev == "*" || ev == kind {
			return true
		}
		if strings.HasSuffix(ev, ".*") && strings.TrimSuffix(ev, ".*") == category {
			return true
		}
	}
	return false
}

// BotAutomationLimits bounds how often and how much an automation may run.
type BotAutomationLimits struct {
	MaxRunsPerHour   int     `json:"max_runs_per_hour,omitempty"`
	MaxRunsPerDay    int     `json:"max_runs_per_day,omitempty"`
	MaxConcurrency   int     `json:"max_concurrency,omitempty"`
	MonthlyBudgetUSD float64 `json:"monthly_budget_usd,omitempty"`
	MaxCostUSD       float64 `json:"max_cost_usd,omitempty"`
}

func (l BotAutomationLimits) normalize() error {
	if l.MaxRunsPerHour < 0 || l.MaxRunsPerDay < 0 || l.MaxConcurrency < 0 {
		return fmt.Errorf("%w: limits must not be negative", ErrBotAutomationInvalidLimits)
	}
	if l.MonthlyBudgetUSD < 0 || l.MaxCostUSD < 0 {
		return fmt.Errorf("%w: budget limits must not be negative", ErrBotAutomationInvalidLimits)
	}
	return nil
}

// EffectiveMaxConcurrency defaults to 1 so overlapping runs of the same
// automation never execute concurrently unless explicitly raised.
func (l BotAutomationLimits) EffectiveMaxConcurrency() int {
	if l.MaxConcurrency > 0 {
		return l.MaxConcurrency
	}
	return 1
}

// BotActionSpec is the parsed action_spec JSON for every supported action:
// create_task (Agent/Terminal task), send_main_message, send_im_message,
// send_im_notification, send_im_approval, call_skill, call_connector and
// update_ops_draft.
type BotActionSpec struct {
	Type              string              `json:"type"`
	TaskType          string              `json:"task_type,omitempty"`
	Title             string              `json:"title,omitempty"`
	Description       string              `json:"description,omitempty"`
	Prompt            string              `json:"prompt,omitempty"`
	Instructions      string              `json:"instructions,omitempty"`
	Message           string              `json:"message,omitempty"`
	Text              string              `json:"text,omitempty"`
	ChannelID         int64               `json:"channel_id,omitempty"`
	ChatID            int64               `json:"chat_id,omitempty"`
	Target            string              `json:"target,omitempty"`
	BindingID         int64               `json:"binding_id,omitempty"`
	Purpose           string              `json:"purpose,omitempty"`
	ThreadID          string              `json:"thread_id,omitempty"`
	ReplyToMessageID  string              `json:"reply_to_message_id,omitempty"`
	SkillKey          string              `json:"skill_key,omitempty"`
	SOPKey            string              `json:"sop_key,omitempty"`
	PromptTemplateKey string              `json:"prompt_template_key,omitempty"`
	Connector         string              `json:"connector,omitempty"`
	Operation         string              `json:"operation,omitempty"`
	Input             map[string]any      `json:"input,omitempty"`
	AssetKind         string              `json:"asset_kind,omitempty"`
	AssetKey          string              `json:"asset_key,omitempty"`
	Content           string              `json:"content,omitempty"`
	Summary           string              `json:"summary,omitempty"`
	BaseVersion       *int64              `json:"base_version,omitempty"`
	Metadata          map[string]any      `json:"metadata,omitempty"`
	EstimatedCostUSD  float64             `json:"estimated_cost_usd,omitempty"`
	CostUSD           float64             `json:"cost_usd,omitempty"`
	Limits            BotAutomationLimits `json:"limits,omitempty"`

	// Workflow action fields (type=workflow). Steps are canonicalized during
	// parsing/validation; Workflow is an accepted input shorthand.
	Workflow *BotWorkflowSpec  `json:"workflow,omitempty"`
	Steps    []BotWorkflowStep `json:"steps,omitempty"`
	Inputs   BotWorkflowInputs `json:"inputs,omitempty"`
	Outputs  map[string]any    `json:"outputs,omitempty"`
	Retry    *BotWorkflowRetry `json:"retry,omitempty"`
	MaxSteps int               `json:"max_steps,omitempty"`
	Key      string            `json:"key,omitempty"`

	// OnApprove / OnReject make an approval node resumable: after this action
	// is approved (send_im_approval) or succeeds (call_connector), OnApprove
	// continues the workflow; when the approval is rejected, OnApprove is not
	// run and OnReject (if set) runs instead. A nil OnReject terminates the
	// workflow as blocked.
	OnApprove *BotActionSpec `json:"on_approve,omitempty"`
	OnReject  *BotActionSpec `json:"on_reject,omitempty"`

	MaxRunsPerHour   int     `json:"max_runs_per_hour,omitempty"`
	MaxRunsPerDay    int     `json:"max_runs_per_day,omitempty"`
	MaxConcurrency   int     `json:"max_concurrency,omitempty"`
	MonthlyBudgetUSD float64 `json:"monthly_budget_usd,omitempty"`
	MaxCostUSD       float64 `json:"max_cost_usd,omitempty"`
}

// ParseBotActionSpec validates and normalizes an action_spec JSON value.
func ParseBotActionSpec(raw string) (BotActionSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return BotActionSpec{}, fmt.Errorf("%w: action_spec is required", ErrBotAutomationInvalidAction)
	}
	var spec BotActionSpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return BotActionSpec{}, fmt.Errorf("%w: %v", ErrBotAutomationInvalidAction, err)
	}
	if err := spec.normalize(); err != nil {
		return BotActionSpec{}, err
	}
	return spec, nil
}

const maxBotActionNestingDepth = 5
const maxBotActionNodes = 32

func normalizeBotAutomationIMTarget(s *BotActionSpec) error {
	s.Target = strings.ToLower(strings.TrimSpace(s.Target))
	s.Purpose = strings.ToLower(strings.TrimSpace(s.Purpose))
	s.ThreadID = strings.TrimSpace(s.ThreadID)
	s.ReplyToMessageID = strings.TrimSpace(s.ReplyToMessageID)
	if s.BindingID < 0 {
		return fmt.Errorf("%w: binding_id must not be negative", ErrBotAutomationInvalidAction)
	}
	if len(s.ThreadID) > BotIMSendMaxRefLen || len(s.ReplyToMessageID) > BotIMSendMaxRefLen {
		return fmt.Errorf("%w: thread_id or reply_to_message_id is too long", ErrBotAutomationInvalidAction)
	}
	if s.Purpose != "" && !IsValidBotChatBindingPurpose(s.Purpose) {
		return fmt.Errorf("%w: invalid purpose %q", ErrBotAutomationInvalidAction, s.Purpose)
	}
	switch s.Target {
	case "", "auto":
		if s.BindingID > 0 {
			s.Target = BotIMSendTargetBinding
		} else if s.Purpose != "" {
			s.Target = BotIMSendTargetPurpose
		} else {
			s.Target = ""
		}
	case "notify", "notification", "notifications":
		s.Target = BotIMSendTargetNotify
		if s.Purpose == "" {
			s.Purpose = BotChatBindingPurposeNotify
		}
	case "binding_id":
		s.Target = BotIMSendTargetBinding
	case "reply", "current":
		s.Target = BotIMSendTargetOrigin
	}
	switch s.Target {
	case "":
		// Legacy channel_id/chat_id targeting (or default notify for bindings).
	case BotIMSendTargetOrigin:
		if s.BindingID > 0 || s.Purpose != "" {
			return fmt.Errorf("%w: origin target cannot set binding_id or purpose", ErrBotAutomationInvalidAction)
		}
	case BotIMSendTargetNotify, BotIMSendTargetPurpose:
		if s.BindingID > 0 {
			return fmt.Errorf("%w: purpose target cannot set binding_id", ErrBotAutomationInvalidAction)
		}
		if s.Purpose == "" {
			s.Purpose = BotChatBindingPurposeNotify
		}
		if !IsValidBotChatBindingPurpose(s.Purpose) {
			return fmt.Errorf("%w: invalid purpose %q", ErrBotAutomationInvalidAction, s.Purpose)
		}
	case BotIMSendTargetBinding:
		if s.BindingID <= 0 {
			return fmt.Errorf("%w: binding_id is required for binding target", ErrBotAutomationInvalidAction)
		}
		if s.Purpose != "" {
			return fmt.Errorf("%w: binding target cannot set purpose", ErrBotAutomationInvalidAction)
		}
	default:
		return fmt.Errorf("%w: unsupported im target %q", ErrBotAutomationInvalidAction, s.Target)
	}
	return nil
}

func (s *BotActionSpec) normalize() error {
	nodes := 0
	return s.normalizeDepth(0, &nodes)
}

func (s *BotActionSpec) normalizeDepth(depth int, nodes *int) error {
	if depth > maxBotActionNestingDepth {
		return fmt.Errorf("%w: on_approve/on_reject nesting is too deep", ErrBotAutomationInvalidAction)
	}
	*nodes++
	if *nodes > maxBotActionNodes {
		return fmt.Errorf("%w: too many chained actions", ErrBotAutomationInvalidAction)
	}
	s.Type = strings.ToLower(strings.TrimSpace(s.Type))
	switch s.Type {
	case "workflow", "multi_step", "multi_step_workflow", "pipeline", "sequence":
		s.Type = BotAutomationActionWorkflow
	case "":
		if len(s.Steps) > 0 || s.Workflow != nil {
			s.Type = BotAutomationActionWorkflow
		} else {
			return fmt.Errorf("%w: action type is required", ErrBotAutomationInvalidAction)
		}
	case "create_agent_task", "agent_task":
		s.Type = BotAutomationActionCreateTask
		s.TaskType = BotTaskTypeAgent
	case "create_terminal_task", "terminal_task":
		s.Type = BotAutomationActionCreateTask
		s.TaskType = BotTaskTypeTerminal
	case BotAutomationActionCreateTask:
		s.TaskType = strings.ToLower(strings.TrimSpace(s.TaskType))
		if s.TaskType == "" {
			s.TaskType = BotTaskTypeAgent
		}
		if !IsValidBotTaskType(s.TaskType) {
			return fmt.Errorf("%w: invalid task_type %q", ErrBotAutomationInvalidAction, s.TaskType)
		}
	case "main_message", "main_chat_message", "main_chat_summary", "summarize_main", "notify_main":
		s.Type = BotAutomationActionSendMainMessage
	case "im_notify", "notify_im", "im_notification":
		s.Type = BotAutomationActionSendIMNotification
	case "im_message", "send_im":
		s.Type = BotAutomationActionSendIMMessage
	case "im_approval", "im_approval_card", "send_im_approval_card", "approval_card":
		s.Type = BotAutomationActionSendIMApproval
	case "invoke_skill", "skill", "skill_call":
		s.Type = BotAutomationActionCallSkill
	case "run_sop", "execute_sop", "sop", "sop_call":
		s.Type = BotAutomationActionCallSOP
	case "invoke_connector", "connector", "connector_call":
		s.Type = BotAutomationActionCallConnector
	case "update_ops_config", "update_ops_asset", "ops_draft", "update_ops":
		s.Type = BotAutomationActionUpdateOpsDraft
	case BotAutomationActionSendMainMessage,
		BotAutomationActionSendIMMessage,
		BotAutomationActionSendIMNotification,
		BotAutomationActionSendIMApproval,
		BotAutomationActionCallSkill,
		BotAutomationActionCallSOP,
		BotAutomationActionCallConnector,
		BotAutomationActionUpdateOpsDraft:
		// canonical type, validated below
	default:
		return fmt.Errorf("%w: unsupported action type %q", ErrBotAutomationInvalidAction, s.Type)
	}
	s.Title = strings.TrimSpace(s.Title)
	s.Description = strings.TrimSpace(s.Description)
	s.Prompt = strings.TrimSpace(s.Prompt)
	s.Instructions = strings.TrimSpace(s.Instructions)
	if strings.TrimSpace(s.Message) == "" {
		s.Message = strings.TrimSpace(s.Text)
	} else {
		s.Message = strings.TrimSpace(s.Message)
	}
	s.Text = ""
	s.SkillKey = strings.TrimSpace(s.SkillKey)
	s.SOPKey = strings.TrimSpace(s.SOPKey)
	s.PromptTemplateKey = strings.TrimSpace(s.PromptTemplateKey)
	s.Connector = strings.TrimSpace(s.Connector)
	s.Operation = strings.TrimSpace(s.Operation)
	s.AssetKind = strings.ToLower(strings.TrimSpace(s.AssetKind))
	s.AssetKey = strings.ToLower(strings.TrimSpace(s.AssetKey))
	s.Summary = strings.TrimSpace(s.Summary)
	if len(s.Title) > 512 {
		return fmt.Errorf("%w: title is too long", ErrBotAutomationInvalidAction)
	}
	if len(s.Description) > 64*1024 || len(s.Prompt) > 64*1024 || len(s.Instructions) > 64*1024 ||
		len(s.Message) > 64*1024 || len(s.Content) > 64*1024 {
		return fmt.Errorf("%w: description, prompt, instructions, message or content is too long", ErrBotAutomationInvalidAction)
	}
	if len(s.Summary) > 500 {
		return fmt.Errorf("%w: summary is too long", ErrBotAutomationInvalidAction)
	}
	if s.ChannelID < 0 || s.ChatID < 0 {
		return fmt.Errorf("%w: channel_id and chat_id must not be negative", ErrBotAutomationInvalidAction)
	}
	if s.Type == BotAutomationActionSendIMMessage || s.Type == BotAutomationActionSendIMNotification || s.Type == BotAutomationActionSendIMApproval {
		if err := normalizeBotAutomationIMTarget(s); err != nil {
			return err
		}
	}
	if s.BaseVersion != nil && *s.BaseVersion < 0 {
		return fmt.Errorf("%w: base_version must not be negative", ErrBotAutomationInvalidAction)
	}
	if s.PromptTemplateKey != "" && !validBotAssetKey(s.PromptTemplateKey) {
		return fmt.Errorf("%w: invalid prompt_template_key %q", ErrBotAutomationInvalidAction, s.PromptTemplateKey)
	}
	if s.PromptTemplateKey != "" && s.Type == BotAutomationActionCallConnector {
		return fmt.Errorf("%w: prompt_template_key is not supported for %s", ErrBotAutomationInvalidAction, s.Type)
	}
	switch s.Type {
	case BotAutomationActionCreateTask:
		// task_type validation happened above.
	case BotAutomationActionSendMainMessage:
		if s.Message == "" && s.PromptTemplateKey == "" {
			return fmt.Errorf("%w: message is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
	case BotAutomationActionSendIMMessage, BotAutomationActionSendIMNotification:
		if s.Message == "" && s.PromptTemplateKey == "" {
			return fmt.Errorf("%w: message is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
	case BotAutomationActionSendIMApproval:
		if s.Message == "" && s.PromptTemplateKey == "" {
			return fmt.Errorf("%w: message is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
	case BotAutomationActionCallSkill:
		if s.SkillKey == "" {
			return fmt.Errorf("%w: skill_key is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
		if !validBotAssetKey(s.SkillKey) {
			return fmt.Errorf("%w: invalid skill_key %q", ErrBotAutomationInvalidAction, s.SkillKey)
		}
	case BotAutomationActionCallSOP:
		if s.SOPKey == "" {
			return fmt.Errorf("%w: sop_key is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
		if !validBotAssetKey(s.SOPKey) {
			return fmt.Errorf("%w: invalid sop_key %q", ErrBotAutomationInvalidAction, s.SOPKey)
		}
	case BotAutomationActionCallConnector:
		if s.Connector == "" {
			return fmt.Errorf("%w: connector is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
		if s.Operation == "" {
			return fmt.Errorf("%w: operation is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
		if len(s.Connector) > 128 || len(s.Operation) > 128 {
			return fmt.Errorf("%w: connector or operation is too long", ErrBotAutomationInvalidAction)
		}
	case BotAutomationActionWorkflow:
		var wf BotWorkflowSpec
		if s.Workflow != nil {
			wf = *s.Workflow
			if len(wf.Steps) == 0 && len(s.Steps) > 0 {
				wf.Steps = s.Steps
			}
		} else {
			wf = BotWorkflowSpec{Key: s.Key, Name: s.Title, Steps: s.Steps, Inputs: s.Inputs, Outputs: s.Outputs, Retry: s.Retry, MaxSteps: s.MaxSteps}
		}
		if wf.Key == "" {
			wf.Key = s.Key
		}
		if wf.MaxSteps == 0 && s.MaxSteps > 0 {
			wf.MaxSteps = s.MaxSteps
		}
		if len(wf.Outputs) == 0 && len(s.Outputs) > 0 {
			wf.Outputs = s.Outputs
		}
		if err := normalizeBotWorkflowSpec(&wf, 0); err != nil {
			return fmt.Errorf("%w: %v", ErrBotAutomationInvalidAction, err)
		}
		s.Steps = wf.Steps
		s.Workflow = nil
		s.Key = wf.Key
		if s.Title == "" {
			s.Title = wf.Name
		}
		s.Inputs = wf.Inputs
		s.Outputs = wf.Outputs
		s.Retry = wf.Retry
		s.MaxSteps = wf.MaxSteps
	case BotAutomationActionUpdateOpsDraft:
		if s.AssetKind == "" {
			s.AssetKind = BotAssetKindAutomationDraft
		}
		if !IsMutableBotAssetKind(s.AssetKind) {
			return fmt.Errorf("%w: asset_kind %q is not a mutable operational asset", ErrBotAutomationInvalidAction, s.AssetKind)
		}
		if s.AssetKey == "" {
			s.AssetKey = "default"
		}
		if !validBotAssetKey(s.AssetKey) {
			return fmt.Errorf("%w: invalid asset_key %q", ErrBotAutomationInvalidAction, s.AssetKey)
		}
		if s.Content == "" && s.PromptTemplateKey == "" {
			return fmt.Errorf("%w: content is required for %s", ErrBotAutomationInvalidAction, s.Type)
		}
	}
	if s.EstimatedCostUSD == 0 && s.CostUSD != 0 {
		s.EstimatedCostUSD = s.CostUSD
	}
	s.CostUSD = 0
	if s.EstimatedCostUSD < 0 {
		return fmt.Errorf("%w: estimated_cost_usd must not be negative", ErrBotAutomationInvalidAction)
	}
	s.mergeAliases()
	if err := s.Limits.normalize(); err != nil {
		return err
	}
	if s.OnApprove != nil {
		if err := s.OnApprove.normalizeDepth(depth+1, nodes); err != nil {
			return fmt.Errorf("on_approve: %w", err)
		}
	}
	if s.OnReject != nil {
		if err := s.OnReject.normalizeDepth(depth+1, nodes); err != nil {
			return fmt.Errorf("on_reject: %w", err)
		}
	}
	return nil
}

func (s *BotActionSpec) mergeAliases() {
	if s.Limits.MaxRunsPerHour == 0 {
		s.Limits.MaxRunsPerHour = s.MaxRunsPerHour
	}
	if s.Limits.MaxRunsPerDay == 0 {
		s.Limits.MaxRunsPerDay = s.MaxRunsPerDay
	}
	if s.Limits.MaxConcurrency == 0 {
		s.Limits.MaxConcurrency = s.MaxConcurrency
	}
	if s.Limits.MonthlyBudgetUSD == 0 {
		s.Limits.MonthlyBudgetUSD = s.MonthlyBudgetUSD
	}
	if s.Limits.MaxCostUSD == 0 {
		s.Limits.MaxCostUSD = s.MaxCostUSD
	}
	s.MaxRunsPerHour = 0
	s.MaxRunsPerDay = 0
	s.MaxConcurrency = 0
	s.MonthlyBudgetUSD = 0
	s.MaxCostUSD = 0
}

// MarshalJSON returns a compact canonical representation.
func (s BotActionSpec) MarshalJSON() ([]byte, error) {
	type alias BotActionSpec
	return json.Marshal(alias(s))
}
