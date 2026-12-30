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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/store"
)

func (s *IMBotService) SetEventBus(bus *event.Bus) { s.eventBus = bus }

// ErrIMBotNotFound is returned when a channel/chat does not exist or does not
// belong to the project the caller is scoped to (handlers map it to 404).
var ErrIMBotNotFound = errors.New("imbot: not found")

// ErrWebhookUnauthorized is returned from HandleWebhook when the adapter's
// platform-native signature verification fails; the handler maps it to HTTP 401
// (a forged webhook), distinct from a malformed/non-actionable body (200).
var ErrWebhookUnauthorized = errors.New("imbot: webhook unauthorized")

// ErrInvalidChannelConfig is returned when a channel's create/update payload is
// internally inconsistent (handlers map it to HTTP 400). Chief case: a
// webhook-mode Lark/Telegram channel with no webhook secret, which would fail
// closed on every inbound request.
var ErrInvalidChannelConfig = errors.New("imbot: invalid channel config")

// ErrDuplicateIMBotCredential is returned when a channel create would register a
// second bot for the same app identity (owner + channel_type + credential
// fingerprint). A single app = a single stream connection; a duplicate would
// fight the existing one for the connection (handlers map it to HTTP 409).
var ErrDuplicateIMBotCredential = errors.New("imbot: a bot for this app already exists under this owner")

// IMBotService owns project-level IM channel CRUD + chat pairing approval.
//
// Credentials are AES-GCM encrypted at rest (credential_enc column) using the
// same server keyring as the other server-side encrypted-credential features
// (external credentials, data sources). This is deliberately chosen over the
// OS-keychain credstore: the hosted edition runs on a headless Linux server
// where no OS keychain exists, so DB-column AES-GCM is the only deploy-safe
// option. The imbot/ adapter package itself never sees ciphertext or the
// keyring — decryption happens only here, and adapters receive a decrypted
// imbot.Credential (honoring the "creds decrypt only in the service layer"
// and "imbot/ does not import integration/" constraints from the design).
type IMBotService struct {
	q        *store.Queries
	db       *store.DB
	keyring  *crypto.Keyring
	authz    *Authz
	adapters map[imbot.ChannelType]imbot.ChannelAdapter
	eventBus *event.Bus // optional; publishes im/webhook automation events

	mgr *imbot.ConnectorManager // set post-construction to break a wiring cycle

	// bots is the Bot service used by IM chat bindings (Phase 4).
	bots *BotService
	// approvals creates pending ask-user/approval requests for Bot binding
	// approval cards. Optional (nil leaves approval-card sending unavailable).
	approvals BotApprovalCreator
	// observeSvc is the observation pipeline (task #26) for observe-purpose and
	// multi-Bot unmentioned messages. Optional; nil degrades to a placeholder.
	observeSvc ObserveService

	// --- inbound collaborators, wired after construction ---
	deliverer MessageDeliverer  // agentproxy.Deliver (interface to avoid an import cycle)
	perm      PermissionDecider // permission-button callback write-back
	askUser   AskUserDecider    // ask-user-question answer write-back (option buttons)

	// wechatSessions holds in-flight WeChat QR-login handshakes keyed by the
	// sha256 of the onboarding token. Ephemeral and process-local (the zero-value
	// sync.Map is ready to use); a lost session just makes the user restart the
	// QR flow. See imbot_wechat_login.go.
	wechatSessions sync.Map

	// procMu guards procReactions: "processing" markers placed on inbound IM
	// messages, keyed by workspace so they can be cleared when the agent turn
	// ends. Process-local and cosmetic; lost on restart.
	procMu        sync.Mutex
	procReactions map[int64][]pendingReaction

	// originMu guards originQueues: pending IM origins for each Bot main
	// workspace, in delivery order, so a reply goes back to the chat/thread that
	// triggered its turn (and never broadcasts to every main binding).
	originMu     sync.Mutex
	originQueues map[int64][]BotIMOrigin
	outboundMu   sync.Mutex
	outbound     *IMBotOutboundQueue

	// delegatedMu guards delegatedFeedback: dedupe keys of subtask results
	// already handed back to the Bot main conversation. A delegated subtask's
	// result is routed into the main conversation (the single IM speaker)
	// instead of being pushed to the IM origin directly; both the event
	// dispatcher and the task outcome notifier may report the same terminal
	// turn, so the key collapses them into one feedback delivery.
	delegatedMu       sync.Mutex
	delegatedFeedback map[string]time.Time

	// policy is the server-side Bot policy engine used to gate proactive IM
	// sends triggered by external content. Optional; nil fails closed for
	// untrusted sources.
	policy *BotPolicyService

	// Proactive Bot IM send guards (rate limit + idempotency); process-local.
	imSendMu         sync.Mutex
	imSendIdem       map[string]botIMSendIdemEntry
	imSendRate       map[int64][]time.Time
	imSendRateLimit  int
	imSendRateWindow time.Duration
	imSendClock      func() time.Time
	imSendRetrySleep func(time.Duration)

	// --- Bot observe mode (task #26) ---
	// observeMu guards the process-local observe rate/cooldown state and the
	// recent Bot outbound fingerprint set used for anti-loop echo suppression.
	observeMu         sync.Mutex
	observeRate       map[string]*botObserveRateState
	observeBotHops    map[string]*botObserveBotHopState
	botOutboundRecent map[string]time.Time
	observeEvaluator  BotObserveEvaluator
	observeBotMemory  *BotMemoryService
	observeNowFn      func() time.Time
}

