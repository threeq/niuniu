package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Claude Code's built-in auto-memory writes Markdown files under
// ~/.claude/projects/<project-key>/memory/ (MEMORY.md + topic files). Those
// files are invisible to the Bot sidebar, which reads bot_memories. This sync
// imports topic files into bot_memories idempotently with deterministic
// source_ref provenance, so local auto-memory stays compatible without
// hand-writing a second store. Future Bot conversations are instructed to call
// bot_memory_* directly; this importer is the safety net for existing files
// and any turn that still writes local auto-memory.

const (
	claudeAutoMemoryMaxContentRunes = 8000
	claudeAutoMemoryDefaultConf     = 0.70
	claudeAutoMemoryFeedbackConf    = 0.75
	claudeAutoMemoryIndexFile       = "MEMORY.md"
)

// ClaudeAutoMemorySyncResult summarizes one import pass.
type ClaudeAutoMemorySyncResult struct {
	WorkspaceID int64    `json:"workspace_id"`
	MemoryDirs  []string `json:"memory_dirs,omitempty"`
	Scanned     int      `json:"scanned"`
	Created     int      `json:"created"`
	Updated     int      `json:"updated"`
	Unchanged   int      `json:"unchanged"`
	Skipped     int      `json:"skipped"`
	Errors      int      `json:"errors"`
}

// ClaudeAutoMemoryProjectKey encodes an absolute workspace path the same way
// Claude Code names its per-project directory under projects/.
func ClaudeAutoMemoryProjectKey(workspacePath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(workspacePath))
	var b strings.Builder
	for _, r := range cleaned {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}

