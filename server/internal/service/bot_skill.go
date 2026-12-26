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

const (
	BotSkillStatusActive   = "active"
	BotSkillStatusDisabled = "archived"

	BotSkillScopeBot     = "bot"
	BotSkillScopeProject = "project"
)

var (
	ErrBotSkillNotFound          = errors.New("bot skill not found")
	ErrBotSkillInvalid           = errors.New("invalid bot skill")
	ErrBotSkillDisabled          = errors.New("bot skill is disabled")
	ErrBotSkillNotGranted        = errors.New("bot skill is not granted to this bot")
	ErrBotSkillScopeDenied       = errors.New("bot skill is not available in this project scope")
	ErrBotSkillInvalidScope      = errors.New("invalid bot skill scope")
	ErrBotSkillProjectNotLinked  = errors.New("bot skill project is not associated with this bot")
	ErrBotSkillInvalidState      = errors.New("bot skill state does not allow this operation")
	ErrBotSkillNotFoundForUpdate = errors.New("bot skill not found for update")
)

const (
	BotAuditEventSkillValidate = "skill_validate"
	BotAuditEventSkillTest     = "skill_test"
	BotAuditEventSkillEnable   = "skill_enable"
	BotAuditEventSkillDisable  = "skill_disable"
	BotAuditEventSkillCall     = "skill_call"
	BotAuditEventSkillDenied   = "skill_call_denied"
)

// allowedBotSkillJSONKeys is the complete structured-skill schema key set. Any
// other key (including governance keys such as allowed_tools, connectors,
// credentials, approval_policy) is rejected.
var allowedBotSkillJSONKeys = map[string]bool{
	"name":         true,
	"description":  true,
	"instructions": true,
	"prompt":       true,
	"content":      true,
	"steps":        true,
	"inputs":       true,
	"outputs":      true,
	"output":       true,
	"examples":     true,
	"tags":         true,
	"version":      true,
	"metadata":     true,
	"notes":        true,
	"parameters":   true,
	"retry":        true,
	"max_steps":    true,
	"key":          true,
}

// BotSkillValidationResult is the outcome of structural + policy validation of
// a Skill document. Validation is deterministic and server-side.
type BotSkillValidationResult struct {
	Valid        bool     `json:"valid"`
	Errors       []string `json:"errors"`
	Warnings     []string `json:"warnings"`
	ContentBytes int      `json:"content_bytes"`
}

// analyzeBotSkillContent validates a Skill document. It assumes the generic
// asset content checks (secret scan + capability scan) already passed.
func analyzeBotSkillContent(content string) BotSkillValidationResult {
	res := BotSkillValidationResult{Valid: true, Errors: []string{}, Warnings: []string{}, ContentBytes: len(content)}
	addErr := func(msg string) {
		res.Valid = false
		res.Errors = append(res.Errors, msg)
	}
	if strings.TrimSpace(content) == "" {
		addErr("skill content is required")
		return res
	}
	if len(content) > botAssetMaxContent(BotAssetKindSkill) {
		addErr("skill content exceeds the size limit")
		return res
	}
	if strings.ContainsRune(content, 0) {
		addErr("skill content must not contain NUL bytes")
	}
	if containsSensitiveMemoryValue(content) {
		addErr("skill content must not contain secret values; use a credential reference")
		return res
	}
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var v any
		if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
			addErr("skill JSON is malformed")
			return res
		}
		obj, ok := v.(map[string]any)
		if !ok {
			addErr("structured skill must be a JSON object")
			return res
		}
		for k := range obj {
			if !allowedBotSkillJSONKeys[strings.ToLower(strings.TrimSpace(k))] {
				addErr(fmt.Sprintf("unknown skill field %q", k))
			}
		}
		hasBody := false
		for _, key := range []string{"instructions", "prompt", "content"} {
			raw, exists := obj[key]
			if !exists {
				continue
			}
			s, ok := raw.(string)
			if !ok {
				addErr(key + " must be a string")
				continue
			}
			if strings.TrimSpace(s) != "" {
				hasBody = true
			}
		}
		if raw, exists := obj["steps"]; exists {
			arr, ok := raw.([]any)
			if !ok {
				addErr("steps must be an array")
			} else if len(arr) == 0 {
				addErr("steps must not be empty")
			} else {
				hasBody = true
				for i, item := range arr {
					switch step := item.(type) {
					case string:
						if strings.TrimSpace(step) == "" {
							addErr(fmt.Sprintf("steps[%d] must not be empty", i))
						}
					case map[string]any:
						fields := []string{}
						for _, key := range []string{"action", "instruction", "prompt", "content", "description",
							"type", "kind", "tool", "connector", "operation", "skill_key", "skill", "wait",
							"duration", "until", "event", "sub_workflow", "workflow", "steps", "output"} {
							if v, ok := step[key].(string); ok && strings.TrimSpace(v) != "" {
								fields = append(fields, v)
							}
							if _, ok := step[key]; ok && (key == "sub_workflow" || key == "workflow" || key == "steps") {
								fields = append(fields, key)
							}
						}
						if len(fields) == 0 {
							addErr(fmt.Sprintf("steps[%d] must describe an action", i))
						}
					default:
						addErr(fmt.Sprintf("steps[%d] must be a string or object", i))
					}
				}
			}
		}
		if !hasBody {
			addErr("skill must define non-empty instructions, prompt, content or steps")
		}
	} else if len(trimmed) < 8 {
		res.Warnings = append(res.Warnings, "skill content is very short")
	}
	return res
}

