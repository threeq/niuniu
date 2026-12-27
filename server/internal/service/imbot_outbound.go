package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotAuditEventOutboundSend   = "outbound_send"
	BotAuditEventOutboundFailed = "outbound_failed"

	outboundDedupMaxEntries = 4096
	outboundDedupTTL        = 24 * time.Hour
	outboundSenderIdle      = 10 * time.Second
)

// IMOutboundRequest is one outbound IM send. Target identifies the concrete
// channel/chat/thread (and, for Bot-scoped sends, the owning Bot and binding
// that must be re-verified). IdempotencyKey suppresses duplicate sends of the
// same logical message (e.g. a redelivered agent_done event, or the dispatcher
// and task-outcome notifier racing on the same turn).
type IMOutboundRequest struct {
	Owner          OwnerRef
	Bot            store.Bot
	BindingID      int64
	ChannelID      int64
	ChatExtID      string
	ThreadExtID    string
	ReplyToMessage string
	PreferReply    bool
	Text           string
	Buttons        []imbot.Button
	EventType      string
	IdempotencyKey string
}

type preparedOutbound struct {
	adapter     imbot.ChannelAdapter
	cred        imbot.Credential
	msg         imbot.OutboundMessage
	replyTo     string
	preferReply bool

	bot         store.Bot
	bindingID   int64
	channelID   int64
	chatExtID   string
	threadExtID string
	eventType   string
	key         string
}

// IMBotOutboundQueue is the unified outbound sender for Bot chat bindings and
// the main conversation: per-chat serial delivery, idempotency keys, bounded
// retry with backoff, platform error classification (retryable vs permanent),
// reply-anchor/thread routing with chat fallback, and an audit trail in
// bot_audit_events.
type IMBotOutboundQueue struct {
	svc *IMBotService

	mu      sync.Mutex
	dedup   map[string]time.Time
	senders map[string]*outboundSender

	// retrySleep overrides the backoff sleeper in tests.
	retrySleep func(d time.Duration, stop <-chan struct{}) bool
}

type outboundSender struct {
	key   string
	queue chan preparedOutbound
}

func newIMBotOutboundQueue(svc *IMBotService) *IMBotOutboundQueue {
	return &IMBotOutboundQueue{
		svc:     svc,
		dedup:   map[string]time.Time{},
		senders: map[string]*outboundSender{},
	}
}

func (s *IMBotService) outboundQueue() *IMBotOutboundQueue {
	s.outboundMu.Lock()
	defer s.outboundMu.Unlock()
	if s.outbound == nil {
		s.outbound = newIMBotOutboundQueue(s)
	}
	return s.outbound
}