// TaskRouter decides continue-vs-new in a project and provisions the
// issue+workspace when new. *DispatchService satisfies it; the seam
// lets tests inject a fake without spinning up real workspace creation.
type TaskRouter interface {
	RouteInProject(ctx context.Context, owner OwnerRef, projectID int64, text string, hint RouteHint) (PlanTarget, error)
}

// MessageDeliverer forwards a routed inbound message into a workspace's agent
// session. *agentproxy.AgentProxy satisfies it; the interface keeps the service
// package free of an agentproxy import cycle.
type MessageDeliverer interface {
	Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (queued bool, queueID int64, err error)
}

// PermissionDecider writes back an IM permission-button decision.
// *PermissionService satisfies it.
type PermissionDecider interface {
	Decide(ctx context.Context, requestID int64, d Decision) error
}

// AskUserDecider writes back an IM ask-user-question answer (the user tapped an
// option button on the pushed question card). *AskUserService satisfies it. Wired
// via SetAskUserDecider after construction; nil leaves ask_user requests as a
// "请到牛牛里查看" nudge (no in-IM answering).
type AskUserDecider interface {
	Decide(ctx context.Context, requestID int64, d AskUserDecision) error
}

// SetInbound wires the W2 inbound collaborators (routing core, agent delivery,
// permission callback). Called from server.go after the proxy/permission
// services exist. Any may be nil in tests that exercise only a subset.
// SetInbound wires the inbound collaborators (agent delivery and permission
// callback). Called from server.go after the proxy/permission services exist.
// Either may be nil in tests that exercise only a subset.
func (s *IMBotService) SetInbound(deliverer MessageDeliverer, perm PermissionDecider) {
	s.deliverer = deliverer
	s.perm = perm
}

// NewIMBotService wires the dependencies. adapters is the same registry handed
// to the ConnectorManager so test pushes reuse the exact adapters.
func NewIMBotService(q *store.Queries, rawDB *sql.DB, kr *crypto.Keyring, authz *Authz, adapters map[imbot.ChannelType]imbot.ChannelAdapter) *IMBotService {
	return &IMBotService{q: q, db: store.Wrap(rawDB), keyring: kr, authz: authz, adapters: adapters}
}

func (s *IMBotService) SetAskUserDecider(a AskUserDecider) { s.askUser = a }

