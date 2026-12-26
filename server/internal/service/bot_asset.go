package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotAssetService owns the operational-layer asset store: versioned SOUL /
// Skill / SOP / working policy / prompt template / automation draft / ops
// config assets, the server-side self-modification policy gate, and the
// append-only audit trail.
// BotContextRefresher refreshes a Bot-owned workspace's runtime context after
// an asset change so live main-chat/task sessions observe the new version
// without waiting for a fresh Agent spawn.
type BotContextRefresher interface {
	RefreshBotContext(ctx context.Context, workspaceID int64) error
}

type BotAssetService struct {
	q          *store.Queries
	db         *store.DB
	evaluator  BotAssetEvaluator
	maxPerHour int
	now        func() time.Time
	secret     []byte
	refresher  BotContextRefresher
}

func NewBotAssetService(q *store.Queries, db *sql.DB) *BotAssetService {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		secret = []byte(fmt.Sprintf("niuniu-bot-asset-%d", time.Now().UnixNano()))
	}
	return &BotAssetService{
		q:          q,
		db:         store.Wrap(db),
		evaluator:  NewDefaultBotAssetEvaluator(),
		maxPerHour: defaultBotAssetMaxModificationsPerHour,
		now:        time.Now,
		secret:     secret,
	}
}

func (s *BotAssetService) SetEvaluator(e BotAssetEvaluator) {
	if e != nil {
		s.evaluator = e
	}
}

// SetEvalModelRunner injects the sandboxed model runner into the default
// evaluator. A custom evaluator set via SetEvaluator owns its own model wiring.
func (s *BotAssetService) SetEvalModelRunner(r BotAssetEvalModelRunner) {
	if d, ok := s.evaluator.(*DefaultBotAssetEvaluator); ok {
		d.Model = r
	}
}

// SetEvalBudgetGate injects the model budget gate into the default evaluator.
func (s *BotAssetService) SetEvalBudgetGate(g BotAssetEvalBudgetGate) {
	if d, ok := s.evaluator.(*DefaultBotAssetEvaluator); ok {
		d.Budget = g
	}
}

// Evaluator returns the active asset evaluator (read-only use for wiring/tests).
func (s *BotAssetService) Evaluator() BotAssetEvaluator { return s.evaluator }

func (s *BotAssetService) SetMaxModificationsPerHour(n int) {
	if n > 0 {
		s.maxPerHour = n
	}
}

func (s *BotAssetService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *BotAssetService) SetContextRefresher(r BotContextRefresher) {
	s.refresher = r
}

// refreshBotRuntimeContext pushes the latest runtime context to the Bot's main
// workspace and active task workspaces. Best-effort: failures are logged and
// never roll back an already-committed asset change (the next spawn/refresh
// will pick up the persisted version).
func (s *BotAssetService) refreshBotRuntimeContext(ctx context.Context, owner OwnerRef, botID int64) {
	if s.refresher == nil {
		return
	}
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		slog.Warn("bot asset: refresh context skipped (bot lookup failed)", "bot_id", botID, "error", err)
		return
	}
	seen := map[int64]bool{}
	var workspaceIDs []int64
	if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 > 0 {
		seen[bot.MainWorkspaceID.Int64] = true
		workspaceIDs = append(workspaceIDs, bot.MainWorkspaceID.Int64)
	}
	tasks, err := s.q.ListBotTasksByBotForOwner(ctx, store.ListBotTasksByBotForOwnerParams{
		BotID: bot.ID, OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	})
	if err != nil {
		slog.Warn("bot asset: refresh context task list failed", "bot_id", botID, "error", err)
	}
	for _, task := range tasks {
		if !task.WorkspaceID.Valid || task.WorkspaceID.Int64 <= 0 || task.Status == BotTaskStatusArchived {
			continue
		}
		wsID := task.WorkspaceID.Int64
		if seen[wsID] {
			continue
		}
		seen[wsID] = true
		workspaceIDs = append(workspaceIDs, wsID)
	}
	for _, wsID := range workspaceIDs {
		if err := s.refresher.RefreshBotContext(ctx, wsID); err != nil {
			slog.Warn("bot asset: refresh workspace context failed", "bot_id", botID, "workspace_id", wsID, "error", err)
		}
	}
}

// BotAssetModifyContext is the verified internal context attached to every
// self-modification. It binds the change to a specific owner, Bot, Run and
// provenance source; untrusted external sources can only create pending
// changes, never apply them directly.
type BotAssetModifyContext struct {
	Owner       OwnerRef
	BotID       int64
	RunID       int64
	TriggerType string
	TriggerRef  string
	SourceType  string
	Verified    bool
}

type botAssetInternalClaims struct {
	OwnerType   string `json:"owner_type"`
	OwnerID     int64  `json:"owner_id"`
	BotID       int64  `json:"bot_id"`
	RunID       int64  `json:"run_id"`
	TriggerType string `json:"trigger_type"`
	TriggerRef  string `json:"trigger_ref"`
	SourceType  string `json:"source_type"`
	ExpiresAt   int64  `json:"expires_at"`
}

// IssueInternalContext signs a short-lived internal context token for a trusted
// in-process caller (agent runtime / MCP bridge). External HTTP callers cannot
// forge it without the per-process secret.
func (s *BotAssetService) IssueInternalContext(ctx BotAssetModifyContext) (string, error) {
	if ctx.Owner.Type == "" || ctx.BotID <= 0 {
		return "", ErrBotAssetInvalidContext
	}
	claims := botAssetInternalClaims{
		OwnerType:   ctx.Owner.Type,
		OwnerID:     ctx.Owner.ID,
		BotID:       ctx.BotID,
		RunID:       ctx.RunID,
		TriggerType: ctx.TriggerType,
		TriggerRef:  ctx.TriggerRef,
		SourceType:  ctx.SourceType,
		ExpiresAt:   s.now().Add(5 * time.Minute).Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(p))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return p + "." + sig, nil
}

// VerifyInternalContext validates the token signature and expiry and returns a
// context marked Verified.
func (s *BotAssetService) VerifyInternalContext(token string) (BotAssetModifyContext, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return BotAssetModifyContext{}, ErrBotAssetUnverifiedContext
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return BotAssetModifyContext{}, ErrBotAssetUnverifiedContext
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return BotAssetModifyContext{}, ErrBotAssetUnverifiedContext
	}
	var claims botAssetInternalClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return BotAssetModifyContext{}, ErrBotAssetUnverifiedContext
	}
	if claims.OwnerType == "" || claims.BotID <= 0 {
		return BotAssetModifyContext{}, ErrBotAssetInvalidContext
	}
	if claims.ExpiresAt > 0 && s.now().Unix() > claims.ExpiresAt {
		return BotAssetModifyContext{}, ErrBotAssetUnverifiedContext
	}
	return BotAssetModifyContext{
		Owner:       OwnerRef{Type: claims.OwnerType, ID: claims.OwnerID},
		BotID:       claims.BotID,
		RunID:       claims.RunID,
		TriggerType: claims.TriggerType,
		TriggerRef:  claims.TriggerRef,
		SourceType:  claims.SourceType,
		Verified:    true,
	}, nil
}

