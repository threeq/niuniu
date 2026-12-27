package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotIMSendStatusSent            = "sent"
	BotIMSendStatusPendingApproval = "pending_approval"

	BotIMSendTargetOrigin  = "origin"
	BotIMSendTargetBinding = "binding"
	BotIMSendTargetPurpose = "purpose"
	BotIMSendTargetNotify  = "notify"

	BotIMSendMaxContentRunes = 4000
	BotIMSendMaxRefLen       = 256

	botIMSendDefaultRateLimit  = 30
	botIMSendDefaultRateWindow = time.Minute
	botIMSendIdempotencyTTL    = 24 * time.Hour
	botIMSendMaxAttempts       = 2
	botIMSendRetryDelay        = 10 * time.Millisecond
)

const (
	BotAuditEventIMSend              = "im_send"
	BotAuditEventIMSendAuthorized    = "im_send_authorized"
	BotAuditEventIMSendDenied        = "im_send_denied"
	BotAuditEventIMSendPending       = "im_send_approval_requested"
	BotAuditEventIMSendDuplicate     = "im_send_duplicate"
	BotAuditEventIMSendFailed        = "im_send_failed"
	BotAuditEventIMSendRateLimited   = "im_send_rate_limited"
	BotApprovalKindIMSend            = "bot_im_send_approval"
	botIMOriginBindingRefPrefix      = "im_binding:"
	botIMSendApprovalActionType      = "im_send"
	botIMSendApprovalOperation       = "send"
	botIMSendApprovalSubjectFmt      = "向 IM 目标 %s 发送消息"
	botIMSendApprovalCardTextFmt     = "外部内容请求向 IM 发送消息，需要你的批准。\n目标：%s\n内容：%s"
	botIMSendApprovalCardHeaderLabel = "批准"
	botIMSendApprovalCardRejectLabel = "拒绝"
)

var (
	ErrBotIMSendInvalidRequest      = errors.New("invalid bot im send request")
	ErrBotIMSendEmptyContent        = errors.New("bot im message content is required")
	ErrBotIMSendContentTooLong      = errors.New("bot im message content is too long")
	ErrBotIMSendInvalidTarget       = errors.New("invalid bot im send target")
	ErrBotIMSendBindingNotFound     = errors.New("bot im binding not found")
	ErrBotIMSendBindingDisabled     = errors.New("bot im binding is disabled")
	ErrBotIMSendOriginUnavailable   = errors.New("bot im origin conversation is unavailable")
	ErrBotIMSendNoTarget            = errors.New("no enabled bot im binding target")
	ErrBotIMSendChannelUnavailable  = errors.New("bot im channel is unavailable")
	ErrBotIMSendRateLimited         = errors.New("bot im send rate limit exceeded")
	ErrBotIMSendIdempotencyConflict = errors.New("bot im send idempotency key conflict")
	ErrBotIMSendUntrustedDenied     = errors.New("untrusted content cannot send im messages without approval")
	ErrBotIMSendApprovalDenied      = errors.New("bot im send approval denied")
	ErrBotIMSendPolicyUnavailable   = errors.New("bot im send policy unavailable")
)

// BotIMSendInput describes one proactive Bot IM message. Owner/Bot are always
// resolved server-side by the caller; model-supplied owner/bot fields are never
// accepted.
type BotIMSendInput struct {
	// WorkspaceID is the originating Bot workspace (main conversation or task
	// workspace). Used for server-side provenance and "origin" target resolution.
	WorkspaceID int64

	Content          string
	Target           string
	BindingID        int64
	Purpose          string
	ChannelID        int64
	ChatID           int64
	ThreadID         string
	ReplyToMessageID string
	IdempotencyKey   string

	// SourceType is the server-derived (or, on the workspace path, advisory
	// caller-reported) provenance source. Trust is decided server-side.
	SourceType        string
	TriggerRef        string
	ApprovalRequestID int64
	RunID             int64
	TaskID            int64
	Actor             string
}

type BotIMSendTargetResult struct {
	BindingID   int64  `json:"binding_id,omitempty"`
	ChannelID   int64  `json:"channel_id,omitempty"`
	ThreadExtID string `json:"thread_ext_id,omitempty"`
	Purpose     string `json:"purpose,omitempty"`
	Sent        bool   `json:"sent"`
	Attempts    int    `json:"attempts,omitempty"`
	Error       string `json:"error,omitempty"`
}

type BotIMSendResult struct {
	Status            string                  `json:"status"`
	Sent              int                     `json:"sent"`
	Failed            int                     `json:"failed,omitempty"`
	Targets           []BotIMSendTargetResult `json:"targets,omitempty"`
	BindingIDs        []int64                 `json:"binding_ids,omitempty"`
	ApprovalRequestID int64                   `json:"approval_request_id,omitempty"`
	UntrustedData     bool                    `json:"untrusted_data,omitempty"`
	SourceType        string                  `json:"source_type,omitempty"`
	Deduplicated      bool                    `json:"deduplicated,omitempty"`
	MessageBytes      int                     `json:"message_bytes,omitempty"`
	AuditEventID      int64                   `json:"audit_event_id,omitempty"`
	IdempotencyKey    string                  `json:"idempotency_key,omitempty"`
}

type botIMSendIdemEntry struct {
	at          time.Time
	fingerprint string
	result      BotIMSendResult
}

type botIMTargetSpec struct {
	kind      string
	bindingID int64
	purpose   string
}

func (s botIMTargetSpec) approvalKey() string {
	switch s.kind {
	case BotIMSendTargetOrigin:
		return BotIMSendTargetOrigin
	case BotIMSendTargetBinding:
		return fmt.Sprintf("binding:%d", s.bindingID)
	default:
		return fmt.Sprintf("purpose:%s", s.purpose)
	}
}