// SetConnectorManager attaches the manager so CRUD can hot-reload connections.
func (s *IMBotService) SetConnectorManager(m *imbot.ConnectorManager) { s.mgr = m }

// SetBotService wires the Bot service so inbound/outbound IM traffic can use
// Bot chat bindings (main/task/notify). Optional; nil preserves legacy routing.
func (s *IMBotService) SetBotService(b *BotService) {
	s.bots = b
	if b != nil {
		b.SetTaskNotifier(s)
	}
}

// SetBotApprovalService wires the ask-user/approval service used to create
// pending approval requests shown as IM cards on Bot bindings.
func (s *IMBotService) SetBotApprovalService(a BotApprovalCreator) { s.approvals = a }

// SetPolicyService wires the Bot policy gate used to authorize proactive IM
// sends (external content requires owner approval).
func (s *IMBotService) SetPolicyService(p *BotPolicyService) { s.policy = p }

// SetBotObserveEvaluator injects the proactive evaluator used by Bot observe
// bindings. Passing nil keeps the default rule/SOP evaluator.
func (s *IMBotService) SetBotObserveEvaluator(e BotObserveEvaluator) { s.observeEvaluator = e }

// SetBotMemoryService wires the Bot memory service so observe-generated
// substantive outcomes can be recorded into the Bot memory system when the
// binding config opts in.
func (s *IMBotService) SetBotMemoryService(m *BotMemoryService) { s.observeBotMemory = m }

// SetObserveClock overrides the clock used by observe rate/cooldown limits
// (tests use it to advance windows without sleeping).
func (s *IMBotService) SetObserveClock(fn func() time.Time) { s.observeNowFn = fn }

// WorkspacePath returns the filesystem path of a workspace, used by callers
// that need to pass a real workDir to MessageDeliverer.Deliver. Returns an
// empty string and a non-nil error when the workspace is not found.
func (s *IMBotService) WorkspacePath(ctx context.Context, workspaceID int64) (string, error) {
	ws, err := s.q.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	return ws.Path, nil
}

// --- DTOs (never carry plaintext credentials) ---

