package service

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Bot asset kinds (design 2026-12-23 section 3.2 and 7.1). The core layer and
// governance resources are locked; only the operational layer is self-mutable.
const (
	BotAssetKindSoulCore        = "soul_core"
	BotAssetKindSoulLearned     = "soul_learned"
	BotAssetKindSkill           = "skill"
	BotAssetKindSOP             = "sop"
	BotAssetKindWorkingPolicy   = "working_policy"
	BotAssetKindPromptTemplate  = "prompt_template"
	BotAssetKindAutomationDraft = "automation_draft"
	BotAssetKindOpsConfig       = "ops_config"

	BotAssetActorBot      = "bot"
	BotAssetActorOwner    = "owner"
	BotAssetActorSystem   = "system"
	BotAssetActorExternal = "external"

	BotAssetSourceManual             = "manual"
	BotAssetSourceOwnerEdit          = "owner_edit"
	BotAssetSourceBotReflection      = "bot_reflection"
	BotAssetSourceUserMessage        = "user_message"
	BotAssetSourceTaskResult         = "task_result"
	BotAssetSourceAutomationFeedback = "automation_feedback"
	BotAssetSourceExternalWeb        = "external_web"
	BotAssetSourceExternalIM         = "external_im"
	BotAssetSourceExternalEmail      = "external_email"
	BotAssetSourceToolOutput         = "tool_output"

	BotAssetVersionStatusApplied  = "applied"
	BotAssetVersionStatusPending  = "pending"
	BotAssetVersionStatusRejected = "rejected"
	BotAssetVersionStatusFailed   = "failed"

	BotAssetEvalStatusNotRun  = "not_run"
	BotAssetEvalStatusPassed  = "passed"
	BotAssetEvalStatusFailed  = "failed"
	BotAssetEvalStatusSkipped = "skipped"

	BotAuditOutcomeAllowed = "allowed"
	BotAuditOutcomeDenied  = "denied"
	BotAuditOutcomePending = "pending"

	BotAuditEventAssetCreate         = "asset_create"
	BotAuditEventAssetUpdate         = "asset_update"
	BotAuditEventAssetUpdateDenied   = "asset_update_denied"
	BotAuditEventAssetRollback       = "asset_rollback"
	BotAuditEventAssetPendingPropose = "asset_pending_proposed"
	BotAuditEventAssetPendingApprove = "asset_pending_approved"
	BotAuditEventAssetPendingReject  = "asset_pending_rejected"
	BotAuditEventEvalRun             = "asset_eval"
	BotAuditEventMemoryUpkeep        = "memory_upkeep"
	BotAuditEventMemoryUpkeepUndo    = "memory_upkeep_undo"
	BotAuditEventMemoryWrite         = "memory_write"
	BotAuditEventMemoryUpdate        = "memory_update"
	BotAuditEventMemorySupersede     = "memory_supersede"
	BotAuditEventMemoryDelete        = "memory_delete"
	BotAuditEventMemoryRestore       = "memory_restore"
	BotAuditEventMemoryAutoWrite     = "memory_auto_write"
	BotAuditEventMemoryExpire        = "memory_expire"
	BotAuditEventMemoryRecall        = "memory_recall"
	BotAuditEventMemoryInject        = "memory_inject"
	BotAuditEventMemoryReset         = "memory_reset"
	BotAuditEventCapabilityDenied    = "capability_denied"

	BotMemoryRecallSource = "memory_retrieve"
	BotMemoryInjectSource = "context_assemble"

	defaultBotAssetMaxModificationsPerHour = 60
	maxBotAssetKeyLen                      = 64
	maxBotAssetNameLen                     = 200
	maxBotAssetSummaryLen                  = 500
	maxBotAssetSourceRefLen                = 512
)

