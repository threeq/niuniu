package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildIncludesUnifiedProjectMemory(t *testing.T) {
	dir := t.TempDir()
	content := "# Project Memory (auto-generated, do not edit)\n\n## Decisions\n\n- **use tx wrapper**\n  run lint before build\n"
	if err := os.WriteFile(filepath.Join(dir, ".learnings.generated.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	sys := Build(dir)
	if !strings.Contains(sys, "# Project memory") {
		t.Fatalf("project memory section missing:\n%.600s", sys)
	}
	if !strings.Contains(sys, "use tx wrapper") || !strings.Contains(sys, "run lint before build") {
		t.Fatalf(".learnings.generated.md content not injected:\n%.800s", sys)
	}
	// Session-stable placement: project context before project memory.
	if i, j := strings.Index(sys, "# Project memory"), strings.Index(sys, "# Host capabilities"); j >= 0 && i > j {
		t.Fatalf("project memory should precede host capabilities")
	}
}

func TestLoadLearnedContextEmptyOrMissing(t *testing.T) {
	dir := t.TempDir()
	if _, ok := LoadLearnedContext(dir); ok {
		t.Fatal("missing .learnings.generated.md must report absent")
	}
	if err := os.WriteFile(filepath.Join(dir, ".learnings.generated.md"), []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadLearnedContext(dir); ok {
		t.Fatal("blank .learnings.generated.md must report absent")
	}
}

func TestLoadLearnedContextTruncates(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", MaxLearnedContextBytes+1024)
	if err := os.WriteFile(filepath.Join(dir, ".learnings.generated.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadLearnedContext(dir)
	if !ok || len(got) > MaxLearnedContextBytes+200 {
		t.Fatalf("expected truncated learned context, ok=%v len=%d", ok, len(got))
	}
	if !strings.Contains(got, "project memory truncated") {
		t.Fatalf("missing truncation marker")
	}
}