// CreateBotAssetInput creates an asset through the owner-controlled path.
type CreateBotAssetInput struct {
	Owner       OwnerRef
	BotID       int64
	Kind        string
	Key         string
	Name        string
	Description string
	Content     string
	Scope       string
	ProjectID   *int64
	EvalCases   []BotAssetEvalCase
	SourceType  string
	SourceRef   string
	Meta        BotManagementMeta
}

// UpdateBotAssetInput updates an asset through the owner-controlled path.
type UpdateBotAssetInput struct {
	Owner       OwnerRef
	BotID       int64
	AssetID     int64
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

// SelfModifyBotAssetInput is the Bot-initiated self-modification payload. It
// must carry a Verified internal context; Patch is limited to the whitelist
// {content, summary, name, description}.
type SelfModifyBotAssetInput struct {
	Context     BotAssetModifyContext
	Kind        string
	Key         string
	Patch       map[string]any
	BaseVersion *int64
	EvalCases   []BotAssetEvalCase
}

type BotAssetModifyResult struct {
	Asset      *store.BotAsset       `json:"asset,omitempty"`
	Version    store.BotAssetVersion `json:"version"`
	Pending    bool                  `json:"pending"`
	AuditEvent store.BotAuditEvent   `json:"audit_event"`
	EvalReport *BotAssetEvalReport   `json:"eval_report,omitempty"`
}

func (s *BotAssetService) getBotForOwner(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	if owner.Type == "" || botID <= 0 {
		return store.Bot{}, ErrBotAssetInvalidContext
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

func (s *BotAssetService) getAssetForOwner(ctx context.Context, owner OwnerRef, botID, assetID int64) (store.BotAsset, error) {
	asset, err := s.q.GetBotAssetForOwner(ctx, store.GetBotAssetForOwnerParams{
		ID: assetID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAsset{}, ErrBotAssetNotFound
	}
	if err != nil {
		return store.BotAsset{}, err
	}
	if asset.BotID != botID {
		return store.BotAsset{}, ErrBotAssetNotFound
	}
	return asset, nil
}

func (s *BotAssetService) ListAssets(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotAsset, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotAssetsByBotForOwner(ctx, store.ListBotAssetsByBotForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

func (s *BotAssetService) GetAsset(ctx context.Context, owner OwnerRef, botID, assetID int64) (store.BotAsset, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotAsset{}, err
	}
	return s.getAssetForOwner(ctx, owner, botID, assetID)
}

func (s *BotAssetService) ListVersions(ctx context.Context, owner OwnerRef, botID, assetID int64) ([]store.BotAssetVersion, error) {
	if _, err := s.getAssetForOwner(ctx, owner, botID, assetID); err != nil {
		return nil, err
	}
	return s.q.ListBotAssetVersions(ctx, assetID)
}

func (s *BotAssetService) GetVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (store.BotAssetVersion, error) {
	v, err := s.q.GetBotAssetVersion(ctx, versionID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAssetVersion{}, ErrBotAssetVersionNotFound
	}
	if err != nil {
		return store.BotAssetVersion{}, err
	}
	if v.BotID != botID {
		return store.BotAssetVersion{}, ErrBotAssetVersionNotFound
	}
	if _, err := s.getAssetForOwner(ctx, owner, botID, v.AssetID); err != nil {
		return store.BotAssetVersion{}, ErrBotAssetVersionNotFound
	}
	return v, nil
}

type BotAssetDiff struct {
	AssetID     int64  `json:"asset_id"`
	FromVersion int64  `json:"from_version"`
	ToVersion   int64  `json:"to_version"`
	FromContent string `json:"from_content"`
	ToContent   string `json:"to_content"`
	Diff        string `json:"diff"`
}

// DiffVersions returns a line diff between two stored asset versions. A zero
// FromVersion compares empty content against ToVersion. Non-applied versions
// (failed eval attempts, pending proposals) are included so a rejected
// candidate's diff stays inspectable.
func (s *BotAssetService) DiffVersions(ctx context.Context, owner OwnerRef, botID, assetID, fromVersion, toVersion int64) (BotAssetDiff, error) {
	if _, err := s.getAssetForOwner(ctx, owner, botID, assetID); err != nil {
		return BotAssetDiff{}, err
	}
	lookup := func(version int64) (store.BotAssetVersion, error) {
		v, err := s.q.GetAppliedBotAssetVersion(ctx, store.GetAppliedBotAssetVersionParams{
			AssetID: assetID, Version: version,
		})
		if err == nil {
			return v, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return store.BotAssetVersion{}, err
		}
		versions, lerr := s.q.ListBotAssetVersions(ctx, assetID)
		if lerr != nil {
			return store.BotAssetVersion{}, lerr
		}
		for _, candidate := range versions {
			if candidate.Version == version {
				return candidate, nil
			}
		}
		return store.BotAssetVersion{}, ErrBotAssetVersionNotFound
	}
	var fromContent string
	if fromVersion > 0 {
		v, err := lookup(fromVersion)
		if err != nil {
			return BotAssetDiff{}, err
		}
		fromContent = v.Content
	}
	to, err := lookup(toVersion)
	if err != nil {
		return BotAssetDiff{}, err
	}
	return BotAssetDiff{
		AssetID:     assetID,
		FromVersion: fromVersion,
		ToVersion:   toVersion,
		FromContent: fromContent,
		ToContent:   to.Content,
		Diff:        computeBotAssetDiff(fromContent, to.Content),
	}, nil
}

func (s *BotAssetService) ListPendingVersions(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotAssetVersion, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListPendingBotAssetVersions(ctx, botID)
}

func (s *BotAssetService) ListAuditEvents(ctx context.Context, owner OwnerRef, botID int64, limit int) ([]store.BotAuditEvent, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.q.ListBotAuditEvents(ctx, store.ListBotAuditEventsParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID, Limit: int64(limit),
	})
}

func (s *BotAssetService) GetAuditEvent(ctx context.Context, owner OwnerRef, eventID int64) (store.BotAuditEvent, error) {
	ev, err := s.q.GetBotAuditEventForOwner(ctx, store.GetBotAuditEventForOwnerParams{
		ID: eventID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotAuditEvent{}, ErrBotAssetAuditNotFound
	}
	return ev, err
}

func normalizeBotAssetKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func normalizeBotAssetKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return "default"
	}
	return k
}

func (s *BotAssetService) appendAudit(ctx context.Context, q *store.Queries, bot store.Bot, eventType, actor, sourceType, sourceRef string, assetID *int64, kind, key string, version int64, outcome, reason string, details map[string]any) (store.BotAuditEvent, error) {
	return appendBotAuditEvent(ctx, q, bot, eventType, actor, sourceType, sourceRef, assetID, kind, key, version, outcome, reason, details)
}

// recordDenied best-effort writes a denied audit event and returns the
// original error.
func (s *BotAssetService) recordDenied(ctx context.Context, bot store.Bot, eventType, actor, sourceType, sourceRef string, assetID *int64, kind, key string, version int64, reason string, err error) error {
	return s.recordDeniedDetails(ctx, bot, eventType, actor, sourceType, sourceRef, assetID, kind, key, version, reason, err, nil)
}

// recordDeniedDetails is recordDenied with additional structured details (for
// example the eval report of a rejected candidate).
func (s *BotAssetService) recordDeniedDetails(ctx context.Context, bot store.Bot, eventType, actor, sourceType, sourceRef string, assetID *int64, kind, key string, version int64, reason string, err error, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	details["error"] = err.Error()
	_, _ = s.appendAudit(ctx, s.q, bot, eventType, actor, sourceType, sourceRef, assetID, kind, key, version,
		BotAuditOutcomeDenied, reason, details)
	return err
}

// recordFailedAssetVersion stores a rejected candidate version (status=failed,
// diff against the previous active content) so the failure and diff stay
// inspectable without moving the active pointer.
func (s *BotAssetService) recordFailedAssetVersion(ctx context.Context, assetID, botID, version, baseVersion int64, content, previous, summary, author, sourceType, sourceRef, evalResult string) (store.BotAssetVersion, error) {
	return s.q.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     assetID,
		BotID:       botID,
		Version:     version,
		Content:     content,
		Diff:        computeBotAssetDiff(previous, content),
		Summary:     trimAssetSummary(summary),
		Author:      author,
		SourceType:  sourceType,
		SourceRef:   sourceRef,
		BaseVersion: baseVersion,
		Status:      BotAssetVersionStatusFailed,
		EvalStatus:  BotAssetEvalStatusFailed,
		EvalResult:  evalResult,
	})
}

func validateAssetActor(author string) (string, error) {
	switch author {
	case BotAssetActorBot, BotAssetActorOwner, BotAssetActorSystem:
		return author, nil
	}
	return "", ErrBotAssetInvalidAuthor
}

func assetLockedFlag(kind string) int64 {
	if kind == BotAssetKindSoulCore {
		return 1
	}
	return 0
}

func trimAssetName(name, key string) string {
	name = strings.TrimSpace(name)
	if len(name) > maxBotAssetNameLen {
		name = name[:maxBotAssetNameLen]
	}
	if name == "" {
		return key
	}
	return name
}

func trimAssetSummary(summary string) string {
	summary = strings.TrimSpace(summary)
	if len(summary) > maxBotAssetSummaryLen {
		summary = summary[:maxBotAssetSummaryLen]
	}
	return summary
}

func (s *BotAssetService) runAssetEval(ctx context.Context, bot store.Bot, kind, key, content, previous string, cases []BotAssetEvalCase) (string, string) {
	status, detail, _ := s.runAssetEvalReport(ctx, bot, kind, key, content, previous, cases)
	return status, detail
}

// runAssetEvalReport runs the configured evaluator and returns the status,
// human-readable detail and structured report. Skipped evaluations return a
// nil report.
func (s *BotAssetService) runAssetEvalReport(ctx context.Context, bot store.Bot, kind, key, content, previous string, cases []BotAssetEvalCase) (string, string, *BotAssetEvalReport) {
	if !botAssetKindUsesEval(kind) || len(cases) == 0 || s.evaluator == nil {
		return BotAssetEvalStatusSkipped, "", nil
	}
	if err := validateBotAssetEvalCases(cases); err != nil {
		return BotAssetEvalStatusFailed, err.Error(), nil
	}
	res, err := s.evaluator.EvaluateBotAsset(ctx, BotAssetEvalRequest{
		Bot: bot, AssetKind: kind, AssetKey: key, Content: content, PreviousContent: previous, Cases: cases,
	})
	now := s.now()
	if err != nil {
		report := newBotAssetEvalReport(0, 0, kind, key, BotAssetEvalResult{
			Passed: false, Detail: err.Error(), CaseCount: len(cases), Evaluator: "error",
		}, now)
		return BotAssetEvalStatusFailed, err.Error(), report
	}
	report := newBotAssetEvalReport(0, 0, kind, key, res, now)
	if !res.Passed {
		detail := res.Detail
		if detail == "" {
			detail = "evaluation failed"
		}
		report.Detail = detail
		return BotAssetEvalStatusFailed, detail, report
	}
	return BotAssetEvalStatusPassed, res.Detail, report
}

func botAssetEvalAuditDetails(details map[string]any, status, detail string, report *BotAssetEvalReport) map[string]any {
	if details == nil {
		details = map[string]any{}
	}
	details["eval_status"] = status
	if report != nil {
		details["eval_report"] = report
	} else if detail != "" {
		details["eval_result"] = detail
	}
	return details
}

// EvaluateAsset runs the eval cases against the active (or overridden)
// content and returns a structured report without mutating the asset. It is
// the on-demand evaluation path behind the asset evaluate endpoint.
func (s *BotAssetService) EvaluateAsset(ctx context.Context, owner OwnerRef, botID, assetID int64, contentOverride *string, casesOverride *[]BotAssetEvalCase) (BotAssetEvalReport, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotAssetEvalReport{}, err
	}
	asset, err := s.getAssetForOwner(ctx, owner, botID, assetID)
	if err != nil {
		return BotAssetEvalReport{}, err
	}
	content := asset.Content
	if contentOverride != nil {
		content = *contentOverride
		if err := validateBotAssetContent(asset.Kind, content); err != nil {
			return BotAssetEvalReport{}, err
		}
		if asset.Kind == BotAssetKindSkill {
			if err := validateBotSkillContent(content); err != nil {
				return BotAssetEvalReport{}, err
			}
		}
	}
	var cases []BotAssetEvalCase
	if casesOverride != nil {
		cases = *casesOverride
	} else {
		cases, err = parseBotAssetEvalCases(asset.EvalCases)
		if err != nil {
			return BotAssetEvalReport{}, err
		}
	}
	if err := validateBotAssetEvalCases(cases); err != nil {
		return BotAssetEvalReport{}, err
	}
	if !botAssetKindUsesEval(asset.Kind) {
		res := BotAssetEvalResult{Passed: true, Detail: "asset kind does not use eval", CaseCount: len(cases), Evaluator: "skipped"}
		return *newBotAssetEvalReport(asset.ID, asset.CurrentVersion, asset.Kind, asset.Key, res, s.now()), nil
	}
	if len(cases) == 0 || s.evaluator == nil {
		res := BotAssetEvalResult{Passed: true, Detail: "no eval cases", CaseCount: len(cases), Evaluator: "skipped"}
		return *newBotAssetEvalReport(asset.ID, asset.CurrentVersion, asset.Kind, asset.Key, res, s.now()), nil
	}
	res, evalErr := s.evaluator.EvaluateBotAsset(ctx, BotAssetEvalRequest{
		Bot: bot, AssetKind: asset.Kind, AssetKey: asset.Key, Content: content, PreviousContent: asset.Content, Cases: cases,
	})
	if evalErr != nil {
		res = BotAssetEvalResult{Passed: false, Detail: evalErr.Error(), CaseCount: len(cases), Evaluator: "error"}
	}
	report := newBotAssetEvalReport(asset.ID, asset.CurrentVersion, asset.Kind, asset.Key, res, s.now())
	if !res.Passed && report.Detail == "" {
		report.Detail = "evaluation failed"
	}
	return *report, nil
}