// validateBotSkillContent applies the generic content checks followed by the
// structured skill analysis. It returns the existing sentinel errors for
// secrets / capability escalation so callers keep their error taxonomy.
func validateBotSkillContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("%w: content is required", ErrBotSkillInvalid)
	}
	if len(content) > botAssetMaxContent(BotAssetKindSkill) {
		return ErrBotAssetContentTooLong
	}
	if containsSensitiveMemoryValue(content) {
		return ErrBotAssetSensitive
	}
	if err := checkBotAssetContentCapability(BotAssetKindSkill, content); err != nil {
		return err
	}
	res := analyzeBotSkillContent(content)
	if !res.Valid {
		return fmt.Errorf("%w: %s", ErrBotSkillInvalid, strings.Join(res.Errors, "; "))
	}
	return nil
}

// BotSkillService manages Bot Skills on top of the versioned Bot asset store:
// create, validate, test, enable/disable, scope (Bot / project) and versioning.
type BotSkillService struct {
	assets *BotAssetService
}

func NewBotSkillService(assets *BotAssetService) *BotSkillService {
	return &BotSkillService{assets: assets}
}

type CreateBotSkillInput struct {
	Key         string
	Name        string
	Description string
	Content     string
	Scope       string
	ProjectID   *int64
	EvalCases   []BotAssetEvalCase
	SourceType  string
	SourceRef   string
	Enabled     *bool
	Meta        BotManagementMeta
}

type BotSkillFilter struct {
	Scope     string
	ProjectID int64
	Status    string
}

type UpdateBotSkillInput struct {
	Content     string
	Name        *string
	Description *string
	Summary     string
	BaseVersion *int64
	EvalCases   *[]BotAssetEvalCase
	SourceType  string
	SourceRef   string
	Meta        BotManagementMeta
}

type BotSkillTestInput struct {
	Content   string
	Input     map[string]any
	EvalCases *[]BotAssetEvalCase
}

type BotSkillTestResult struct {
	Passed       bool                     `json:"passed"`
	Validation   BotSkillValidationResult `json:"validation"`
	EvalStatus   string                   `json:"eval_status"`
	EvalResult   string                   `json:"eval_result"`
	EvalReport   *BotAssetEvalReport      `json:"eval_report,omitempty"`
	CaseCount    int                      `json:"case_count"`
	Rendered     string                   `json:"rendered,omitempty"`
	SkillID      int64                    `json:"skill_id"`
	SkillKey     string                   `json:"skill_key"`
	SkillVersion int64                    `json:"skill_version"`
	AuditEventID int64                    `json:"audit_event_id"`
}

func normalizeBotSkillScope(scope string) string {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" {
		return BotSkillScopeBot
	}
	return s
}

