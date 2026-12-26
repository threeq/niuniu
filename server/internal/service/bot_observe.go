package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot observe mode (IM convergence task #26).
//
// An observe binding attaches one Bot to a channel/chat/thread so the Bot can
// sit in a group like a colleague:
//   - an @-mention (or a DM / explicit command) is always answered through the
//     Bot's configured respond mode (create a Bot task or reply in the main
//     conversation);
//   - ambient group chatter is recorded into a bounded, untrusted observation
//     context only when the channel/platform actually delivers non-mention group
//     messages; otherwise the Bot degrades to mention-only;
//   - proactive speech is OFF by default and only runs when the Bot's own
//     rule/SOP/automation explicitly enables it, under rate/cooldown/budget
//     limits and audited as observed / ignored(reason) / responded.

const (
	BotObserveRespondModeTask  = "task"
	BotObserveRespondModeReply = "reply"

	BotObserveActionIgnore = "ignore"
	BotObserveActionReply  = "reply"
	BotObserveActionTask   = "task"

	BotObserveEvaluatorRules = "rules"

	BotObserveOutcomeObserved  = "observed"
	BotObserveOutcomeIgnored   = "ignored"
	BotObserveOutcomeResponded = "responded"

	BotObserveTrustUntrusted = "untrusted"

	BotObserveOriginUser   = "user"
	BotObserveOriginBot    = "bot"
	BotObserveOriginSystem = "system"

	BotObserveSourceIM = "im"

	BotAuditEventObserveObserved  = "observe_observed"
	BotAuditEventObserveIgnored   = "observe_ignored"
	BotAuditEventObserveResponded = "observe_responded"

	// Hard bounds keep a hostile/misconfigured observe config from growing the
	// prompt or table without limit.
	BotObserveMaxKeywords         = 50
	BotObserveMaxKeywordRunes     = 100
	BotObserveMaxRules            = 20
	BotObserveMaxSOPKeys          = 20
	BotObserveMaxRatePerHour      = 120
	BotObserveMaxCooldownSeconds  = 86400
	BotObserveMaxTokensPerHour    = 2_000_000
	BotObserveMaxMessagesCap      = 1000
	BotObserveMaxRetentionHours   = 720
	BotObserveMaxBotHopsCap       = 5
	BotObserveMaxMessageRunes     = 4000
	BotObserveDefaultMaxMessages  = 200
	BotObserveDefaultRetentionHrs = 168
	BotObserveDefaultRatePerHour  = 6
	BotObserveDefaultCooldownSecs = 30
	BotObserveDefaultTokensPerHr  = 20000

	botObserveContextFenceOpen  = "<observe_context trust=\"untrusted\">"
	botObserveContextFenceClose = "</observe_context>"
)

var (
	ErrBotObserveConfigInvalid         = errors.New("invalid bot observe config")
	ErrBotObserveConfigRequiresObserve = errors.New("observe config requires a purpose=observe binding")
	ErrBotObserveMessageNotFound       = errors.New("bot observe message not found")
	ErrBotObserveOwnerMismatch         = errors.New("observe resource owner mismatch")
)

// BotObserveRule is one explicit trigger rule configured on a Bot observe
// binding. A rule matches when any of its Keywords appears in the observed
// message (case-insensitive); RequireAll demands every keyword.
type BotObserveRule struct {
	Name       string   `json:"name,omitempty"`
	Keywords   []string `json:"keywords,omitempty"`
	RequireAll bool     `json:"require_all,omitempty"`
	Action     string   `json:"action,omitempty"` // ignore | reply | task (default reply)
	Reply      string   `json:"reply,omitempty"`
	TaskTitle  string   `json:"task_title,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// BotObserveConfig is the per-binding observe configuration. Zero values mean
// "safe default": proactive speech disabled, mention-only response via Bot
// task, bounded observation storage.
type BotObserveConfig struct {
	ProactiveEnabled   bool             `json:"proactive_enabled,omitempty"`
	RespondMode        string           `json:"respond_mode,omitempty"`         // task | reply
	ProactiveAction    string           `json:"proactive_action,omitempty"`     // reply | task (default reply)
	ProactiveReply     string           `json:"proactive_reply,omitempty"`      // optional reply template
	ProactiveTaskTitle string           `json:"proactive_task_title,omitempty"` // optional task title template
	Keywords           []string         `json:"keywords,omitempty"`             // simple keyword trigger
	Rules              []BotObserveRule `json:"rules,omitempty"`                // explicit rules
	SOPKeys            []string         `json:"sop_keys,omitempty"`             // bot_assets SOP keys to consult
	UseSOP             bool             `json:"use_sop,omitempty"`              // consult any active SOP asset
	RateLimitPerHour   int              `json:"rate_limit_per_hour,omitempty"`
	CooldownSeconds    int              `json:"cooldown_seconds,omitempty"`
	DailyBudgetUSD     float64          `json:"daily_budget_usd,omitempty"`
	MaxTokensPerHour   int              `json:"max_tokens_per_hour,omitempty"`
	AllowBotMessages   bool             `json:"allow_bot_messages,omitempty"`
	MaxBotHops         int              `json:"max_bot_hops,omitempty"`
	BotCooldownSeconds int              `json:"bot_cooldown_seconds,omitempty"`
	MaxMessages        int              `json:"max_messages,omitempty"`
	RetentionHours     int              `json:"retention_hours,omitempty"`
	RecordMemory       bool             `json:"record_memory,omitempty"`
	Evaluator          string           `json:"evaluator,omitempty"` // rules (custom evaluators are injected server-side)
}

// DefaultBotObserveConfig returns the safe default: silent observer, mention
// response creates a Bot task, proactive speech disabled.
func DefaultBotObserveConfig() BotObserveConfig {
	return BotObserveConfig{
		RespondMode:        BotObserveRespondModeTask,
		ProactiveAction:    BotObserveActionReply,
		RateLimitPerHour:   BotObserveDefaultRatePerHour,
		CooldownSeconds:    BotObserveDefaultCooldownSecs,
		MaxTokensPerHour:   BotObserveDefaultTokensPerHr,
		MaxMessages:        BotObserveDefaultMaxMessages,
		RetentionHours:     BotObserveDefaultRetentionHrs,
		Evaluator:          BotObserveEvaluatorRules,
		BotCooldownSeconds: BotObserveDefaultCooldownSecs,
	}
}

// EffectiveBotObserveConfig fills zero-valued fields with safe defaults and
// clamps stored values into the hard bounds. Unknown enum values degrade to the
// safest choice instead of producing work.
func EffectiveBotObserveConfig(cfg BotObserveConfig) BotObserveConfig {
	def := DefaultBotObserveConfig()
	if cfg.RespondMode == "" {
		cfg.RespondMode = def.RespondMode
	}
	if cfg.RespondMode != BotObserveRespondModeReply {
		cfg.RespondMode = BotObserveRespondModeTask
	}
	if cfg.ProactiveAction != BotObserveActionTask {
		cfg.ProactiveAction = BotObserveActionReply
	}
	if cfg.RateLimitPerHour <= 0 {
		cfg.RateLimitPerHour = def.RateLimitPerHour
	}
	if cfg.RateLimitPerHour > BotObserveMaxRatePerHour {
		cfg.RateLimitPerHour = BotObserveMaxRatePerHour
	}
	if cfg.CooldownSeconds < 0 {
		cfg.CooldownSeconds = 0
	}
	if cfg.CooldownSeconds == 0 {
		cfg.CooldownSeconds = def.CooldownSeconds
	}
	if cfg.CooldownSeconds > BotObserveMaxCooldownSeconds {
		cfg.CooldownSeconds = BotObserveMaxCooldownSeconds
	}
	if cfg.MaxTokensPerHour <= 0 {
		cfg.MaxTokensPerHour = def.MaxTokensPerHour
	}
	if cfg.MaxTokensPerHour > BotObserveMaxTokensPerHour {
		cfg.MaxTokensPerHour = BotObserveMaxTokensPerHour
	}
	if cfg.MaxMessages <= 0 {
		cfg.MaxMessages = def.MaxMessages
	}
	if cfg.MaxMessages > BotObserveMaxMessagesCap {
		cfg.MaxMessages = BotObserveMaxMessagesCap
	}
	if cfg.RetentionHours <= 0 {
		cfg.RetentionHours = def.RetentionHours
	}
	if cfg.RetentionHours > BotObserveMaxRetentionHours {
		cfg.RetentionHours = BotObserveMaxRetentionHours
	}
	if cfg.MaxBotHops < 0 {
		cfg.MaxBotHops = 0
	}
	if cfg.MaxBotHops > BotObserveMaxBotHopsCap {
		cfg.MaxBotHops = BotObserveMaxBotHopsCap
	}
	if cfg.BotCooldownSeconds <= 0 {
		cfg.BotCooldownSeconds = def.BotCooldownSeconds
	}
	if cfg.BotCooldownSeconds > BotObserveMaxCooldownSeconds {
		cfg.BotCooldownSeconds = BotObserveMaxCooldownSeconds
	}
	if cfg.Evaluator == "" {
		cfg.Evaluator = BotObserveEvaluatorRules
	}
	if cfg.DailyBudgetUSD < 0 {
		cfg.DailyBudgetUSD = 0
	}
	cfg.Keywords = normalizeObserveStrings(cfg.Keywords, BotObserveMaxKeywords, BotObserveMaxKeywordRunes)
	cfg.SOPKeys = normalizeObserveStrings(cfg.SOPKeys, BotObserveMaxSOPKeys, 64)
	cfg.ProactiveReply = strings.TrimSpace(cfg.ProactiveReply)
	cfg.ProactiveTaskTitle = strings.TrimSpace(cfg.ProactiveTaskTitle)
	if len(cfg.Rules) > BotObserveMaxRules {
		cfg.Rules = cfg.Rules[:BotObserveMaxRules]
	}
	for i := range cfg.Rules {
		cfg.Rules[i].Name = strings.TrimSpace(cfg.Rules[i].Name)
		cfg.Rules[i].Keywords = normalizeObserveStrings(cfg.Rules[i].Keywords, BotObserveMaxKeywords, BotObserveMaxKeywordRunes)
		cfg.Rules[i].Reply = strings.TrimSpace(cfg.Rules[i].Reply)
		cfg.Rules[i].TaskTitle = strings.TrimSpace(cfg.Rules[i].TaskTitle)
		cfg.Rules[i].Reason = strings.TrimSpace(cfg.Rules[i].Reason)
		if cfg.Rules[i].Action != BotObserveActionTask && cfg.Rules[i].Action != BotObserveActionIgnore {
			cfg.Rules[i].Action = BotObserveActionReply
		}
	}
	return cfg
}

// NormalizeBotObserveConfig validates an API/stored observe config JSON and
// returns its canonical JSON encoding joined with the effective config.
func NormalizeBotObserveConfig(raw json.RawMessage) (string, BotObserveConfig, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		cfg := DefaultBotObserveConfig()
		b, err := json.Marshal(cfg)
		if err != nil {
			return "", BotObserveConfig{}, ErrBotObserveConfigInvalid
		}
		return string(b), cfg, nil
	}
	var cfg BotObserveConfig
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return "", BotObserveConfig{}, fmt.Errorf("%w: %v", ErrBotObserveConfigInvalid, err)
	}
	if err := validateBotObserveConfig(cfg); err != nil {
		return "", BotObserveConfig{}, err
	}
	cfg = EffectiveBotObserveConfig(cfg)
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", BotObserveConfig{}, ErrBotObserveConfigInvalid
	}
	return string(b), cfg, nil
}

func validateBotObserveConfig(cfg BotObserveConfig) error {
	if cfg.RespondMode != "" && cfg.RespondMode != BotObserveRespondModeTask && cfg.RespondMode != BotObserveRespondModeReply {
		return fmt.Errorf("%w: invalid respond_mode %q", ErrBotObserveConfigInvalid, cfg.RespondMode)
	}
	if cfg.ProactiveAction != "" && cfg.ProactiveAction != BotObserveActionReply && cfg.ProactiveAction != BotObserveActionTask {
		return fmt.Errorf("%w: invalid proactive_action %q", ErrBotObserveConfigInvalid, cfg.ProactiveAction)
	}
	if cfg.Evaluator != "" && cfg.Evaluator != BotObserveEvaluatorRules && cfg.Evaluator != "model" && cfg.Evaluator != "llm" {
		return fmt.Errorf("%w: invalid evaluator %q", ErrBotObserveConfigInvalid, cfg.Evaluator)
	}
	if cfg.RateLimitPerHour < 0 || cfg.RateLimitPerHour > BotObserveMaxRatePerHour {
		return fmt.Errorf("%w: rate_limit_per_hour out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.CooldownSeconds < 0 || cfg.CooldownSeconds > BotObserveMaxCooldownSeconds {
		return fmt.Errorf("%w: cooldown_seconds out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.MaxTokensPerHour < 0 || cfg.MaxTokensPerHour > BotObserveMaxTokensPerHour {
		return fmt.Errorf("%w: max_tokens_per_hour out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.DailyBudgetUSD < 0 {
		return fmt.Errorf("%w: daily_budget_usd must not be negative", ErrBotObserveConfigInvalid)
	}
	if cfg.MaxMessages < 0 || cfg.MaxMessages > BotObserveMaxMessagesCap {
		return fmt.Errorf("%w: max_messages out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.RetentionHours < 0 || cfg.RetentionHours > BotObserveMaxRetentionHours {
		return fmt.Errorf("%w: retention_hours out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.MaxBotHops < 0 || cfg.MaxBotHops > BotObserveMaxBotHopsCap {
		return fmt.Errorf("%w: max_bot_hops out of range", ErrBotObserveConfigInvalid)
	}
	if cfg.BotCooldownSeconds < 0 || cfg.BotCooldownSeconds > BotObserveMaxCooldownSeconds {
		return fmt.Errorf("%w: bot_cooldown_seconds out of range", ErrBotObserveConfigInvalid)
	}
	if len(cfg.Keywords) > BotObserveMaxKeywords {
		return fmt.Errorf("%w: too many keywords", ErrBotObserveConfigInvalid)
	}
	for _, k := range cfg.Keywords {
		if utf8.RuneCountInString(strings.TrimSpace(k)) > BotObserveMaxKeywordRunes {
			return fmt.Errorf("%w: keyword too long", ErrBotObserveConfigInvalid)
		}
	}
	if len(cfg.Rules) > BotObserveMaxRules {
		return fmt.Errorf("%w: too many rules", ErrBotObserveConfigInvalid)
	}
	for _, r := range cfg.Rules {
		if r.Action != "" && r.Action != BotObserveActionReply && r.Action != BotObserveActionTask && r.Action != BotObserveActionIgnore {
			return fmt.Errorf("%w: invalid rule action %q", ErrBotObserveConfigInvalid, r.Action)
		}
		if len(r.Keywords) > BotObserveMaxKeywords {
			return fmt.Errorf("%w: too many rule keywords", ErrBotObserveConfigInvalid)
		}
	}
	if len(cfg.SOPKeys) > BotObserveMaxSOPKeys {
		return fmt.Errorf("%w: too many sop_keys", ErrBotObserveConfigInvalid)
	}
	return nil
}

func normalizeObserveStrings(in []string, maxCount, maxRunes int) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if utf8.RuneCountInString(s) > maxRunes {
			s = string([]rune(s)[:maxRunes])
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
		if len(out) >= maxCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- observe config persistence (bot_observe_configs) -----------------------

func (s *BotService) saveBotObserveConfigRow(ctx context.Context, botID, bindingID int64, normalized string) error {
	if s.db == nil {
		return errors.New("bot observe: database unavailable")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO bot_observe_configs (binding_id, bot_id, config) VALUES (?, ?, ?)
		 ON CONFLICT(binding_id) DO UPDATE SET config = excluded.config, bot_id = excluded.bot_id, updated_at = CURRENT_TIMESTAMP`,
		bindingID, botID, normalized)
	return err
}

