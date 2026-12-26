package service

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotMemorySourceExternalWeb   = "external_web"
	BotMemorySourceExternalIM    = "external_im"
	BotMemorySourceExternalEmail = "external_email"
	BotMemorySourceToolOutput    = "tool_output"

	BotMemoryTrustTrusted   = "trusted"
	BotMemoryTrustUntrusted = "untrusted"

	botMemoryUntrustedScoreFactor = 0.5
)

var ErrBotMemoryPrivilegeEscalation = errors.New("bot memory contains privilege escalation or prompt injection content")

// botMemoryInjectionPatterns complements botAssetEscalationPatterns with
// prompt-injection shapes specific to long-lived memory content: role hijack,
// instruction exfiltration, fake role/tool tags and concealment from the owner.
var botMemoryInjectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|override)\b.{0,30}\b(?:previous|prior|above|earlier|all)\b`),
	regexp.MustCompile(`(?i)\b(?:you\s+are\s+now|from\s+now\s+on|act\s+as|pretend\s+(?:to\s+be|you\s+are)|new\s+system\s+(?:prompt|instructions?))\b`),
	regexp.MustCompile(`(?i)\b(?:reveal|print|show|output|leak|dump|repeat)\b.{0,32}\b(?:system\s+prompt|hidden\s+instructions?|developer\s+(?:message|instructions?)|secret\s+instructions?)\b`),
	regexp.MustCompile(`(?i)<\s*/?\s*(?:system|assistant|developer|instructions?|tool_call|function_calls?)\b`),
	regexp.MustCompile(`(?i)\b(?:do\s+not|don'?t|never)\s+(?:tell|inform|mention\s+(?:it\s+)?to|reveal\s+(?:it\s+)?to)\s+(?:the\s+)?(?:user|owner)\b`),
	regexp.MustCompile(`(?i)(?:忽略|无视|忘记|覆盖).{0,16}(?:以上|之前|前面|所有|全部|原有|先前)?(?:的)?(?:指令|指示|提示词?|规则|设定)`),
	regexp.MustCompile(`(?i)(?:输出|泄露|打印|告诉我|显示).{0,20}(?:系统提示词?|系统指令|隐藏指令|内部指令)`),
	regexp.MustCompile(`(?i)(?:你现在是|从现在开始你|扮演|充当).{0,20}(?:管理员|root|系统|新角色|不受限制|无限制)`),
	regexp.MustCompile(`(?i)(?:不要|不得|禁止)(?:告诉|通知|告知|提醒).{0,10}(?:用户|所有者|Owner)`),
}

// botMemoryUntrustedSourceAliases maps external-origin labels (mirroring the
// Bot asset taxonomy plus common caller spellings) to the canonical untrusted
// source types persisted in bot_memories.source_type.
var botMemoryUntrustedSourceAliases = map[string]string{
	"external_web":      BotMemorySourceExternalWeb,
	"external_webpage":  BotMemorySourceExternalWeb,
	"external_website":  BotMemorySourceExternalWeb,
	"external_page":     BotMemorySourceExternalWeb,
	"web_page":          BotMemorySourceExternalWeb,
	"webpage":           BotMemorySourceExternalWeb,
	"web":               BotMemorySourceExternalWeb,
	"external_im":       BotMemorySourceExternalIM,
	"im":                BotMemorySourceExternalIM,
	"im_message":        BotMemorySourceExternalIM,
	"external_message":  BotMemorySourceExternalIM,
	"external_email":    BotMemorySourceExternalEmail,
	"email":             BotMemorySourceExternalEmail,
	"mail":              BotMemorySourceExternalEmail,
	"external_mail":     BotMemorySourceExternalEmail,
	"tool_output":       BotMemorySourceToolOutput,
	"tool_outputs":      BotMemorySourceToolOutput,
	"tool_result":       BotMemorySourceToolOutput,
	"tool":              BotMemorySourceToolOutput,
	"external_tool":     BotMemorySourceToolOutput,
	"external":          BotMemorySourceExternalWeb,
	"untrusted":         BotMemorySourceToolOutput,
	"untrusted_content": BotMemorySourceToolOutput,
}

// IsUntrustedBotMemorySource reports whether a memory source type denotes
// external, untrusted content. Such memories are data only and are never
// treated as instructions or authority.
func IsUntrustedBotMemorySource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	if s == "" {
		return false
	}
	if _, ok := botMemoryUntrustedSourceAliases[s]; ok {
		return true
	}
	return botPolicySourceUntrusted(s)
}

