// Package imbot is the self-contained IM remote-channel capability (Epic #555).
//
// It defines a single ChannelAdapter abstraction plus per-channel adapters
// (lark/, later dingtalk/telegram/wework) that each implement an OUTBOUND long
// connection (Connect) + message Push. The outbound connection model — the bot
// dials out to the platform (Lark WS / TG long-poll / DingTalk Stream) rather
// than exposing a public webhook — is what makes niuniu usable behind a
// LAN/NAT with no public IP (the core constraint from the design spec).
//
// This package is deliberately NOT coupled to internal/integration/ (that is
// the GitHub/Jira/TAPD issue-tracker stack, unrelated to IM). Credentials
// arrive already decrypted (see Credential); decryption happens only in the
// service layer, never here.
package imbot

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ErrWebhookUnauthorized is returned by an adapter's VerifyWebhook when the
// platform-native signature check fails (bad msg_signature / secret_token /
// sign). The service maps it to an HTTP 401 so a forged webhook is rejected,
// distinct from a merely malformed/non-actionable body (acknowledged 200 so the
// platform stops retrying). This is the webhook-mode hardening from design §8.
var ErrWebhookUnauthorized = errors.New("imbot: webhook unauthorized")

// PushError wraps a failed outbound send with the platform's HTTP status, so the
// dispatcher can tell a transient failure from a permanent one (issue #681).
//
// The distinction decides whether retrying is useful or harmful: a 429 or 5xx is
// the platform saying "not now", while a 401/403/400 is it saying "not ever with
// this request" — retrying those burns quota and, for auth failures, can look like
// credential brute-forcing to platform risk controls.
//
// Adapters that do not classify their failures simply return a plain error; the
// dispatcher treats an unclassified error as retryable, because the failure this
// fix exists to stop (a reply silently lost to a network blip) is more common than
// a permanent error worth giving up on immediately.
type PushError struct {
	// Status is the platform's HTTP status code, or 0 when the request never got a
	// response (DNS failure, connection refused, timeout — all retryable).
	Status int
	// Err is the underlying error, preserved so existing log output is unchanged.
	Err error
}

func (e *PushError) Error() string {
	if e == nil || e.Err == nil {
		return "imbot: push failed"
	}
	return e.Err.Error()
}