// prepare validates the target against its owning Bot/channel/binding and
// builds the concrete adapter payload. It never trusts caller-supplied
// ownership fields: Bot, channel and binding are all re-read and checked.
func (q *IMBotOutboundQueue) prepare(ctx context.Context, req IMOutboundRequest) (preparedOutbound, error) {
	if q == nil || q.svc == nil {
		return preparedOutbound{}, errors.New("imbot outbound: queue unavailable")
	}
	svc := q.svc
	if req.ChannelID <= 0 || strings.TrimSpace(req.ChatExtID) == "" {
		return preparedOutbound{}, errors.New("imbot outbound: missing channel or chat target")
	}
	if err := normalizeOwner(req.Owner); err != nil {
		return preparedOutbound{}, err
	}

	bot := req.Bot
	if bot.ID > 0 {
		if bot.OwnerType != req.Owner.Type || bot.OwnerID != req.Owner.ID {
			return preparedOutbound{}, ErrBotOwnerMismatch
		}
		if svc.bots != nil {
			loaded, err := svc.bots.GetBot(ctx, req.Owner, bot.ID)
			if err != nil {
				return preparedOutbound{}, err
			}
			if loaded.Status != BotStatusActive {
				return preparedOutbound{}, ErrBotPolicyBotInactive
			}
			bot = loaded
		}
	}

	channelID := req.ChannelID
	chatExtID := strings.TrimSpace(req.ChatExtID)
	threadExtID := strings.TrimSpace(req.ThreadExtID)
	bindingID := req.BindingID

	if bindingID > 0 {
		if bot.ID <= 0 || svc.bots == nil {
			return preparedOutbound{}, ErrBotChatBindingNoTarget
		}
		binding, err := svc.bots.GetBotChatBinding(ctx, req.Owner, bot.ID, bindingID)
		if err != nil {
			return preparedOutbound{}, err
		}
		if binding.Enabled == 0 {
			return preparedOutbound{}, ErrBotChatBindingNoTarget
		}
		if binding.ChannelID != channelID {
			return preparedOutbound{}, ErrBotChatBindingUnauthorized
		}
		if binding.ExternalChatID != "" && binding.ExternalChatID != chatExtID {
			return preparedOutbound{}, ErrBotChatBindingUnauthorized
		}
		if binding.ExternalThreadID != "" {
			if threadExtID == "" {
				threadExtID = binding.ExternalThreadID
			} else if binding.ExternalThreadID != threadExtID {
				return preparedOutbound{}, ErrBotChatBindingUnauthorized
			}
		}
	}

	ch, err := svc.q.GetIMBotChannel(ctx, channelID)
	if err != nil {
		return preparedOutbound{}, err
	}
	if ch.OwnerType != req.Owner.Type || ch.OwnerID != req.Owner.ID || ch.Status != "active" {
		return preparedOutbound{}, ErrBotChatBindingUnauthorized
	}
	adapter, ok := svc.adapters[imbot.ChannelType(ch.ChannelType)]
	if !ok {
		return preparedOutbound{}, ErrBotAutomationIMUnavailable
	}
	cred, err := svc.decryptCred(ch.ChannelType, ch.CredentialEnc)
	if err != nil {
		return preparedOutbound{}, err
	}

	text := sanitizeOutboundText(req.Text)
	return preparedOutbound{
		adapter:     adapter,
		cred:        cred,
		msg:         imbot.OutboundMessage{ChatExtID: chatExtID, ThreadExtID: threadExtID, Text: text, Buttons: req.Buttons},
		replyTo:     strings.TrimSpace(req.ReplyToMessage),
		preferReply: req.PreferReply,
		bot:         bot,
		bindingID:   bindingID,
		channelID:   channelID,
		chatExtID:   chatExtID,
		threadExtID: threadExtID,
		eventType:   strings.TrimSpace(req.EventType),
		key:         strings.TrimSpace(req.IdempotencyKey),
	}, nil
}

// reserve claims an idempotency key. It returns false when the same key was
// already accepted (in flight or completed), which suppresses duplicate sends.
func (q *IMBotOutboundQueue) reserve(key string) bool {
	if key == "" {
		return true
	}
	now := time.Now()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.dedup == nil {
		q.dedup = map[string]time.Time{}
	}
	if at, ok := q.dedup[key]; ok && now.Sub(at) < outboundDedupTTL {
		return false
	}
	q.dedup[key] = now
	if len(q.dedup) > outboundDedupMaxEntries {
		var oldestKey string
		var oldest time.Time
		for k, at := range q.dedup {
			if oldestKey == "" || at.Before(oldest) {
				oldestKey, oldest = k, at
			}
		}
		if oldestKey != "" {
			delete(q.dedup, oldestKey)
		}
	}
	return true
}