// validateBotSkillScope enforces that project-scoped Skills reference a project
// the Bot is explicitly associated with, owned by the same Owner.
func validateBotSkillScope(ctx context.Context, q *store.Queries, owner OwnerRef, botID int64, scope string, projectID *int64) (string, sql.NullInt64, error) {
	scope = normalizeBotSkillScope(scope)
	switch scope {
	case BotSkillScopeBot:
		if projectID != nil && *projectID > 0 {
			return "", sql.NullInt64{}, fmt.Errorf("%w: bot-scoped skill must not set project_id", ErrBotSkillInvalidScope)
		}
		return scope, sql.NullInt64{}, nil
	case BotSkillScopeProject:
		if projectID == nil || *projectID <= 0 {
			return "", sql.NullInt64{}, fmt.Errorf("%w: project-scoped skill requires project_id", ErrBotSkillInvalidScope)
		}
		p, err := q.GetProject(ctx, *projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", sql.NullInt64{}, fmt.Errorf("%w: project not found", ErrBotSkillProjectNotLinked)
		}
		if err != nil {
			return "", sql.NullInt64{}, err
		}
		if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
			return "", sql.NullInt64{}, ErrBotOwnerMismatch
		}
		if _, err := q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: *projectID}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", sql.NullInt64{}, ErrBotSkillProjectNotLinked
			}
			return "", sql.NullInt64{}, err
		}
		return scope, sql.NullInt64{Int64: *projectID, Valid: true}, nil
	default:
		return "", sql.NullInt64{}, fmt.Errorf("%w: unsupported scope %q", ErrBotSkillInvalidScope, scope)
	}
}

func (s *BotSkillService) getSkillForOwner(ctx context.Context, owner OwnerRef, botID, skillID int64) (store.BotAsset, error) {
	if s == nil || s.assets == nil {
		return store.BotAsset{}, ErrBotAssetInvalidContext
	}
	asset, err := s.assets.GetAsset(ctx, owner, botID, skillID)
	if err != nil {
		if errors.Is(err, ErrBotAssetNotFound) {
			return store.BotAsset{}, ErrBotSkillNotFound
		}
		return store.BotAsset{}, err
	}
	if asset.Kind != BotAssetKindSkill {
		return store.BotAsset{}, ErrBotSkillNotFound
	}
	return asset, nil
}

