package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Reply policies for IM-originated tasks. They are stored on the chat binding
// (when the schema provides reply_policy) and snapshotted into the task's
// im_origin metadata at creation time so a later binding edit cannot rewrite
// how an already-created task reports back.
const (
	BotReplyPolicyFinalOnly        = "final_only"
	BotReplyPolicyProgressAndFinal = "progress_and_final"
	BotReplyPolicyNone             = "none"

	defaultBotReplyPolicy = BotReplyPolicyFinalOnly
)

// IsValidBotReplyPolicy reports whether s is a supported reply policy.
func IsValidBotReplyPolicy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case BotReplyPolicyFinalOnly, BotReplyPolicyProgressAndFinal, BotReplyPolicyNone:
		return true
	}
	return false
}

// NormalizeBotReplyPolicy maps empty or unknown values to the safe default
// (final_only: only the final result/failure is posted back).
func NormalizeBotReplyPolicy(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case BotReplyPolicyFinalOnly, BotReplyPolicyProgressAndFinal, BotReplyPolicyNone:
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return defaultBotReplyPolicy
	}
}

// BotIMOrigin is the server-recorded IM source of a Bot task / run or a main
// conversation turn. Every field is derived from the admitted inbound event
// and the matched binding — never from model output. It is persisted in
// bot_tasks.metadata under "im_origin" and, for the main conversation, in
// bot_workspace_provenance.source_ref while a reply is pending.
type BotIMOrigin struct {
	ChannelID         int64  `json:"channel_id"`
	ChannelType       string `json:"channel_type,omitempty"`
	ChatID            string `json:"chat_id"`
	ThreadID          string `json:"thread_id,omitempty"`
	ExternalMessageID string `json:"external_message_id,omitempty"`
	BindingID         int64  `json:"binding_id,omitempty"`
	SenderID          string `json:"sender_id,omitempty"`
	SenderName        string `json:"sender_name,omitempty"`
	ReplyPolicy       string `json:"reply_policy,omitempty"`
	EventID           string `json:"event_id,omitempty"`
	SourceRef         string `json:"source_ref,omitempty"`
	// Delegated marks a task created by an IM-triggered main conversation
	// (as opposed to a task created directly from an IM task binding). The
	// main conversation is the sole IM speaker for delegated tasks: its result
	// is fed back into the main conversation instead of being pushed to the
	// IM origin directly.
	Delegated       bool  `json:"delegated,omitempty"`
	MainWorkspaceID int64 `json:"main_workspace_id,omitempty"`
}

// HasTarget reports whether the origin names a usable chat/channel.
func (o BotIMOrigin) HasTarget() bool {
	return o.ChannelID > 0 && strings.TrimSpace(o.ChatID) != ""
}

// targetKey identifies the concrete destination of an origin (used by
// idempotency keys and audit details).
func (o BotIMOrigin) targetKey() string {
	return fmt.Sprintf("%d:%d:%s:%s", o.ChannelID, o.BindingID, o.ChatID, o.ThreadID)
}

// botIMOriginFromInbound builds a BotIMOrigin from a verified inbound event,
// its channel row, the binding that matched it (nil for legacy project chats),
// and the effective reply policy.
func botIMOriginFromInbound(channel store.ImBotChannel, binding *store.BotChatBinding, ev imbot.InboundEvent, policy string) BotIMOrigin {
	o := BotIMOrigin{
		ChannelID:         channel.ID,
		ChannelType:       channel.ChannelType,
		ChatID:            strings.TrimSpace(ev.ChatExtID),
		ThreadID:          strings.TrimSpace(ev.ThreadExtID),
		ExternalMessageID: strings.TrimSpace(ev.MessageExtID),
		SenderID:          strings.TrimSpace(ev.ActorExtID),
		SenderName:        strings.TrimSpace(ev.ActorName),
		ReplyPolicy:       NormalizeBotReplyPolicy(policy),
		EventID:           strings.TrimSpace(ev.EventID),
		SourceRef:         botBindingSourceRef(channel.ID, ev),
	}
	if binding != nil {
		o.BindingID = binding.ID
	}
	if o.ReplyPolicy == "" {
		o.ReplyPolicy = defaultBotReplyPolicy
	}
	return o
}