// SetIMSendRateLimit overrides the per-Bot proactive send rate limit. Primarily
// for tests; non-positive values restore the defaults.
func (s *IMBotService) SetIMSendRateLimit(limit int, window time.Duration) {
	if s == nil {
		return
	}
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	if limit <= 0 || window <= 0 {
		s.imSendRateLimit = 0
		s.imSendRateWindow = 0
		return
	}
	s.imSendRateLimit = limit
	s.imSendRateWindow = window
}

// SetIMSendClock overrides the clock used for rate limiting and idempotency.
func (s *IMBotService) SetIMSendClock(fn func() time.Time) {
	if s == nil {
		return
	}
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	s.imSendClock = fn
}

// SetIMSendRetrySleep overrides the retry backoff sleeper (tests).
func (s *IMBotService) SetIMSendRetrySleep(fn func(time.Duration)) {
	if s == nil {
		return
	}
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	s.imSendRetrySleep = fn
}

func (s *IMBotService) imSendNow() time.Time {
	s.imSendMu.Lock()
	fn := s.imSendClock
	s.imSendMu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (s *IMBotService) imSendRateConfig() (int, time.Duration) {
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	limit := s.imSendRateLimit
	if limit <= 0 {
		limit = botIMSendDefaultRateLimit
	}
	window := s.imSendRateWindow
	if window <= 0 {
		window = botIMSendDefaultRateWindow
	}
	return limit, window
}

func (s *IMBotService) imSendSleep(d time.Duration) {
	s.imSendMu.Lock()
	fn := s.imSendRetrySleep
	s.imSendMu.Unlock()
	if fn != nil {
		fn(d)
		return
	}
	timer := time.NewTimer(d)
	<-timer.C
}

func normalizeBotIMSendContent(raw string) (string, error) {
	content := strings.TrimSpace(raw)
	if content == "" {
		return "", ErrBotIMSendEmptyContent
	}
	if utf8.RuneCountInString(content) > BotIMSendMaxContentRunes {
		return "", ErrBotIMSendContentTooLong
	}
	return content, nil
}

func normalizeBotIMSendTarget(in BotIMSendInput, defaultTarget string) (botIMTargetSpec, error) {
	target := strings.ToLower(strings.TrimSpace(in.Target))
	bindingID := in.BindingID
	purpose := strings.ToLower(strings.TrimSpace(in.Purpose))
	if bindingID < 0 {
		return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
	}
	if purpose != "" && !IsValidBotChatBindingPurpose(purpose) {
		return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
	}
	switch target {
	case "", "auto":
		if bindingID > 0 {
			target = BotIMSendTargetBinding
		} else if purpose != "" {
			target = BotIMSendTargetPurpose
		} else {
			target = defaultTarget
		}
	case "notify", "notification", "notifications":
		target = BotIMSendTargetPurpose
		if purpose == "" {
			purpose = BotChatBindingPurposeNotify
		}
	case "binding_id":
		target = BotIMSendTargetBinding
	case "reply", "current":
		target = BotIMSendTargetOrigin
	}
	switch target {
	case BotIMSendTargetBinding:
		if bindingID <= 0 || purpose != "" {
			return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
		}
		return botIMTargetSpec{kind: BotIMSendTargetBinding, bindingID: bindingID}, nil
	case BotIMSendTargetPurpose:
		if bindingID > 0 {
			return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
		}
		if purpose == "" {
			purpose = BotChatBindingPurposeNotify
		}
		if !IsValidBotChatBindingPurpose(purpose) {
			return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
		}
		return botIMTargetSpec{kind: BotIMSendTargetPurpose, purpose: purpose}, nil
	case BotIMSendTargetOrigin:
		if bindingID > 0 || purpose != "" {
			return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
		}
		return botIMTargetSpec{kind: BotIMSendTargetOrigin}, nil
	default:
		return botIMTargetSpec{}, ErrBotIMSendInvalidTarget
	}
}

// recordBotWorkspaceOriginBinding persists the server-observed inbound IM
// binding for a workspace so "origin" sends reply to the right chat. Only
// server-side binding ids may reach this helper.
func recordBotWorkspaceOriginBinding(ctx context.Context, db *store.DB, workspaceID, bindingID int64) error {
	if workspaceID <= 0 || bindingID <= 0 {
		return nil
	}
	// The main-conversation path stores a richer pending-origin payload in the
	// same provenance column (task #24). Do not clobber it: the payload already
	// carries the binding id, and losing it would break reply anchoring and task
	// origin inheritance.
	if _, ref, found, err := getBotWorkspaceProvenance(ctx, db, workspaceID); err == nil && found {
		if len(decodeIMOriginQueueRef(ref)) > 0 {
			return nil
		}
	}
	return recordBotWorkspaceProvenance(ctx, db, workspaceID, BotAssetSourceExternalIM,
		fmt.Sprintf("%s%d", botIMOriginBindingRefPrefix, bindingID))
}

func (s *IMBotService) resolveBotIMOriginBinding(ctx context.Context, owner OwnerRef, bot store.Bot, workspaceID int64) (store.BotChatBinding, error) {
	if workspaceID <= 0 || s.bots == nil {
		return store.BotChatBinding{}, ErrBotIMSendOriginUnavailable
	}
	ws, err := s.q.GetWorkspace(ctx, workspaceID)
	if err != nil || ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return store.BotChatBinding{}, ErrBotIMSendOriginUnavailable
	}
	var task store.BotTask
	belongs := bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == workspaceID
	if !belongs {
		t, terr := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: workspaceID, Valid: true})
		if terr != nil || t.BotID != bot.ID || t.OwnerType != owner.Type || t.OwnerID != owner.ID {
			return store.BotChatBinding{}, ErrBotIMSendOriginUnavailable
		}
		task = t
	}
	var bindingID int64
	if task.ID > 0 && strings.TrimSpace(task.Metadata) != "" {
		var meta struct {
			BindingID int64 `json:"binding_id"`
		}
		if json.Unmarshal([]byte(task.Metadata), &meta) == nil {
			bindingID = meta.BindingID
		}
	}
	if bindingID <= 0 {
		source, ref, found, perr := getBotWorkspaceProvenance(ctx, s.db, workspaceID)
		if perr == nil && found && IsUntrustedBotAssetSource(source) {
			ref = strings.TrimSpace(ref)
			if strings.HasPrefix(ref, botIMOriginBindingRefPrefix) {
				if id, err := strconv.ParseInt(strings.TrimPrefix(ref, botIMOriginBindingRefPrefix), 10, 64); err == nil && id > 0 {
					bindingID = id
				}
			} else if origins := decodeIMOriginQueueRef(ref); len(origins) > 0 && origins[0].BindingID > 0 {
				bindingID = origins[0].BindingID
			}
		}
	}
	if bindingID <= 0 {
		return store.BotChatBinding{}, ErrBotIMSendOriginUnavailable
	}
	b, err := s.bots.GetBotChatBinding(ctx, owner, bot.ID, bindingID)
	if err != nil {
		if errors.Is(err, ErrBotChatBindingNotFound) || errors.Is(err, ErrBotNotFound) {
			return store.BotChatBinding{}, ErrBotIMSendOriginUnavailable
		}
		return store.BotChatBinding{}, err
	}
	return b, nil
}

