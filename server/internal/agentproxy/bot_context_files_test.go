package agentproxy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteBotGeneratedFiles_WritesAndRepairsLocalEdits(t *testing.T) {
	dir := t.TempDir()
	data := &BotContextData{
		Prompt: "## SOUL-core\n\nidentity",
		Files: []BotContextFile{
			{Path: "SOUL.md", Content: "<!-- BEGIN niuniu:generated:SOUL.md -->\nSOUL-V1\n<!-- END niuniu:generated:SOUL.md -->\n"},
			{Path: "MEMORY.md", Content: "<!-- BEGIN niuniu:generated:MEMORY.md -->\nMEMORY-V1\n<!-- END niuniu:generated:MEMORY.md -->\n"},
			{Path: "memory/bot.md", Content: "<!-- BEGIN niuniu:generated:memory/bot.md -->\nTOPIC-V1\n<!-- END niuniu:generated:memory/bot.md -->\n"},
		},
	}
	if err := writeBotContextInstructionBlock(dir, "claude", data); err != nil {
		t.Fatalf("writeBotContextInstructionBlock: %v", err)
	}
	soulPath := filepath.Join(dir, "SOUL.md")
	memPath := filepath.Join(dir, "MEMORY.md")
	topicPath := filepath.Join(dir, "memory", "bot.md")
	for path, want := range map[string]string{soulPath: "SOUL-V1", memPath: "MEMORY-V1", topicPath: "TOPIC-V1"} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if !strings.Contains(string(got), want) {
			t.Fatalf("%s missing %q:\n%s", path, want, got)
		}
	}
	if claude, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); err != nil || !strings.Contains(string(claude), BotContextBlockBegin) {
		t.Fatalf("CLAUDE.md managed block missing: %v\n%s", err, claude)
	}

	// Simulate a local edit bypassing the server: the next refresh restores.
	if err := os.WriteFile(soulPath, []byte("locally forged SOUL"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeBotContextInstructionBlock(dir, "claude", data); err != nil {
		t.Fatalf("repair write: %v", err)
	}
	got, err := os.ReadFile(soulPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "locally forged") || !strings.Contains(string(got), "SOUL-V1") {
		t.Fatalf("local edit was not repaired:\n%s", got)
	}

	// Server-side update replaces content in place.
	data.Files[0].Content = "<!-- BEGIN niuniu:generated:SOUL.md -->\nSOUL-V2\n<!-- END niuniu:generated:SOUL.md -->\n"
	if err := writeBotGeneratedFiles(dir, data); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(soulPath)
	if !strings.Contains(string(got), "SOUL-V2") || strings.Contains(string(got), "SOUL-V1") {
		t.Fatalf("SOUL.md not updated to V2:\n%s", got)
	}
}

func TestWriteBotGeneratedFiles_CleansStaleManagedTopicFiles(t *testing.T) {
	dir := t.TempDir()
	memDir := filepath.Join(dir, "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleManaged := filepath.Join(memDir, "project.md")
	if err := os.WriteFile(staleManaged, []byte("<!-- BEGIN niuniu:generated:memory/project.md -->\nstale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(memDir, "user-notes.md")
	if err := os.WriteFile(userFile, []byte("# user notes\nkeep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := &BotContextData{Files: []BotContextFile{
		{Path: "memory/bot.md", Content: "<!-- BEGIN niuniu:generated:memory/bot.md -->\nbot\n<!-- END niuniu:generated:memory/bot.md -->\n"},
	}}
	if err := writeBotGeneratedFiles(dir, data); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staleManaged); !os.IsNotExist(err) {
		t.Fatalf("stale managed topic file should be removed, err=%v", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("non-managed user file must be preserved: %v", err)
	}
}

func TestWriteBotGeneratedFiles_RejectsUnsafePaths(t *testing.T) {
	for _, p := range []string{
		"../escape.md",
		"/tmp/abs.md",
		"memory/../SOUL.md",
		"memory/sub/bot.md",
		"CLAUDE.md",
		"AGENTS.md",
		"memory\\bot.md",
		"memory/",
		"",
	} {
		dir := t.TempDir()
		data := &BotContextData{Files: []BotContextFile{{Path: p, Content: "x"}}}
		if err := writeBotGeneratedFiles(dir, data); err == nil {
			t.Fatalf("expected unsafe path %q to be rejected", p)
		}
	}
}

func TestWriteBotGeneratedFiles_RejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "memory")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	data := &BotContextData{Files: []BotContextFile{{
		Path:    "memory/bot.md",
		Content: "<!-- BEGIN niuniu:generated:memory/bot.md -->\nbot\n",
	}}}
	if err := writeBotGeneratedFiles(dir, data); err == nil {
		t.Fatalf("expected symlink escape to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outside, "bot.md")); !os.IsNotExist(err) {
		t.Fatalf("file must not be written outside workspace, err=%v", err)
	}
}

func TestWriteBotGeneratedFiles_EmptyContentAndNilData(t *testing.T) {
	dir := t.TempDir()
	if err := writeBotGeneratedFiles(dir, nil); err != nil {
		t.Fatalf("nil data should be a no-op: %v", err)
	}
	data := &BotContextData{Files: []BotContextFile{{Path: "SOUL.md", Content: "  "}}}
	if err := writeBotGeneratedFiles(dir, data); err == nil {
		t.Fatalf("expected empty content to be rejected")
	}
}
