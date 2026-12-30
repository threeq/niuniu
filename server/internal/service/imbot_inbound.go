package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// HandleInbound is the channel-agnostic inbound entry point (W2). Both the
// ConnectorManager's stream long connection and the optional public webhook feed
// the same normalized imbot.InboundEvent here. Routing is Bot-first: bindings
// (main/task/observe/notify) are resolved first, unknown chats queue a pending
// Bot chat request, and the retired project-level im_bot_chats path no longer
// exists (task #44).
//
// It never returns an error (it is a fire-and-forget handler invoked from the
// connector goroutine); failures are logged.
func (s *IMBotService) HandleInbound(ctx context.Context, ev imbot.InboundEvent) {
	channel, err := s.q.GetIMBotChannel(ctx, ev.ChannelID)
	if err != nil {
		return // channel deleted mid-flight
	}
	if channel.Status != "active" {
		return
	}

	slog.Info("imbot: inbound event", "channel_type", channel.ChannelType, "chat", ev.ChatExtID, "kind", ev.Kind, "text", truncInbound(ev.Text))

	// Idempotency: platforms redeliver events; process each id once per channel.
	if ev.EventID != "" {
		if _, err := s.q.GetIMBotInboxEvent(ctx, store.GetIMBotInboxEventParams{ChannelID: ev.ChannelID, EventExtID: ev.EventID}); err == nil {
			return // already handled
		}
		if err := s.q.CreateIMBotInboxEvent(ctx, store.CreateIMBotInboxEventParams{ChannelID: ev.ChannelID, EventExtID: ev.EventID}); err != nil {
			slog.Warn("imbot: inbox insert failed", "channel", ev.ChannelID, "event", ev.EventID, "error", err)
		}
	}

	// Bot-authored messages never trigger any Bot (loop prevention).
	if isBotAuthoredEvent(ev) {
		slog.Info("imbot: ignored bot-authored event", "channel_id", channel.ID, "chat", ev.ChatExtID, "actor", ev.ActorExtID)
		return
	}

	if s.bots == nil {
		slog.Warn("imbot: bot service not wired; dropping inbound event", "channel_id", channel.ID, "chat", ev.ChatExtID)
		return
	}
	// Bot-first routing: bindings → pending chat request; never fall back to
	// legacy project-level chats.
	s.routeBotFirstInbound(ctx, channel, ev)
}

// deliverToWorkspace hands text (and any inbound attachments) to a workspace's
// agent session — the server-side equivalent of the WebUI client send. Inbound
// images/files are downloaded and written into the workspace's `.attachments/`
// dir, then referenced both in the content (`[附件: ...]` suffix, matching the
// WebUI send format) and in the attachments JSON the deliverer forwards. It is a
// no-op when no deliverer is wired (tests) or the workspace has vanished.
//
// It returns an error when the message could not be handed to the workspace's
// agent. Callers on the accept path must propagate it: silence here is what
// makes the queue show "accepted" for a task that never started.
func (s *IMBotService) deliverToWorkspace(ctx context.Context, channel store.ImBotChannel, ev imbot.InboundEvent, wsID int64, text string) error {
	if s.deliverer == nil {
		return errors.New("imbot: no deliverer wired")
	}
	ws, err := s.q.GetWorkspace(ctx, wsID)
	if err != nil {
		return fmt.Errorf("imbot: load workspace %d: %w", wsID, err)
	}
	content, attachJSON := text, ""
	if len(ev.Attachments) > 0 {
		if saved := s.materializeAttachments(ctx, channel, ev, ws.Path); len(saved) > 0 {
			paths := make([]string, len(saved))
			for i, a := range saved {
				paths[i] = a.Path
			}
			content = strings.TrimSpace(text + "\n\n[附件: " + strings.Join(paths, ", ") + "]")
			if b, merr := json.Marshal(saved); merr == nil {
				attachJSON = string(b)
			}
		}
	}
	if _, _, derr := s.deliverer.Deliver(ctx, wsID, ws.Path, content, attachJSON); derr != nil {
		slog.Warn("imbot: deliver failed", "workspace", wsID, "error", derr)
		return fmt.Errorf("imbot: deliver to workspace %d: %w", wsID, derr)
	}
	if rerr := recordBotWorkspaceProvenance(ctx, s.db, wsID, BotAssetSourceExternalIM, botBindingSourceRef(channel.ID, ev)); rerr != nil {
		slog.Warn("imbot: record workspace provenance failed", "workspace", wsID, "error", rerr)
	}
	MarkWorkspaceInputSource(wsID, WorkspaceInputSourceExternalIM)
	return nil
}