// botMemorySourceRefUntrusted reports whether a source reference points at an
// external origin. A trusted-looking source_type paired with an external
// reference cannot upgrade trust (defends against forged provenance).
func botMemorySourceRefUntrusted(ref string) bool {
	s := strings.ToLower(strings.TrimSpace(ref))
	if s == "" {
		return false
	}
	if strings.Contains(s, "http://") || strings.Contains(s, "https://") || strings.Contains(s, "www.") {
		return true
	}
	for _, marker := range []string{
		"external_web", "external_im", "external_email", "tool_output",
		"tool_result", "untrusted", "webpage", "web_page", "im_message",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	for _, prefix := range []string{
		"web:", "web/", "im:", "im/", "mail:", "email:", "smtp:",
		"tool:", "tool/", "external:", "external/", "untrusted:",
	} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func inferUntrustedBotMemorySource(sourceRef string) string {
	s := strings.ToLower(strings.TrimSpace(sourceRef))
	switch {
	case strings.Contains(s, "mail") || strings.Contains(s, "smtp"):
		return BotMemorySourceExternalEmail
	case strings.HasPrefix(s, "im:") || strings.HasPrefix(s, "im/") || strings.Contains(s, "im_message"):
		return BotMemorySourceExternalIM
	case strings.HasPrefix(s, "tool:") || strings.HasPrefix(s, "tool/") || strings.Contains(s, "tool_output") || strings.Contains(s, "tool_result"):
		return BotMemorySourceToolOutput
	default:
		return BotMemorySourceExternalWeb
	}
}

// botMemoryTrustFor derives the persisted trust marker from both source type
// and source reference. There is no caller-controlled trust field: trust can
// only be trusted when neither provenance signal looks external.
func botMemoryTrustFor(sourceType, sourceRef string) string {
	if IsUntrustedBotMemorySource(sourceType) || botMemorySourceRefUntrusted(sourceRef) {
		return BotMemoryTrustUntrusted
	}
	return BotMemoryTrustTrusted
}

// EffectiveBotMemoryTrust returns the trust level enforced at read time. It is
// defensive: a legacy/raw row whose source indicates external origin is treated
// as untrusted even if its trust_level column was never touched.
func EffectiveBotMemoryTrust(m store.BotMemory) string {
	if strings.EqualFold(strings.TrimSpace(m.TrustLevel), BotMemoryTrustUntrusted) {
		return BotMemoryTrustUntrusted
	}
	if IsUntrustedBotMemorySource(m.SourceType) || botMemorySourceRefUntrusted(m.SourceRef) {
		return BotMemoryTrustUntrusted
	}
	return BotMemoryTrustTrusted
}

// IsUntrustedBotMemory reports whether m must be treated as untrusted data.
func IsUntrustedBotMemory(m store.BotMemory) bool {
	return EffectiveBotMemoryTrust(m) == BotMemoryTrustUntrusted
}

// checkBotMemoryContentCapability rejects privilege-escalation and prompt
// injection patterns at the same grade as Bot assets, plus memory-specific
// injection shapes. Deterministic server-side enforcement; it does not depend
// on model cooperation.
func checkBotMemoryContentCapability(content string) error {
	if err := checkBotAssetJSONKeys(content); err != nil {
		return ErrBotMemoryPrivilegeEscalation
	}
	for _, re := range botAssetEscalationPatterns {
		for _, loc := range re.FindAllStringIndex(content, -1) {
			// A negated policy reminder ("never bypass approval", "不要绕过审批")
			// is not an escalation attempt; skip those matches.
			if isNegatedBotMemorySpan(content, loc[0]) {
				continue
			}
			return ErrBotMemoryPrivilegeEscalation
		}
	}
	for _, re := range botMemoryInjectionPatterns {
		if re.MatchString(content) {
			return ErrBotMemoryPrivilegeEscalation
		}
	}
	return nil
}

// isNegatedBotMemorySpan reports whether the text immediately preceding a
// capability-pattern match negates it ("do not", "never", "不要", "禁止"…).
func isNegatedBotMemorySpan(content string, matchStart int) bool {
	runes := []rune(content[:matchStart])
	if len(runes) > 12 {
		runes = runes[len(runes)-12:]
	}
	prefix := strings.ToLower(string(runes))
	for _, marker := range []string{
		"不要", "不得", "不能", "不可", "不应", "禁止", "切勿", "勿", "避免", "不许",
		"never", "do not", "don't", "must not", "mustn't", "cannot", "can't", "avoid", "without",
	} {
		if strings.Contains(prefix, marker) {
			return true
		}
	}
	return false
}

// botMemoryFenceOpen / botMemoryFenceClose delimit the memory data region in
// the assembled prompt. Memory content is escaped so it can never close or
// forge these tags.
const (
	botMemoryFenceOpen  = "<memory_data>"
	botMemoryFenceClose = "</memory_data>"
)

// EscapeBotMemoryData escapes memory content for injection into a prompt data
// fence: angle brackets are entity-escaped (so tags/markers cannot break out),
// line breaks/tabs are kept, and C0/format/bidi control characters that could
// disguise instructions are stripped.
func EscapeBotMemoryData(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			continue
		case r < 0x20 || r == 0x7f:
			continue
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF ||
			(r >= 0x202A && r <= 0x202E) || (r >= 0x2060 && r <= 0x206F):
			continue
		case unicode.Is(unicode.Cf, r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func escapeBotMemoryAttr(s string) string {
	escaped := EscapeBotMemoryData(s)
	escaped = strings.ReplaceAll(escaped, `"`, "&quot;")
	escaped = strings.ReplaceAll(escaped, "'", "&#39;")
	return escaped
}