func (s *BotSkillService) ListSkills(ctx context.Context, owner OwnerRef, botID int64, filter BotSkillFilter) ([]store.BotAsset, error) {
	assets, err := s.assets.ListAssets(ctx, owner, botID)
	if err != nil {
		return nil, err
	}
	out := make([]store.BotAsset, 0)
	for _, a := range assets {
		if a.Kind != BotAssetKindSkill {
			continue
		}
		if filter.Scope != "" && a.Scope != filter.Scope {
			continue
		}
		if filter.ProjectID > 0 && (!a.ProjectID.Valid || a.ProjectID.Int64 != filter.ProjectID) {
			continue
		}
		if filter.Status != "" && a.Status != filter.Status {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *BotSkillService) GetSkill(ctx context.Context, owner OwnerRef, botID, skillID int64) (store.BotAsset, error) {
	return s.getSkillForOwner(ctx, owner, botID, skillID)
}

func (s *BotSkillService) CreateSkill(ctx context.Context, owner OwnerRef, botID int64, in CreateBotSkillInput) (BotAssetModifyResult, error) {
	if err := validateBotSkillContent(in.Content); err != nil {
		return BotAssetModifyResult{}, err
	}
	scope, projectID, err := validateBotSkillScope(ctx, s.assets.q, owner, botID, in.Scope, in.ProjectID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	res, err := s.assets.CreateOwnerAsset(ctx, CreateBotAssetInput{
		Owner:       owner,
		BotID:       botID,
		Kind:        BotAssetKindSkill,
		Key:         in.Key,
		Name:        in.Name,
		Description: in.Description,
		Content:     in.Content,
		Scope:       scope,
		ProjectID:   nullableProjectPtr(projectID),
		EvalCases:   in.EvalCases,
		SourceType:  in.SourceType,
		SourceRef:   in.SourceRef,
		Meta:        in.Meta,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if in.Enabled != nil && !*in.Enabled && res.Asset != nil {
		updated, err := s.SetSkillEnabledWithMeta(ctx, owner, botID, res.Asset.ID, false, in.Meta)
		if err != nil {
			return res, err
		}
		res.Asset = &updated
	}
	return res, nil
}

func nullableProjectPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func (s *BotSkillService) UpdateSkill(ctx context.Context, owner OwnerRef, botID, skillID int64, in UpdateBotSkillInput) (BotAssetModifyResult, error) {
	if _, err := s.getSkillForOwner(ctx, owner, botID, skillID); err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := validateBotSkillContent(in.Content); err != nil {
		return BotAssetModifyResult{}, err
	}
	return s.assets.UpdateOwnerAsset(ctx, UpdateBotAssetInput{
		Owner:       owner,
		BotID:       botID,
		AssetID:     skillID,
		Content:     in.Content,
		Name:        in.Name,
		Description: in.Description,
		Summary:     in.Summary,
		BaseVersion: in.BaseVersion,
		EvalCases:   in.EvalCases,
		SourceType:  in.SourceType,
		SourceRef:   in.SourceRef,
		Meta:        in.Meta,
	})
}

func (s *BotSkillService) ValidateSkill(ctx context.Context, owner OwnerRef, botID, skillID int64, contentOverride *string) (BotSkillValidationResult, error) {
	skill, err := s.getSkillForOwner(ctx, owner, botID, skillID)
	if err != nil {
		return BotSkillValidationResult{}, err
	}
	bot, err := s.assets.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotSkillValidationResult{}, err
	}
	content := skill.Content
	if contentOverride != nil {
		content = *contentOverride
	}
	res := analyzeBotSkillContent(content)
	// When the candidate carries secrets / escalation, analyze already marks it
	// invalid; generic capability errors are surfaced as an error detail instead.
	if res.Valid {
		if err := validateBotSkillContent(content); err != nil {
			res.Valid = false
			res.Errors = append(res.Errors, err.Error())
		}
	}
	outcome := BotAuditOutcomeAllowed
	reason := ""
	if !res.Valid {
		outcome = BotAuditOutcomeDenied
		reason = strings.Join(res.Errors, "; ")
	}
	assetID := skill.ID
	ev, aerr := appendBotAuditEvent(ctx, s.assets.q, bot, BotAuditEventSkillValidate, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, "", &assetID, BotAssetKindSkill, skill.Key, skill.CurrentVersion,
		outcome, reason, map[string]any{"valid": res.Valid, "warnings": res.Warnings, "content_bytes": res.ContentBytes})
	if aerr == nil {
		_ = ev
	}
	return res, nil
}

func (s *BotSkillService) TestSkill(ctx context.Context, owner OwnerRef, botID, skillID int64, in BotSkillTestInput) (BotSkillTestResult, error) {
	skill, err := s.getSkillForOwner(ctx, owner, botID, skillID)
	if err != nil {
		return BotSkillTestResult{}, err
	}
	bot, err := s.assets.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotSkillTestResult{}, err
	}
	content := skill.Content
	if strings.TrimSpace(in.Content) != "" {
		content = in.Content
	}
	res := BotSkillTestResult{
		SkillID:      skill.ID,
		SkillKey:     skill.Key,
		SkillVersion: skill.CurrentVersion,
		Validation:   analyzeBotSkillContent(content),
		EvalStatus:   BotAssetEvalStatusSkipped,
	}
	if res.Validation.Valid {
		if err := validateBotSkillContent(content); err != nil {
			res.Validation.Valid = false
			res.Validation.Errors = append(res.Validation.Errors, err.Error())
		}
	}
	var cases []BotAssetEvalCase
	if in.EvalCases != nil {
		cases = *in.EvalCases
	} else {
		parsed, perr := parseBotAssetEvalCases(skill.EvalCases)
		if perr != nil {
			return BotSkillTestResult{}, perr
		}
		cases = parsed
	}
	if err := validateBotAssetEvalCases(cases); err != nil {
		return BotSkillTestResult{}, err
	}
	res.CaseCount = len(cases)
	if !res.Validation.Valid {
		res.Passed = false
		res.EvalStatus = BotAssetEvalStatusFailed
		res.EvalResult = strings.Join(res.Validation.Errors, "; ")
		res.EvalReport = newBotAssetEvalReport(skill.ID, skill.CurrentVersion, BotAssetKindSkill, skill.Key, BotAssetEvalResult{
			Passed: false, Detail: res.EvalResult, CaseCount: len(cases), FailedCount: len(cases), Evaluator: "validation",
		}, s.assets.now())
	} else {
		evalStatus, evalResult, evalReport := s.assets.runAssetEvalReport(ctx, bot, BotAssetKindSkill, skill.Key, content, skill.Content, cases)
		res.EvalStatus = evalStatus
		res.EvalResult = evalResult
		res.Passed = evalStatus != BotAssetEvalStatusFailed
		if evalReport != nil {
			evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = skill.ID, BotAssetKindSkill, skill.Key, skill.CurrentVersion
		}
		res.EvalReport = evalReport
	}
	if in.Input != nil {
		res.Rendered = renderBotSkillTemplate(content, in.Input)
	}
	outcome := BotAuditOutcomeAllowed
	reason := ""
	if !res.Passed {
		outcome = BotAuditOutcomeDenied
		reason = res.EvalResult
	}
	assetID := skill.ID
	ev, err := appendBotAuditEvent(ctx, s.assets.q, bot, BotAuditEventSkillTest, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, "", &assetID, BotAssetKindSkill, skill.Key, skill.CurrentVersion,
		outcome, reason, botAssetEvalAuditDetails(map[string]any{
			"passed": res.Passed, "case_count": res.CaseCount, "content_bytes": len(content),
		}, res.EvalStatus, res.EvalResult, res.EvalReport))
	if err != nil {
		return BotSkillTestResult{}, err
	}
	res.AuditEventID = ev.ID
	return res, nil
}

func renderBotSkillTemplate(content string, input map[string]any) string {
	ctx := &botWorkflowRenderContext{input: input}
	return renderBotWorkflowTemplateString(content, ctx)
}

func (s *BotSkillService) SetSkillEnabled(ctx context.Context, owner OwnerRef, botID, skillID int64, enabled bool) (store.BotAsset, error) {
	return s.SetSkillEnabledWithMeta(ctx, owner, botID, skillID, enabled, BotManagementMeta{})
}

// SetSkillEnabledWithMeta toggles a skill and records the supplied actor/source.
func (s *BotSkillService) SetSkillEnabledWithMeta(ctx context.Context, owner OwnerRef, botID, skillID int64, enabled bool, meta BotManagementMeta) (store.BotAsset, error) {
	skill, err := s.getSkillForOwner(ctx, owner, botID, skillID)
	if err != nil {
		return store.BotAsset{}, err
	}
	if skill.Status == "draft" {
		return store.BotAsset{}, ErrBotSkillInvalidState
	}
	target := BotSkillStatusDisabled
	eventType := BotAuditEventSkillDisable
	if enabled {
		target = BotSkillStatusActive
		eventType = BotAuditEventSkillEnable
	}
	if skill.Status == target {
		return skill, nil
	}
	bot, err := s.assets.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotAsset{}, err
	}
	updated, err := s.assets.q.UpdateBotAssetMeta(ctx, store.UpdateBotAssetMetaParams{
		Name: skill.Name, Description: skill.Description, Status: target,
		EvalCases: skill.EvalCases, ID: skill.ID,
	})
	if err != nil {
		return store.BotAsset{}, err
	}
	assetID := skill.ID
	_, _ = appendBotAuditEvent(ctx, s.assets.q, bot, eventType,
		meta.actor(BotAssetActorOwner), meta.sourceType(BotAssetSourceOwnerEdit),
		meta.sourceRef(""), &assetID, BotAssetKindSkill, skill.Key, skill.CurrentVersion, BotAuditOutcomeAllowed, "",
		map[string]any{"enabled": enabled, "status": target})
	return updated, nil
}

func (s *BotSkillService) ListSkillVersions(ctx context.Context, owner OwnerRef, botID, skillID int64) ([]store.BotAssetVersion, error) {
	if _, err := s.getSkillForOwner(ctx, owner, botID, skillID); err != nil {
		return nil, err
	}
	return s.assets.ListVersions(ctx, owner, botID, skillID)
}

func (s *BotSkillService) RollbackSkill(ctx context.Context, owner OwnerRef, botID, skillID, targetVersion int64, summary string) (BotAssetModifyResult, error) {
	if _, err := s.getSkillForOwner(ctx, owner, botID, skillID); err != nil {
		return BotAssetModifyResult{}, err
	}
	return s.assets.RollbackAsset(ctx, owner, botID, skillID, targetVersion, summary)
}