// CreateOwnerAsset creates a Bot asset explicitly through the owner path.
// soul_core is allowed only here (locked to the bot); governance targets are
// rejected.
func (s *BotAssetService) CreateOwnerAsset(ctx context.Context, in CreateBotAssetInput) (BotAssetModifyResult, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	kind := normalizeBotAssetKind(in.Kind)
	if IsLockedBotAssetKind(kind) && kind != BotAssetKindSoulCore {
		return BotAssetModifyResult{}, ErrBotAssetTargetLocked
	}
	if !IsKnownBotAssetKind(kind) {
		return BotAssetModifyResult{}, ErrBotAssetInvalidKind
	}
	key := normalizeBotAssetKey(in.Key)
	if !validBotAssetKey(key) {
		return BotAssetModifyResult{}, ErrBotAssetInvalidKey
	}
	if err := validateBotAssetContent(kind, in.Content); err != nil {
		return BotAssetModifyResult{}, err
	}
	if kind == BotAssetKindSkill {
		if err := validateBotSkillContent(in.Content); err != nil {
			return BotAssetModifyResult{}, err
		}
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "bot"
	}
	if scope != "bot" && scope != "project" {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	var projectID sql.NullInt64
	if in.ProjectID != nil && *in.ProjectID > 0 {
		projectID = sql.NullInt64{Int64: *in.ProjectID, Valid: true}
	}
	if kind == BotAssetKindSkill {
		normalizedScope, pid, serr := validateBotSkillScope(ctx, s.q, in.Owner, bot.ID, in.Scope, in.ProjectID)
		if serr != nil {
			return BotAssetModifyResult{}, serr
		}
		scope = normalizedScope
		projectID = pid
	}
	if _, err := s.q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: kind, Key: key,
	}); err == nil {
		return BotAssetModifyResult{}, ErrBotAssetVersionConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, err
	}
	evalCases, err := marshalBotAssetEvalCases(in.EvalCases)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = in.Meta.sourceType(BotAssetSourceOwnerEdit)
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotAssetModifyResult{}, ErrBotAssetInvalidSource
	}
	actor := in.Meta.actor(BotAssetActorOwner)
	sourceRef := in.Meta.sourceRef(in.SourceRef)
	evalStatus, evalResult, evalReport := s.runAssetEvalReport(ctx, bot, kind, key, in.Content, "", in.EvalCases)
	if evalStatus == BotAssetEvalStatusFailed {
		if evalReport != nil {
			evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = kind, key, 1
		}
		return BotAssetModifyResult{}, s.recordDeniedDetails(ctx, bot, BotAuditEventEvalRun, actor,
			sourceType, sourceRef, nil, kind, key, 1, "eval failed", ErrBotAssetEvalFailed,
			botAssetEvalAuditDetails(nil, evalStatus, evalResult, evalReport))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	asset, err := tq.CreateBotAsset(ctx, store.CreateBotAssetParams{
		BotID:          bot.ID,
		OwnerType:      bot.OwnerType,
		OwnerID:        bot.OwnerID,
		Kind:           kind,
		Key:            key,
		Name:           trimAssetName(in.Name, key),
		Description:    strings.TrimSpace(in.Description),
		Content:        in.Content,
		Scope:          scope,
		ProjectID:      projectID,
		Status:         "active",
		Locked:         assetLockedFlag(kind),
		CurrentVersion: 1,
		EvalCases:      evalCases,
		Metadata:       "{}",
	})
	if err != nil {
		// A concurrent create wins the UNIQUE(bot_id, kind, key) race.
		return BotAssetModifyResult{}, ErrBotAssetVersionConflict
	}
	version, err := tq.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     asset.ID,
		BotID:       bot.ID,
		Version:     1,
		Content:     in.Content,
		Diff:        computeBotAssetDiff("", in.Content),
		Summary:     trimAssetSummary(in.SourceRef),
		Author:      actor,
		SourceType:  sourceType,
		SourceRef:   sourceRef,
		BaseVersion: 0,
		Status:      BotAssetVersionStatusApplied,
		EvalStatus:  evalStatus,
		EvalResult:  evalResult,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	assetID := asset.ID
	if evalReport != nil {
		evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = assetID, kind, key, 1
	}
	ev, err := s.appendAudit(ctx, tq, bot, BotAuditEventAssetCreate, actor, sourceType, sourceRef,
		&assetID, kind, key, 1, BotAuditOutcomeAllowed, "", botAssetEvalAuditDetails(
			map[string]any{"content_bytes": len(in.Content)}, evalStatus, evalResult, evalReport))
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	s.refreshBotRuntimeContext(ctx, in.Owner, bot.ID)
	return BotAssetModifyResult{Asset: &asset, Version: version, AuditEvent: ev, EvalReport: evalReport}, nil
}