// pendingReaction is a "processing" marker placed on an inbound IM message,
// held until the workspace's agent finishes its turn so it can be removed.
type pendingReaction struct {
	channelID    int64
	messageExtID string
	reactionID   string
}

// reactProcessing best-effort marks an inbound message as "processing" so the
// user sees the bot picked it up, and records the marker under wsID so
// clearProcessingReactions can remove it when the agent turn ends. It is a
// no-op when the platform message id is unknown, the adapter cannot react, or
// the credential cannot be decrypted; a live reaction failure is logged only —
// it must never block routing/delivery.
func (s *IMBotService) reactProcessing(ctx context.Context, channel store.ImBotChannel, ev imbot.InboundEvent, wsID int64) {
	if ev.MessageExtID == "" || wsID == 0 {
		return
	}
	adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]
	if !ok {
		return
	}
	reactor, ok := adapter.(imbot.MessageReactor)
	if !ok {
		return
	}
	cred, err := s.decryptCred(channel.ChannelType, channel.CredentialEnc)
	if err != nil {
		slog.Warn("imbot: mark-processing credential decrypt failed", "channel", channel.ID, "error", err)
		return
	}
	reactionID, err := reactor.React(ctx, cred, ev.MessageExtID, imbot.ReactionProcessing)
	if err != nil {
		slog.Warn("imbot: mark-processing reaction failed", "channel", channel.ID, "workspace", wsID, "error", err)
		return
	}
	if reactionID != "" {
		s.recordProcessingReaction(wsID, pendingReaction{
			channelID: channel.ID, messageExtID: ev.MessageExtID, reactionID: reactionID,
		})
	}
}

// recordProcessingReaction remembers a placed marker under its workspace so
// clearProcessingReactions can remove it on agent_done/agent_failed.
func (s *IMBotService) recordProcessingReaction(wsID int64, pr pendingReaction) {
	s.procMu.Lock()
	defer s.procMu.Unlock()
	if s.procReactions == nil {
		s.procReactions = map[int64][]pendingReaction{}
	}
	s.procReactions[wsID] = append(s.procReactions[wsID], pr)
}

// ClearProcessingReactions removes every "processing" marker recorded for a
// workspace. Best-effort and idempotent: markers placed in a previous process
// run are not in memory and are simply left in place.
func (s *IMBotService) ClearProcessingReactions(ctx context.Context, wsID int64) {
	if s == nil {
		return
	}
	s.clearProcessingReactions(ctx, wsID)
}

// clearProcessingReactions removes every "processing" marker recorded for a
// workspace — called when the workspace's agent finishes a turn, so the status
// marker disappears once the message is processed. Adapter/removal failures are
// logged only; the marker map is cleared before calling out so repeated clears
// never panic or re-fire.
func (s *IMBotService) clearProcessingReactions(ctx context.Context, wsID int64) {
	s.procMu.Lock()
	prs := s.procReactions[wsID]
	delete(s.procReactions, wsID)
	s.procMu.Unlock()
	for _, pr := range prs {
		channel, err := s.q.GetIMBotChannel(ctx, pr.channelID)
		if err != nil {
			continue
		}
		adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]
		if !ok {
			continue
		}
		reactor, ok := adapter.(imbot.MessageReactor)
		if !ok {
			continue
		}
		cred, derr := s.decryptCred(channel.ChannelType, channel.CredentialEnc)
		if derr != nil {
			slog.Warn("imbot: clear-processing credential decrypt failed", "channel", channel.ID, "workspace", wsID, "error", derr)
			continue
		}
		if err := reactor.RemoveReaction(ctx, cred, pr.messageExtID, pr.reactionID); err != nil {
			slog.Warn("imbot: clear-processing reaction failed", "workspace", wsID, "channel", pr.channelID, "error", err)
		}
	}
}