func (s *IMBotService) resolveBotIMSendBindings(ctx context.Context, owner OwnerRef, bot store.Bot, in BotIMSendInput, spec botIMTargetSpec) ([]store.BotChatBinding, error) {
	if s.bots == nil {
		return nil, ErrBotIMSendNoTarget
	}
	switch spec.kind {
	case BotIMSendTargetBinding:
		b, err := s.bots.GetBotChatBinding(ctx, owner, bot.ID, spec.bindingID)
		if err != nil {
			if errors.Is(err, ErrBotChatBindingNotFound) || errors.Is(err, ErrBotNotFound) || errors.Is(err, sql.ErrNoRows) {
				return nil, ErrBotIMSendBindingNotFound
			}
			return nil, err
		}
		if b.Enabled == 0 {
			return nil, ErrBotIMSendBindingDisabled
		}
		if strings.TrimSpace(b.ExternalChatID) == "" {
			return nil, ErrBotIMSendInvalidTarget
		}
		return []store.BotChatBinding{b}, nil
	case BotIMSendTargetPurpose:
		rows, err := s.bots.ListBotChatBindings(ctx, owner, bot.ID)
		if err != nil {
			return nil, err
		}
		var out []store.BotChatBinding
		sawDisabled := false
		for _, b := range rows {
			if b.Purpose != spec.purpose {
				continue
			}
			if b.Enabled == 0 || strings.TrimSpace(b.ExternalChatID) == "" {
				sawDisabled = true
				continue
			}
			out = append(out, b)
		}
		if len(out) == 0 {
			if sawDisabled {
				return nil, ErrBotIMSendBindingDisabled
			}
			return nil, ErrBotIMSendNoTarget
		}
		return out, nil
	case BotIMSendTargetOrigin:
		b, err := s.resolveBotIMOriginBinding(ctx, owner, bot, in.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if b.Enabled == 0 {
			return nil, ErrBotIMSendBindingDisabled
		}
		if strings.TrimSpace(b.ExternalChatID) == "" {
			return nil, ErrBotIMSendInvalidTarget
		}
		return []store.BotChatBinding{b}, nil
	default:
		return nil, ErrBotIMSendInvalidTarget
	}
}

func (s *IMBotService) authorizeBotIMSend(ctx context.Context, owner OwnerRef, bot store.Bot, sourceType, targetKey, triggerRef, actor string, in BotIMSendInput) (BotPolicyDecision, error) {
	if s.policy != nil {
		return s.policy.authorizeIMSendForBot(ctx, owner, bot, BotIMSendPolicyRequest{
			SourceType: sourceType, Target: targetKey, Operation: botIMSendApprovalOperation,
			TriggerRef: triggerRef, ApprovalRequestID: in.ApprovalRequestID,
			RunID: in.RunID, TaskID: in.TaskID, Actor: actor,
		})
	}
	if botPolicySourceUntrusted(sourceType) {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, UntrustedData: true, Reason: ErrBotIMSendUntrustedDenied.Error()}, ErrBotIMSendUntrustedDenied
	}
	if bot.Status != BotStatusActive {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: ErrBotPolicyBotInactive.Error()}, ErrBotPolicyBotInactive
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, owner); kerr != nil {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: kerr.Error()}, kerr
	} else if enabled {
		return BotPolicyDecision{Status: BotPolicyStatusDenied, Reason: ErrBotKillSwitchEnabled.Error()}, ErrBotKillSwitchEnabled
	}
	return BotPolicyDecision{Status: BotPolicyStatusAllowed, Allowed: true, SourceType: sourceType}, nil
}

func (s *IMBotService) checkBotIMSendAvailable(ctx context.Context, owner OwnerRef, bot store.Bot) error {
	if bot.Status != BotStatusActive {
		return ErrBotPolicyBotInactive
	}
	if enabled, err := isBotKillSwitchEnabled(ctx, s.db, owner); err != nil {
		return err
	} else if enabled {
		return ErrBotKillSwitchEnabled
	}
	return nil
}