// UpdateOwnerAsset updates an existing asset explicitly through the owner path.
func (s *BotAssetService) UpdateOwnerAsset(ctx context.Context, in UpdateBotAssetInput) (BotAssetModifyResult, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	asset, err := s.getAssetForOwner(ctx, in.Owner, in.BotID, in.AssetID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := validateBotAssetContent(asset.Kind, in.Content); err != nil {
		return BotAssetModifyResult{}, err
	}
	if asset.Kind == BotAssetKindSkill {
		if err := validateBotSkillContent(in.Content); err != nil {
			return BotAssetModifyResult{}, err
		}
	}
	base := asset.CurrentVersion
	if in.BaseVersion != nil {
		base = *in.BaseVersion
	}
	actor := in.Meta.actor(BotAssetActorOwner)
	sourceType := in.Meta.sourceType(BotAssetSourceOwnerEdit)
	if strings.TrimSpace(in.SourceType) != "" {
		if !IsValidBotAssetSource(in.SourceType) {
			return BotAssetModifyResult{}, ErrBotAssetInvalidSource
		}
		sourceType = strings.TrimSpace(in.SourceType)
	}
	assetID := asset.ID
	if base != asset.CurrentVersion {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, actor,
			sourceType, in.SourceRef, &assetID, asset.Kind, asset.Key, asset.CurrentVersion+1,
			"version conflict", ErrBotAssetVersionConflict)
	}
	evalCasesStr := asset.EvalCases
	var cases []BotAssetEvalCase
	if in.EvalCases != nil {
		evalCasesStr, err = marshalBotAssetEvalCases(*in.EvalCases)
		if err != nil {
			return BotAssetModifyResult{}, err
		}
		cases = *in.EvalCases
	} else {
		cases, err = parseBotAssetEvalCases(asset.EvalCases)
		if err != nil {
			return BotAssetModifyResult{}, err
		}
	}
	evalStatus, evalResult, evalReport := s.runAssetEvalReport(ctx, bot, asset.Kind, asset.Key, in.Content, asset.Content, cases)
	if evalStatus == BotAssetEvalStatusFailed {
		if evalReport != nil {
			evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = asset.ID, asset.Kind, asset.Key, base+1
		}
		_, _ = s.recordFailedAssetVersion(ctx, asset.ID, bot.ID, base+1, base, in.Content, asset.Content,
			in.Summary, actor, sourceType, in.SourceRef, evalResult)
		return BotAssetModifyResult{}, s.recordDeniedDetails(ctx, bot, BotAuditEventAssetUpdateDenied, actor,
			sourceType, in.SourceRef, &assetID, asset.Kind, asset.Key, base+1,
			"eval failed", ErrBotAssetEvalFailed,
			botAssetEvalAuditDetails(nil, evalStatus, evalResult, evalReport))
	}
	name := asset.Name
	if in.Name != nil {
		name = trimAssetName(*in.Name, asset.Key)
	}
	description := asset.Description
	if in.Description != nil {
		description = strings.TrimSpace(*in.Description)
	}
	newVersion := base + 1
	sourceRef := in.Meta.sourceRef(in.SourceRef)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	updated, err := tq.UpdateBotAssetContent(ctx, store.UpdateBotAssetContentParams{
		Content: in.Content, CurrentVersion: newVersion, ID: asset.ID, CurrentVersion_2: base,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, actor,
			sourceType, sourceRef, &assetID, asset.Kind, asset.Key, newVersion,
			"version conflict", ErrBotAssetVersionConflict)
	}
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	status := updated.Status
	if status == "draft" {
		status = "active"
	}
	updated, err = tq.UpdateBotAssetMeta(ctx, store.UpdateBotAssetMetaParams{
		Name: name, Description: description, Status: status, EvalCases: evalCasesStr, ID: updated.ID,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	version, err := tq.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     asset.ID,
		BotID:       bot.ID,
		Version:     newVersion,
		Content:     in.Content,
		Diff:        computeBotAssetDiff(asset.Content, in.Content),
		Summary:     trimAssetSummary(in.Summary),
		Author:      actor,
		SourceType:  sourceType,
		SourceRef:   sourceRef,
		BaseVersion: base,
		Status:      BotAssetVersionStatusApplied,
		EvalStatus:  evalStatus,
		EvalResult:  evalResult,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if evalReport != nil {
		evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = asset.ID, asset.Kind, asset.Key, newVersion
	}
	ev, err := s.appendAudit(ctx, tq, bot, BotAuditEventAssetUpdate, actor, sourceType, sourceRef,
		&assetID, asset.Kind, asset.Key, newVersion, BotAuditOutcomeAllowed, "", botAssetEvalAuditDetails(
			map[string]any{"base_version": base, "content_bytes": len(in.Content), "eval_status": evalStatus}, evalStatus, evalResult, evalReport))
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	s.refreshBotRuntimeContext(ctx, in.Owner, bot.ID)
	return BotAssetModifyResult{Asset: &updated, Version: version, AuditEvent: ev, EvalReport: evalReport}, nil
}

func (s *BotAssetService) checkRateLimit(ctx context.Context, botID int64) error {
	since := s.now().UTC().Add(-time.Hour)
	versions, err := s.q.ListBotAssetVersionsByBot(ctx, botID)
	if err != nil {
		return err
	}
	count := 0
	for _, v := range versions {
		if v.Status != BotAssetVersionStatusApplied && v.Status != BotAssetVersionStatusPending {
			continue
		}
		if !v.CreatedAt.Before(since) {
			count++
		}
	}
	if count >= s.maxPerHour {
		return ErrBotAssetRateLimited
	}
	return nil
}

type selfModifyPatchValues struct {
	content     string
	summary     string
	name        string
	description string
	hasName     bool
	hasDesc     bool
}

func extractSelfModifyPatch(patch map[string]any) (selfModifyPatchValues, error) {
	var out selfModifyPatchValues
	for k, v := range patch {
		str, ok := v.(string)
		if !ok {
			return out, ErrBotAssetFieldNotAllowed
		}
		switch k {
		case "content":
			out.content = str
		case "summary":
			out.summary = str
		case "name":
			out.name = str
			out.hasName = true
		case "description":
			out.description = str
			out.hasDesc = true
		}
	}
	return out, nil
}

// SelfModify applies a Bot-initiated self-modification through the server-side
// policy gate: verified provenance, capability check, field whitelist, size
// and rate limits, optimistic concurrency, diff, optional eval and audit.
func (s *BotAssetService) SelfModify(ctx context.Context, in SelfModifyBotAssetInput) (BotAssetModifyResult, error) {
	c := in.Context
	if !c.Verified {
		return BotAssetModifyResult{}, ErrBotAssetUnverifiedContext
	}
	if c.Owner.Type == "" || c.BotID <= 0 {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	if c.RunID <= 0 && strings.TrimSpace(c.TriggerRef) == "" {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	sourceType := strings.TrimSpace(c.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceBotReflection
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotAssetModifyResult{}, ErrBotAssetInvalidSource
	}
	bot, err := s.getBotForOwner(ctx, c.Owner, c.BotID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, c.Owner); kerr != nil {
		return BotAssetModifyResult{}, kerr
	} else if enabled {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, normalizeBotAssetKind(in.Kind), normalizeBotAssetKey(in.Key), 0,
			"kill switch enabled", ErrBotKillSwitchEnabled)
	}
	kind := normalizeBotAssetKind(in.Kind)
	if kind == BotAssetKindSoulCore || IsLockedBotAssetKind(kind) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, normalizeBotAssetKey(in.Key), 0, "locked asset", ErrBotAssetLocked)
	}
	if !IsKnownBotAssetKind(kind) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, normalizeBotAssetKey(in.Key), 0, "invalid kind", ErrBotAssetInvalidKind)
	}
	key := normalizeBotAssetKey(in.Key)
	if !validBotAssetKey(key) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "invalid key", ErrBotAssetInvalidKey)
	}
	if err := checkBotAssetPatch(in.Patch); err != nil {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "patch rejected", err)
	}
	values, err := extractSelfModifyPatch(in.Patch)
	if err != nil {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "patch value type", err)
	}
	if err := validateBotAssetContent(kind, values.content); err != nil {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "content rejected", err)
	}
	if kind == BotAssetKindSkill {
		if err := validateBotSkillContent(values.content); err != nil {
			return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
				sourceType, c.TriggerRef, nil, kind, key, 0, "skill validation", err)
		}
	}
	if err := checkBotAssetContentCapability(kind, values.content); err != nil {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "capability check", err)
	}
	if len(in.EvalCases) > 0 {
		if err := validateBotAssetEvalCases(in.EvalCases); err != nil {
			return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
				sourceType, c.TriggerRef, nil, kind, key, 0, "eval cases", err)
		}
	}
	if err := s.checkRateLimit(ctx, bot.ID); err != nil {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, nil, kind, key, 0, "rate limited", err)
	}

	existing, existingErr := s.q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
		BotID: bot.ID, Kind: kind, Key: key,
	})
	assetExists := existingErr == nil
	if existingErr != nil && !errors.Is(existingErr, sql.ErrNoRows) {
		return BotAssetModifyResult{}, existingErr
	}
	if assetExists && (existing.OwnerType != bot.OwnerType || existing.OwnerID != bot.OwnerID) {
		return BotAssetModifyResult{}, ErrBotAssetNotFound
	}
	base := int64(0)
	if assetExists {
		base = existing.CurrentVersion
	}
	if in.BaseVersion != nil && *in.BaseVersion != base {
		var aid *int64
		if assetExists {
			id := existing.ID
			aid = &id
		}
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
			sourceType, c.TriggerRef, aid, kind, key, base+1, "version conflict", ErrBotAssetVersionConflict)
	}
	newVersion := base + 1

	// Untrusted external content can only become a pending, audited proposal.
	if IsUntrustedBotAssetSource(sourceType) {
		return s.proposePendingSelfModification(ctx, bot, existing, assetExists, kind, key, base, newVersion,
			values, c, sourceType)
	}

	evalCases := in.EvalCases
	if len(evalCases) == 0 && assetExists {
		parsed, perr := parseBotAssetEvalCases(existing.EvalCases)
		if perr != nil {
			return BotAssetModifyResult{}, perr
		}
		evalCases = parsed
	}
	previous := ""
	if assetExists {
		previous = existing.Content
	}
	evalStatus, evalResult, evalReport := s.runAssetEvalReport(ctx, bot, kind, key, values.content, previous, evalCases)
	if evalStatus == BotAssetEvalStatusFailed {
		var assetID *int64
		if assetExists {
			id := existing.ID
			assetID = &id
			if evalReport != nil {
				evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = existing.ID, kind, key, newVersion
			}
			// Record the failed attempt without touching the active version.
			_, _ = s.recordFailedAssetVersion(ctx, existing.ID, bot.ID, newVersion, base, values.content, previous,
				values.summary, BotAssetActorBot, sourceType, c.TriggerRef, evalResult)
		}
		return BotAssetModifyResult{}, s.recordDeniedDetails(ctx, bot, BotAuditEventEvalRun, BotAssetActorBot,
			sourceType, c.TriggerRef, assetID, kind, key, newVersion, "eval failed", ErrBotAssetEvalFailed,
			botAssetEvalAuditDetails(nil, evalStatus, evalResult, evalReport))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	var asset store.BotAsset
	var eventType string
	if assetExists {
		asset, err = tq.UpdateBotAssetContent(ctx, store.UpdateBotAssetContentParams{
			Content: values.content, CurrentVersion: newVersion, ID: existing.ID, CurrentVersion_2: base,
		})
		if errors.Is(err, sql.ErrNoRows) {
			id := existing.ID
			return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
				sourceType, c.TriggerRef, &id, kind, key, newVersion, "version conflict", ErrBotAssetVersionConflict)
		}
		if err != nil {
			return BotAssetModifyResult{}, err
		}
		name := asset.Name
		if values.hasName {
			name = trimAssetName(values.name, key)
		}
		description := asset.Description
		if values.hasDesc {
			description = strings.TrimSpace(values.description)
		}
		if values.hasName || values.hasDesc || asset.Status == "draft" || len(in.EvalCases) > 0 {
			status := asset.Status
			if status == "draft" {
				status = "active"
			}
			evalCasesStr := asset.EvalCases
			if len(in.EvalCases) > 0 {
				merged, merr := marshalBotAssetEvalCases(in.EvalCases)
				if merr != nil {
					return BotAssetModifyResult{}, merr
				}
				evalCasesStr = merged
			}
			asset, err = tq.UpdateBotAssetMeta(ctx, store.UpdateBotAssetMetaParams{
				Name: name, Description: description, Status: status, EvalCases: evalCasesStr, ID: asset.ID,
			})
			if err != nil {
				return BotAssetModifyResult{}, err
			}
		}
		eventType = BotAuditEventAssetUpdate
	} else {
		evalCasesStr, merr := marshalBotAssetEvalCases(in.EvalCases)
		if merr != nil {
			return BotAssetModifyResult{}, merr
		}
		asset, err = tq.CreateBotAsset(ctx, store.CreateBotAssetParams{
			BotID:          bot.ID,
			OwnerType:      bot.OwnerType,
			OwnerID:        bot.OwnerID,
			Kind:           kind,
			Key:            key,
			Name:           trimAssetName(values.name, key),
			Description:    strings.TrimSpace(values.description),
			Content:        values.content,
			Scope:          "bot",
			Status:         "active",
			Locked:         0,
			CurrentVersion: newVersion,
			EvalCases:      evalCasesStr,
			Metadata:       "{}",
		})
		if err != nil {
			return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetUpdateDenied, BotAssetActorBot,
				sourceType, c.TriggerRef, nil, kind, key, newVersion, "concurrent create", ErrBotAssetVersionConflict)
		}
		eventType = BotAuditEventAssetCreate
	}
	version, err := tq.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     asset.ID,
		BotID:       bot.ID,
		Version:     newVersion,
		Content:     values.content,
		Diff:        computeBotAssetDiff(previous, values.content),
		Summary:     trimAssetSummary(values.summary),
		Author:      BotAssetActorBot,
		SourceType:  sourceType,
		SourceRef:   c.TriggerRef,
		BaseVersion: base,
		Status:      BotAssetVersionStatusApplied,
		EvalStatus:  evalStatus,
		EvalResult:  evalResult,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	assetID := asset.ID
	if evalReport != nil {
		evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = assetID, kind, key, newVersion
	}
	ev, err := s.appendAudit(ctx, tq, bot, eventType, BotAssetActorBot, sourceType, c.TriggerRef,
		&assetID, kind, key, newVersion, BotAuditOutcomeAllowed, "", botAssetEvalAuditDetails(
			map[string]any{
				"run_id": c.RunID, "trigger_type": c.TriggerType, "base_version": base,
				"content_bytes": len(values.content), "fields": sortedPatchKeys(in.Patch),
			}, evalStatus, evalResult, evalReport))
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	s.refreshBotRuntimeContext(ctx, c.Owner, bot.ID)
	return BotAssetModifyResult{Asset: &asset, Version: version, AuditEvent: ev, EvalReport: evalReport}, nil
}