// --- task metadata helpers --------------------------------------------------

// attachIMOrigin adds/replaces the im_origin object in a task metadata JSON
// document while preserving every other key.
func attachIMOrigin(metadata string, origin BotIMOrigin) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(metadata) != "" {
		if err := json.Unmarshal([]byte(metadata), &obj); err != nil {
			return "", err
		}
	}
	obj["im_origin"] = origin
	b, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// taskIMOrigin extracts the IM origin recorded on a task. It understands both
// the canonical nested im_origin object and the legacy flat keys written by
// earlier IM task-creation code.
func taskIMOrigin(task store.BotTask) (BotIMOrigin, bool) {
	raw := strings.TrimSpace(task.Metadata)
	if raw == "" {
		return BotIMOrigin{}, false
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return BotIMOrigin{}, false
	}
	if rawOrigin, ok := meta["im_origin"]; ok && len(rawOrigin) > 0 {
		var o BotIMOrigin
		if err := json.Unmarshal(rawOrigin, &o); err == nil && o.HasTarget() {
			o.ReplyPolicy = NormalizeBotReplyPolicy(o.ReplyPolicy)
			return o, true
		}
	}
	// Legacy/flat shape ("binding_id", "channel_id", "chat_ext_id", ...).
	var flat struct {
		BindingID   int64  `json:"binding_id"`
		ChannelID   int64  `json:"channel_id"`
		ChannelTyp  string `json:"channel_type"`
		ChatExtID   string `json:"chat_ext_id"`
		ThreadExt   string `json:"thread_ext_id"`
		ActorExtID  string `json:"actor_ext_id"`
		ActorName   string `json:"sender_name"`
		ReplyPolicy string `json:"reply_policy"`
	}
	if err := json.Unmarshal([]byte(raw), &flat); err != nil {
		return BotIMOrigin{}, false
	}
	o := BotIMOrigin{
		ChannelID:   flat.ChannelID,
		ChannelType: flat.ChannelTyp,
		ChatID:      strings.TrimSpace(flat.ChatExtID),
		ThreadID:    strings.TrimSpace(flat.ThreadExt),
		BindingID:   flat.BindingID,
		SenderID:    strings.TrimSpace(flat.ActorExtID),
		SenderName:  strings.TrimSpace(flat.ActorName),
		ReplyPolicy: NormalizeBotReplyPolicy(flat.ReplyPolicy),
		SourceRef:   task.SourceRef,
	}
	if !o.HasTarget() {
		return BotIMOrigin{}, false
	}
	return o, true
}

// resolveBindingReplyPolicy resolves the binding's configured reply policy.
// The binding column reply_policy is authored by task #22; it is read
// dynamically so this task stays compatible with both the pre-#22 schema and
// the merged one. When the column is absent, a Bot-level settings default is
// consulted; otherwise final_only applies.
func (s *IMBotService) resolveBindingReplyPolicy(ctx context.Context, owner OwnerRef, bot store.Bot, binding *store.BotChatBinding) string {
	if binding != nil && binding.ID > 0 {
		if p := s.lookupBindingReplyPolicyColumn(ctx, binding.ID); IsValidBotReplyPolicy(p) {
			return NormalizeBotReplyPolicy(p)
		}
	}
	if p := botSettingsValue(bot.Settings, "reply_policy"); IsValidBotReplyPolicy(p) {
		return NormalizeBotReplyPolicy(p)
	}
	return defaultBotReplyPolicy
}

func (s *IMBotService) lookupBindingReplyPolicyColumn(ctx context.Context, bindingID int64) string {
	if s == nil || s.db == nil || bindingID <= 0 {
		return ""
	}
	return lookupBindingReplyPolicyColumn(ctx, s.db, bindingID)
}