func (s *IMBotService) auditBotIMSend(ctx context.Context, bot store.Bot, eventType, actor, sourceType, sourceRef, outcome, reason string, details map[string]any) int64 {
	if details == nil {
		details = map[string]any{}
	}
	ev, err := appendBotAuditEvent(ctx, s.q, bot, eventType, actor, sourceType, sourceRef, nil, "im_send", "", 0, outcome, reason, details)
	if err != nil {
		slog.Warn("imbot: bot im send audit write failed", "bot", bot.ID, "type", eventType, "error", err)
		return 0
	}
	return ev.ID
}

func (s *IMBotService) checkAndRecordIMSendRate(ctx context.Context, bot store.Bot, owner OwnerRef, sourceType, triggerRef, actor string, in BotIMSendInput) error {
	limit, window := s.imSendRateConfig()
	now := s.imSendNow()
	s.imSendMu.Lock()
	if s.imSendRate == nil {
		s.imSendRate = map[int64][]time.Time{}
	}
	cutoff := now.Add(-window)
	entries := s.imSendRate[bot.ID]
	kept := make([]time.Time, 0, len(entries)+1)
	for _, at := range entries {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= limit {
		s.imSendRate[bot.ID] = kept
		s.imSendMu.Unlock()
		s.auditBotIMSend(ctx, bot, BotAuditEventIMSendRateLimited, actor, sourceType, triggerRef, BotAuditOutcomeDenied, ErrBotIMSendRateLimited.Error(), map[string]any{
			"limit": limit, "window_seconds": int(window.Seconds()), "run_id": in.RunID, "task_id": in.TaskID,
		})
		return ErrBotIMSendRateLimited
	}
	s.imSendRate[bot.ID] = append(kept, now)
	s.imSendMu.Unlock()
	return nil
}

func (s *IMBotService) lookupIMSendIdempotency(botID int64, key, fingerprint string, now time.Time, approvalRequestID int64) (BotIMSendResult, bool, bool) {
	if key == "" {
		return BotIMSendResult{}, false, false
	}
	muKey := fmt.Sprintf("%d:%s", botID, key)
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	s.pruneIMSendIdempotencyLocked(now)
	entry, ok := s.imSendIdem[muKey]
	if !ok {
		return BotIMSendResult{}, false, false
	}
	if entry.fingerprint != fingerprint {
		return BotIMSendResult{}, false, true
	}
	if entry.result.Status == BotIMSendStatusPendingApproval && approvalRequestID > 0 {
		// Retrying with an owner approval request id must proceed to the gate so
		// the approved request can be consumed instead of replaying the pending
		// response.
		return BotIMSendResult{}, false, false
	}
	cp := entry.result
	cp.Targets = append([]BotIMSendTargetResult(nil), entry.result.Targets...)
	cp.BindingIDs = append([]int64(nil), entry.result.BindingIDs...)
	return cp, true, false
}

func (s *IMBotService) cacheIMSendIdempotency(botID int64, key, fingerprint string, result BotIMSendResult, now time.Time) {
	if key == "" {
		return
	}
	muKey := fmt.Sprintf("%d:%s", botID, key)
	cp := result
	cp.Targets = append([]BotIMSendTargetResult(nil), result.Targets...)
	cp.BindingIDs = append([]int64(nil), result.BindingIDs...)
	s.imSendMu.Lock()
	defer s.imSendMu.Unlock()
	if s.imSendIdem == nil {
		s.imSendIdem = map[string]botIMSendIdemEntry{}
	}
	s.pruneIMSendIdempotencyLocked(now)
	s.imSendIdem[muKey] = botIMSendIdemEntry{at: now, fingerprint: fingerprint, result: cp}
}

func (s *IMBotService) pruneIMSendIdempotencyLocked(now time.Time) {
	for k, e := range s.imSendIdem {
		if now.Sub(e.at) > botIMSendIdempotencyTTL {
			delete(s.imSendIdem, k)
		}
	}
}

func (s *IMBotService) deliverBotIMTargets(
	ctx context.Context,
	owner OwnerRef,
	bot store.Bot,
	bindings []store.BotChatBinding,
	content, threadOverride, replyTo string,
	buttons []imbot.Button,
) ([]BotIMSendTargetResult, error) {
	results := make([]BotIMSendTargetResult, 0, len(bindings))
	sent := 0
	var lastErr error
	for _, b := range bindings {
		res := BotIMSendTargetResult{
			BindingID: b.ID, ChannelID: b.ChannelID, Purpose: b.Purpose,
			ThreadExtID: b.ExternalThreadID,
		}
		chatExtID := strings.TrimSpace(b.ExternalChatID)
		if b.BotID != bot.ID || b.Enabled == 0 || chatExtID == "" {
			res.Error = ErrBotIMSendBindingDisabled.Error()
			lastErr = ErrBotIMSendBindingDisabled
			results = append(results, res)
			continue
		}
		ch, err := s.q.GetIMBotChannel(ctx, b.ChannelID)
		if err != nil || ch.OwnerType != owner.Type || ch.OwnerID != owner.ID || ch.Status != "active" {
			res.Error = ErrBotIMSendChannelUnavailable.Error()
			lastErr = ErrBotIMSendChannelUnavailable
			results = append(results, res)
			continue
		}
		adapter, ok := s.adapters[imbot.ChannelType(ch.ChannelType)]
		if !ok {
			res.Error = ErrBotAutomationIMUnavailable.Error()
			lastErr = ErrBotAutomationIMUnavailable
			results = append(results, res)
			continue
		}
		cred, err := s.decryptCred(ch.ChannelType, ch.CredentialEnc)
		if err != nil {
			res.Error = "credential unavailable"
			lastErr = err
			results = append(results, res)
			continue
		}
		threadID := b.ExternalThreadID
		if override := strings.TrimSpace(threadOverride); override != "" {
			threadID = override
		}
		res.ThreadExtID = threadID
		var perr error
		attempts := 0
		for attempt := 1; attempt <= botIMSendMaxAttempts; attempt++ {
			attempts = attempt
			if len(buttons) == 0 && strings.TrimSpace(replyTo) != "" {
				if replier, ok := adapter.(imbot.MessageReplier); ok {
					perr = replier.Reply(ctx, cred, replyTo, content)
				} else {
					perr = adapter.Push(ctx, cred, imbot.OutboundMessage{
						ChatExtID: chatExtID, ThreadExtID: threadID, Text: content,
					})
				}
			} else {
				perr = adapter.Push(ctx, cred, imbot.OutboundMessage{
					ChatExtID: chatExtID, ThreadExtID: threadID, Text: content,
					Buttons: buttons,
				})
			}
			if perr == nil {
				break
			}
			if !imbot.IsRetryablePush(perr) || attempt >= botIMSendMaxAttempts {
				break
			}
			s.imSendSleep(botIMSendRetryDelay)
		}
		res.Attempts = attempts
		if perr != nil {
			res.Error = perr.Error()
			lastErr = perr
			results = append(results, res)
			continue
		}
		res.Sent = true
		sent++
		results = append(results, res)
	}
	if sent == 0 {
		if lastErr != nil {
			return results, lastErr
		}
		return results, ErrBotIMSendNoTarget
	}
	return results, nil
}

func botIMBindingIDs(bindings []store.BotChatBinding) []int64 {
	ids := make([]int64, 0, len(bindings))
	for _, b := range bindings {
		ids = append(ids, b.ID)
	}
	return ids
}

func countBotIMTargets(targets []BotIMSendTargetResult) (sent, failed int) {
	for _, t := range targets {
		if t.Sent {
			sent++
		} else {
			failed++
		}
	}
	return sent, failed
}

func (s *IMBotService) notifyBotIMSendApprovalPending(ctx context.Context, owner OwnerRef, bot store.Bot, reqID int64, targetKey, content string) {
	if reqID <= 0 {
		return
	}
	bindings, err := s.botBindingsForPurpose(ctx, owner, bot.ID, BotChatBindingPurposeNotify)
	if err != nil || len(bindings) == 0 {
		return
	}
	preview := truncateBotIMPreview(content, 300)
	text := fmt.Sprintf(botIMSendApprovalCardTextFmt, targetKey, preview)
	buttons := []imbot.Button{
		{Label: botIMSendApprovalCardHeaderLabel, Value: fmt.Sprintf("askuser:%d:0", reqID)},
		{Label: botIMSendApprovalCardRejectLabel, Value: fmt.Sprintf("askuser:%d:1", reqID)},
	}
	if _, err := s.sendToBotBindings(ctx, owner, bot, bindings, text, buttons); err != nil {
		slog.Info("imbot: im send approval card not delivered", "bot", bot.ID, "request", reqID, "error", err)
	}
}

func truncateBotIMPreview(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

// SendBotIMMessage is the core proactive send path: it validates content and
// target ownership, runs the server-side policy gate (untrusted external
// content requires owner approval), applies idempotency and rate limits,
// delivers through the Bot's own enabled bindings and audits the outcome.
func (s *IMBotService) SendBotIMMessage(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput) (BotIMSendResult, error) {
	if s == nil || s.bots == nil {
		return BotIMSendResult{}, ErrBotIMSendNoTarget
	}
	if err := normalizeOwner(owner); err != nil {
		return BotIMSendResult{}, err
	}
	content, err := normalizeBotIMSendContent(in.Content)
	if err != nil {
		return BotIMSendResult{}, err
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.ThreadID)) > BotIMSendMaxRefLen ||
		utf8.RuneCountInString(strings.TrimSpace(in.ReplyToMessageID)) > BotIMSendMaxRefLen {
		return BotIMSendResult{}, ErrBotIMSendInvalidRequest
	}
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return BotIMSendResult{}, err
	}
	spec, err := normalizeBotIMSendTarget(in, BotIMSendTargetOrigin)
	if err != nil {
		return BotIMSendResult{}, err
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceOwnerEdit
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotIMSendResult{}, ErrBotAssetInvalidSource
	}
	actor := normalizeBotPolicyActor(in.Actor)
	targetKey := spec.approvalKey()
	triggerRef := strings.TrimSpace(in.TriggerRef)
	if triggerRef == "" {
		if in.WorkspaceID > 0 {
			triggerRef = fmt.Sprintf("workspace:%d", in.WorkspaceID)
		} else {
			triggerRef = "im_send:" + targetKey
		}
	}
	denyAudit := func(eventType, reason string, extra map[string]any) {
		details := map[string]any{
			"target": targetKey, "workspace_id": in.WorkspaceID, "run_id": in.RunID, "task_id": in.TaskID,
			"idempotency_key": strings.TrimSpace(in.IdempotencyKey),
		}
		for k, v := range extra {
			details[k] = v
		}
		s.auditBotIMSend(ctx, bot, eventType, actor, sourceType, triggerRef, BotAuditOutcomeDenied, reason, details)
	}

	bindings, rerr := s.resolveBotIMSendBindings(ctx, owner, bot, in, spec)
	if rerr != nil {
		denyAudit(BotAuditEventIMSendDenied, rerr.Error(), map[string]any{"binding_id": spec.bindingID, "purpose": spec.purpose})
		return BotIMSendResult{}, rerr
	}

	now := s.imSendNow()
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	fingerprint := targetKey + "\x00" + content + "\x00" + strings.TrimSpace(in.ThreadID) + "\x00" + strings.TrimSpace(in.ReplyToMessageID)
	if idemKey != "" {
		if cached, found, conflict := s.lookupIMSendIdempotency(bot.ID, idemKey, fingerprint, now, in.ApprovalRequestID); conflict {
			denyAudit(BotAuditEventIMSendDenied, ErrBotIMSendIdempotencyConflict.Error(), nil)
			return BotIMSendResult{}, ErrBotIMSendIdempotencyConflict
		} else if found {
			cached.Deduplicated = true
			cached.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSendDuplicate, actor, sourceType, triggerRef,
				BotAuditOutcomeAllowed, "duplicate idempotency key", map[string]any{
					"target": targetKey, "idempotency_key": idemKey, "binding_ids": cached.BindingIDs,
					"original_audit_event_id": cached.AuditEventID,
				})
			return cached, nil
		}
	}

	decision, perr := s.authorizeBotIMSend(ctx, owner, bot, sourceType, targetKey, triggerRef, actor, in)
	if perr != nil {
		return BotIMSendResult{}, perr
	}
	if decision.Status == BotPolicyStatusPendingApproval {
		s.notifyBotIMSendApprovalPending(ctx, owner, bot, decision.ApprovalRequestID, targetKey, content)
		res := BotIMSendResult{
			Status: BotIMSendStatusPendingApproval, ApprovalRequestID: decision.ApprovalRequestID,
			UntrustedData: true, SourceType: decision.SourceType, MessageBytes: len(content),
			AuditEventID: decision.AuditEventID, BindingIDs: botIMBindingIDs(bindings),
			IdempotencyKey: idemKey,
		}
		s.cacheIMSendIdempotency(bot.ID, idemKey, fingerprint, res, now)
		return res, nil
	}
	if decision.Status != BotPolicyStatusAllowed || !decision.Allowed {
		if decision.Reason == "" {
			decision.Reason = ErrBotIMSendApprovalDenied.Error()
		}
		return BotIMSendResult{}, ErrBotIMSendApprovalDenied
	}

	if rerr := s.checkAndRecordIMSendRate(ctx, bot, owner, sourceType, triggerRef, actor, in); rerr != nil {
		return BotIMSendResult{}, rerr
	}

	targets, sendErr := s.deliverBotIMTargets(ctx, owner, bot, bindings, content, in.ThreadID, in.ReplyToMessageID, nil)
	sent, failed := countBotIMTargets(targets)
	res := BotIMSendResult{
		Status: BotIMSendStatusSent, Sent: sent, Failed: failed, Targets: targets,
		BindingIDs: botIMBindingIDs(bindings), SourceType: decision.SourceType,
		UntrustedData: decision.UntrustedData, MessageBytes: len(content), IdempotencyKey: idemKey,
	}
	if sent == 0 {
		if sendErr == nil {
			sendErr = ErrBotIMSendNoTarget
		}
		res.Status = BotAuditOutcomeDenied
		res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSendFailed, actor, decision.SourceType, triggerRef,
			BotAuditOutcomeDenied, sendErr.Error(), map[string]any{
				"target": targetKey, "binding_ids": res.BindingIDs, "failed": failed, "targets": targets,
				"idempotency_key": idemKey, "approval_request_id": decision.ApprovalRequestID,
				"run_id": in.RunID, "task_id": in.TaskID,
			})
		return res, sendErr
	}
	details := map[string]any{
		"target": targetKey, "binding_ids": res.BindingIDs, "sent": sent, "failed": failed,
		"message_bytes": len(content), "untrusted_data": decision.UntrustedData,
		"source_type": decision.SourceType, "idempotency_key": idemKey,
		"approval_request_id": decision.ApprovalRequestID, "run_id": in.RunID, "task_id": in.TaskID,
		"targets": targets, "policy_audit_event_id": decision.AuditEventID,
	}
	res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSend, actor, decision.SourceType, triggerRef,
		BotAuditOutcomeAllowed, "", details)
	s.cacheIMSendIdempotency(bot.ID, idemKey, fingerprint, res, now)
	return res, nil
}