// SendSync delivers one request synchronously (still with retry/backoff,
// idempotency and audit). Used by callers whose contract is synchronous
// (manual notifications, approval cards, task progress updates).
func (q *IMBotOutboundQueue) SendSync(ctx context.Context, req IMOutboundRequest) error {
	if q == nil {
		return errors.New("imbot outbound: queue unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !q.reserve(strings.TrimSpace(req.IdempotencyKey)) {
		return nil
	}
	p, err := q.prepare(ctx, req)
	if err != nil {
		q.audit(ctx, preparedOutbound{bot: req.Bot, bindingID: req.BindingID, channelID: req.ChannelID, chatExtID: req.ChatExtID, threadExtID: req.ThreadExtID, eventType: req.EventType, key: req.IdempotencyKey}, BotAuditEventOutboundFailed, BotAuditOutcomeDenied, "target rejected: "+err.Error(), 0)
		return err
	}
	_, err, _ = q.deliverWithRetry(ctx, p, ctx.Done())
	return err
}

// Enqueue queues one request for asynchronous delivery on its chat's serial
// sender. Duplicate idempotency keys are skipped. A full per-chat queue drops
// the message and records a failed audit row rather than blocking the caller.
func (q *IMBotOutboundQueue) Enqueue(ctx context.Context, req IMOutboundRequest) error {
	if q == nil {
		return errors.New("imbot outbound: queue unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !q.reserve(strings.TrimSpace(req.IdempotencyKey)) {
		return nil
	}
	p, err := q.prepare(ctx, req)
	if err != nil {
		q.audit(ctx, preparedOutbound{bot: req.Bot, bindingID: req.BindingID, channelID: req.ChannelID, chatExtID: req.ChatExtID, threadExtID: req.ThreadExtID, eventType: req.EventType, key: req.IdempotencyKey}, BotAuditEventOutboundFailed, BotAuditOutcomeDenied, "target rejected: "+err.Error(), 0)
		return err
	}
	chatKey := fmt.Sprintf("%d:%s:%s", p.channelID, p.chatExtID, p.threadExtID)
	q.mu.Lock()
	if q.senders == nil {
		q.senders = map[string]*outboundSender{}
	}
	s := q.senders[chatKey]
	if s == nil {
		s = &outboundSender{key: chatKey, queue: make(chan preparedOutbound, pushSenderQueue)}
		q.senders[chatKey] = s
		go q.runOutboundSender(s)
	}
	select {
	case s.queue <- p:
		q.mu.Unlock()
		return nil
	default:
		q.mu.Unlock()
		slog.Warn("imbot: outbound queue full; message dropped",
			"channel", p.channelID, "chat", p.chatExtID, "queue", pushSenderQueue)
		q.audit(ctx, p, BotAuditEventOutboundFailed, BotAuditOutcomeDenied, "outbound queue full; message dropped", 0)
		return errors.New("imbot outbound: queue full")
	}
}

func (q *IMBotOutboundQueue) runOutboundSender(s *outboundSender) {
	idle := time.NewTimer(outboundSenderIdle)
	defer idle.Stop()
	for {
		select {
		case p := <-s.queue:
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			// Detach from the caller's context (inbound request / bus event) while
			// keeping a bounded per-attempt timeout inside deliverWithRetry.
			_, _, _ = q.deliverWithRetry(context.Background(), p, nil)
			idle.Reset(outboundSenderIdle)
		case <-idle.C:
			q.mu.Lock()
			if len(s.queue) == 0 {
				if q.senders[s.key] == s {
					delete(q.senders, s.key)
				}
				q.mu.Unlock()
				return
			}
			q.mu.Unlock()
			idle.Reset(time.Second)
		}
	}
}

func (q *IMBotOutboundQueue) deliverWithRetry(ctx context.Context, p preparedOutbound, stop <-chan struct{}) (attempts int, err error, permanent bool) {
	for attempt := 1; ; attempt++ {
		attemptStop := stop
		if attemptStop == nil {
			attemptStop = make(chan struct{})
		}
		attemptCtx, cancel := contextWithStop(attemptStop, pushAttemptTimeout)
		if ctx != nil {
			if ctx.Err() != nil {
				cancel()
				return attempt - 1, ctx.Err(), false
			}
		}
		err = q.attemptOnce(attemptCtx, p)
		cancel()
		if err == nil {
			if attempt > 1 {
				slog.Info("imbot: outbound send succeeded on retry",
					"channel", p.channelID, "chat", p.chatExtID, "attempt", attempt)
			}
			// Record the outbound fingerprint so Bot observe anti-loop can suppress
			// echo of messages this Bot just sent.
			if q.svc != nil {
				q.svc.recordBotOutboundFingerprint(p.channelID, p.chatExtID, p.threadExtID, p.msg.Text)
			}
			q.audit(ctx, p, BotAuditEventOutboundSend, BotAuditOutcomeAllowed, "", attempt)
			return attempt, nil, false
		}
		if !imbot.IsRetryablePush(err) {
			slog.Warn("imbot: outbound send failed permanently; not retrying",
				"channel", p.channelID, "chat", p.chatExtID, "attempt", attempt, "error", err)
			q.audit(ctx, p, BotAuditEventOutboundFailed, BotAuditOutcomeDenied, "permanent failure: "+err.Error(), attempt)
			return attempt, err, true
		}
		if attempt >= pushMaxAttempts {
			slog.Error("imbot: outbound send gave up after retries; message lost",
				"channel", p.channelID, "chat", p.chatExtID, "attempts", attempt, "error", err)
			q.audit(ctx, p, BotAuditEventOutboundFailed, BotAuditOutcomeDenied, "retries exhausted: "+err.Error(), attempt)
			return attempt, err, false
		}
		delay := pushRetryBaseDelay << (attempt - 1)
		slog.Warn("imbot: outbound send failed; will retry",
			"channel", p.channelID, "chat", p.chatExtID, "attempt", attempt,
			"retry_in", delay.String(), "error", err)
		if !q.sleep(delay, stop, ctx) {
			return attempt, err, false
		}
	}
}

// attemptOnce performs a single delivery attempt: thread push when a thread is
// known, otherwise an anchored reply to the source message when the adapter
// supports it (falling back to a plain chat push), otherwise a chat push.
func (q *IMBotOutboundQueue) attemptOnce(ctx context.Context, p preparedOutbound) error {
	if p.threadExtID == "" && len(p.msg.Buttons) == 0 && p.preferReply && p.replyTo != "" {
		if replier, ok := p.adapter.(imbot.MessageReplier); ok {
			if err := replier.Reply(ctx, p.cred, p.replyTo, p.msg.Text); err == nil {
				return nil
			} else {
				slog.Warn("imbot: outbound reply-anchor failed; falling back to chat send",
					"channel", p.channelID, "chat", p.chatExtID, "error", err)
			}
		}
	}
	return p.adapter.Push(ctx, p.cred, p.msg)
}

func (q *IMBotOutboundQueue) sleep(dur time.Duration, stop <-chan struct{}, ctx context.Context) bool {
	if q.retrySleep != nil {
		return q.retrySleep(dur, stop)
	}
	t := time.NewTimer(dur)
	defer t.Stop()
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case <-stop:
		return false
	case <-ctxDone:
		return false
	case <-t.C:
		return true
	}
}

// audit appends a bot-scoped outbound audit row. Failures to write the audit
// must never break delivery.
func (q *IMBotOutboundQueue) audit(ctx context.Context, p preparedOutbound, eventType, outcome, reason string, attempts int) {
	if q == nil || q.svc == nil || q.svc.q == nil || p.bot.ID <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(reason) > 300 {
		reason = reason[:300]
	}
	reason = sanitizeOutboundText(reason)
	details := map[string]any{
		"binding_id":      p.bindingID,
		"channel_id":      p.channelID,
		"chat_id":         p.chatExtID,
		"thread_id":       p.threadExtID,
		"event_type":      p.eventType,
		"idempotency_key": p.key,
		"attempts":        attempts,
	}
	if _, err := appendBotAuditEvent(ctx, q.svc.q, p.bot, eventType, BotAssetActorSystem, "im",
		fmt.Sprintf("im:%d:%s", p.channelID, p.chatExtID), nil, "", "", 0, outcome, reason, details); err != nil {
		slog.Warn("imbot: outbound audit write failed", "bot", p.bot.ID, "type", eventType, "error", err)
	}
}

// --- shared outbound retry helpers (used by IMBotOutboundQueue) ---

const (
	// pushMaxAttempts bounds one message's delivery attempts, including the first.
	pushMaxAttempts = 3

	// pushRetryBaseDelay is the first backoff, doubled per attempt (1s, 2s).
	pushRetryBaseDelay = time.Second

	// pushSenderQueue bounds one chat's pending sends.
	pushSenderQueue = 32

	// pushAttemptTimeout bounds one delivery attempt so a hung platform request
	// cannot occupy a chat's sender indefinitely.
	pushAttemptTimeout = 30 * time.Second
)

// contextWithStop returns a context that expires after timeout OR when stop
// closes, whichever comes first. The returned cancel must always be called; it
// also releases the watchdog goroutine. Calling it more than once is safe, as
// context.CancelFunc requires.
func contextWithStop(stop <-chan struct{}, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	done := make(chan struct{})
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		case <-done:
		}
	}()
	var once sync.Once
	return ctx, func() {
		once.Do(func() { close(done) })
		cancel()
	}
}