func (e *PushError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Retryable reports whether sending the same message again could plausibly
// succeed.
//
// The default is RETRY: only a status that is a definite client-side rejection
// (401/403/404/400-class) gives up. Everything else — 408/429 (slow down), any 5xx
// (platform trouble), status 0 (never reached the platform) — is retried.
//
// A 2xx status is retryable, which reads oddly until you look at what the adapters
// actually pass in. Feishu, WeCom and DingTalk all answer a REJECTED send with
// HTTP 200 plus a business error code in the body (Feishu code=99991400 rate
// limit, WeCom errcode=42001 expired token, ...). The adapters wrap those as
// PushError{Status: 200}, so treating 2xx as permanent would make the two failures
// this fix exists to survive — rate limiting and a briefly-expired token — the
// exact two that never retry. When the body carried a business code the HTTP
// status simply is not the classification, so it must not be read as one.
//
// 404 is deliberately NOT retryable: for a push it means the chat or thread is
// gone, and no amount of retrying brings it back.
func (e *PushError) Retryable() bool {
	if e == nil {
		return false
	}
	switch {
	case e.Status == http.StatusRequestTimeout, e.Status == http.StatusTooManyRequests:
		return true // 408/429 — explicitly "try again later"
	case e.Status == http.StatusUnauthorized, e.Status == http.StatusForbidden:
		return false // credentials rejected: identical forever, and retrying looks like brute force
	case e.Status == http.StatusNotFound:
		return false // chat/thread gone — retrying cannot bring it back
	case e.Status >= 400 && e.Status < 500:
		return false // malformed/rejected request: the same bytes fail the same way
	default:
		// 0 (never reached the platform), 5xx (platform trouble), and 2xx-with-a-
		// business-error all land here and retry.
		return true
	}
}

// NewPushError wraps err with a platform status. Returns nil when err is nil so
// call sites can wrap unconditionally.
func NewPushError(status int, err error) error {
	if err == nil {
		return nil
	}
	return &PushError{Status: status, Err: err}
}

// IsRetryablePush reports whether a push error is worth retrying. A plain error
// carrying no classification counts as retryable — see PushError.
func IsRetryablePush(err error) bool {
	if err == nil {
		return false
	}
	var pe *PushError
	if errors.As(err, &pe) {
		return pe.Retryable()
	}
	return true
}

// ChannelType identifies an IM platform.
type ChannelType string

const (
	ChannelLark     ChannelType = "lark"
	ChannelDingTalk ChannelType = "dingtalk"
	ChannelTelegram ChannelType = "telegram"
	ChannelWework   ChannelType = "wework"
	// ChannelWechat is the WeChat 微信ClawBot (Tencent openclaw-weixin / iLink)
	// personal-account bot. Unlike the app-credential channels above, its
	// bot_token is minted by a QR-scan login flow; the adapter carries the full
	// iLink protocol (getupdates long-poll, sendmessage, media CDN + AES-128-ECB,
	// sendtyping, getconfig).
	ChannelWechat ChannelType = "wechat"
)

// InboundEvent is the normalized shape every adapter produces for an inbound
// message or interaction, regardless of platform. ChannelID is stamped by the
// ConnectorManager (adapters do not know their DB row id).
type InboundEvent struct {
	ChannelID    int64               // filled by ConnectorManager, not the adapter
	Channel      ChannelType         // platform type
	ChatExtID    string              // external id of the group/DM
	ThreadExtID  string              // topic/reply-thread id (empty if none)
	ActorExtID   string              // sender external id
	MessageExtID string              // external id of THIS message (for reactions/replies; empty for callbacks)
	Text         string              // plain text (post title+text extracted for rich-text messages)
	Attachments  []InboundAttachment // images/files/audio/video carried by the message
	Kind         string              // "message" | "action_callback"
	CallbackData string              // interaction-button payload (e.g. permission:approve:<reqID>)
	EventID      string              // platform event id, for idempotent dedupe
	Raw          map[string]any
	// SentAt is when the platform says the message was sent. Zero when the
	// adapter cannot tell; the intake layer then falls back to arrival time.
	// Staleness must use send time, not arrival time — a reconnect can deliver a
	// backlog that is already minutes or hours old.
	SentAt time.Time

	// --- Agent employee signals (issue #664) ---
	// These three let the service tell "a user is talking to the bot" apart from
	// "the bot overheard the team talking to each other", which is what makes
	// observe-and-act-proactively possible without spawning a task per sentence.

	// ActorName is the sender's display name when the platform provides one on the
	// event. Purely for the observation transcript (so a proactive analysis reads
	// "张三: 明天要交" rather than an opaque open_id); routing never uses it.
	ActorName string

	// IsGroup reports whether this message came from a multi-party chat rather
	// than a 1:1 DM. A DM is always addressed to the bot; only in a group is
	// "stay quiet unless spoken to" meaningful.
	IsGroup bool

	// Mentioned reports whether the bot itself was @-mentioned in this message.
	// Adapters set it while stripping their own mention prefix/placeholder — the
	// only place the platform-specific mention shape is known. A DM carries no
	// mention syntax, so adapters report false there and the service treats a
	// non-group chat as addressed regardless (see service.addressedToBot).
	Mentioned bool

	// ChatName/ChatType carry the chat's display name and canonical type
	// ("group" | "dm") when the platform provides them. Used for Bot-first
	// admission requests and multi-Bot group rules; empty ChatType falls back to
	// IsGroup ("group"/"dm").
	ChatName string
	ChatType string

	// ActorIsBot reports whether the platform says the sender is a bot/app
	// identity. Bot-authored messages never trigger any Bot (loop prevention).
	ActorIsBot bool

	// MentionedBotIDs optionally carries the external/bot identifiers explicitly
	// @-mentioned in this message, for apps that can read all group messages and
	// need to tell "@this bot" apart from "@another bot".
	MentionedBotIDs []string

	// SenderIsBot is the observe-mode alias for ActorIsBot (task #26). Both
	// flags are set by adapters that identify bot/app senders.
	SenderIsBot bool
}

// InboundAttachment references a media/file resource carried by an inbound
// message. The bytes are NOT inlined — platforms hand back an opaque resource
// key that must be downloaded separately (MessageResourceFetcher), which the
// service does lazily when it materializes the message for the agent.
type InboundAttachment struct {
	Kind       string // "image" | "file" | "audio" | "video"
	ResourceID string // platform resource key (Lark image_key / file_key)
	Name       string // original filename when the platform provides one
}

// Button is an interactive action rendered on an outbound card.
type Button struct {
	Label string // user-visible label
	Value string // callback payload echoed back as InboundEvent.CallbackData
}

// OutboundMessage is the normalized shape the dispatcher hands to an adapter to
// Push. ThreadExtID, when set, targets the corresponding thread/topic.
type OutboundMessage struct {
	ChatExtID   string
	ThreadExtID string
	Text        string
	Buttons     []Button
}

// InboundHandler receives every normalized inbound event.
type InboundHandler func(ctx context.Context, ev InboundEvent)

// Credential is the decrypted credential handed to an adapter. It must never
// escape the service layer's decryption boundary into a DTO or a log line.
type Credential struct {
	Channel ChannelType
	// Config holds channel-specific secrets:
	//   lark:     {app_id, app_secret, [base_url]}
	//   telegram: {bot_token}
	Config map[string]any
}

// String returns a redacted string so an accidental %v/%s never leaks secrets.
func (c Credential) String() string {
	return "imbot.Credential{channel=" + string(c.Channel) + ",<redacted>}"
}

// ChannelAdapter is the per-platform capability. Connect + Push are the
// LAN-usable outbound path; VerifyWebhook + Challenge back the optional public
// webhook mode.
type ChannelAdapter interface {
	Type() ChannelType

	// Connect establishes the outbound long connection (Lark WS / TG long-poll
	// / DingTalk Stream) and invokes handler for every inbound event. It blocks
	// until ctx is cancelled or the connection fails unrecoverably; the
	// ConnectorManager owns backoff+reconnect. This is the key to working
	// behind a LAN/NAT with no public URL.
	Connect(ctx context.Context, cred Credential, handler InboundHandler) error

	// Push sends a message over the outbound connection (no public reachability
	// required).
	Push(ctx context.Context, cred Credential, msg OutboundMessage) error

	// --- optional public webhook mode only ---
	VerifyWebhook(r *http.Request, cred Credential) (InboundEvent, error)
	Challenge(r *http.Request) (bodyEcho []byte, isChallenge bool)
}

// CredentialVerifier is an optional capability an adapter may implement so the
// service's "test connectivity" action can validate credentials without
// sending a real message (e.g. Lark mints a tenant_access_token).
type CredentialVerifier interface {
	VerifyCredential(ctx context.Context, cred Credential) error
}

// Reaction is a platform-neutral, semantic marker the service asks an adapter to
// attach to an inbound message. Each adapter maps it to its own platform emoji
// (e.g. Lark's fixed emoji_type enum). Keeping it semantic — not a raw emoji —
// lets the service stay channel-agnostic while each platform picks the right key.
type Reaction string

// ReactionProcessing marks the inbound message that 牛牛 has picked up and is now
// working on (the "正在执行中" marker). Lark renders it as the 牛 emoji (AWESOMEN).
const ReactionProcessing Reaction = "processing"

// MessageReactor is an optional capability: an adapter that can attach an emoji
// reaction to a specific inbound message. The service uses it to mark a message
// as being processed. Adapters whose platform has no reaction API simply do not
// implement it, and the service silently skips the marker.
type MessageReactor interface {
	// React attaches reaction to the message identified by messageExtID and
	// returns the platform reaction id (needed to remove it later; may be empty
	// when the platform doesn't return one). It is best-effort: a failure is
	// logged by the caller but never blocks routing.
	React(ctx context.Context, cred Credential, messageExtID string, reaction Reaction) (reactionID string, err error)

	// RemoveReaction deletes a previously-added reaction (by the id React
	// returned) — used to clear the "正在处理" marker once the message is done.
	RemoveReaction(ctx context.Context, cred Credential, messageExtID, reactionID string) error
}

// MessageReplier is an optional capability: an adapter that can post a text
// reply anchored to a specific inbound message. The service uses it to mark a
// message with the task that picked it up (`#<id> <标题>`), since platforms like
// Feishu allow no arbitrary text label on another user's message — a quoted
// reply is the way to attach visible text to it.
type MessageReplier interface {
	Reply(ctx context.Context, cred Credential, messageExtID, text string) error
}

// MessageResourceFetcher is an optional capability: an adapter that can download
// the bytes of a media/file resource carried by an inbound message (an
// InboundAttachment). The service calls it to materialize attachments into the
// workspace so the agent can read the files. att.Kind selects the platform
// resource type (image vs file). Adapters whose platform inlines media, or has
// no download API, simply do not implement it.
type MessageResourceFetcher interface {
	FetchResource(ctx context.Context, cred Credential, messageExtID string, att InboundAttachment) (data []byte, err error)
}

// CredChallenger is an optional capability for webhook-mode URL-verification
// challenges that need the decrypted credential — WeCom's GET echostr must be
// AES-decrypted with the app's aes_key, which the plain ChannelAdapter.Challenge
// (request-only) cannot do. When an adapter implements this, the service calls it
// with the decrypted credential in preference to Challenge. Adapters that answer
// the challenge from the request alone (Lark) leave this unimplemented.
type CredChallenger interface {
	ChallengeWithCred(r *http.Request, cred Credential) (bodyEcho []byte, isChallenge bool)
}