// SendBotIMMessageForWorkspace is the MCP/workspace entrypoint. The Bot and
// Owner are derived from the authenticated workspace; trust provenance is
// derived server-side and a caller-supplied trusted source can never downgrade
// an untrusted workspace.
func (s *IMBotService) SendBotIMMessageForWorkspace(ctx context.Context, workspaceID int64, in BotIMSendInput) (BotIMSendResult, error) {
	if s == nil || s.bots == nil {
		return BotIMSendResult{}, ErrBotIMSendNoTarget
	}
	owner, bot, ws, err := s.bots.ResolveBotForWorkspace(ctx, workspaceID)
	if err != nil {
		return BotIMSendResult{}, err
	}
	if ws.ID != workspaceID {
		return BotIMSendResult{}, ErrBotInvalidWorkspace
	}
	derived, ref := deriveBotWorkspaceSource(ctx, s.q, s.db, workspaceID)
	sourceType, serr := resolveSelfModifySource(derived, in.SourceType)
	if serr != nil {
		return BotIMSendResult{}, serr
	}
	in.WorkspaceID = workspaceID
	in.SourceType = sourceType
	if strings.TrimSpace(in.TriggerRef) == "" {
		if strings.TrimSpace(ref) != "" {
			in.TriggerRef = fmt.Sprintf("workspace:%d:%s", workspaceID, ref)
		} else {
			in.TriggerRef = fmt.Sprintf("workspace:%d", workspaceID)
		}
	}
	if strings.TrimSpace(in.Target) == "" && in.BindingID == 0 && in.Purpose == "" {
		in.Target = BotIMSendTargetOrigin
	}
	return s.SendBotIMMessage(ctx, owner, bot.ID, in)
}