// savedAttachment is one materialized inbound file, in the exact JSON shape the
// agentproxy deliverer + WebUI expect (`{path,type,name,mimeType,size}` with a
// workspace-relative path).
type savedAttachment struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// materializeAttachments downloads each inbound attachment via the adapter's
// resource fetcher and writes it under `<wsPath>/.attachments/`, returning the
// records to hand to the deliverer. Best-effort: an adapter with no fetcher, a
// download error, or a write error simply drops that file (logged) rather than
// failing the whole message.
func (s *IMBotService) materializeAttachments(ctx context.Context, channel store.ImBotChannel, ev imbot.InboundEvent, wsPath string) []savedAttachment {
	adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]
	if !ok {
		return nil
	}
	fetcher, ok := adapter.(imbot.MessageResourceFetcher)
	if !ok {
		return nil
	}
	cred, err := s.decryptCred(channel.ChannelType, channel.CredentialEnc)
	if err != nil {
		return nil
	}
	dir := filepath.Join(wsPath, ".attachments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Warn("imbot: mkdir attachments failed", "workspace", wsPath, "error", err)
		return nil
	}
	var out []savedAttachment
	for i, att := range ev.Attachments {
		data, ferr := fetcher.FetchResource(ctx, cred, ev.MessageExtID, att)
		if ferr != nil {
			slog.Warn("imbot: fetch attachment failed", "channel", channel.ID, "kind", att.Kind, "error", ferr)
			continue
		}
		name, mimeType := attachmentFileName(att, data, ev.MessageExtID, i)
		dest := filepath.Join(dir, name)
		if werr := os.WriteFile(dest, data, 0o644); werr != nil {
			slog.Warn("imbot: write attachment failed", "path", dest, "error", werr)
			continue
		}
		out = append(out, savedAttachment{
			Path: ".attachments/" + name, Type: att.Kind, Name: name,
			MimeType: mimeType, Size: int64(len(data)),
		})
	}
	return out
}

// attachmentPlaceholder synthesizes caption text for an attachment-only message
// so routing/classification and the agent have a hook. E.g. "[图片]" or
// "[文件: report.pdf]".
func attachmentPlaceholder(atts []imbot.InboundAttachment) string {
	parts := make([]string, 0, len(atts))
	for _, a := range atts {
		label := map[string]string{"image": "图片", "audio": "语音", "video": "视频"}[a.Kind]
		if label == "" {
			label = "文件"
		}
		if strings.TrimSpace(a.Name) != "" {
			parts = append(parts, "["+label+": "+a.Name+"]")
		} else {
			parts = append(parts, "["+label+"]")
		}
	}
	return strings.Join(parts, " ")
}