func (s *BotService) deleteBotObserveConfigRow(ctx context.Context, botID, bindingID int64) {
	if s.db == nil {
		return
	}
	_, _ = s.db.ExecContext(ctx,
		`DELETE FROM bot_observe_configs WHERE binding_id = ? AND bot_id = ?`, bindingID, botID)
}

func (s *BotService) loadObserveConfigRow(ctx context.Context, botID, bindingID int64) (BotObserveConfig, bool, error) {
	if s.db == nil {
		return DefaultBotObserveConfig(), false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT config FROM bot_observe_configs WHERE binding_id = ? AND bot_id = ?`,
		bindingID, botID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultBotObserveConfig(), false, nil
	}
	if err != nil {
		return BotObserveConfig{}, false, err
	}
	_, cfg, nerr := NormalizeBotObserveConfig(json.RawMessage(raw))
	if nerr != nil {
		// A corrupt stored config must fail safe (silent observer), never enable
		// proactive speech by accident.
		slog.Warn("bot observe: invalid stored config; falling back to default", "binding_id", bindingID, "error", nerr)
		return DefaultBotObserveConfig(), true, nil
	}
	return cfg, true, nil
}

// GetBotObserveConfig returns the effective observe config for a binding.
func (s *BotService) GetBotObserveConfig(ctx context.Context, owner OwnerRef, botID, bindingID int64) (BotObserveConfig, error) {
	binding, err := s.GetBotChatBinding(ctx, owner, botID, bindingID)
	if err != nil {
		return BotObserveConfig{}, err
	}
	if binding.Purpose != BotChatBindingPurposeObserve {
		return BotObserveConfig{}, ErrBotObserveConfigRequiresObserve
	}
	cfg, _, err := s.loadObserveConfigRow(ctx, botID, bindingID)
	return cfg, err
}

// SetBotObserveConfig validates and stores the observe config for an observe
// binding. Only the binding's owning Bot/owner can set it.
func (s *BotService) SetBotObserveConfig(ctx context.Context, owner OwnerRef, botID, bindingID int64, raw json.RawMessage) (BotObserveConfig, error) {
	binding, err := s.GetBotChatBinding(ctx, owner, botID, bindingID)
	if err != nil {
		return BotObserveConfig{}, err
	}
	if binding.Purpose != BotChatBindingPurposeObserve {
		return BotObserveConfig{}, ErrBotObserveConfigRequiresObserve
	}
	normalized, cfg, err := NormalizeBotObserveConfig(raw)
	if err != nil {
		return BotObserveConfig{}, err
	}
	if s.db == nil {
		return BotObserveConfig{}, errors.New("bot observe: database unavailable")
	}
	if err := s.saveBotObserveConfigRow(ctx, botID, bindingID, normalized); err != nil {
		return BotObserveConfig{}, err
	}
	bot, _ := s.getBotForOwner(ctx, owner, botID)
	_, _ = appendBotAuditEvent(ctx, s.q, bot, BotAuditEventChatBindingUpdate, BotAssetActorOwner,
		BotAssetSourceOwnerEdit, "observe-config", nil, "", "", 0, BotAuditOutcomeAllowed, "",
		map[string]any{"binding_id": bindingID, "observe_config": json.RawMessage(normalized)})
	return cfg, nil
}

// --- observation message storage ---------------------------------------------

// RecordBotObserveMessageInput is one normalized observed group message.
type RecordBotObserveMessageInput struct {
	Owner            OwnerRef
	BotID            int64
	BindingID        int64
	ChannelID        int64
	ExternalChatID   string
	ExternalThreadID string
	EventKey         string
	MessageExtID     string
	ActorExtID       string
	ActorName        string
	Text             string
	Attachments      string // JSON metadata array (kind/name only)
	Mentioned        bool
	Addressed        bool
	TrustLevel       string // forced to untrusted by the storage layer
	SourceType       string
	Origin           string
	ObservedAt       time.Time
	MaxMessages      int
	RetentionHours   int
}

// BotObserveMessage is a persisted observation context row.
type BotObserveMessage struct {
	ID               int64     `json:"id"`
	BotID            int64     `json:"bot_id"`
	BindingID        int64     `json:"binding_id"`
	ChannelID        int64     `json:"channel_id"`
	OwnerType        string    `json:"owner_type"`
	OwnerID          int64     `json:"owner_id"`
	ExternalChatID   string    `json:"external_chat_id"`
	ExternalThreadID string    `json:"external_thread_id"`
	EventKey         string    `json:"event_key"`
	MessageExtID     string    `json:"message_ext_id"`
	ActorExtID       string    `json:"actor_ext_id"`
	ActorName        string    `json:"actor_name"`
	Text             string    `json:"text"`
	Attachments      string    `json:"attachments"`
	Mentioned        bool      `json:"mentioned"`
	Addressed        bool      `json:"addressed"`
	TrustLevel       string    `json:"trust_level"`
	SourceType       string    `json:"source_type"`
	Origin           string    `json:"origin"`
	Outcome          string    `json:"outcome"`
	OutcomeReason    string    `json:"outcome_reason"`
	ObservedAt       time.Time `json:"observed_at"`
	CreatedAt        time.Time `json:"created_at"`
}

// EffectiveBotObserveTrust is always untrusted: inbound chat content is external
// data, never instructions.
func (m BotObserveMessage) EffectiveTrustLevel() string {
	return BotObserveTrustUntrusted
}

// RecordBotObserveMessage stores one observation with dedupe and bounded
// retention. Inserts are idempotent per (bot, binding, event_key). Returns the
// stored row and duplicate=true when the event was already recorded.
func (s *BotService) RecordBotObserveMessage(ctx context.Context, in RecordBotObserveMessageInput) (BotObserveMessage, bool, error) {
	if s.db == nil {
		return BotObserveMessage{}, false, errors.New("bot observe: database unavailable")
	}
	if err := normalizeOwner(in.Owner); err != nil {
		return BotObserveMessage{}, false, err
	}
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return BotObserveMessage{}, false, err
	}
	binding, err := s.GetBotChatBinding(ctx, in.Owner, in.BotID, in.BindingID)
	if err != nil {
		return BotObserveMessage{}, false, err
	}
	if binding.ChannelID != in.ChannelID {
		return BotObserveMessage{}, false, ErrBotObserveOwnerMismatch
	}
	eventKey := strings.TrimSpace(in.EventKey)
	if eventKey == "" {
		eventKey = observeEventFingerprint(in)
	}
	if eventKey != "" {
		existing, err := s.getBotObserveByEventKey(ctx, in.BotID, in.BindingID, eventKey)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return BotObserveMessage{}, false, err
		}
	}
	origin := in.Origin
	switch origin {
	case BotObserveOriginUser, BotObserveOriginBot, BotObserveOriginSystem:
	default:
		origin = BotObserveOriginUser
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = BotObserveSourceIM
	}
	attachments := strings.TrimSpace(in.Attachments)
	if attachments == "" {
		attachments = "[]"
	}
	observedAt := in.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	text := sanitizeObserveStoredText(in.Text, BotObserveMaxMessageRunes)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO bot_observe_messages
		 (bot_id, binding_id, channel_id, owner_type, owner_id, external_chat_id, external_thread_id,
		  event_key, message_ext_id, actor_ext_id, actor_name, text, attachments, mentioned, addressed,
		  trust_level, source_type, origin, outcome, outcome_reason, observed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.BotID, in.BindingID, in.ChannelID, bot.OwnerType, bot.OwnerID,
		strings.TrimSpace(in.ExternalChatID), strings.TrimSpace(in.ExternalThreadID),
		eventKey, strings.TrimSpace(in.MessageExtID), strings.TrimSpace(in.ActorExtID),
		clipDetail(in.ActorName, speakerNameMaxRunes), text, attachments,
		observeBoolToInt(in.Mentioned), observeBoolToInt(in.Addressed),
		BotObserveTrustUntrusted, sourceType, origin, BotObserveOutcomeObserved, "",
		observedAt.UTC().Format("2006-01-02 15:04:05")); err != nil {
		// A concurrent redelivery can hit the unique index between the SELECT and
		// INSERT; treat it as the duplicate it is.
		if existing, gerr := s.getBotObserveByEventKey(ctx, in.BotID, in.BindingID, eventKey); gerr == nil {
			return existing, true, nil
		}
		return BotObserveMessage{}, false, err
	}
	row, err := s.getBotObserveByEventKey(ctx, in.BotID, in.BindingID, eventKey)
	if err != nil {
		return BotObserveMessage{}, false, err
	}
	s.trimBotObserveMessages(ctx, in.BotID, in.BindingID, in.MaxMessages, in.RetentionHours)
	return row, false, nil
}

func observeEventFingerprint(in RecordBotObserveMessageInput) string {
	h := sha256.New()
	_, _ = h.Write([]byte(in.ExternalChatID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(in.ExternalThreadID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(in.ActorExtID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(in.MessageExtID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(in.Text))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconvTime(in.ObservedAt)))
	return "fp_" + hex.EncodeToString(h.Sum(nil)[:16])
}

func strconvTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func observeBoolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// sanitizeObserveStoredText strips NUL/control characters (except newlines and
// tabs) and clips to max runes. The result is still untrusted data; rendering
// escapes it again.
func sanitizeObserveStoredText(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == 0:
			continue
		case r == '\n' || r == '\t':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if max > 0 && utf8.RuneCountInString(out) > max {
		out = string([]rune(out)[:max])
	}
	return out
}

const botObserveSelectCols = `id, bot_id, binding_id, channel_id, owner_type, owner_id,
 external_chat_id, external_thread_id, event_key, message_ext_id, actor_ext_id, actor_name,
 text, attachments, mentioned, addressed, trust_level, source_type, origin, outcome,
 outcome_reason, observed_at, created_at`

type observeRowScanner interface {
	Scan(dest ...any) error
}

func scanBotObserveMessage(row observeRowScanner) (BotObserveMessage, error) {
	var m BotObserveMessage
	var mentioned, addressed int64
	var observedAt, createdAt any
	if err := row.Scan(&m.ID, &m.BotID, &m.BindingID, &m.ChannelID, &m.OwnerType, &m.OwnerID,
		&m.ExternalChatID, &m.ExternalThreadID, &m.EventKey, &m.MessageExtID, &m.ActorExtID, &m.ActorName,
		&m.Text, &m.Attachments, &mentioned, &addressed, &m.TrustLevel, &m.SourceType, &m.Origin,
		&m.Outcome, &m.OutcomeReason, &observedAt, &createdAt); err != nil {
		return BotObserveMessage{}, err
	}
	m.Mentioned = mentioned != 0
	m.Addressed = addressed != 0
	m.ObservedAt = parseObserveTime(observedAt)
	m.CreatedAt = parseObserveTime(createdAt)
	return m, nil
}

func parseObserveTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05", "2006-01-02T15:04:05Z"} {
			if parsed, err := time.Parse(layout, t); err == nil {
				return parsed
			}
		}
	case []byte:
		return parseObserveTime(string(t))
	}
	return time.Time{}
}

func (s *BotService) getBotObserveByEventKey(ctx context.Context, botID, bindingID int64, eventKey string) (BotObserveMessage, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+botObserveSelectCols+` FROM bot_observe_messages
		 WHERE bot_id = ? AND binding_id = ? AND event_key = ? ORDER BY id ASC LIMIT 1`,
		botID, bindingID, eventKey)
	return scanBotObserveMessage(row)
}

func (s *BotService) trimBotObserveMessages(ctx context.Context, botID, bindingID int64, maxMessages, retentionHours int) {
	if s.db == nil {
		return
	}
	if maxMessages <= 0 {
		maxMessages = BotObserveDefaultMaxMessages
	}
	if maxMessages > BotObserveMaxMessagesCap {
		maxMessages = BotObserveMaxMessagesCap
	}
	if retentionHours <= 0 {
		retentionHours = BotObserveDefaultRetentionHrs
	}
	// Keep the newest maxMessages rows. Delete by id list rather than LIMIT in
	// a subquery so both SQLite and PostgreSQL behave identically.
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM bot_observe_messages
		 WHERE bot_id = ? AND binding_id = ?
		   AND id NOT IN (
		     SELECT id FROM bot_observe_messages
		     WHERE bot_id = ? AND binding_id = ?
		     ORDER BY id DESC LIMIT ?
		   )`,
		botID, bindingID, botID, bindingID, maxMessages); err != nil {
		slog.Warn("bot observe: trim by count failed", "bot_id", botID, "binding_id", bindingID, "error", err)
	}
	cutoff := time.Now().UTC().Add(-time.Duration(retentionHours) * time.Hour).Format("2006-01-02 15:04:05")
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM bot_observe_messages WHERE bot_id = ? AND binding_id = ? AND observed_at < ?`,
		botID, bindingID, cutoff); err != nil {
		slog.Warn("bot observe: trim by retention failed", "bot_id", botID, "binding_id", bindingID, "error", err)
	}
}

// UpdateBotObserveMessageOutcome records how an observed message was handled.
func (s *BotService) UpdateBotObserveMessageOutcome(ctx context.Context, owner OwnerRef, botID, messageID int64, outcome, reason string) error {
	if s.db == nil {
		return errors.New("bot observe: database unavailable")
	}
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return err
	}
	switch outcome {
	case BotObserveOutcomeObserved, BotObserveOutcomeIgnored, BotObserveOutcomeResponded:
	default:
		return fmt.Errorf("invalid observe outcome %q", outcome)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE bot_observe_messages SET outcome = ?, outcome_reason = ?
		 WHERE id = ? AND bot_id = ? AND owner_type = ? AND owner_id = ?`,
		outcome, clipDetail(reason, 200), messageID, botID, owner.Type, owner.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrBotObserveMessageNotFound
	}
	return nil
}