// SendBotIMMessageForOwner is the owner-authenticated REST entrypoint. Provenance
// defaults to owner_edit; an explicit untrusted source is honored only as a
// stricter restriction.
func (s *IMBotService) SendBotIMMessageForOwner(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput) (BotIMSendResult, error) {
	sourceType, serr := resolveSelfModifySource(BotAssetSourceOwnerEdit, in.SourceType)
	if serr != nil {
		return BotIMSendResult{}, serr
	}
	in.WorkspaceID = 0
	in.SourceType = sourceType
	in.Actor = BotAssetActorOwner
	if strings.TrimSpace(in.TriggerRef) == "" {
		in.TriggerRef = fmt.Sprintf("owner_api:bot:%d", botID)
	}
	if strings.TrimSpace(in.Target) == "" && in.BindingID == 0 && in.Purpose == "" {
		in.Target = BotIMSendTargetNotify
	}
	return s.SendBotIMMessage(ctx, owner, botID, in)
}

// SendBotAutomationIMMessage is the automation/action entrypoint. SourceType is
// derived server-side from the automation trigger; legacy channel_id/chat_id
// targets keep their existing delivery path but still pass the policy gate.
func (s *IMBotService) SendBotAutomationIMMessage(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput) (BotIMSendResult, error) {
	if s == nil || s.bots == nil {
		return BotIMSendResult{}, ErrBotIMSendNoTarget
	}
	if err := normalizeOwner(owner); err != nil {
		return BotIMSendResult{}, err
	}
	content, err := normalizeBotIMSendContent(in.Content)
	if err != nil {
		return BotIMSendResult{}, err
	}
	if strings.TrimSpace(in.Target) == "" && in.BindingID == 0 && strings.TrimSpace(in.Purpose) == "" &&
		(in.ChannelID > 0 || in.ChatID > 0) {
		return s.sendLegacyAutomationIMMessage(ctx, owner, botID, in, content)
	}
	if strings.TrimSpace(in.Target) == "" && in.BindingID == 0 && strings.TrimSpace(in.Purpose) == "" {
		in.Target = BotIMSendTargetNotify
	}
	in.Content = content
	return s.SendBotIMMessage(ctx, owner, botID, in)
}

