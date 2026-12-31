package service

// CliSubscriptionPlatform describes a first-class local CLI subscription
// account (Claude Code / Codex) that authenticates through the host's existing
// CLI login instead of a provider API key. Mirrors the frontend definitions in
// server/web/src/lib/provider-presets.ts (SUBSCRIPTION_PLATFORMS).
type CliSubscriptionPlatform struct {
	// ID is also the persisted platform identifier ("claude" / "codex") and
	// maps 1:1 to the session cli_type.
	ID           string
	CliType      string
	DefaultModel string
	Models       []string
}

var cliSubscriptionPlatforms = []CliSubscriptionPlatform{
	{
		ID:           "claude",
		CliType:      "claude",
		DefaultModel: "opus",
		Models:       []string{"opus", "sonnet", "haiku"},
	},
	{
		ID:           "codex",
		CliType:      "codex",
		DefaultModel: "gpt-5-codex",
		Models:       []string{"gpt-5-codex", "gpt-5.2-codex", "o4-mini"},
	},
}

// CliSubscriptionPlatforms returns a copy of the built-in subscription
// platform definitions.
func CliSubscriptionPlatforms() []CliSubscriptionPlatform {
	out := make([]CliSubscriptionPlatform, len(cliSubscriptionPlatforms))
	copy(out, cliSubscriptionPlatforms)
	return out
}

// FindCliSubscriptionPlatform looks up a subscription platform by id.
func FindCliSubscriptionPlatform(id string) (CliSubscriptionPlatform, bool) {
	for _, p := range cliSubscriptionPlatforms {
		if p.ID == id {
			return p, true
		}
	}
	return CliSubscriptionPlatform{}, false
}

// IsCliSubscriptionPlatform reports whether id is a built-in subscription
// platform (claude/codex).
func IsCliSubscriptionPlatform(id string) bool {
	_, ok := FindCliSubscriptionPlatform(id)
	return ok
}