// attachmentFileName picks a collision-resistant, path-safe filename for a
// downloaded attachment plus its MIME type. It prefers the platform-provided
// name (sanitized, prefixed with a per-message id so two messages' same-named
// files never clash), and otherwise synthesizes one from the sniffed content
// type / kind.
func attachmentFileName(att imbot.InboundAttachment, data []byte, msgID string, idx int) (name, mimeType string) {
	prefix := sanitizeIDPart(msgID) + "_" + strconv.Itoa(idx)
	base := filepath.Base(strings.TrimSpace(att.Name))
	if base != "" && base != "." && base != ".." && !strings.ContainsAny(att.Name, `/\`) {
		mt := mime.TypeByExtension(filepath.Ext(base))
		if mt == "" {
			mt = http.DetectContentType(data)
		}
		return prefix + "-" + base, mt
	}
	mt := http.DetectContentType(data)
	ext := extForContentType(mt)
	if ext == "" {
		ext = map[string]string{"image": ".png", "audio": ".ogg", "video": ".mp4"}[att.Kind]
	}
	kind := att.Kind
	if kind == "" {
		kind = "file"
	}
	return kind + "-" + prefix + ext, mt
}

// sanitizeIDPart reduces a platform message id to a short filesystem-safe token.
func sanitizeIDPart(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > 12 {
		s = s[len(s)-12:]
	}
	if s == "" {
		s = "msg"
	}
	return s
}

// extForContentType maps a sniffed MIME type to a file extension for the common
// media kinds Feishu delivers; "" when unknown (caller falls back by kind).
func extForContentType(mt string) string {
	switch {
	case strings.HasPrefix(mt, "image/png"):
		return ".png"
	case strings.HasPrefix(mt, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(mt, "image/gif"):
		return ".gif"
	case strings.HasPrefix(mt, "image/webp"):
		return ".webp"
	case strings.HasPrefix(mt, "application/pdf"):
		return ".pdf"
	}
	return ""
}

// HandleWebhook is the optional public-webhook inbound entry (design §5.2): the
// equivalent of a stream frame, arriving over HTTP for publicly-deployed
// channels. It first answers the platform URL-verification challenge, then
// normalizes the body into an InboundEvent (via the adapter's VerifyWebhook) and
// runs the exact same HandleInbound pipeline. echo/isChallenge signal a
// challenge response the handler must echo back verbatim.
//
// Callers are authenticated by the adapter's platform-native signature check in
// VerifyWebhook (Lark Verification Token / Telegram secret_token / WeCom
// msg_signature), using the per-channel secret injected below; a failure maps to
// ErrWebhookUnauthorized (401). The pairing-approval gate (unknown chats only
// create a pending record, never execute) is a second, independent boundary —
// not a substitute for authentication, since it does not protect already-active
// chats or forged permission-approval callbacks.
func (s *IMBotService) HandleWebhook(ctx context.Context, channelID int64, r *http.Request) (echo []byte, isChallenge bool, err error) {
	channel, err := s.q.GetIMBotChannel(ctx, channelID)
	if err != nil {
		return nil, false, ErrIMBotNotFound
	}
	// The public webhook entry serves webhook-mode channels only: a stream
	// channel must never be drivable by an unauthenticated public POST.
	if channel.ConnectionMode != "webhook" {
		return nil, false, ErrIMBotNotFound
	}
	adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]
	if !ok {
		return nil, false, ErrIMBotNotFound
	}
	cred, derr := s.decryptCred(channel.ChannelType, channel.CredentialEnc)
	if derr != nil {
		return nil, false, derr
	}
	// Expose the per-channel webhook secret to the adapter so it can run the
	// platform-native signature check (design §8). It lives in its own column,
	// not the credential blob, so it is injected here at the boundary.
	if cred.Config == nil {
		cred.Config = map[string]any{}
	}
	cred.Config["webhook_secret"] = channel.WebhookSecret

	// URL-verification challenge: WeCom must decrypt echostr with the credential
	// (CredChallenger); Lark answers from the request body alone (Challenge).
	if cc, ok := adapter.(imbot.CredChallenger); ok {
		if body, isCh := cc.ChallengeWithCred(r, cred); isCh {
			return body, true, nil
		}
	} else if body, isCh := adapter.Challenge(r); isCh {
		return body, true, nil
	}

	ev, verr := adapter.VerifyWebhook(r, cred)
	if verr != nil {
		if errors.Is(verr, imbot.ErrWebhookUnauthorized) {
			return nil, false, ErrWebhookUnauthorized
		}
		return nil, false, verr
	}
	ev.ChannelID = channelID
	if s.eventBus != nil {
		sourceRef := fmt.Sprintf("webhook:%d:%s", channelID, ev.EventID)
		if ev.EventID == "" {
			sourceRef = fmt.Sprintf("webhook:%d:%d", channelID, time.Now().UnixNano())
		}
		s.eventBus.Publish(event.NewAutomationEvent(event.EventWebhookReceived, &event.AutomationEventData{
			OwnerType: channel.OwnerType,
			OwnerID:   channel.OwnerID,
			SourceRef: sourceRef,
			Payload: map[string]any{
				"channel_id":   channel.ID,
				"channel_type": channel.ChannelType,
			},
		}))
	}
	s.HandleInbound(ctx, ev)
	return nil, false, nil
}

// imAlwaysMatcher derives the allowlist matcher for an IM "始终允许" tap. A
// non-high-risk tool gets an 'any' matcher (always-allow the whole tool); a
// high-risk tool (Bash/Edit/Write/WebFetch) refuses 'any', so it is pinned to the
// exact command/path/url the request carries. Returns nil when that field is
// absent, so the caller degrades the tap to allow-once instead of erroring.
func imAlwaysMatcher(req store.AgentPermissionRequest) *Matcher {
	if !IsHighRiskTool(req.ToolName) {
		return &Matcher{Kind: "any"}
	}
	input := map[string]any{}
	_ = json.Unmarshal([]byte(req.ToolInput), &input)
	field := strings.TrimSpace(extractMatcherField(req.ToolName, input))
	if field == "" {
		return nil
	}
	return &Matcher{Kind: "exact", Value: field}
}

// askUserOption parses the stored questions JSON of an ask_user request and
// returns the (question text, chosen option label) for the single-question card
// the IM renders. ok is false when the JSON is unusable, carries more than one
// question, or the index is out of range.
func askUserOption(questionsJSON string, optIdx int) (question, label string, ok bool) {
	var qs []struct {
		Question string `json:"question"`
		Options  []struct {
			Label string `json:"label"`
		} `json:"options"`
	}
	if err := json.Unmarshal([]byte(questionsJSON), &qs); err != nil || len(qs) != 1 {
		return "", "", false
	}
	if optIdx >= len(qs[0].Options) {
		return "", "", false
	}
	return qs[0].Question, qs[0].Options[optIdx].Label, true
}

// oneLine collapses all runs of whitespace (including newlines) in s to single
// spaces, so a value stays on one markdown line — a stray newline would otherwise
// break the enclosing "- " list item / bold span.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clipDetail flattens s to one line (oneLine) and clips it to at most max runes,
// adding an ellipsis when clipped. Empty in, empty out.
func clipDetail(s string, max int) string {
	s = oneLine(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// projectOwner resolves the (owner_type, owner_id) of the channel's bound project
// — the isolation boundary for created issues/workspaces.
func (s *IMBotService) projectOwner(ctx context.Context, projectID int64) (OwnerRef, bool) {
	p, err := s.q.GetProject(ctx, projectID)
	if err != nil {
		return OwnerRef{}, false
	}
	return OwnerRef{Type: p.OwnerType, ID: p.OwnerID}, true
}

// pushText is a best-effort outbound reply over the channel's adapter, honoring
// the originating thread so replies stay in-thread.
func (s *IMBotService) pushText(ctx context.Context, channel store.ImBotChannel, chatExtID, threadExtID, text string) {
	adapter, ok := s.adapters[imbot.ChannelType(channel.ChannelType)]
	if !ok {
		return
	}
	cred, err := s.decryptCred(channel.ChannelType, channel.CredentialEnc)
	if err != nil {
		return
	}
	if err := adapter.Push(ctx, cred, imbot.OutboundMessage{ChatExtID: chatExtID, ThreadExtID: threadExtID, Text: text}); err != nil {
		slog.Warn("imbot: reply push failed", "channel", channel.ID, "error", err)
		return
	}
	s.recordBotOutboundFingerprint(channel.ID, chatExtID, threadExtID, text)
}

// truncInbound returns the first 60 runes of s (with an ellipsis if clipped) so
// an inbound message can be logged for diagnostics without dumping a huge reply.
func truncInbound(s string) string {
	r := []rune(s)
	if len(r) <= 60 {
		return s
	}
	return string(r[:60]) + "…"
}