func (s *BotAssetService) proposePendingSelfModification(
	ctx context.Context, bot store.Bot, existing store.BotAsset, assetExists bool,
	kind, key string, base, newVersion int64, values selfModifyPatchValues,
	c BotAssetModifyContext, sourceType string,
) (BotAssetModifyResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	asset := existing
	if !assetExists {
		// Create an inactive draft shell so the proposal can be reviewed and
		// approved later without ever becoming effective automatically.
		asset, err = tq.CreateBotAsset(ctx, store.CreateBotAssetParams{
			BotID:          bot.ID,
			OwnerType:      bot.OwnerType,
			OwnerID:        bot.OwnerID,
			Kind:           kind,
			Key:            key,
			Name:           trimAssetName(values.name, key),
			Description:    strings.TrimSpace(values.description),
			Content:        "",
			Scope:          "bot",
			Status:         "draft",
			Locked:         0,
			CurrentVersion: 0,
			EvalCases:      "[]",
			Metadata:       "{}",
		})
		if err != nil {
			return BotAssetModifyResult{}, ErrBotAssetVersionConflict
		}
	} else if existing.Status != "active" {
		return BotAssetModifyResult{}, ErrBotAssetVersionConflict
	}
	previous := asset.Content
	summary := trimAssetSummary(values.summary)
	if summary == "" {
		summary = "external content proposal (requires owner approval)"
	}
	version, err := tq.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     asset.ID,
		BotID:       bot.ID,
		Version:     newVersion,
		Content:     values.content,
		Diff:        computeBotAssetDiff(previous, values.content),
		Summary:     summary,
		Author:      BotAssetActorBot,
		SourceType:  sourceType,
		SourceRef:   c.TriggerRef,
		BaseVersion: base,
		Status:      BotAssetVersionStatusPending,
		EvalStatus:  BotAssetEvalStatusNotRun,
		EvalResult:  "",
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	assetID := asset.ID
	ev, err := s.appendAudit(ctx, tq, bot, BotAuditEventAssetPendingPropose, BotAssetActorBot, sourceType, c.TriggerRef,
		&assetID, kind, key, newVersion, BotAuditOutcomePending, "untrusted source requires owner approval", map[string]any{
			"run_id": c.RunID, "trigger_type": c.TriggerType, "base_version": base,
			"content_bytes": len(values.content), "fields": sortedPatchKeysFromValues(values),
		})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	return BotAssetModifyResult{Asset: &asset, Version: version, Pending: true, AuditEvent: ev}, nil
}