type IMBotChannelDTO struct {
	ID             int64     `json:"id"`
	OwnerType      string    `json:"owner_type"`
	OwnerID        int64     `json:"owner_id"`
	ChannelType    string    `json:"channel_type"`
	Name           string    `json:"name"`
	ConnectionMode string    `json:"connection_mode"`
	Status         string    `json:"status"`
	HasCredential  bool      `json:"has_credential"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// credentialFingerprint derives a stable, non-reversible SHA-256 (hex) of the
// app-identity fields of a credential, per platform. It is used to forbid a
// second bot/connection for the same app under one owner. NEVER a hash of the
// full secret — only the identity (app_id / token / client_id / corp:agent), so
// two channels for the same app collide while different apps do not. Returns ""
// when the identity fields are absent (unknown type / empty cred), which the
// caller treats as "no fingerprint" (skips the dedupe check, leaves column ”).
func credentialFingerprint(channelType string, cred map[string]any) string {
	get := func(k string) string {
		if cred == nil {
			return ""
		}
		v, _ := cred[k].(string)
		return strings.TrimSpace(v)
	}
	var identity string
	switch imbot.ChannelType(channelType) {
	case imbot.ChannelLark:
		identity = get("app_id")
	case imbot.ChannelTelegram:
		identity = get("token")
	case imbot.ChannelDingTalk:
		identity = get("client_id")
	case imbot.ChannelWework:
		// 智能机器人 (AI-Bot) stream channels are identified by bot_id (one live
		// long connection per bot); self-built-app channels by corp_id:agent_id.
		if bot := get("bot_id"); bot != "" {
			identity = "bot:" + bot
		} else if corp, agent := get("corp_id"), get("agent_id"); corp != "" || agent != "" {
			identity = corp + ":" + agent
		}
	case imbot.ChannelWechat:
		// The QR-login-minted bot identity (ilink_bot_id) uniquely names the
		// connected WeChat account; a second channel for the same bot would fight
		// it for the getupdates long-poll.
		identity = get("account_id")
	}
	if identity == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(channelType + ":" + identity))
	return hex.EncodeToString(sum[:])
}

func channelDTO(r store.ImBotChannel) IMBotChannelDTO {
	return IMBotChannelDTO{
		ID:             r.ID,
		OwnerType:      r.OwnerType,
		OwnerID:        r.OwnerID,
		ChannelType:    r.ChannelType,
		Name:           r.Name,
		ConnectionMode: r.ConnectionMode,
		Status:         r.Status,
		HasCredential:  r.CredentialEnc != "",
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}

func nullInt64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func ptrToNullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

// --- credential crypto ---

func (s *IMBotService) encryptCred(config map[string]any) (string, error) {
	if config == nil {
		config = map[string]any{}
	}
	plain, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	ct, err := s.keyring.Encrypt(plain)
	if err != nil {
		return "", err
	}
	return string(ct), nil
}

func (s *IMBotService) decryptCred(channelType, enc string) (imbot.Credential, error) {
	cred := imbot.Credential{Channel: imbot.ChannelType(channelType), Config: map[string]any{}}
	if enc == "" {
		return cred, nil
	}
	plain, err := s.keyring.Decrypt([]byte(enc))
	if err != nil {
		return cred, err
	}
	if err := json.Unmarshal(plain, &cred.Config); err != nil {
		return cred, err
	}
	return cred, nil
}

// BackfillCredentialFingerprints computes and stores credential_fingerprint for
// channels created before the fingerprint dedup existed (empty fingerprint), so
// the one-bot-per-app UNIQUE constraint becomes enforceable and a second channel
// for the same app is blocked at creation. A channel whose fingerprint would
// collide with an existing one is a leftover duplicate connection: it is left
// empty and logged (never auto-deleted) so an admin can reconcile it. Best-effort
// and idempotent — safe to run on every startup.
func (s *IMBotService) BackfillCredentialFingerprints(ctx context.Context) {
	rows, err := s.q.ListIMBotChannelsMissingFingerprint(ctx)
	if err != nil {
		slog.Warn("imbot: fingerprint backfill list failed", "error", err)
		return
	}
	for _, ch := range rows {
		cred, derr := s.decryptCred(ch.ChannelType, ch.CredentialEnc)
		if derr != nil {
			slog.Warn("imbot: fingerprint backfill decrypt failed", "channel", ch.ID, "error", derr)
			continue
		}
		fp := credentialFingerprint(ch.ChannelType, cred.Config)
		if fp == "" {
			continue // credential lacks identity fields; nothing to fingerprint
		}
		// A pre-existing channel with this fingerprint means two channels share one
		// app (the duplicate-connection bug). Don't trip the UNIQUE index; surface it.
		if dup, e := s.q.GetIMBotChannelByFingerprint(ctx, store.GetIMBotChannelByFingerprintParams{
			OwnerType: ch.OwnerType, OwnerID: ch.OwnerID, ChannelType: ch.ChannelType, CredentialFingerprint: fp,
		}); e == nil && dup.ID != ch.ID {
			slog.Warn("imbot: duplicate bot channel for the same app — remove one in settings",
				"channel", ch.ID, "duplicate_of", dup.ID, "owner_type", ch.OwnerType, "owner_id", ch.OwnerID)
			continue
		}
		if e := s.q.SetIMBotChannelFingerprint(ctx, store.SetIMBotChannelFingerprintParams{
			CredentialFingerprint: fp, ID: ch.ID,
		}); e != nil {
			slog.Warn("imbot: fingerprint backfill set failed", "channel", ch.ID, "error", e)
		}
	}
}

// --- channel CRUD ---

type CreateChannelInput struct {
	ChannelType    string
	Name           string
	ConnectionMode string
	WebhookSecret  string
	Credential     map[string]any
	OwnerActorID   string
}

// validateWebhookConfig enforces defense-in-depth at write time: a webhook-mode
// Lark/Telegram channel MUST carry a webhook secret (the Lark Verification Token
// / Telegram secret_token). Without it VerifyWebhook fails closed on every
// request, so the channel would be dead while still inviting forged-request
// probing — reject the misconfiguration up front. WeCom (webhook-only) keeps its
// token/aes_key in the credential blob rather than the WebhookSecret column, so
// it is exempt from this column check.
func validateWebhookConfig(channelType, mode, webhookSecret string) error {
	if mode != "webhook" {
		return nil
	}
	switch channelType {
	case string(imbot.ChannelLark), string(imbot.ChannelTelegram):
		if strings.TrimSpace(webhookSecret) == "" {
			return fmt.Errorf("%w: %s webhook mode requires a webhook secret", ErrInvalidChannelConfig, channelType)
		}
	}
	return nil
}

// CreateChannel creates an owner-level bot (channel). The bot belongs to owner
// and to no project; all of the owner's projects are peers and reach it through
// the chats routed to them. Callers derive owner from their context (an owner-level
// route, or the project whose panel/onboarding kicked off the create).
func (s *IMBotService) CreateChannel(ctx context.Context, owner OwnerRef, in CreateChannelInput) (IMBotChannelDTO, error) {
	mode := in.ConnectionMode
	if mode == "" {
		mode = "stream"
	}
	if err := validateWebhookConfig(in.ChannelType, mode, in.WebhookSecret); err != nil {
		return IMBotChannelDTO{}, err
	}
	if owner.Type == "" {
		return IMBotChannelDTO{}, ErrIMBotNotFound
	}
	// Fingerprint the app identity (non-plaintext) so a second bot for the same
	// app under this owner is rejected before it opens a rival connection.
	fp := credentialFingerprint(in.ChannelType, in.Credential)
	if fp != "" {
		if _, derr := s.q.GetIMBotChannelByFingerprint(ctx, store.GetIMBotChannelByFingerprintParams{
			OwnerType:             owner.Type,
			OwnerID:               owner.ID,
			ChannelType:           in.ChannelType,
			CredentialFingerprint: fp,
		}); derr == nil {
			return IMBotChannelDTO{}, ErrDuplicateIMBotCredential
		} else if !errors.Is(derr, sql.ErrNoRows) {
			return IMBotChannelDTO{}, derr
		}
	}
	enc, err := s.encryptCred(in.Credential)
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	row, err := s.q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType:             owner.Type,
		OwnerID:               owner.ID,
		CredentialFingerprint: fp,
		ChannelType:           in.ChannelType,
		Name:                  in.Name,
		ConnectionMode:        mode,
		CredentialEnc:         enc,
		WebhookSecret:         in.WebhookSecret,
		Status:                "active",
	})
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	if ownerActor := strings.TrimSpace(in.OwnerActorID); ownerActor != "" {
		if serr := s.q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{OwnerActorID: ownerActor, ID: row.ID}); serr != nil {
			slog.Warn("imbot: set channel owner actor failed", "channel", row.ID, "error", serr)
		}
	}
	s.reload(ctx, row.ID)
	return channelDTO(row), nil
}

type UpdateChannelInput struct {
	Name           string
	ConnectionMode string
	WebhookSecret  string
	Status         string
	Credential     map[string]any // nil = keep existing
	OwnerActorID   string         // empty = keep existing
}

func (s *IMBotService) UpdateChannel(ctx context.Context, owner OwnerRef, id int64, in UpdateChannelInput) (IMBotChannelDTO, error) {
	cur, err := s.getOwnedChannelByOwner(ctx, owner, id)
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	name := in.Name
	if name == "" {
		name = cur.Name
	}
	mode := in.ConnectionMode
	if mode == "" {
		mode = cur.ConnectionMode
	}
	// Preserve the stored webhook secret when the caller omits it (empty), the
	// same preserve-on-empty contract as name/mode/status. Otherwise a name-only
	// edit (e.g. the rename affordance) would blank the secret and break a
	// webhook-mode bot. There is no UI path that intentionally clears it.
	webhookSecret := in.WebhookSecret
	if webhookSecret == "" {
		webhookSecret = cur.WebhookSecret
	}
	if err := validateWebhookConfig(cur.ChannelType, mode, webhookSecret); err != nil {
		return IMBotChannelDTO{}, err
	}
	status := in.Status
	if status == "" {
		status = cur.Status
	}
	if status != "active" && status != "disabled" {
		return IMBotChannelDTO{}, fmt.Errorf("%w: status must be active|disabled, got %q", ErrInvalidChannelConfig, status)
	}
	row, err := s.q.UpdateIMBotChannel(ctx, store.UpdateIMBotChannelParams{
		Name:           name,
		ConnectionMode: mode,
		WebhookSecret:  webhookSecret,
		Status:         status,
		ID:             id,
	})
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	if in.Credential != nil {
		// Re-derive the app-identity fingerprint from the new credential and
		// re-flush it. Without this, updating a bot's credential to a different
		// app leaves the stale fingerprint in place, so a second bot for the NEW
		// app would slip past the create-time dedupe check and open a rival
		// connection — the exact double-connection the fingerprint UNIQUE is meant
		// to forbid (design §3.1/§6). Guard against colliding with a *different*
		// existing bot for the same owner + new app identity.
		fp := credentialFingerprint(cur.ChannelType, in.Credential)
		if fp != "" && fp != cur.CredentialFingerprint {
			if other, derr := s.q.GetIMBotChannelByFingerprint(ctx, store.GetIMBotChannelByFingerprintParams{
				OwnerType:             cur.OwnerType,
				OwnerID:               cur.OwnerID,
				ChannelType:           cur.ChannelType,
				CredentialFingerprint: fp,
			}); derr == nil {
				if other.ID != id {
					return IMBotChannelDTO{}, ErrDuplicateIMBotCredential
				}
			} else if !errors.Is(derr, sql.ErrNoRows) {
				return IMBotChannelDTO{}, derr
			}
		}
		enc, err := s.encryptCred(in.Credential)
		if err != nil {
			return IMBotChannelDTO{}, err
		}
		if err := s.q.UpdateIMBotChannelCredential(ctx, store.UpdateIMBotChannelCredentialParams{CredentialEnc: enc, ID: id}); err != nil {
			return IMBotChannelDTO{}, err
		}
		if fp != cur.CredentialFingerprint {
			if err := s.q.SetIMBotChannelFingerprint(ctx, store.SetIMBotChannelFingerprintParams{CredentialFingerprint: fp, ID: id}); err != nil {
				return IMBotChannelDTO{}, err
			}
			row.CredentialFingerprint = fp
		}
		row.CredentialEnc = enc
	}
	if ownerActor := strings.TrimSpace(in.OwnerActorID); ownerActor != "" {
		if serr := s.q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{OwnerActorID: ownerActor, ID: id}); serr != nil {
			slog.Warn("imbot: set channel owner actor failed", "channel", id, "error", serr)
		}
	}
	s.reload(ctx, id)
	return channelDTO(row), nil
}

// SetChannelEnabled enables or disables an Owner-level channel connection and
// reloads the connector manager so a disabled connection stops streaming and a
// re-enabled one reconnects.
func (s *IMBotService) SetChannelEnabled(ctx context.Context, owner OwnerRef, id int64, enabled bool) (IMBotChannelDTO, error) {
	status := "disabled"
	if enabled {
		status = "active"
	}
	return s.SetChannelStatus(ctx, owner, id, status)
}

// SetChannelStatus sets an Owner-level channel connection status (active or
// disabled). Cross-owner access is hidden as ErrIMBotNotFound.
func (s *IMBotService) SetChannelStatus(ctx context.Context, owner OwnerRef, id int64, status string) (IMBotChannelDTO, error) {
	if status != "active" && status != "disabled" {
		return IMBotChannelDTO{}, fmt.Errorf("%w: status must be active|disabled, got %q", ErrInvalidChannelConfig, status)
	}
	if _, err := s.getOwnedChannelByOwner(ctx, owner, id); err != nil {
		return IMBotChannelDTO{}, err
	}
	row, err := s.q.SetIMBotChannelStatus(ctx, store.SetIMBotChannelStatusParams{Status: status, ID: id})
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	s.reload(ctx, id)
	return channelDTO(row), nil
}

func (s *IMBotService) DeleteChannel(ctx context.Context, owner OwnerRef, id int64) error {
	if _, err := s.getOwnedChannelByOwner(ctx, owner, id); err != nil {
		return err
	}
	if err := s.q.DeleteIMBotChannel(ctx, id); err != nil {
		return err
	}
	if s.mgr != nil {
		s.mgr.StopChannel(id)
	}
	return nil
}

// TestChannel validates connectivity: it decrypts the credential and, when the
// adapter supports it, verifies without sending a message.
func (s *IMBotService) TestChannel(ctx context.Context, owner OwnerRef, id int64) error {
	ch, err := s.getOwnedChannelByOwner(ctx, owner, id)
	if err != nil {
		return err
	}
	adapter, ok := s.adapters[imbot.ChannelType(ch.ChannelType)]
	if !ok {
		return fmt.Errorf("imbot: unsupported channel type %q", ch.ChannelType)
	}
	cred, err := s.decryptCred(ch.ChannelType, ch.CredentialEnc)
	if err != nil {
		return fmt.Errorf("imbot: decrypt credential: %w", err)
	}
	if v, ok := adapter.(imbot.CredentialVerifier); ok {
		return v.VerifyCredential(ctx, cred)
	}
	return fmt.Errorf("imbot: %s does not support connectivity test", ch.ChannelType)
}

// getOwnedChannelByOwner loads a channel and enforces it belongs to owner,
// mapping a missing row or a cross-owner channel to ErrIMBotNotFound (hide
// existence). This is the owner-level authorization used by channel CRUD now
// that channels carry no project_id.
func (s *IMBotService) getOwnedChannelByOwner(ctx context.Context, owner OwnerRef, id int64) (store.ImBotChannel, error) {
	row, err := s.q.GetIMBotChannel(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.ImBotChannel{}, ErrIMBotNotFound
		}
		return store.ImBotChannel{}, err
	}
	if row.OwnerType != owner.Type || row.OwnerID != owner.ID {
		return store.ImBotChannel{}, ErrIMBotNotFound
	}
	return row, nil
}

// BotOwner returns a bot's (channel's) owner. Used by owner-level bot routes to
// authorize the caller by owner before the owner-keyed CRUD methods.
func (s *IMBotService) BotOwner(ctx context.Context, channelID int64) (owner OwnerRef, err error) {
	ch, err := s.q.GetIMBotChannel(ctx, channelID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OwnerRef{}, ErrIMBotNotFound
		}
		return OwnerRef{}, err
	}
	return OwnerRef{Type: ch.OwnerType, ID: ch.OwnerID}, nil
}

// GetChannelByOwner returns a single bot (channel) as a DTO, enforcing it belongs
// to owner (cross-owner or missing -> ErrIMBotNotFound). Used for owner-scoped
// status lookups that must not depend on a project routing a chat to the bot.
func (s *IMBotService) GetChannelByOwner(ctx context.Context, owner OwnerRef, id int64) (IMBotChannelDTO, error) {
	row, err := s.getOwnedChannelByOwner(ctx, owner, id)
	if err != nil {
		return IMBotChannelDTO{}, err
	}
	return channelDTO(row), nil
}

// ListBotsByOwner lists all bots (channels) owned by owner. Owner-level bot CRUD
// entry (design §8): the caller is authorized at the handler via the owner.
func (s *IMBotService) ListBotsByOwner(ctx context.Context, owner OwnerRef) ([]IMBotChannelDTO, error) {
	rows, err := s.q.ListIMBotChannelsByOwner(ctx, store.ListIMBotChannelsByOwnerParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]IMBotChannelDTO, len(rows))
	for i, r := range rows {
		out[i] = channelDTO(r)
	}
	return out, nil
}

// ListBotsByOwners aggregates bots across several owners — the settings page
// shows an org admin their personal space plus every org they administer, so one
// list spans multiple owners (design 2026-07-08 §10 + owner-scope follow-up).
//
// Owners is small by construction (personal space + the caller's admin orgs), so
// this loops the single-owner query instead of expanding an IN (...) clause: the
// placeholder expansion would have to differ between SQLite and Postgres, which
// costs more than the handful of extra round trips saves. Results are re-sorted
// by (created_at, id) so the merged list keeps the per-owner ordering contract.
func (s *IMBotService) ListBotsByOwners(ctx context.Context, owners []OwnerRef) ([]IMBotChannelDTO, error) {
	out := make([]IMBotChannelDTO, 0, len(owners))
	for _, o := range owners {
		items, err := s.ListBotsByOwner(ctx, o)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	sortChannelDTOs(out)
	return out, nil
}

// ListAllBots returns every bot regardless of owner — global-admin scope only.
// Callers MUST gate this on Authz.IsGlobalAdmin; the service does not re-check.
func (s *IMBotService) ListAllBots(ctx context.Context) ([]IMBotChannelDTO, error) {
	rows, err := s.q.ListAllIMBotChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]IMBotChannelDTO, len(rows))
	for i, r := range rows {
		out[i] = channelDTO(r)
	}
	return out, nil
}

// sortChannelDTOs / sortChatDTOs restore the (created_at, id) ordering that each
// per-owner query guarantees but a concatenation of several does not.
func sortChannelDTOs(items []IMBotChannelDTO) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		}
		return items[i].ID < items[j].ID
	})
}

func (s *IMBotService) reload(ctx context.Context, id int64) {
	if s.mgr == nil {
		return
	}
	if err := s.mgr.ReloadChannel(ctx, id); err != nil {
		slog.Warn("imbot: reload channel failed", "channel", id, "error", err)
	}
}

// --- imbot.ChannelProvider implementation (for ConnectorManager) ---

// ActiveStreamChannels implements imbot.ChannelProvider: every active stream
// channel across all projects, credentials decrypted.
func (s *IMBotService) ActiveStreamChannels(ctx context.Context) ([]imbot.ManagedChannel, error) {
	rows, err := s.q.ListActiveStreamChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]imbot.ManagedChannel, 0, len(rows))
	for _, r := range rows {
		mc, ok := s.toManaged(r)
		if ok {
			out = append(out, mc)
		}
	}
	return out, nil
}

// ChannelByID implements imbot.ChannelProvider: returns ok=false unless the
// channel currently qualifies as an active stream channel.
func (s *IMBotService) ChannelByID(ctx context.Context, id int64) (imbot.ManagedChannel, bool, error) {
	r, err := s.q.GetIMBotChannel(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return imbot.ManagedChannel{}, false, nil
		}
		return imbot.ManagedChannel{}, false, err
	}
	if r.Status != "active" || r.ConnectionMode != "stream" {
		return imbot.ManagedChannel{}, false, nil
	}
	mc, ok := s.toManaged(r)
	return mc, ok, nil
}

func (s *IMBotService) toManaged(r store.ImBotChannel) (imbot.ManagedChannel, bool) {
	cred, err := s.decryptCred(r.ChannelType, r.CredentialEnc)
	if err != nil {
		slog.Warn("imbot: decrypt credential for connector failed", "channel", r.ID, "error", err)
		return imbot.ManagedChannel{}, false
	}
	return imbot.ManagedChannel{
		ID:   r.ID,
		Type: imbot.ChannelType(r.ChannelType),
		Cred: cred,
	}, true
}
