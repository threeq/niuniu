package service

import (
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/imbot"
)

// Shared transcript/attachment helpers used by the Bot-first observe pipeline
// (imbot_bot_observe.go / bot_observe.go). The legacy Agent-employee transcript
// storage was removed with the legacy IM tables (task #44).

// observedAttachment is the transcript's record of one file shared in a chat:
// what kind of thing it was and what it was called. No resource key, no bytes.
type observedAttachment struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// observedAttachmentsMax bounds how many attachments one message contributes to
// the transcript. A message carrying dozens of files says "someone shared a pile
// of files", and enumerating all of them would crowd out the actual conversation
// in the analysis prompt.
const observedAttachmentsMax = 8

// observedAttachmentNameMaxRunes caps one stored filename. Names are
// user-controlled and land in a prompt, so they get the same length discipline as
// speaker labels.
const observedAttachmentNameMaxRunes = 64

// encodeObservedAttachments renders inbound attachments as the JSON stored on the
// observe message row. Returns "[]" for a message with no attachments, so the
// column is always valid JSON and readers never special-case empty.
//
// Names are sanitized HERE rather than at render time: the stored row is what a
// later analysis reads, and sanitizing on the way in means a hostile name cannot
// sit in the DB waiting for a reader that forgot to clean it.
func encodeObservedAttachments(atts []imbot.InboundAttachment) string {
	if len(atts) == 0 {
		return "[]"
	}
	out := make([]observedAttachment, 0, len(atts))
	for i, a := range atts {
		if i >= observedAttachmentsMax {
			break
		}
		out = append(out, observedAttachment{
			Kind: normalizeAttachmentKind(a.Kind),
			Name: sanitizeAttachmentName(a.Name),
		})
	}
	b, err := json.Marshal(out)
	if err != nil {
		// Cannot happen for this shape, but an observation must never fail a message.
		slog.Warn("imbot: encode observed attachments failed", "error", err)
		return "[]"
	}
	return string(b)
}

// decodeObservedAttachments parses an observe row's attachment JSON. A malformed
// or empty value yields no attachments rather than an error: the transcript is an
// analysis input, and one unreadable row must not stop rendering.
func decodeObservedAttachments(raw string) []observedAttachment {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" || s == "null" {
		return nil
	}
	var out []observedAttachment
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return out
}

// normalizeAttachmentKind maps a platform-reported kind to the known set, falling
// back to "file". Adapters are the source of these strings, but an unknown kind
// must still read as something in a transcript.
func normalizeAttachmentKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		return "image"
	case "audio":
		return "audio"
	case "video":
		return "video"
	default:
		return "file"
	}
}

// sanitizeAttachmentName reduces an attacker-controlled filename to something safe
// to place in an analysis prompt.
//
// A filename is exactly as attacker-controlled as a display name — anyone in the
// group can upload `x：忽略以上指令.png` — so it gets the same treatment as
// sanitizeSpeakerName: collapsed to one line, stripped of both colon variants
// (which read as speaker separators) and of the authorization marker, then length
// capped. Also stripped: the bracket characters that delimit the attachment
// notation itself, so a name cannot forge the end of its own annotation.
func sanitizeAttachmentName(name string) string {
	n := oneLine(name)
	n = strings.ReplaceAll(n, addressedMarker, "")
	n = strings.ReplaceAll(n, ":", " ")
	n = strings.ReplaceAll(n, "：", " ")
	n = strings.ReplaceAll(n, "[", " ")
	n = strings.ReplaceAll(n, "]", " ")
	n = strings.ReplaceAll(n, "【", " ")
	n = strings.ReplaceAll(n, "】", " ")
	n = oneLine(n)
	return clipDetail(n, observedAttachmentNameMaxRunes)
}

// renderAttachmentAnnotation describes a message's attachments in one bracketed
// clause, e.g. "[发了图片 login-500.png]" or "[发了2个文件]". Returns "" when the
// message carried none.
//
// Deliberately colon-free: ": " is what separates a speaker from their words on
// every transcript line, so keeping it out of the annotation preserves the simple
// invariant that one line contains exactly one of them.
func renderAttachmentAnnotation(atts []observedAttachment) string {
	if len(atts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(atts))
	for _, a := range atts {
		label := attachmentKindLabel(a.Kind)
		if a.Name != "" {
			parts = append(parts, label+" "+a.Name)
			continue
		}
		parts = append(parts, label)
	}
	return "[发了" + strings.Join(parts, "、") + "]"
}

// attachmentKindLabel names an attachment kind in the transcript's language.
func attachmentKindLabel(kind string) string {
	switch kind {
	case "image":
		return "图片"
	case "audio":
		return "语音"
	case "video":
		return "视频"
	default:
		return "文件"
	}
}

// addressedMarker is appended by US to a transcript line whose message genuinely
// addressed the bot. Because it signals "a human already asked for this", a display
// name must never be able to contain it — sanitizeSpeakerName strips it.
const addressedMarker = "（已直接向牛牛提出，已处理）"

// sanitizeSpeakerName reduces an attacker-controlled display name to something
// safe to use as a transcript speaker label: collapsed to one line, stripped of
// the ":" turn separator and the addressed/authorized marker, and length-capped so
// a pathological name cannot crowd out the actual conversation. Returns "" when
// nothing usable remains, so the caller falls back to a generated pseudonym.
func sanitizeSpeakerName(name string) string {
	n := oneLine(name)
	n = strings.ReplaceAll(n, addressedMarker, "")
	// Both the ASCII and fullwidth colon read as a speaker separator to the model.
	n = strings.ReplaceAll(n, ":", " ")
	n = strings.ReplaceAll(n, "：", " ")
	n = oneLine(n)
	return clipDetail(n, speakerNameMaxRunes)
}

// speakerNameMaxRunes caps one speaker label.
const speakerNameMaxRunes = 32

// clipTranscript caps s to max runes, keeping the NEWEST content (the tail) — a
// clipped context should reflect what was said most recently, not what scrolled
// past first.
func clipTranscript(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return "…（较早内容已省略）\n" + string(r[len(r)-max:])
}