// lookupBindingReplyPolicyColumn reads the binding's reply_policy column when
// the schema provides it (added by task #22), returning "" when absent.
func lookupBindingReplyPolicyColumn(ctx context.Context, db *store.DB, bindingID int64) string {
	if db == nil || bindingID <= 0 {
		return ""
	}
	var raw sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT reply_policy FROM bot_chat_bindings WHERE id = ?`, bindingID).Scan(&raw); err != nil {
		return ""
	}
	return strings.TrimSpace(raw.String)
}

// resolveTaskReplyPolicy returns the snapshotted policy for an IM-origin task.
// It falls back to the still-existing binding's current setting when the task
// predates the snapshot.
func (s *IMBotService) resolveTaskReplyPolicy(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, origin BotIMOrigin) string {
	if origin.ReplyPolicy != "" && IsValidBotReplyPolicy(origin.ReplyPolicy) {
		return NormalizeBotReplyPolicy(origin.ReplyPolicy)
	}
	if origin.BindingID > 0 && s.bots != nil {
		if b, err := s.bots.GetBotChatBinding(ctx, owner, bot.ID, origin.BindingID); err == nil {
			return s.resolveBindingReplyPolicy(ctx, owner, bot, &b)
		}
	}
	return defaultBotReplyPolicy
}

// --- main conversation pending origin ---------------------------------------
//
// The main conversation is a single shared workspace per Bot, so the inbound
// message's source cannot live on the workspace alone — multiple chats can
// address the same Bot. Pending origins are kept in a per-workspace FIFO (for
// ordering when a second message arrives before the first turn finishes) and
// the newest pending origin is persisted in bot_workspace_provenance.source_ref
// using an "im-origin:" encoded payload so a restart between delivery and the
// agent's reply still routes the reply back to the original chat.

const (
	imOriginSourceRefPrefix = "im:origin:"
	imOriginQueueRefPrefix  = "im:queue:"
)

func encodeIMOriginRef(o BotIMOrigin) (string, error) {
	// Keep the ref safely under maxBotAssetSourceRefLen (512) by trimming the
	// purely cosmetic sender name first.
	if utf8.RuneCountInString(o.SenderName) > 64 {
		o.SenderName = string([]rune(o.SenderName)[:64])
	}
	b, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	ref := imOriginSourceRefPrefix + base64.RawURLEncoding.EncodeToString(b)
	if len(ref) > maxBotAssetSourceRefLen {
		o.SenderName, o.SourceRef = "", ""
		b, err = json.Marshal(o)
		if err != nil {
			return "", err
		}
		ref = imOriginSourceRefPrefix + base64.RawURLEncoding.EncodeToString(b)
	}
	if len(ref) > maxBotAssetSourceRefLen {
		return "", fmt.Errorf("im origin ref too long (%d)", len(ref))
	}
	return ref, nil
}

func decodeIMOriginRef(ref string) (BotIMOrigin, bool) {
	if !strings.HasPrefix(ref, imOriginSourceRefPrefix) {
		return BotIMOrigin{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ref, imOriginSourceRefPrefix))
	if err != nil {
		return BotIMOrigin{}, false
	}
	var o BotIMOrigin
	if err := json.Unmarshal(raw, &o); err != nil || !o.HasTarget() {
		return BotIMOrigin{}, false
	}
	o.ReplyPolicy = NormalizeBotReplyPolicy(o.ReplyPolicy)
	return o, true
}

// compactIMOrigin shrinks a queued origin's JSON keys so a multi-origin FIFO
// usually still fits in the bounded provenance ref.
type compactIMOrigin struct {
	ChannelID         int64  `json:"c"`
	ChannelType       string `json:"t,omitempty"`
	ChatID            string `json:"h"`
	ThreadID          string `json:"r,omitempty"`
	ExternalMessageID string `json:"m,omitempty"`
	BindingID         int64  `json:"b,omitempty"`
	SenderID          string `json:"s,omitempty"`
	SenderName        string `json:"n,omitempty"`
	ReplyPolicy       string `json:"p,omitempty"`
	EventID           string `json:"e,omitempty"`
	SourceRef         string `json:"f,omitempty"`
	Delegated         bool   `json:"d,omitempty"`
	MainWorkspaceID   int64  `json:"w,omitempty"`
}

func compactIMOrigins(origins []BotIMOrigin) []compactIMOrigin {
	out := make([]compactIMOrigin, len(origins))
	for i, o := range origins {
		out[i] = compactIMOrigin{
			ChannelID: o.ChannelID, ChannelType: o.ChannelType, ChatID: o.ChatID,
			ThreadID: o.ThreadID, ExternalMessageID: o.ExternalMessageID,
			BindingID: o.BindingID, SenderID: o.SenderID, SenderName: o.SenderName,
			ReplyPolicy: o.ReplyPolicy, EventID: o.EventID, SourceRef: o.SourceRef,
			Delegated: o.Delegated, MainWorkspaceID: o.MainWorkspaceID,
		}
	}
	return out
}

func expandIMOrigins(list []compactIMOrigin) []BotIMOrigin {
	out := make([]BotIMOrigin, 0, len(list))
	for _, c := range list {
		o := BotIMOrigin{
			ChannelID: c.ChannelID, ChannelType: c.ChannelType, ChatID: c.ChatID,
			ThreadID: c.ThreadID, ExternalMessageID: c.ExternalMessageID,
			BindingID: c.BindingID, SenderID: c.SenderID, SenderName: c.SenderName,
			ReplyPolicy: NormalizeBotReplyPolicy(c.ReplyPolicy), EventID: c.EventID,
			SourceRef: c.SourceRef, Delegated: c.Delegated, MainWorkspaceID: c.MainWorkspaceID,
		}
		if o.HasTarget() {
			out = append(out, o)
		}
	}
	return out
}

// encodeIMOriginQueueRef serializes a pending-origin FIFO for restart
// recovery. A single origin keeps the historical "im:origin:" shape; multiple
// origins use a compact "im:queue:" array and fall back to stripping cosmetic
// fields (then to the newest origin) so the provenance ref stays bounded.
func encodeIMOriginQueueRef(origins []BotIMOrigin) (string, error) {
	if len(origins) == 0 {
		return "", nil
	}
	if len(origins) == 1 {
		return encodeIMOriginRef(origins[0])
	}
	encodeList := func(list []BotIMOrigin) (string, error) {
		b, err := json.Marshal(compactIMOrigins(list))
		if err != nil {
			return "", err
		}
		return imOriginQueueRefPrefix + base64.RawURLEncoding.EncodeToString(b), nil
	}
	ref, err := encodeList(origins)
	if err != nil {
		return "", err
	}
	if len(ref) <= maxBotAssetSourceRefLen {
		return ref, nil
	}
	trimmed := make([]BotIMOrigin, len(origins))
	for i, o := range origins {
		o.SenderName, o.SourceRef = "", ""
		trimmed[i] = o
	}
	ref, err = encodeList(trimmed)
	if err != nil {
		return "", err
	}
	if len(ref) <= maxBotAssetSourceRefLen {
		return ref, nil
	}
	return encodeIMOriginRef(origins[len(origins)-1])
}

// decodeIMOriginQueueRef decodes either a single-origin or FIFO ref.
func decodeIMOriginQueueRef(ref string) []BotIMOrigin {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if strings.HasPrefix(ref, imOriginQueueRefPrefix) {
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ref, imOriginQueueRefPrefix))
		if err != nil {
			return nil
		}
		var list []compactIMOrigin
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil
		}
		return expandIMOrigins(list)
	}
	if o, ok := decodeIMOriginRef(ref); ok {
		return []BotIMOrigin{o}
	}
	return nil
}

func (s *IMBotService) persistPendingMainOriginQueue(ctx context.Context, wsID int64, origins []BotIMOrigin) {
	if s == nil || s.db == nil || wsID <= 0 || len(origins) == 0 {
		return
	}
	ref, err := encodeIMOriginQueueRef(origins)
	if err != nil {
		slog.Warn("imbot: encode main origin failed", "workspace", wsID, "error", err)
		return
	}
	if rerr := recordBotWorkspaceProvenance(ctx, s.db, wsID, BotAssetSourceExternalIM, ref); rerr != nil {
		slog.Warn("imbot: persist main origin failed", "workspace", wsID, "error", rerr)
	}
}

// clearPendingMainOrigin rewrites the provenance ref to a plain (non-pending)
// IM ref, keeping the workspace marked as externally sourced while ensuring a
// later WebUI-initiated turn does not route its reply to a stale IM chat.
func (s *IMBotService) clearPendingMainOrigin(ctx context.Context, wsID int64, origin BotIMOrigin) {
	if s == nil || s.db == nil || wsID <= 0 {
		return
	}
	plain := strings.TrimSpace(origin.SourceRef)
	if plain == "" {
		plain = fmt.Sprintf("im:%d:%s", origin.ChannelID, origin.ChatID)
	}
	if rerr := recordBotWorkspaceProvenance(ctx, s.db, wsID, BotAssetSourceExternalIM, plain); rerr != nil {
		slog.Warn("imbot: clear main origin failed", "workspace", wsID, "error", rerr)
	}
}

func (s *IMBotService) loadPendingMainOrigin(ctx context.Context, wsID int64) (BotIMOrigin, bool) {
	if s == nil || s.db == nil || wsID <= 0 {
		return BotIMOrigin{}, false
	}
	return loadPendingIMOrigin(ctx, s.db, wsID)
}

// loadPendingIMOrigin loads a persisted pending origin from a workspace's
// provenance row. Shared by the Bot main-conversation delivery path and task
// creation (a task created from an IM-triggered main conversation inherits the
// origin).
func loadPendingIMOrigin(ctx context.Context, db *store.DB, wsID int64) (BotIMOrigin, bool) {
	queue := loadPendingIMOriginQueue(ctx, db, wsID)
	if len(queue) == 0 {
		return BotIMOrigin{}, false
	}
	return queue[0], true
}

// loadPendingIMOriginQueue returns the persisted pending-origin FIFO for a
// workspace (oldest first).
func loadPendingIMOriginQueue(ctx context.Context, db *store.DB, wsID int64) []BotIMOrigin {
	if db == nil || wsID <= 0 {
		return nil
	}
	_, ref, found, err := getBotWorkspaceProvenance(ctx, db, wsID)
	if err != nil || !found {
		return nil
	}
	return decodeIMOriginQueueRef(ref)
}

// parseWorkspaceSourceRef extracts the workspace id from a "workspace:<id>"
// task SourceRef.
func parseWorkspaceSourceRef(ref string) (int64, bool) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "workspace:") {
		return 0, false
	}
	var id int64
	if _, err := fmt.Sscanf(strings.TrimPrefix(ref, "workspace:"), "%d", &id); err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// pushMainOrigin records a new pending origin for the Bot's main workspace.
// The FIFO preserves delivery order across multiple chats/messages; after a
// restart it is recovered from the persisted provenance ref before appending
// so a new message/feedback never overwrites an older pending origin.
func (s *IMBotService) pushMainOrigin(ctx context.Context, wsID int64, origin BotIMOrigin) {
	if s == nil || wsID <= 0 || !origin.HasTarget() {
		return
	}
	s.originMu.Lock()
	defer s.originMu.Unlock()
	if s.originQueues == nil {
		s.originQueues = map[int64][]BotIMOrigin{}
	}
	if _, ok := s.originQueues[wsID]; !ok {
		if persisted := loadPendingIMOriginQueue(ctx, s.db, wsID); len(persisted) > 0 {
			s.originQueues[wsID] = persisted
		}
	}
	s.originQueues[wsID] = append(s.originQueues[wsID], origin)
	s.persistPendingMainOriginQueue(ctx, wsID, s.originQueues[wsID])
}

// popPendingMainOrigin returns the oldest pending origin for a workspace.
// consume=true removes it (a turn ended); false peeks (mid-turn interaction
// cards like permission/ask_user still belong to the same origin).
func (s *IMBotService) popPendingMainOrigin(ctx context.Context, wsID int64, consume bool) (BotIMOrigin, bool) {
	if s == nil || wsID <= 0 {
		return BotIMOrigin{}, false
	}
	s.originMu.Lock()
	defer s.originMu.Unlock()
	if s.originQueues == nil {
		s.originQueues = map[int64][]BotIMOrigin{}
	}
	q, ok := s.originQueues[wsID]
	if !ok {
		q = loadPendingIMOriginQueue(ctx, s.db, wsID)
		if len(q) > 0 {
			s.originQueues[wsID] = q
		}
	}
	if len(q) == 0 {
		return BotIMOrigin{}, false
	}
	origin := q[0]
	if consume {
		q = q[1:]
		if len(q) == 0 {
			delete(s.originQueues, wsID)
			s.clearPendingMainOrigin(ctx, wsID, origin)
		} else {
			s.originQueues[wsID] = q
			s.persistPendingMainOriginQueue(ctx, wsID, q)
		}
	}
	return origin, true
}

// removePendingMainOriginEntry rolls back one just-pushed origin (used when
// feedback delivery to the main workspace fails) without disturbing older or
// newer pending origins.
func (s *IMBotService) removePendingMainOriginEntry(ctx context.Context, wsID int64, origin BotIMOrigin) {
	if s == nil || wsID <= 0 {
		return
	}
	s.originMu.Lock()
	defer s.originMu.Unlock()
	q := s.originQueues[wsID]
	for i := len(q) - 1; i >= 0; i-- {
		if q[i].ChannelID == origin.ChannelID && q[i].ChatID == origin.ChatID &&
			q[i].ThreadID == origin.ThreadID && q[i].BindingID == origin.BindingID &&
			q[i].ExternalMessageID == origin.ExternalMessageID && q[i].EventID == origin.EventID {
			q = append(q[:i], q[i+1:]...)
			if len(q) == 0 {
				delete(s.originQueues, wsID)
				s.clearPendingMainOrigin(ctx, wsID, origin)
			} else {
				s.originQueues[wsID] = q
				s.persistPendingMainOriginQueue(ctx, wsID, q)
			}
			return
		}
	}
}

// resolveOriginTarget re-verifies that an origin still maps to an enabled
// binding of the same Bot/Owner and an active channel owned by that Owner.
// It fails closed on any mismatch so a forged or stale origin can never send
// to another Owner/Bot's binding.
func (s *IMBotService) resolveOriginTarget(ctx context.Context, owner OwnerRef, bot store.Bot, origin BotIMOrigin) (store.BotChatBinding, store.ImBotChannel, error) {
	if !origin.HasTarget() {
		return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingInvalidTarget
	}
	ch, err := s.q.GetIMBotChannel(ctx, origin.ChannelID)
	if err != nil {
		return store.BotChatBinding{}, store.ImBotChannel{}, err
	}
	if ch.OwnerType != owner.Type || ch.OwnerID != owner.ID || ch.Status != "active" {
		return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingUnauthorized
	}
	var binding store.BotChatBinding
	if origin.BindingID > 0 {
		if s.bots == nil {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingNoTarget
		}
		b, berr := s.bots.GetBotChatBinding(ctx, owner, bot.ID, origin.BindingID)
		if berr != nil {
			return store.BotChatBinding{}, store.ImBotChannel{}, berr
		}
		if b.Enabled == 0 {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingNoTarget
		}
		if b.ChannelID != ch.ID {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingUnauthorized
		}
		if b.ExternalChatID != "" && b.ExternalChatID != origin.ChatID {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingUnauthorized
		}
		if b.ExternalThreadID != "" && origin.ThreadID != "" && b.ExternalThreadID != origin.ThreadID {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingUnauthorized
		}
		binding = b
	} else if s.bots != nil {
		// Older metadata without binding_id: still require an enabled binding of
		// THIS Bot matching the channel/chat (and thread) before sending.
		bindings, berr := s.bots.ListBotChatBindings(ctx, owner, bot.ID)
		if berr != nil {
			return store.BotChatBinding{}, store.ImBotChannel{}, berr
		}
		matched := false
		for _, b := range bindings {
			if b.Enabled == 0 || b.ChannelID != ch.ID {
				continue
			}
			if b.ExternalChatID != "" && b.ExternalChatID != origin.ChatID {
				continue
			}
			if b.ExternalThreadID != "" && origin.ThreadID != "" && b.ExternalThreadID != origin.ThreadID {
				continue
			}
			binding = b
			matched = true
			break
		}
		if !matched {
			return store.BotChatBinding{}, store.ImBotChannel{}, ErrBotChatBindingUnauthorized
		}
	}
	return binding, ch, nil
}

// --- redaction / sanitization -----------------------------------------------

// sanitizeOutboundText removes credential-shaped substrings before text leaves
// the server over IM. It reuses the Bot memory secret patterns (private keys,
// API keys, bearer headers, password assignments, ...) and replaces each match
// with a visible redaction marker so a clipped reply still tells the reader
// something was removed.
func sanitizeOutboundText(s string) string {
	if s == "" {
		return s
	}
	out := s
	for _, re := range botMemorySecretPatterns {
		out = re.ReplaceAllString(out, "[已脱敏]")
	}
	return out
}

// --- task outcome helpers ---------------------------------------------------

type botTaskOutcomeNotifier interface {
	NotifyBotTaskOutcome(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask, eventKind, content, turnRef string)
}

func shortContentHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// eventTurnRef builds a stable idempotency discriminator for one agent turn
// event. Real events carry Ts (unix ms); tests and synthetic events may not, so
// content hash is always mixed in.
func eventTurnRef(ev event.OutputEvent) string {
	return fmt.Sprintf("%d:%s:%s", ev.Ts, ev.MessageId, shortContentHash(ev.Content))
}

func botTaskResultPhase(eventKind string) string {
	switch eventKind {
	case "result_done", BotTaskStatusDone:
		return "done"
	case "result_failed", BotTaskStatusFailed:
		return "failed"
	}
	return ""
}

// RestoreTaskMainOrigin re-queues a task's IM origin on the main conversation
// workspace (deduped by target) so a main-conversation turn triggered by a
// task progress/question/answer can route its reply back to the original IM
// chat. Never sends to IM directly; the main conversation remains the sole IM
// speaker (#46).
func (s *IMBotService) RestoreTaskMainOrigin(ctx context.Context, owner OwnerRef, bot store.Bot, task store.BotTask) {
	if s == nil || s.bots == nil || s.q == nil {
		return
	}
	if bot.OwnerType != task.OwnerType || bot.OwnerID != task.OwnerID {
		return
	}
	origin, ok := taskIMOrigin(task)
	if !ok || !origin.HasTarget() {
		return
	}
	if s.resolveTaskReplyPolicy(ctx, owner, bot, task, origin) == BotReplyPolicyNone {
		return
	}
	mainWSID := origin.MainWorkspaceID
	if bot.MainWorkspaceID.Valid {
		if mainWSID == 0 {
			mainWSID = bot.MainWorkspaceID.Int64
		}
		if mainWSID != bot.MainWorkspaceID.Int64 {
			return
		}
	}
	if mainWSID <= 0 {
		return
	}
	ws, err := s.q.GetWorkspace(ctx, mainWSID)
	if err != nil || ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return
	}
	s.originMu.Lock()
	if s.originQueues == nil {
		s.originQueues = map[int64][]BotIMOrigin{}
	}
	q, ok := s.originQueues[mainWSID]
	if !ok {
		q = loadPendingIMOriginQueue(ctx, s.db, mainWSID)
		if len(q) > 0 {
			s.originQueues[mainWSID] = q
		}
	}
	for _, existing := range q {
		if existing.targetKey() == origin.targetKey() {
			s.originMu.Unlock()
			return
		}
	}
	s.originMu.Unlock()
	s.pushMainOrigin(ctx, mainWSID, origin)
}