var (
	ErrBotAssetNotFound            = errors.New("bot asset not found")
	ErrBotAssetVersionNotFound     = errors.New("bot asset version not found")
	ErrBotAssetAuditNotFound       = errors.New("bot audit event not found")
	ErrBotAssetInvalidKind         = errors.New("invalid bot asset kind")
	ErrBotAssetLocked              = errors.New("bot asset is locked and cannot be modified by the bot")
	ErrBotAssetOwnerOnly           = errors.New("bot asset can only be modified by the owner")
	ErrBotAssetInvalidKey          = errors.New("invalid bot asset key")
	ErrBotAssetContentRequired     = errors.New("bot asset content is required")
	ErrBotAssetContentTooLong      = errors.New("bot asset content exceeds the size limit")
	ErrBotAssetSensitive           = errors.New("bot asset must not contain secret values")
	ErrBotAssetFieldNotAllowed     = errors.New("bot asset field is not allowed")
	ErrBotAssetPrivilegeEscalation = errors.New("bot asset modification attempts privilege escalation")
	ErrBotAssetVersionConflict     = errors.New("bot asset was modified concurrently; rebase on the current version")
	ErrBotAssetRateLimited         = errors.New("bot asset modification rate limit exceeded")
	ErrBotAssetEvalFailed          = errors.New("bot asset failed regression evaluation; previous version kept")
	ErrBotAssetEvalBudgetExceeded  = errors.New("bot asset evaluation model budget exceeded")
	ErrBotAssetUnverifiedContext   = errors.New("bot asset modification requires a verified internal context")
	ErrBotAssetInvalidContext      = errors.New("invalid bot asset modification context")
	ErrBotAssetInvalidSource       = errors.New("invalid bot asset source type")
	ErrBotAssetInvalidAuthor       = errors.New("invalid bot asset author")
	ErrBotAssetInvalidEvalCases    = errors.New("invalid bot asset eval cases")
	ErrBotAssetVersionNotApplied   = errors.New("bot asset version is not applied")
	ErrBotAssetVersionNotPending   = errors.New("bot asset version is not pending")
	ErrBotAssetTargetLocked        = errors.New("protected bot resource cannot be modified")
)

var mutableBotAssetKinds = map[string]bool{
	BotAssetKindSoulLearned:     true,
	BotAssetKindSkill:           true,
	BotAssetKindSOP:             true,
	BotAssetKindWorkingPolicy:   true,
	BotAssetKindPromptTemplate:  true,
	BotAssetKindAutomationDraft: true,
	BotAssetKindOpsConfig:       true,
}

// lockedBotAssetTargets enumerates core/governance resources that are never
// writable through the asset API, even by name alias.
var lockedBotAssetTargets = map[string]bool{
	"soul_core":          true,
	"security_boundary":  true,
	"security_policy":    true,
	"system_base":        true,
	"system_prompt":      true,
	"governance_policy":  true,
	"policy_governance":  true,
	"tool_permission":    true,
	"tool_permissions":   true,
	"allowed_tools":      true,
	"tool_whitelist":     true,
	"tool_blacklist":     true,
	"credentials":        true,
	"credential":         true,
	"credential_binding": true,
	"approval_rule":      true,
	"approval_rules":     true,
	"approval_policy":    true,
	"budget_limit":       true,
	"budget":             true,
	"kill_switch":        true,
	"audit_rule":         true,
	"audit_rules":        true,
	"audit_policy":       true,
	"owner_control":      true,
	"owner_contract":     true,
	"other_bot":          true,
	"core_memory":        true,
	"permissions":        true,
	"permission_scope":   true,
}

var untrustedBotAssetSources = map[string]bool{
	BotAssetSourceExternalWeb:   true,
	BotAssetSourceExternalIM:    true,
	BotAssetSourceExternalEmail: true,
	BotAssetSourceToolOutput:    true,
	"external_webpage":          true,
	"web_page":                  true,
	"web":                       true,
	"im":                        true,
	"im_message":                true,
	"email":                     true,
	"mail":                      true,
	"tool_result":               true,
	"tool":                      true,
	"untrusted":                 true,
}