func sortedPatchKeys(patch map[string]any) []string {
	out := make([]string, 0, len(patch))
	for k := range patch {
		out = append(out, k)
	}
	// Deterministic ordering without importing sort twice elsewhere.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func sortedPatchKeysFromValues(v selfModifyPatchValues) []string {
	out := []string{"content"}
	if v.summary != "" {
		out = append(out, "summary")
	}
	if v.hasName {
		out = append(out, "name")
	}
	if v.hasDesc {
		out = append(out, "description")
	}
	return out
}

// ApprovePendingVersion applies an externally-sourced pending proposal after
// owner approval. The active version must still be the base the proposal was
// made against; otherwise approval fails with a conflict.
func (s *BotAssetService) ApprovePendingVersion(ctx context.Context, owner OwnerRef, botID, versionID int64) (BotAssetModifyResult, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	v, err := s.GetVersion(ctx, owner, botID, versionID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if v.Status != BotAssetVersionStatusPending {
		return BotAssetModifyResult{}, ErrBotAssetVersionNotPending
	}
	asset, err := s.getAssetForOwner(ctx, owner, botID, v.AssetID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	assetID := asset.ID
	if asset.CurrentVersion != v.BaseVersion {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetPendingApprove, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", &assetID, asset.Kind, asset.Key, v.Version, "version conflict", ErrBotAssetVersionConflict)
	}
	cases, perr := parseBotAssetEvalCases(asset.EvalCases)
	if perr != nil {
		return BotAssetModifyResult{}, perr
	}
	evalStatus, evalResult, evalReport := s.runAssetEvalReport(ctx, bot, asset.Kind, asset.Key, v.Content, asset.Content, cases)
	if evalStatus == BotAssetEvalStatusFailed {
		if evalReport != nil {
			evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = asset.ID, asset.Kind, asset.Key, v.Version
		}
		_, _ = s.q.UpdateBotAssetVersionStatus(ctx, store.UpdateBotAssetVersionStatusParams{
			Status: BotAssetVersionStatusFailed, EvalStatus: BotAssetEvalStatusFailed, EvalResult: evalResult, ID: v.ID,
		})
		return BotAssetModifyResult{}, s.recordDeniedDetails(ctx, bot, BotAuditEventEvalRun, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", &assetID, asset.Kind, asset.Key, v.Version, "eval failed", ErrBotAssetEvalFailed,
			botAssetEvalAuditDetails(nil, evalStatus, evalResult, evalReport))
	}
	newVersion := asset.CurrentVersion + 1
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	updated, err := tq.UpdateBotAssetContent(ctx, store.UpdateBotAssetContentParams{
		Content: v.Content, CurrentVersion: newVersion, ID: asset.ID, CurrentVersion_2: asset.CurrentVersion,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetPendingApprove, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", &assetID, asset.Kind, asset.Key, v.Version, "version conflict", ErrBotAssetVersionConflict)
	}
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if updated.Status == "draft" {
		updated, err = tq.UpdateBotAssetMeta(ctx, store.UpdateBotAssetMetaParams{
			Name: updated.Name, Description: updated.Description, Status: "active", EvalCases: updated.EvalCases, ID: updated.ID,
		})
		if err != nil {
			return BotAssetModifyResult{}, err
		}
	}
	applied, err := tq.ApplyBotAssetVersion(ctx, v.ID)
	if err != nil {
		return BotAssetModifyResult{}, ErrBotAssetVersionConflict
	}
	// Align the applied record with the actual applied version number and eval.
	applied, err = tq.UpdateBotAssetVersionStatus(ctx, store.UpdateBotAssetVersionStatusParams{
		Status: BotAssetVersionStatusApplied, EvalStatus: evalStatus, EvalResult: evalResult, ID: applied.ID,
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if applied.Version != newVersion {
		// The pending row carried version base+1; keep the invariant explicit.
		return BotAssetModifyResult{}, ErrBotAssetVersionConflict
	}
	if evalReport != nil {
		evalReport.AssetID, evalReport.AssetKind, evalReport.AssetKey, evalReport.Version = asset.ID, asset.Kind, asset.Key, newVersion
	}
	ev, err := s.appendAudit(ctx, tq, bot, BotAuditEventAssetPendingApprove, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, v.SourceRef, &assetID, asset.Kind, asset.Key, newVersion,
		BotAuditOutcomeAllowed, "", botAssetEvalAuditDetails(
			map[string]any{"proposed_by": v.Author, "proposal_source": v.SourceType}, evalStatus, evalResult, evalReport))
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	s.refreshBotRuntimeContext(ctx, owner, bot.ID)
	return BotAssetModifyResult{Asset: &updated, Version: applied, AuditEvent: ev, EvalReport: evalReport}, nil
}

func (s *BotAssetService) RejectPendingVersion(ctx context.Context, owner OwnerRef, botID, versionID int64, reason string) (store.BotAssetVersion, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotAssetVersion{}, err
	}
	v, err := s.GetVersion(ctx, owner, botID, versionID)
	if err != nil {
		return store.BotAssetVersion{}, err
	}
	if v.Status != BotAssetVersionStatusPending {
		return store.BotAssetVersion{}, ErrBotAssetVersionNotPending
	}
	updated, err := s.q.UpdateBotAssetVersionStatus(ctx, store.UpdateBotAssetVersionStatusParams{
		Status: BotAssetVersionStatusRejected, EvalStatus: v.EvalStatus, EvalResult: reason, ID: v.ID,
	})
	if err != nil {
		return store.BotAssetVersion{}, err
	}
	asset, _ := s.getAssetForOwner(ctx, owner, botID, v.AssetID)
	assetID := v.AssetID
	_, _ = s.appendAudit(ctx, s.q, bot, BotAuditEventAssetPendingReject, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, "", &assetID, asset.Kind, asset.Key, v.Version,
		BotAuditOutcomeDenied, reason, map[string]any{"proposal_source": v.SourceType})
	return updated, nil
}

// RollbackAsset creates a new applied version from the target version's
// content; history is never deleted.
func (s *BotAssetService) RollbackAsset(ctx context.Context, owner OwnerRef, botID, assetID, targetVersion int64, summary string) (BotAssetModifyResult, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	asset, err := s.getAssetForOwner(ctx, owner, botID, assetID)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	target, err := s.q.GetAppliedBotAssetVersion(ctx, store.GetAppliedBotAssetVersionParams{
		AssetID: asset.ID, Version: targetVersion,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, ErrBotAssetVersionNotFound
	}
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := validateBotAssetContent(asset.Kind, target.Content); err != nil {
		return BotAssetModifyResult{}, err
	}
	base := asset.CurrentVersion
	newVersion := base + 1
	if strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("rollback to v%d", targetVersion)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	defer tx.Rollback()
	tq := tx.Queries()
	updated, err := tq.UpdateBotAssetContent(ctx, store.UpdateBotAssetContentParams{
		Content: target.Content, CurrentVersion: newVersion, ID: asset.ID, CurrentVersion_2: base,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, s.recordDenied(ctx, bot, BotAuditEventAssetRollback, BotAssetActorOwner,
			BotAssetSourceOwnerEdit, "", &assetID, asset.Kind, asset.Key, newVersion, "version conflict", ErrBotAssetVersionConflict)
	}
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	version, err := tq.CreateBotAssetVersion(ctx, store.CreateBotAssetVersionParams{
		AssetID:     asset.ID,
		BotID:       bot.ID,
		Version:     newVersion,
		Content:     target.Content,
		Diff:        computeBotAssetDiff(asset.Content, target.Content),
		Summary:     trimAssetSummary(summary),
		Author:      BotAssetActorOwner,
		SourceType:  BotAssetSourceOwnerEdit,
		SourceRef:   fmt.Sprintf("rollback:%d", targetVersion),
		BaseVersion: base,
		Status:      BotAssetVersionStatusApplied,
		EvalStatus:  BotAssetEvalStatusSkipped,
		EvalResult:  "",
	})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	ev, err := s.appendAudit(ctx, tq, bot, BotAuditEventAssetRollback, BotAssetActorOwner, BotAssetSourceOwnerEdit,
		version.SourceRef, &assetID, asset.Kind, asset.Key, newVersion, BotAuditOutcomeAllowed, "",
		map[string]any{"target_version": targetVersion, "base_version": base})
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BotAssetModifyResult{}, err
	}
	s.refreshBotRuntimeContext(ctx, owner, bot.ID)
	return BotAssetModifyResult{Asset: &updated, Version: version, AuditEvent: ev}, nil
}

// BotAssetDigest returns a stable digest of the active asset set for a Bot,
// suitable for recording on runs.
func (s *BotAssetService) BotAssetDigest(ctx context.Context, owner OwnerRef, botID int64) (string, error) {
	assets, err := s.ListAssets(ctx, owner, botID)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, a := range assets {
		if a.Status != "active" {
			continue
		}
		fmt.Fprintf(h, "%s/%s@%d:%s\n", a.Kind, a.Key, a.CurrentVersion, a.Content)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WorkspaceSelfModifyInput is the MCP/conversation entry to Bot
// self-modification. The Bot and Owner are derived server-side from the
// authenticated workspace (never from the request body). SourceType is an
// optional caller hint that can only add restriction (an untrusted value is
// honoured); trust is decided from server-observed workspace provenance.
type WorkspaceSelfModifyInput struct {
	WorkspaceID int64
	Kind        string
	Key         string
	Patch       map[string]any
	BaseVersion *int64
	EvalCases   []BotAssetEvalCase
	SourceType  string
}

// SelfModifyFromWorkspace resolves the Bot that owns the workspace (main or
// task workspace) and applies the modification through the policy gate with a
// server-verified context bound to that Bot, Owner and workspace trigger.
func (s *BotAssetService) SelfModifyFromWorkspace(ctx context.Context, in WorkspaceSelfModifyInput) (BotAssetModifyResult, error) {
	if in.WorkspaceID <= 0 {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	wsRef := sql.NullInt64{Int64: in.WorkspaceID, Valid: true}
	ws, err := s.q.GetWorkspace(ctx, in.WorkspaceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BotAssetModifyResult{}, ErrBotAssetInvalidContext
		}
		return BotAssetModifyResult{}, err
	}
	bot, err := s.q.GetBotByMainWorkspace(ctx, wsRef)
	if errors.Is(err, sql.ErrNoRows) {
		bot, err = s.q.GetBotByTaskWorkspace(ctx, wsRef)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	if err != nil {
		return BotAssetModifyResult{}, err
	}
	if bot.OwnerType != ws.OwnerType || bot.OwnerID != ws.OwnerID {
		return BotAssetModifyResult{}, ErrBotAssetInvalidContext
	}
	derivedSource, _ := s.DeriveWorkspaceSource(ctx, in.WorkspaceID)
	sourceType, serr := resolveSelfModifySource(derivedSource, in.SourceType)
	if serr != nil {
		return BotAssetModifyResult{}, serr
	}
	var runID int64
	if task, terr := s.q.GetBotTaskByWorkspace(ctx, wsRef); terr == nil && task.BotRunID.Valid {
		runID = task.BotRunID.Int64
	}
	return s.SelfModify(ctx, SelfModifyBotAssetInput{
		Context: BotAssetModifyContext{
			Owner:       OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID},
			BotID:       bot.ID,
			RunID:       runID,
			TriggerType: "mcp_workspace",
			TriggerRef:  fmt.Sprintf("workspace:%d", in.WorkspaceID),
			SourceType:  sourceType,
			Verified:    true,
		},
		Kind:        in.Kind,
		Key:         in.Key,
		Patch:       in.Patch,
		BaseVersion: in.BaseVersion,
		EvalCases:   in.EvalCases,
	})
}

// ContextResolver returns a BotAssetResolver that reads default SOUL-core /
// SOUL-learned / working-policy assets and falls back to settings fields for
// any asset not created yet. Allowed tools/connectors always come from the
// locked settings resolver and are never influenced by editable assets.
func (s *BotAssetService) ContextResolver() BotAssetResolver {
	return &botAssetContextResolver{svc: s}
}

type botAssetContextResolver struct {
	svc *BotAssetService
}

func (r *botAssetContextResolver) ResolveBotContextAssets(ctx context.Context, owner OwnerRef, bot store.Bot, projectID int64) (BotContextAssetSet, error) {
	set, err := (settingsBotAssetResolver{}).ResolveBotContextAssets(ctx, owner, bot, projectID)
	if err != nil {
		return set, err
	}
	lookup := func(kind string) string {
		asset, err := r.svc.q.GetBotAssetByKindKey(ctx, store.GetBotAssetByKindKeyParams{
			BotID: bot.ID, Kind: kind, Key: "default",
		})
		if err != nil || asset.Status != "active" || strings.TrimSpace(asset.Content) == "" {
			return ""
		}
		if asset.OwnerType != bot.OwnerType || asset.OwnerID != bot.OwnerID {
			return ""
		}
		if !botAssetAllowedForProject(asset, projectID) {
			return ""
		}
		return strings.TrimSpace(asset.Content)
	}
	if v := lookup(BotAssetKindSoulCore); v != "" {
		set.SoulCore = v
	}
	if v := lookup(BotAssetKindSoulLearned); v != "" {
		set.SoulLearned = v
	}
	if v := lookup(BotAssetKindWorkingPolicy); v != "" {
		set.WorkingPolicy = v
	}
	set.SOPs = loadBotSOPs(ctx, r.svc.q, bot, projectID)
	// Explicit connector grants are surfaced by key/operation only. Credential
	// references and target internals never enter the prompt context.
	if conns, err := r.svc.q.ListEnabledBotConnectorsByBotForOwner(ctx, store.ListEnabledBotConnectorsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: bot.OwnerType, OwnerID: bot.OwnerID,
	}); err == nil && len(conns) > 0 {
		seen := map[string]bool{}
		merged := make([]string, 0, len(set.AllowedConnectors)+len(conns))
		for _, existing := range set.AllowedConnectors {
			seen[existing] = true
			merged = append(merged, existing)
		}
		for _, c := range conns {
			if !seen[c.Key] {
				seen[c.Key] = true
				merged = append(merged, c.Key)
			}
		}
		set.AllowedConnectors = merged
	}
	return set, nil
}
