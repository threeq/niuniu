package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Runtime consumption helpers for operational-layer Bot assets: SOP context
// injection, prompt-template rendering for tasks/automations, ops_config
// runtime knobs and automation_draft promotion.

const (
	defaultBotOpsConfigKey       = "default"
	minBotOpsContextBudgetTokens = 200
	maxBotOpsContextBudgetTokens = 32000
	maxBotOpsContextMemories     = 200
)

var (
	ErrBotPromptTemplateNotFound    = errors.New("bot prompt template not found or inactive")
	ErrBotPromptTemplateScopeDenied = errors.New("bot prompt template is outside the allowed project scope")
	ErrBotPromptTemplateInvalid     = errors.New("bot prompt template rendered to empty content")
	ErrBotAutomationDraftInvalid    = errors.New("invalid bot automation draft content")
	ErrBotAutomationDraftInactive   = errors.New("bot automation draft is not active")
	ErrBotAutomationDraftKind       = errors.New("asset is not an automation draft")
	ErrBotAutomationSOPNotFound     = errors.New("bot SOP not found or inactive")
	ErrBotAutomationSOPScopeDenied  = errors.New("bot SOP is outside the allowed project scope")
)

// BotSOPEntry is one active SOP asset injected into the runtime context.
type BotSOPEntry struct {
	AssetID   int64  `json:"asset_id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	Scope     string `json:"scope"`
	ProjectID int64  `json:"project_id,omitempty"`
	Version   int64  `json:"version"`
}

// BotOpsConfig is the whitelisted runtime subset parsed from an active
// `ops_config` asset. It only carries operational knobs (context budget,
// automation limits/template defaults); governance fields are never read here,
// so a mutable ops_config asset can never widen permissions or bypass policy.
type BotOpsConfig struct {
	ContextBudgetTokens                int     `json:"context_budget_tokens,omitempty"`
	ContextMaxMemories                 int     `json:"context_max_memories,omitempty"`
	ContextIncludeSOPs                 *bool   `json:"context_include_sops,omitempty"`
	AutomationMaxRunsPerHour           int     `json:"automation_max_runs_per_hour,omitempty"`
	AutomationMaxRunsPerDay            int     `json:"automation_max_runs_per_day,omitempty"`
	AutomationMaxConcurrency           int     `json:"automation_max_concurrency,omitempty"`
	AutomationMonthlyBudgetUSD         float64 `json:"automation_monthly_budget_usd,omitempty"`
	AutomationMaxCostUSD               float64 `json:"automation_max_cost_usd,omitempty"`
	AutomationDefaultPromptTemplateKey string  `json:"automation_default_prompt_template_key,omitempty"`
	TaskDefaultPromptTemplateKey       string  `json:"task_default_prompt_template_key,omitempty"`
}

// ParseBotOpsConfig leniently parses ops_config content. Malformed or
// out-of-range values are ignored rather than failing the runtime path.
func ParseBotOpsConfig(content string) BotOpsConfig {
	var cfg BotOpsConfig
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return cfg
	}
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return BotOpsConfig{}
	}
	if cfg.ContextBudgetTokens < minBotOpsContextBudgetTokens || cfg.ContextBudgetTokens > maxBotOpsContextBudgetTokens {
		cfg.ContextBudgetTokens = 0
	}
	if cfg.ContextMaxMemories < 0 || cfg.ContextMaxMemories > maxBotOpsContextMemories {
		cfg.ContextMaxMemories = 0
	}
	if cfg.AutomationMaxRunsPerHour < 0 {
		cfg.AutomationMaxRunsPerHour = 0
	}
	if cfg.AutomationMaxRunsPerDay < 0 {
		cfg.AutomationMaxRunsPerDay = 0
	}
	if cfg.AutomationMaxConcurrency < 0 {
		cfg.AutomationMaxConcurrency = 0
	}
	if cfg.AutomationMonthlyBudgetUSD < 0 {
		cfg.AutomationMonthlyBudgetUSD = 0
	}
	if cfg.AutomationMaxCostUSD < 0 {
		cfg.AutomationMaxCostUSD = 0
	}
	cfg.AutomationDefaultPromptTemplateKey = strings.TrimSpace(cfg.AutomationDefaultPromptTemplateKey)
	if cfg.AutomationDefaultPromptTemplateKey != "" && !validBotAssetKey(cfg.AutomationDefaultPromptTemplateKey) {
		cfg.AutomationDefaultPromptTemplateKey = ""
	}
	cfg.TaskDefaultPromptTemplateKey = strings.TrimSpace(cfg.TaskDefaultPromptTemplateKey)
	if cfg.TaskDefaultPromptTemplateKey != "" && !validBotAssetKey(cfg.TaskDefaultPromptTemplateKey) {
		cfg.TaskDefaultPromptTemplateKey = ""
	}
	return cfg
}

func botAssetOwnedBy(a store.BotAsset, bot store.Bot) bool {
	return a.BotID == bot.ID && a.OwnerType == bot.OwnerType && a.OwnerID == bot.OwnerID
}

func botAssetAllowedForProject(a store.BotAsset, projectID int64) bool {
	if a.Status != "active" {
		return false
	}
	switch a.Scope {
	case "project":
		return projectID > 0 && a.ProjectID.Valid && a.ProjectID.Int64 == projectID
	case "bot", "":
		return true
	default:
		return false
	}
}

func loadActiveBotAsset(ctx context.Context, q *store.Queries, bot store.Bot, kind, key string, projectID int64) (store.BotAsset, error) {
	asset, err := q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: kind, Key: key,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAsset{}, ErrBotAssetNotFound
	}
	if err != nil {
		return store.BotAsset{}, err
	}
	if !botAssetOwnedBy(asset, bot) {
		return store.BotAsset{}, ErrBotAssetNotFound
	}
	if !botAssetAllowedForProject(asset, projectID) {
		return store.BotAsset{}, ErrBotPromptTemplateScopeDenied
	}
	return asset, nil
}

// loadBotSOPs returns the active SOP assets applicable to the given project
// scope (bot-scoped always; project-scoped only for that exact project).
func loadBotSOPs(ctx context.Context, q *store.Queries, bot store.Bot, projectID int64) []BotSOPEntry {
	rows, err := q.ListBotAssetsByBotForOwner(ctx, store.ListBotAssetsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	})
	if err != nil {
		return nil
	}
	var out []BotSOPEntry
	for _, a := range rows {
		if a.Kind != BotAssetKindSOP || !botAssetOwnedBy(a, bot) {
			continue
		}
		if a.Status != "active" || strings.TrimSpace(a.Content) == "" {
			continue
		}
		if a.Scope == "project" {
			if projectID <= 0 || !a.ProjectID.Valid || a.ProjectID.Int64 != projectID {
				continue
			}
		} else if a.Scope != "bot" && a.Scope != "" {
			continue
		}
		entry := BotSOPEntry{
			AssetID: a.ID,
			Key:     a.Key,
			Name:    strings.TrimSpace(a.Name),
			Content: strings.TrimSpace(a.Content),
			Scope:   a.Scope,
			Version: a.CurrentVersion,
		}
		if a.ProjectID.Valid {
			entry.ProjectID = a.ProjectID.Int64
		}
		if entry.Name == "" {
			entry.Name = entry.Key
		}
		out = append(out, entry)
	}
	return out
}

// loadBotOpsConfig reads the Bot's active default ops_config asset. Missing,
// inactive or malformed config yields the zero value (all runtime defaults).
func loadBotOpsConfig(ctx context.Context, q *store.Queries, bot store.Bot) BotOpsConfig {
	asset, err := q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: BotAssetKindOpsConfig, Key: defaultBotOpsConfigKey,
	})
	if err != nil || !botAssetOwnedBy(asset, bot) || asset.Status != "active" {
		return BotOpsConfig{}
	}
	if asset.Scope != "bot" && asset.Scope != "" {
		return BotOpsConfig{}
	}
	return ParseBotOpsConfig(asset.Content)
}

func resolveBotPromptTemplate(ctx context.Context, q *store.Queries, bot store.Bot, key string, projectID int64) (store.BotAsset, error) {
	key = strings.TrimSpace(key)
	if key == "" || !validBotAssetKey(key) {
		return store.BotAsset{}, ErrBotPromptTemplateNotFound
	}
	asset, err := q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: BotAssetKindPromptTemplate, Key: key,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAsset{}, ErrBotPromptTemplateNotFound
	}
	if err != nil {
		return store.BotAsset{}, err
	}
	if !botAssetOwnedBy(asset, bot) || asset.Status != "active" || strings.TrimSpace(asset.Content) == "" {
		return store.BotAsset{}, ErrBotPromptTemplateNotFound
	}
	if asset.Scope == "project" {
		if projectID <= 0 || !asset.ProjectID.Valid || asset.ProjectID.Int64 != projectID {
			return store.BotAsset{}, ErrBotPromptTemplateScopeDenied
		}
	} else if asset.Scope != "bot" && asset.Scope != "" {
		return store.BotAsset{}, ErrBotPromptTemplateNotFound
	}
	return asset, nil
}

// resolveBotSOP returns an active SOP asset usable for the given project.
func resolveBotSOP(ctx context.Context, q *store.Queries, bot store.Bot, key string, projectID int64) (store.BotAsset, error) {
	key = strings.TrimSpace(key)
	if key == "" || !validBotAssetKey(key) {
		return store.BotAsset{}, ErrBotAutomationSOPNotFound
	}
	asset, err := q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: BotAssetKindSOP, Key: key,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAsset{}, ErrBotAutomationSOPNotFound
	}
	if err != nil {
		return store.BotAsset{}, err
	}
	if !botAssetOwnedBy(asset, bot) || asset.Status != "active" || strings.TrimSpace(asset.Content) == "" {
		return store.BotAsset{}, ErrBotAutomationSOPNotFound
	}
	if asset.Scope == "project" {
		if projectID <= 0 || !asset.ProjectID.Valid || asset.ProjectID.Int64 != projectID {
			return store.BotAsset{}, ErrBotAutomationSOPScopeDenied
		}
	} else if asset.Scope != "bot" && asset.Scope != "" {
		return store.BotAsset{}, ErrBotAutomationSOPNotFound
	}
	return asset, nil
}

// renderBotRuntimeTemplate substitutes {{key}} placeholders from vars. Unknown
// placeholders are left untouched so user content is never silently dropped.
func renderBotRuntimeTemplate(tmpl string, vars map[string]string) string {
	out := tmpl
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	return out
}

func botAutomationTemplateVars(auto store.BotAutomation, in TriggerBotAutomationInput, input map[string]any) map[string]string {
	vars := map[string]string{
		"automation.id":    fmt.Sprintf("%d", auto.ID),
		"automation.name":  auto.Name,
		"event.kind":       in.EventKind,
		"event.source_ref": in.EventSourceRef,
		"trigger.type":     in.TriggerType,
		"trigger.ref":      in.TriggerRef,
	}
	for k, v := range in.EventPayload {
		vars["payload."+k] = fmt.Sprint(v)
	}
	for k, v := range input {
		vars["input."+k] = stringifyAutomationInputValue(v)
	}
	return vars
}

func botTaskTemplateVars(ctx context.Context, q *store.Queries, bot store.Bot, projectID int64, title string, input map[string]any) map[string]string {
	vars := map[string]string{
		"bot.id":     fmt.Sprintf("%d", bot.ID),
		"bot.name":   strings.TrimSpace(bot.Name),
		"task.title": title,
		"project.id": "",
	}
	if projectID > 0 {
		vars["project.id"] = fmt.Sprintf("%d", projectID)
		if p, err := q.GetProject(ctx, projectID); err == nil {
			vars["project.name"] = p.Name
		}
	}
	for k, v := range input {
		vars["input."+k] = stringifyAutomationInputValue(v)
	}
	return vars
}

// renderBotTaskPromptTemplate renders a prompt_template asset for a Bot task.
func renderBotTaskPromptTemplate(ctx context.Context, q *store.Queries, bot store.Bot, key string, projectID int64, title string, input map[string]any) (store.BotAsset, string, error) {
	asset, err := resolveBotPromptTemplate(ctx, q, bot, key, projectID)
	if err != nil {
		return store.BotAsset{}, "", err
	}
	rendered := strings.TrimSpace(renderBotRuntimeTemplate(asset.Content, botTaskTemplateVars(ctx, q, bot, projectID, title, input)))
	if rendered == "" {
		return asset, "", ErrBotPromptTemplateInvalid
	}
	return asset, rendered, nil
}

// applyBotTaskPromptTemplate renders the task's prompt_template (explicit
// input, metadata prompt_template_key, or ops_config task default) and records
// the rendered prompt + template version in the task metadata.
func applyBotTaskPromptTemplate(ctx context.Context, q *store.Queries, bot store.Bot, projectID int64, title, metadata, templateKey string, templateInput map[string]any) (string, error) {
	metaObj := map[string]any{}
	if strings.TrimSpace(metadata) != "" {
		_ = json.Unmarshal([]byte(metadata), &metaObj)
		if metaObj == nil {
			metaObj = map[string]any{}
		}
	}
	templateKey = strings.TrimSpace(templateKey)
	if templateKey == "" {
		if v, ok := metaObj["prompt_template_key"].(string); ok {
			templateKey = strings.TrimSpace(v)
		}
	}
	if len(templateInput) == 0 {
		if v, ok := metaObj["template_input"].(map[string]any); ok {
			templateInput = v
		}
	}
	if templateKey == "" {
		templateKey = loadBotOpsConfig(ctx, q, bot).TaskDefaultPromptTemplateKey
	}
	if templateKey == "" {
		return metadata, nil
	}
	asset, rendered, err := renderBotTaskPromptTemplate(ctx, q, bot, templateKey, projectID, title, templateInput)
	if err != nil {
		return "", err
	}
	metaObj["prompt_template_key"] = asset.Key
	metaObj["prompt_template_version"] = asset.CurrentVersion
	metaObj["rendered_prompt"] = rendered
	if metaString(metaObj["description"]) == "" && metaString(metaObj["instructions"]) == "" && metaString(metaObj["task_description"]) == "" {
		metaObj["description"] = rendered
	}
	b, err := json.Marshal(metaObj)
	if err != nil {
		return "", ErrBotInvalidMetadata
	}
	return string(b), nil
}

func metaString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func minPositiveInt(a, b int) int {
	if a > 0 && b > 0 {
		if a < b {
			return a
		}
		return b
	}
	if a > 0 {
		return a
	}
	return b
}

func minPositiveFloat(a, b float64) float64 {
	if a > 0 && b > 0 {
		if a < b {
			return a
		}
		return b
	}
	if a > 0 {
		return a
	}
	return b
}

// mergeBotAutomationLimits applies ops_config limits as caps/defaults on top of
// per-automation limits. It can only tighten limits, never loosen them.
func mergeBotAutomationLimits(spec BotAutomationLimits, ops BotOpsConfig) BotAutomationLimits {
	out := spec
	out.MaxRunsPerHour = minPositiveInt(spec.MaxRunsPerHour, ops.AutomationMaxRunsPerHour)
	out.MaxRunsPerDay = minPositiveInt(spec.MaxRunsPerDay, ops.AutomationMaxRunsPerDay)
	out.MaxConcurrency = minPositiveInt(spec.MaxConcurrency, ops.AutomationMaxConcurrency)
	out.MonthlyBudgetUSD = minPositiveFloat(spec.MonthlyBudgetUSD, ops.AutomationMonthlyBudgetUSD)
	out.MaxCostUSD = minPositiveFloat(spec.MaxCostUSD, ops.AutomationMaxCostUSD)
	return out
}

type botAutomationDraftSpec struct {
	Name         string          `json:"name"`
	ProjectID    *int64          `json:"project_id"`
	ScheduleSpec json.RawMessage `json:"schedule_spec"`
	TriggerSpec  json.RawMessage `json:"trigger_spec"`
	ActionSpec   json.RawMessage `json:"action_spec"`
	Enabled      *bool           `json:"enabled"`
}

func rawJSONSpecString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	return trimmed
}

func parseBotAutomationDraft(content string) (botAutomationDraftSpec, error) {
	var draft struct {
		Name         string          `json:"name"`
		ProjectID    *int64          `json:"project_id"`
		ScheduleSpec json.RawMessage `json:"schedule_spec"`
		TriggerSpec  json.RawMessage `json:"trigger_spec"`
		ActionSpec   json.RawMessage `json:"action_spec"`
		Enabled      *bool           `json:"enabled"`
		// Accept shorthand aliases used by hand-written / bot-written drafts.
		Schedule json.RawMessage `json:"schedule"`
		Trigger  json.RawMessage `json:"trigger"`
		Action   json.RawMessage `json:"action"`
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return botAutomationDraftSpec{}, fmt.Errorf("%w: content must be a JSON object", ErrBotAutomationDraftInvalid)
	}
	if err := json.Unmarshal([]byte(trimmed), &draft); err != nil {
		return botAutomationDraftSpec{}, fmt.Errorf("%w: %v", ErrBotAutomationDraftInvalid, err)
	}
	out := botAutomationDraftSpec{
		Name:         strings.TrimSpace(draft.Name),
		ProjectID:    draft.ProjectID,
		ScheduleSpec: draft.ScheduleSpec,
		TriggerSpec:  draft.TriggerSpec,
		ActionSpec:   draft.ActionSpec,
		Enabled:      draft.Enabled,
	}
	if rawJSONSpecString(out.ScheduleSpec) == "" {
		out.ScheduleSpec = draft.Schedule
	}
	if rawJSONSpecString(out.TriggerSpec) == "" {
		out.TriggerSpec = draft.Trigger
	}
	if rawJSONSpecString(out.ActionSpec) == "" {
		out.ActionSpec = draft.Action
	}
	if rawJSONSpecString(out.ActionSpec) == "" {
		return botAutomationDraftSpec{}, fmt.Errorf("%w: action_spec is required", ErrBotAutomationDraftInvalid)
	}
	if out.ProjectID != nil && *out.ProjectID <= 0 {
		out.ProjectID = nil
	}
	return out, nil
}