func (s *IMBotService) sendLegacyAutomationIMMessage(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput, content string) (BotIMSendResult, error) {
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return BotIMSendResult{}, err
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceAutomationFeedback
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotIMSendResult{}, ErrBotAssetInvalidSource
	}
	actor := normalizeBotPolicyActor(in.Actor)
	targetKey := fmt.Sprintf("legacy:%d:%d", in.ChannelID, in.ChatID)
	triggerRef := strings.TrimSpace(in.TriggerRef)
	if triggerRef == "" {
		triggerRef = "im_send:" + targetKey
	}
	decision, perr := s.authorizeBotIMSend(ctx, owner, bot, sourceType, targetKey, triggerRef, actor, in)
	if perr != nil {
		return BotIMSendResult{}, perr
	}
	if decision.Status == BotPolicyStatusPendingApproval {
		s.notifyBotIMSendApprovalPending(ctx, owner, bot, decision.ApprovalRequestID, targetKey, content)
		return BotIMSendResult{
			Status: BotIMSendStatusPendingApproval, ApprovalRequestID: decision.ApprovalRequestID,
			UntrustedData: true, SourceType: decision.SourceType, MessageBytes: len(content),
			AuditEventID: decision.AuditEventID, IdempotencyKey: strings.TrimSpace(in.IdempotencyKey),
		}, nil
	}
	if decision.Status != BotPolicyStatusAllowed || !decision.Allowed {
		return BotIMSendResult{}, ErrBotIMSendApprovalDenied
	}
	now := s.imSendNow()
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	fingerprint := targetKey + "\x00" + content
	if idemKey != "" {
		if cached, found, conflict := s.lookupIMSendIdempotency(bot.ID, idemKey, fingerprint, now, in.ApprovalRequestID); conflict {
			return BotIMSendResult{}, ErrBotIMSendIdempotencyConflict
		} else if found {
			cached.Deduplicated = true
			cached.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSendDuplicate, actor, decision.SourceType, triggerRef,
				BotAuditOutcomeAllowed, "duplicate idempotency key", map[string]any{"target": targetKey, "idempotency_key": idemKey})
			return cached, nil
		}
	}
	if rerr := s.checkAndRecordIMSendRate(ctx, bot, owner, sourceType, triggerRef, actor, in); rerr != nil {
		return BotIMSendResult{}, rerr
	}
	sent, sendErr := s.SendBotAutomationIMForBot(ctx, owner, bot.ID, BotAutomationIMTarget{ChannelID: in.ChannelID, ChatID: in.ChatID}, content, nil)
	res := BotIMSendResult{
		Status: BotIMSendStatusSent, Sent: sent, SourceType: decision.SourceType,
		UntrustedData: decision.UntrustedData, MessageBytes: len(content), IdempotencyKey: idemKey,
	}
	if sendErr != nil || sent == 0 {
		if sendErr == nil {
			sendErr = ErrBotAutomationNoIMTarget
		}
		res.Status = BotAuditOutcomeDenied
		res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSendFailed, actor, decision.SourceType, triggerRef,
			BotAuditOutcomeDenied, sendErr.Error(), map[string]any{
				"target": targetKey, "channel_id": in.ChannelID, "chat_id": in.ChatID,
				"approval_request_id": decision.ApprovalRequestID, "run_id": in.RunID, "task_id": in.TaskID,
			})
		return res, sendErr
	}
	res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSend, actor, decision.SourceType, triggerRef,
		BotAuditOutcomeAllowed, "", map[string]any{
			"target": targetKey, "channel_id": in.ChannelID, "chat_id": in.ChatID, "sent": sent,
			"message_bytes": len(content), "untrusted_data": decision.UntrustedData,
			"approval_request_id": decision.ApprovalRequestID, "run_id": in.RunID, "task_id": in.TaskID,
			"idempotency_key": idemKey, "policy_audit_event_id": decision.AuditEventID,
		})
	s.cacheIMSendIdempotency(bot.ID, idemKey, fingerprint, res, now)
	return res, nil
}