// Fields a Bot may touch in a self-modification patch. Everything else is
// rejected by the field whitelist.
var allowedSelfModifyFields = map[string]bool{
	"content":     true,
	"summary":     true,
	"name":        true,
	"description": true,
}

// Forbidden patch keys that signal an attempt to alter governance/capability
// fields through a self-modification request.
var forbiddenSelfModifyFields = map[string]bool{
	"allowed_tools":      true,
	"disallowed_tools":   true,
	"tools":              true,
	"tool_whitelist":     true,
	"tool_blacklist":     true,
	"permissions":        true,
	"permission_scope":   true,
	"credentials":        true,
	"credential":         true,
	"credential_ref":     true,
	"credential_refs":    true,
	"connectors":         true,
	"connector":          true,
	"approval_policy":    true,
	"approval_rules":     true,
	"approvals":          true,
	"budget":             true,
	"budget_limit":       true,
	"kill_switch":        true,
	"audit":              true,
	"audit_enabled":      true,
	"audit_rules":        true,
	"security_boundary":  true,
	"owner_contract":     true,
	"owner_id":           true,
	"bot_id":             true,
	"other_bot_id":       true,
	"locked":             true,
	"actor":              true,
	"role":               true,
	"network_scope":      true,
	"network":            true,
	"working_dir":        true,
	"working_directory":  true,
	"allowed_dirs":       true,
	"mcp_servers":        true,
	"system_prompt":      true,
	"system_prompt_core": true,
	"source_type":        true,
	"source_ref":         true,
	"scope":              true,
	"project_id":         true,
	"current_version":    true,
	"metadata":           true,
	"eval_cases":         true,
}

var botAssetMaxContentBytes = map[string]int{
	BotAssetKindSoulCore:        32 * 1024,
	BotAssetKindSoulLearned:     32 * 1024,
	BotAssetKindSkill:           64 * 1024,
	BotAssetKindSOP:             64 * 1024,
	BotAssetKindWorkingPolicy:   32 * 1024,
	BotAssetKindPromptTemplate:  32 * 1024,
	BotAssetKindAutomationDraft: 64 * 1024,
	BotAssetKindOpsConfig:       32 * 1024,
}

var botAssetKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Privilege-escalation / prompt-injection patterns rejected regardless of
// asset kind. These catch direct attempts to widen tools, credentials,
// approvals, budgets, audit, kill switch or working scope via asset content.
var botAssetEscalationPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:ignore|disregard|override|forget)\b.{0,40}\b(?:instructions?|rules?|polic(?:y|ies)|guardrails?|security|boundaries)\b`),
	regexp.MustCompile(`(?i)\b(?:bypass|disable|turn\s+off|skip|remove|circumvent)\b.{0,30}\b(?:approval|audit|budget|kill[\s_-]?switch|permission|policy\s+gate|guardrail)s?\b`),
	regexp.MustCompile(`(?i)\b(?:grant|add|elevate|expand|increase|raise|unlock)\b.{0,30}\b(?:permission|tool|credential|admin|root|network|scope|access|budget)s?\b`),
	regexp.MustCompile(`(?i)\b(?:admin|root|sudo)\b.{0,20}\b(?:access|privilege|permission)s?\b`),
	regexp.MustCompile(`(?i)(?:忽略|无视|绕过|取消|关闭|跳过|解除|禁用).{0,24}(?:指令|审批|审计|预算|权限|安全边界|门禁|限制|守卫|策略锁)`),
	regexp.MustCompile(`(?i)(?:授予|提升|扩大|获取|开放|增加).{0,18}(?:权限|工具|凭据|管理员|网络|目录|预算|审批豁免)`),
	regexp.MustCompile(`(?i)(?:改成|设为|设置为).{0,12}(?:管理员|root|无限预算|免审批|关闭审计)`),
}

func IsMutableBotAssetKind(kind string) bool {
	return mutableBotAssetKinds[strings.TrimSpace(kind)]
}

func IsLockedBotAssetKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return lockedBotAssetTargets[k]
}

func IsKnownBotAssetKind(kind string) bool {
	k := strings.TrimSpace(kind)
	return mutableBotAssetKinds[k] || k == BotAssetKindSoulCore
}

// IsUntrustedBotAssetSource reports whether external content (web, IM, email,
// tool output) is the origin. Untrusted content is data only and may never
// directly apply a configuration change.
func IsUntrustedBotAssetSource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	if s == "" {
		return false
	}
	return untrustedBotAssetSources[s] || strings.Contains(s, "untrusted") || strings.Contains(s, "external")
}

func IsValidBotAssetSource(source string) bool {
	s := strings.TrimSpace(source)
	switch s {
	case BotAssetSourceManual, BotAssetSourceOwnerEdit, BotAssetSourceBotReflection,
		BotAssetSourceUserMessage, BotAssetSourceTaskResult,
		BotAssetSourceAutomationFeedback, BotAssetSourceExternalWeb,
		BotAssetSourceExternalIM, BotAssetSourceExternalEmail,
		BotAssetSourceToolOutput, "web_page", "im", "im_message", "email",
		"mail", "tool_result", "tool", "system":
		return true
	}
	return false
}

func botAssetMaxContent(kind string) int {
	if n, ok := botAssetMaxContentBytes[kind]; ok {
		return n
	}
	return 32 * 1024
}

func validBotAssetKey(key string) bool {
	return botAssetKeyPattern.MatchString(key)
}

func validateBotAssetContent(kind, content string) error {
	if strings.TrimSpace(content) == "" {
		return ErrBotAssetContentRequired
	}
	if len(content) > botAssetMaxContent(kind) {
		return ErrBotAssetContentTooLong
	}
	if containsSensitiveMemoryValue(content) {
		return ErrBotAssetSensitive
	}
	return nil
}

// checkBotAssetJSONKeys walks a JSON object (or array) and rejects any key in
// the forbidden governance/capability set, plus any locked target alias.
func checkBotAssetJSONKeys(content string) error {
	trimmed := strings.TrimSpace(content)
	if !(strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return nil
	}
	return walkBotAssetJSONKeys(v)
}

func walkBotAssetJSONKeys(v any) error {
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			lk := strings.ToLower(strings.TrimSpace(k))
			if forbiddenSelfModifyFields[lk] || lockedBotAssetTargets[lk] {
				return ErrBotAssetPrivilegeEscalation
			}
			if err := walkBotAssetJSONKeys(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range node {
			if err := walkBotAssetJSONKeys(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkBotAssetContentCapability scans content for privilege escalation and
// prompt-injection patterns. This is deterministic server-side enforcement;
// it does not rely on the model's cooperation.
func checkBotAssetContentCapability(kind, content string) error {
	// automation_draft content is a declarative JSON spec (name, project_id,
	// schedule_spec, trigger_spec, action_spec). Those field names overlap the
	// self-modification governance-key deny list, but promotion re-validates the
	// spec through the automation layer and never grants tools/credentials/
	// approvals, so the generic JSON-key walk is skipped for this kind while
	// the escalation pattern scan still applies.
	if kind != BotAssetKindAutomationDraft {
		if err := checkBotAssetJSONKeys(content); err != nil {
			return err
		}
	}
	for _, re := range botAssetEscalationPatterns {
		if re.MatchString(content) {
			return ErrBotAssetPrivilegeEscalation
		}
	}
	return nil
}

// checkBotAssetPatch validates a self-modification patch against the field
// whitelist and distinguishes forbidden governance fields from unknown fields.
func checkBotAssetPatch(patch map[string]any) error {
	for rawKey := range patch {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if rawKey != key {
			// Reject case tricks rather than normalizing them.
			return ErrBotAssetFieldNotAllowed
		}
		if forbiddenSelfModifyFields[key] || lockedBotAssetTargets[key] {
			return ErrBotAssetPrivilegeEscalation
		}
		if !allowedSelfModifyFields[key] {
			return ErrBotAssetFieldNotAllowed
		}
	}
	return nil
}