// ClaudeAutoMemoryMemoryDirs returns the existing Claude auto-memory
// directories for a workspace path, honoring CLAUDE_CONFIG_DIR and the default
// ~/.claude / XDG locations.
func ClaudeAutoMemoryMemoryDirs(workspacePath string) []string {
	key := ClaudeAutoMemoryProjectKey(workspacePath)
	if key == "" {
		return nil
	}
	var roots []string
	seenRoots := map[string]bool{}
	addRoot := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		dir = filepath.Clean(dir)
		if seenRoots[dir] {
			return
		}
		seenRoots[dir] = true
		roots = append(roots, dir)
	}
	if env := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); env != "" {
		for _, part := range strings.Split(env, ",") {
			if p := strings.TrimSpace(part); p != "" {
				addRoot(filepath.Join(p, "projects"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addRoot(filepath.Join(home, ".claude", "projects"))
		addRoot(filepath.Join(home, ".config", "claude", "projects"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		addRoot(filepath.Join(xdg, "claude", "projects"))
	}

	var dirs []string
	seen := map[string]bool{}
	for _, root := range roots {
		dir := filepath.Join(root, key, "memory")
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

type claudeAutoMemoryEntry struct {
	name        string
	description string
	memType     string
	body        string
}

func parseClaudeAutoMemoryMarkdown(raw string) claudeAutoMemoryEntry {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.TrimPrefix(normalized, "\ufeff")
	lines := strings.Split(normalized, "\n")
	var entry claudeAutoMemoryEntry
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		entry.body = strings.TrimSpace(normalized)
		return entry
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		entry.body = strings.TrimSpace(normalized)
		return entry
	}
	for _, line := range lines[1:end] {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "name":
			if entry.name == "" {
				entry.name = value
			}
		case "description":
			if entry.description == "" {
				entry.description = value
			}
		case "type":
			if entry.memType == "" {
				entry.memType = value
			}
		}
	}
	entry.body = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	return entry
}

func claudeAutoMemoryContent(entry claudeAutoMemoryEntry) string {
	desc := strings.TrimSpace(entry.description)
	body := strings.TrimSpace(entry.body)
	var content string
	switch {
	case desc == "":
		content = body
	case body == "":
		content = desc
	case strings.Contains(strings.ToLower(body), strings.ToLower(desc)):
		content = body
	default:
		content = desc + "\n\n" + body
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	if utf8.RuneCountInString(content) > claudeAutoMemoryMaxContentRunes {
		content = truncateBotMemoryRunes(content, claudeAutoMemoryMaxContentRunes)
	}
	return content
}

func claudeAutoMemoryScope(owner OwnerRef, memType string) (string, int64) {
	switch strings.ToLower(strings.TrimSpace(memType)) {
	case "feedback", "user":
		return BotMemoryScopeUser, owner.ID
	default:
		return BotMemoryScopeBot, 0
	}
}

func claudeAutoMemoryKind(memType string) string {
	switch strings.ToLower(strings.TrimSpace(memType)) {
	case "feedback", "user":
		return "preference"
	case "reference":
		return "reference"
	default:
		return "note"
	}
}

func claudeAutoMemoryConfidence(memType string) float64 {
	switch strings.ToLower(strings.TrimSpace(memType)) {
	case "feedback", "user":
		return claudeAutoMemoryFeedbackConf
	default:
		return claudeAutoMemoryDefaultConf
	}
}

// SyncClaudeAutoMemoryForBot imports the Bot main workspace's Claude
// auto-memory files into bot_memories. It is safe to call on every list: files
// with unchanged content are skipped and user-deleted memories are never
// resurrected.
func (c *BotMemoryAutoCapture) SyncClaudeAutoMemoryForBot(ctx context.Context, owner OwnerRef, botID int64) (ClaudeAutoMemorySyncResult, error) {
	bot, err := c.memories.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return ClaudeAutoMemorySyncResult{}, err
	}
	if !bot.MainWorkspaceID.Valid {
		return ClaudeAutoMemorySyncResult{}, nil
	}
	ws, err := c.q.GetWorkspace(ctx, bot.MainWorkspaceID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return ClaudeAutoMemorySyncResult{}, nil
	}
	if err != nil {
		return ClaudeAutoMemorySyncResult{}, err
	}
	if ws.OwnerType != owner.Type || ws.OwnerID != owner.ID {
		return ClaudeAutoMemorySyncResult{}, nil
	}
	return c.SyncClaudeAutoMemory(ctx, owner, bot, ws.ID, "")
}

// SyncClaudeAutoMemoryForWorkspace resolves the Bot that owns workspaceID (main
// conversation only) and imports its Claude auto-memory files.
func (c *BotMemoryAutoCapture) SyncClaudeAutoMemoryForWorkspace(ctx context.Context, workspaceID int64) (ClaudeAutoMemorySyncResult, error) {
	owner, bot, isMain, _, err := c.resolveWorkspaceBot(ctx, workspaceID)
	if err != nil {
		return ClaudeAutoMemorySyncResult{}, err
	}
	if !isMain {
		return ClaudeAutoMemorySyncResult{}, nil
	}
	return c.SyncClaudeAutoMemory(ctx, owner, bot, workspaceID, "")
}

// SyncClaudeAutoMemory imports every topic .md file under memoryDir (or the
// auto-discovered Claude auto-memory directories for workspaceID) into
// bot_memories. Re-running is idempotent: existing rows are matched by
// claude_auto_memory source_ref, refreshed in place (version bumped + audited)
// when the file changed, and skipped when deleted/superseded by the user.
func (c *BotMemoryAutoCapture) SyncClaudeAutoMemory(ctx context.Context, owner OwnerRef, bot store.Bot, workspaceID int64, memoryDir string) (ClaudeAutoMemorySyncResult, error) {
	result := ClaudeAutoMemorySyncResult{WorkspaceID: workspaceID}
	if bot.Status != BotStatusActive {
		return result, nil
	}
	if blocked, err := isBotKillSwitchEnabled(ctx, c.db, owner); err != nil {
		return result, err
	} else if blocked {
		return result, nil
	}

	var dirs []string
	if strings.TrimSpace(memoryDir) != "" {
		dirs = []string{filepath.Clean(memoryDir)}
	} else {
		ws, err := c.q.GetWorkspace(ctx, workspaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return result, nil
		}
		if err != nil {
			return result, err
		}
		dirs = ClaudeAutoMemoryMemoryDirs(ws.Path)
	}
	if len(dirs) == 0 {
		return result, nil
	}

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			result.Errors++
			slog.Warn("bot memory auto: read Claude auto-memory dir failed", "dir", dir, "error", err)
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		result.MemoryDirs = append(result.MemoryDirs, dir)

		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if strings.HasPrefix(name, ".") || !strings.EqualFold(filepath.Ext(name), ".md") {
				continue
			}
			if strings.EqualFold(name, claudeAutoMemoryIndexFile) {
				continue
			}
			result.Scanned++
			raw, rerr := os.ReadFile(filepath.Join(dir, name))
			if rerr != nil {
				result.Errors++
				slog.Warn("bot memory auto: read Claude auto-memory file failed", "file", name, "error", rerr)
				continue
			}
			entry := parseClaudeAutoMemoryMarkdown(string(raw))
			content := claudeAutoMemoryContent(entry)
			if content == "" {
				result.Skipped++
				continue
			}
			sourceRef := "claude_auto_memory:" + strconv.FormatInt(workspaceID, 10) + ":" + name
			scope, scopeID := claudeAutoMemoryScope(owner, entry.memType)
			kind := claudeAutoMemoryKind(entry.memType)
			conf := claudeAutoMemoryConfidence(entry.memType)

			existing, active, ferr := c.findClaudeAutoMemoryBySourceRef(ctx, owner, bot.ID, sourceRef)
			if ferr != nil {
				result.Errors++
				slog.Warn("bot memory auto: lookup Claude auto-memory failed", "source_ref", sourceRef, "error", ferr)
				continue
			}
			if existing != nil {
				// Respect an explicit user deletion or supersession: never
				// resurrect a memory the owner removed or corrected.
				if !active {
					result.Skipped++
					continue
				}
				if existing.Content == content && existing.Kind == kind {
					result.Unchanged++
					continue
				}
				updated, uerr := c.memories.Update(ctx, owner, bot.ID, existing.ID, UpdateBotMemoryInput{
					Kind:       kind,
					Content:    content,
					Confidence: &conf,
					SourceType: BotMemorySourceClaudeAutoMemory,
					SourceRef:  sourceRef,
					Actor:      BotAssetActorSystem,
					Auto:       true,
				})
				if uerr != nil {
					if errors.Is(uerr, ErrBotMemorySensitive) || errors.Is(uerr, ErrBotMemoryDuplicate) ||
						errors.Is(uerr, ErrBotMemoryInvalidState) || errors.Is(uerr, ErrBotMemoryProtected) {
						result.Skipped++
						continue
					}
					result.Errors++
					slog.Warn("bot memory auto: update Claude auto-memory failed", "source_ref", sourceRef, "error", uerr)
					continue
				}
				_ = updated
				result.Updated++
				continue
			}

			res, werr := c.memories.Write(ctx, WriteBotMemoryInput{
				Owner:      owner,
				BotID:      bot.ID,
				Scope:      scope,
				ScopeID:    scopeID,
				Kind:       kind,
				Content:    content,
				Confidence: &conf,
				SourceType: BotMemorySourceClaudeAutoMemory,
				SourceRef:  sourceRef,
				Actor:      BotAssetActorSystem,
				Auto:       true,
			})
			if werr != nil {
				if errors.Is(werr, ErrBotMemorySensitive) || errors.Is(werr, ErrBotMemoryInvalidCredential) ||
					errors.Is(werr, ErrBotMemoryInjection) || errors.Is(werr, ErrBotMemoryContentTooLong) {
					result.Skipped++
					continue
				}
				result.Errors++
				slog.Warn("bot memory auto: import Claude auto-memory failed", "source_ref", sourceRef, "error", werr)
				continue
			}
			if res.Deduplicated {
				result.Unchanged++
				continue
			}
			result.Created++
		}
	}
	return result, nil
}

// findClaudeAutoMemoryBySourceRef returns the existing imported row for a
// deterministic source_ref regardless of scope, plus whether it is still active.
func (c *BotMemoryAutoCapture) findClaudeAutoMemoryBySourceRef(ctx context.Context, owner OwnerRef, botID int64, sourceRef string) (*store.BotMemory, bool, error) {
	rows, err := c.memories.List(ctx, owner, botID, BotMemoryListFilter{
		IncludeInactive:   true,
		IncludeDeleted:    true,
		IncludeSuperseded: true,
	})
	if err != nil {
		return nil, false, err
	}
	now := time.Now()
	var found *store.BotMemory
	for i := range rows {
		m := rows[i]
		if m.SourceType != BotMemorySourceClaudeAutoMemory || m.SourceRef != sourceRef {
			continue
		}
		copied := m
		found = &copied
		if botMemoryActive(m, now) {
			return &copied, true, nil
		}
	}
	if found == nil {
		return nil, false, nil
	}
	return found, false, nil
}
