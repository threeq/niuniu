package api

import "testing"

// The API contract must round-trip every engine the DB CHECK admits. A miss
// here makes a dsh workspace report cli_type="claude" to the SPA, which then
// renders the wrong engine label and hints.
func TestNormalizeCliType(t *testing.T) {
	for _, v := range []string{"claude", "codex", "qwen", "omp", "goose", "cursor", "niuniu", "dsh"} {
		if got := normalizeCliType(v); got != v {
			t.Errorf("normalizeCliType(%q) = %q, want %q", v, got, v)
		}
	}
	for _, v := range []string{"", "bogus"} {
		if got := normalizeCliType(v); got != "claude" {
			t.Errorf("normalizeCliType(%q) = %q, want claude", v, got)
		}
	}
}
