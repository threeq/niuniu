package agentproxy

import (
	"errors"
	"strings"
	"testing"
)

func TestNiuniuAgentStartFailureMessage(t *testing.T) {
	configErrs := []string{
		"niuniu-agent session/new error: no model configured: pass -model or set the provider's *_MODEL env var",
		"niuniu-agent session/new error: no anthropic credentials: set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN",
		"niuniu-agent session/new error: no openai credentials: set OPENAI_API_KEY",
		`niuniu-agent session/new error: unknown provider "foo" (want "anthropic" or "openai")`,
	}
	for _, raw := range configErrs {
		got := niuniuAgentStartFailureMessage(errors.New(raw))
		if !strings.Contains(got, "Settings → Environment Variables") {
			t.Errorf("config error %q did not include the settings hint: %q", raw, got)
		}
		if !strings.Contains(got, raw) {
			t.Errorf("config error %q lost the original detail: %q", raw, got)
		}
	}

	raw := "niuniu-agent start: executable file not found"
	got := niuniuAgentStartFailureMessage(errors.New(raw))
	if got != "Failed to start niuniu-agent: "+raw {
		t.Errorf("generic error = %q", got)
	}
}