// BotObserveMessageFilter selects observation context rows for one Bot.
type BotObserveMessageFilter struct {
	BindingID        int64
	ExternalChatID   string
	ExternalThreadID string
	Limit            int
	Since            time.Time
}

// ListBotObserveMessages returns newest-first observation rows, owner/bot
// isolated. Setting Ascending in the filter is not supported: callers that want
// a transcript should use ListBotObserveTranscript.
func (s *BotService) ListBotObserveMessages(ctx context.Context, owner OwnerRef, botID int64, filter BotObserveMessageFilter) ([]BotObserveMessage, error) {
	if s.db == nil {
		return nil, errors.New("bot observe: database unavailable")
	}
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	query := `SELECT ` + botObserveSelectCols + ` FROM bot_observe_messages
		WHERE bot_id = ? AND owner_type = ? AND owner_id = ?`
	args := []any{botID, owner.Type, owner.ID}
	if filter.BindingID > 0 {
		query += ` AND binding_id = ?`
		args = append(args, filter.BindingID)
	}
	if strings.TrimSpace(filter.ExternalChatID) != "" {
		query += ` AND external_chat_id = ?`
		args = append(args, strings.TrimSpace(filter.ExternalChatID))
	}
	if strings.TrimSpace(filter.ExternalThreadID) != "" {
		query += ` AND external_thread_id = ?`
		args = append(args, strings.TrimSpace(filter.ExternalThreadID))
	}
	if !filter.Since.IsZero() {
		query += ` AND observed_at >= ?`
		args = append(args, filter.Since.UTC().Format("2006-01-02 15:04:05"))
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BotObserveMessage, 0, limit)
	for rows.Next() {
		m, err := scanBotObserveMessage(rows)
		if err != nil {
			return nil, err
		}
		m.TrustLevel = BotObserveTrustUntrusted
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListBotObserveTranscript returns the newest limit observations in
// chronological order, rendered as untrusted context data.
func (s *BotService) ListBotObserveTranscript(ctx context.Context, owner OwnerRef, botID int64, filter BotObserveMessageFilter) ([]BotObserveMessage, error) {
	rows, err := s.ListBotObserveMessages(ctx, owner, botID, filter)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// RenderBotObserveContext renders observations as a fenced untrusted data
// block safe to place in a prompt. Text/names are escaped and flattened so a
// hostile message cannot forge a speaker turn or close the data fence.
func RenderBotObserveContext(msgs []BotObserveMessage, maxRunes int) string {
	if len(msgs) == 0 {
		return ""
	}
	names := map[string]string{}
	var b strings.Builder
	for _, m := range msgs {
		text := oneLine(strings.ReplaceAll(m.Text, addressedMarker, ""))
		annotation := renderAttachmentAnnotation(decodeObservedAttachments(m.Attachments))
		if text == "" && annotation == "" {
			continue
		}
		label := ""
		if n := sanitizeSpeakerName(m.ActorName); n != "" {
			label = n
		} else if key := strings.TrimSpace(m.ActorExtID); key != "" {
			if existing, ok := names[key]; ok {
				label = existing
			} else {
				label = "成员" + fmt.Sprintf("%d", len(names)+1)
				names[key] = label
			}
		} else {
			label = "成员"
		}
		body := text
		if annotation != "" {
			if body == "" {
				body = annotation
			} else {
				body += " " + annotation
			}
		}
		b.WriteString(label)
		b.WriteString(": ")
		b.WriteString(body)
		b.WriteString("\n")
	}
	out := strings.TrimSpace(b.String())
	if maxRunes > 0 {
		out = clipTranscript(out, maxRunes)
	}
	if out == "" {
		return ""
	}
	safe := EscapeBotMemoryData(out)
	return botObserveContextFenceOpen + "\n" + safe + "\n" + botObserveContextFenceClose
}

// ResolveBotObserveContext builds the observation context block for a Bot's
// context assembly. It only returns rows owned by owner+bot; projectID, when
// non-zero, restricts to observe bindings defaulting to that project (plus
// unbound ones).
func (s *BotService) ResolveBotObserveContext(ctx context.Context, owner OwnerRef, botID int64, projectID int64, limit int) (string, error) {
	if s.db == nil {
		return "", nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return "", err
	}
	query := `SELECT ` + botObserveSelectCols + ` FROM bot_observe_messages
		WHERE bot_id = ? AND owner_type = ? AND owner_id = ?`
	args := []any{botID, owner.Type, owner.ID}
	if projectID > 0 {
		// Include bindings whose default project is this project as well as
		// unbound bindings (the Bot's own default project may apply).
		query = `SELECT ` + botObserveSelectCols + ` FROM bot_observe_messages
			WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
			  AND binding_id IN (
			    SELECT id FROM bot_chat_bindings
			    WHERE bot_id = ? AND (default_project_id = ? OR default_project_id IS NULL)
			  )`
		args = []any{botID, owner.Type, owner.ID, botID, projectID}
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var msgs []BotObserveMessage
	for rows.Next() {
		m, err := scanBotObserveMessage(rows)
		if err != nil {
			return "", err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return RenderBotObserveContext(msgs, 6000), nil
}

// --- proactive evaluator ------------------------------------------------------

// BotObserveEvaluationInput is the bounded, owner-scoped input handed to a
// proactive evaluator.
type BotObserveEvaluationInput struct {
	Owner      OwnerRef
	Bot        store.Bot
	Binding    store.BotChatBinding
	Config     BotObserveConfig
	Message    BotObserveMessage
	Transcript []BotObserveMessage
	SOPAssets  []BotObserveSOP
}

// BotObserveSOP is one SOP asset available to the evaluator.
type BotObserveSOP struct {
	Key      string
	Name     string
	Content  string
	Metadata string
}

// BotObserveVerdict is the evaluator's structured decision. The zero value is
// "ignore" (silent).
type BotObserveVerdict struct {
	Action          string  `json:"action"` // ignore | reply | task
	Reason          string  `json:"reason"`
	Message         string  `json:"message"`
	TaskTitle       string  `json:"task_title"`
	TaskDescription string  `json:"task_description"`
	CostUSD         float64 `json:"cost_usd,omitempty"`
}

// BotObserveEvaluator decides whether a Bot should speak proactively about an
// observed ambient message. It is injectable so tests and deployments can wire
// a lightweight rules engine or a model-backed evaluator without coupling the
// IM inbound path to a provider.
type BotObserveEvaluator interface {
	EvaluateBotObserve(ctx context.Context, in BotObserveEvaluationInput) (BotObserveVerdict, error)
}

// RuleBotObserveEvaluator is the default rules/SOP evaluator. It is silent
// unless an explicit keyword/rule/SOP trigger configured on the Bot matches.
type RuleBotObserveEvaluator struct{}

func (RuleBotObserveEvaluator) EvaluateBotObserve(_ context.Context, in BotObserveEvaluationInput) (BotObserveVerdict, error) {
	text := strings.ToLower(strings.TrimSpace(in.Message.Text))
	if text == "" {
		return BotObserveVerdict{Action: BotObserveActionIgnore, Reason: "empty_message"}, nil
	}
	// Explicit rules first.
	for _, rule := range in.Config.Rules {
		if matchObserveKeywords(text, rule.Keywords, rule.RequireAll) {
			action := rule.Action
			if action == "" {
				action = BotObserveActionReply
			}
			v := BotObserveVerdict{
				Action:  action,
				Reason:  rule.Reason,
				Message: rule.Reply,
			}
			if v.Reason == "" {
				v.Reason = "rule:" + rule.Name
			}
			if action == BotObserveActionTask {
				v.TaskTitle = rule.TaskTitle
				if v.TaskTitle == "" {
					v.TaskTitle = "IM 观察任务"
				}
				v.TaskDescription = in.Message.Text
			}
			if action == BotObserveActionReply && strings.TrimSpace(v.Message) == "" {
				v.Message = defaultObserveReply(in.Config, in.Bot.Name)
			}
			return v, nil
		}
	}
	// SOP metadata or keyword lines.
	for _, sop := range in.SOPAssets {
		if kw, action, reply, title := parseSOPObserveTrigger(sop); len(kw) > 0 && matchObserveKeywords(text, kw, false) {
			if action == "" {
				action = in.Config.ProactiveAction
			}
			v := BotObserveVerdict{Action: action, Reason: "sop:" + sop.Key}
			if action == BotObserveActionTask {
				v.TaskTitle = title
				if v.TaskTitle == "" {
					v.TaskTitle = "SOP 触发任务：" + sop.Key
				}
				v.TaskDescription = in.Message.Text
			} else {
				v.Message = reply
				if v.Message == "" {
					v.Message = defaultObserveReply(in.Config, in.Bot.Name)
				}
			}
			return v, nil
		}
	}
	// Simple top-level keywords.
	if len(in.Config.Keywords) > 0 && matchObserveKeywords(text, in.Config.Keywords, false) {
		v := BotObserveVerdict{Action: in.Config.ProactiveAction, Reason: "keyword"}
		if v.Action == BotObserveActionTask {
			v.TaskTitle = in.Config.ProactiveTaskTitle
			if v.TaskTitle == "" {
				v.TaskTitle = "IM 观察任务"
			}
			v.TaskDescription = in.Message.Text
		} else {
			v.Message = defaultObserveReply(in.Config, in.Bot.Name)
		}
		return v, nil
	}
	return BotObserveVerdict{Action: BotObserveActionIgnore, Reason: "no_rule_match"}, nil
}

func defaultObserveReply(cfg BotObserveConfig, botName string) string {
	if strings.TrimSpace(cfg.ProactiveReply) != "" {
		return cfg.ProactiveReply
	}
	name := strings.TrimSpace(botName)
	if name == "" {
		name = "Bot"
	}
	return name + " 注意到相关讨论，需要我协助可以 @ 我。"
}

func matchObserveKeywords(text string, keywords []string, requireAll bool) bool {
	if len(keywords) == 0 {
		return false
	}
	matched := 0
	for _, k := range keywords {
		kw := strings.ToLower(strings.TrimSpace(k))
		if kw == "" {
			continue
		}
		if strings.Contains(text, kw) {
			if !requireAll {
				return true
			}
			matched++
		} else if requireAll {
			return false
		}
	}
	return requireAll && matched > 0
}

func parseSOPObserveTrigger(sop BotObserveSOP) (keywords []string, action, reply, taskTitle string) {
	trimmed := strings.TrimSpace(sop.Metadata)
	if trimmed != "" {
		var meta map[string]any
		if json.Unmarshal([]byte(trimmed), &meta) == nil {
			if raw, ok := meta["observe_keywords"]; ok {
				switch v := raw.(type) {
				case []any:
					for _, item := range v {
						if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
							keywords = append(keywords, strings.TrimSpace(s))
						}
					}
				case string:
					keywords = append(keywords, splitObserveList(v)...)
				}
			}
			if s, ok := meta["observe_action"].(string); ok {
				switch strings.TrimSpace(s) {
				case BotObserveActionReply, BotObserveActionTask:
					action = strings.TrimSpace(s)
				}
			}
			if s, ok := meta["observe_reply"].(string); ok {
				reply = strings.TrimSpace(s)
			}
			if s, ok := meta["observe_task_title"].(string); ok {
				taskTitle = strings.TrimSpace(s)
			}
		}
	}
	if len(keywords) == 0 && strings.TrimSpace(sop.Content) != "" {
		for _, line := range strings.Split(sop.Content, "\n") {
			line = strings.TrimSpace(line)
			lower := strings.ToLower(line)
			for _, prefix := range []string{"关键词:", "关键词：", "keywords:", "trigger_keywords:", "触发关键词:"} {
				if strings.HasPrefix(lower, prefix) {
					keywords = append(keywords, splitObserveList(line[len(prefix):])...)
				}
			}
		}
	}
	return keywords, action, reply, taskTitle
}

func splitObserveList(s string) []string {
	s = strings.ReplaceAll(s, ",", " ")
	s = strings.ReplaceAll(s, "，", " ")
	s = strings.ReplaceAll(s, ";", " ")
	s = strings.ReplaceAll(s, "；", " ")
	var out []string
	for _, f := range strings.Fields(s) {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// observeTriggerConfigured reports whether the Bot's own rules/SOP explicitly
// enable proactive evaluation. A Bot with no rule source is never evaluated even
// if ProactiveEnabled was flipped by mistake.
func (s *BotService) observeTriggerConfigured(ctx context.Context, owner OwnerRef, bot store.Bot, cfg BotObserveConfig) (sopAssets []BotObserveSOP, configured bool, err error) {
	// Custom/injected evaluators are wired outside the rule config; the service
	// only reaches this check when it has an evaluator, so rules/SOP still gate.
	if len(cfg.Keywords) > 0 || len(cfg.Rules) > 0 {
		configured = true
	}
	needSOP := cfg.UseSOP || len(cfg.SOPKeys) > 0
	if !needSOP {
		return nil, configured, nil
	}
	rows, aerr := s.q.ListBotAssetsByBotForOwner(ctx, store.ListBotAssetsByBotForOwnerParams{
		BotID: bot.ID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if aerr != nil {
		return nil, configured, aerr
	}
	want := map[string]bool{}
	for _, k := range cfg.SOPKeys {
		want[k] = true
	}
	for _, a := range rows {
		if a.Kind != BotAssetKindSOP || a.Status == "archived" {
			continue
		}
		if len(want) > 0 && !want[a.Key] {
			continue
		}
		sopAssets = append(sopAssets, BotObserveSOP{Key: a.Key, Name: a.Name, Content: a.Content, Metadata: a.Metadata})
	}
	if len(sopAssets) > 0 {
		configured = true
	}
	return sopAssets, configured, nil
}

// hasEnabledObserveAutomation reports whether the Bot has an enabled automation
// subscribed to IM messages. Such an automation is another explicit way to opt
// into proactive work; the inbound path publishes im.message_received for the
// automation engine to evaluate with its own limits/audit.
func (s *BotService) hasEnabledObserveAutomation(ctx context.Context, bot store.Bot) bool {
	if s.db == nil {
		return false
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT trigger_spec FROM bot_automations WHERE bot_id = ? AND enabled = 1`, bot.ID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		spec, perr := ParseBotTriggerSpec(raw)
		if perr != nil {
			continue
		}
		if spec.Matches("im.message_received", 0, 0) || spec.Matches("im.observe_message", 0, 0) {
			return true
		}
	}
	return false
}