// SendBotIMMessageWithButtons delivers a message with interactive buttons
// (e.g. an automation approval card) to the Bot's own active bindings. It
// enforces ownership, enabled state, channel status and rate limits, but does
// not require approval itself — it is the approval prompt path.
func (s *IMBotService) SendBotIMMessageWithButtons(ctx context.Context, owner OwnerRef, botID int64, in BotIMSendInput, text string, buttons []imbot.Button) (BotIMSendResult, error) {
	if s == nil || s.bots == nil {
		return BotIMSendResult{}, ErrBotIMSendNoTarget
	}
	if err := normalizeOwner(owner); err != nil {
		return BotIMSendResult{}, err
	}
	content, err := normalizeBotIMSendContent(text)
	if err != nil {
		return BotIMSendResult{}, err
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.ThreadID)) > BotIMSendMaxRefLen {
		return BotIMSendResult{}, ErrBotIMSendInvalidRequest
	}
	bot, err := s.bots.GetBot(ctx, owner, botID)
	if err != nil {
		return BotIMSendResult{}, err
	}
	spec, err := normalizeBotIMSendTarget(in, BotIMSendTargetNotify)
	if err != nil {
		return BotIMSendResult{}, err
	}
	sourceType := strings.TrimSpace(in.SourceType)
	if sourceType == "" {
		sourceType = BotAssetSourceAutomationFeedback
	}
	if !IsValidBotAssetSource(sourceType) {
		return BotIMSendResult{}, ErrBotAssetInvalidSource
	}
	actor := normalizeBotPolicyActor(in.Actor)
	targetKey := spec.approvalKey()
	triggerRef := strings.TrimSpace(in.TriggerRef)
	if triggerRef == "" {
		triggerRef = "im_send:" + targetKey
	}
	if err := s.checkBotIMSendAvailable(ctx, owner, bot); err != nil {
		s.auditBotIMSend(ctx, bot, BotAuditEventIMSendDenied, actor, sourceType, triggerRef, BotAuditOutcomeDenied, err.Error(), map[string]any{
			"target": targetKey, "workspace_id": in.WorkspaceID, "run_id": in.RunID,
		})
		return BotIMSendResult{}, err
	}
	bindings, rerr := s.resolveBotIMSendBindings(ctx, owner, bot, in, spec)
	if rerr != nil {
		s.auditBotIMSend(ctx, bot, BotAuditEventIMSendDenied, actor, sourceType, triggerRef, BotAuditOutcomeDenied, rerr.Error(), map[string]any{
			"target": targetKey, "binding_id": spec.bindingID, "purpose": spec.purpose,
		})
		return BotIMSendResult{}, rerr
	}
	if rerr := s.checkAndRecordIMSendRate(ctx, bot, owner, sourceType, triggerRef, actor, in); rerr != nil {
		return BotIMSendResult{}, rerr
	}
	targets, sendErr := s.deliverBotIMTargets(ctx, owner, bot, bindings, content, in.ThreadID, "", buttons)
	sent, failed := countBotIMTargets(targets)
	res := BotIMSendResult{
		Status: BotIMSendStatusSent, Sent: sent, Failed: failed, Targets: targets,
		BindingIDs: botIMBindingIDs(bindings), SourceType: sourceType, MessageBytes: len(content),
	}
	if sent == 0 {
		if sendErr == nil {
			sendErr = ErrBotIMSendNoTarget
		}
		res.Status = BotAuditOutcomeDenied
		res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSendFailed, actor, sourceType, triggerRef,
			BotAuditOutcomeDenied, sendErr.Error(), map[string]any{
				"target": targetKey, "binding_ids": res.BindingIDs, "failed": failed, "targets": targets,
				"buttons": len(buttons), "run_id": in.RunID,
			})
		return res, sendErr
	}
	res.AuditEventID = s.auditBotIMSend(ctx, bot, BotAuditEventIMSend, actor, sourceType, triggerRef,
		BotAuditOutcomeAllowed, "", map[string]any{
			"target": targetKey, "binding_ids": res.BindingIDs, "sent": sent, "failed": failed,
			"buttons": len(buttons), "message_bytes": len(content), "run_id": in.RunID,
			"task_id": in.TaskID, "source_type": sourceType,
		})
	return res, nil
}

// isBotIMSendPermissionError reports whether err is a permission/target denial
// that an automation run should surface as blocked rather than a noisy failure.
func isBotIMSendPermissionError(err error) bool {
	if err == nil {
		return false
	}
	for _, target := range []error{
		ErrBotIMSendBindingNotFound, ErrBotIMSendBindingDisabled, ErrBotIMSendOriginUnavailable,
		ErrBotIMSendChannelUnavailable, ErrBotIMSendUntrustedDenied,
		ErrBotIMSendApprovalDenied, ErrBotIMSendInvalidTarget, ErrBotPolicyBotInactive,
		ErrBotKillSwitchEnabled, ErrBotPolicyApprovalInvalid,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
