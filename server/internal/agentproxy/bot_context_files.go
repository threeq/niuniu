package agentproxy

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// botGeneratedMarkerPrefix identifies a file managed by Niuniu's Bot
	// config-file generator. Only files carrying this marker are ever removed
	// during stale-file cleanup, so user files are never touched.
	botGeneratedMarkerPrefix = "<!-- BEGIN niuniu:generated:"
	botGeneratedMemoryDir    = "memory"
)

// writeBotGeneratedFiles writes the server-managed, read-only Bot config files
// (SOUL.md, MEMORY.md, memory/<scope>.md) into workDir. Writes are atomic
// (temp file + rename) and overwrite any local edit, so local edits never take
// effect and are repaired on the next refresh. Managed topic files under
// memory/ that are no longer part of the current scope set are removed.
func writeBotGeneratedFiles(workDir string, data *BotContextData) error {
	if data == nil || len(data.Files) == 0 {
		return nil
	}
	if strings.TrimSpace(workDir) == "" {
		return fmt.Errorf("bot generated files: empty workspace dir")
	}
	root, err := filepath.Abs(workDir)
	if err != nil {
		return fmt.Errorf("bot generated files: resolve workspace dir: %w", err)
	}
	if info, statErr := os.Stat(root); statErr != nil || !info.IsDir() {
		return fmt.Errorf("bot generated files: workspace dir unavailable: %s", workDir)
	}
	written := make(map[string]bool, len(data.Files))
	for _, f := range data.Files {
		rel, err := safeBotGeneratedPath(f.Path)
		if err != nil {
			return err
		}
		if strings.TrimSpace(f.Content) == "" {
			return fmt.Errorf("bot generated file %q: empty content", f.Path)
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := ensureBotGeneratedPathWithin(root, abs); err != nil {
			return err
		}
		if err := writeBotGeneratedFile(abs, []byte(f.Content)); err != nil {
			return fmt.Errorf("bot generated file %q: %w", f.Path, err)
		}
		written[rel] = true
	}
	cleanupStaleBotGeneratedMemoryFiles(filepath.Join(root, botGeneratedMemoryDir), written)
	return nil
}

// safeBotGeneratedPath validates a workspace-relative generated file path and
// restricts it to the managed Bot config file allowlist. This prevents path
// traversal and prevents an unexpected path from overwriting user files.
func safeBotGeneratedPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("bot generated file: empty path")
	}
	if strings.Contains(p, "\\") || strings.ContainsRune(p, '\x00') || strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return "", fmt.Errorf("bot generated file: unsafe path %q", p)
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("bot generated file: unsafe path %q", p)
		}
	}
	switch {
	case p == "SOUL.md" || p == "MEMORY.md":
	case len(parts) == 2 && parts[0] == botGeneratedMemoryDir && strings.HasSuffix(parts[1], ".md"):
	default:
		return "", fmt.Errorf("bot generated file: unsupported path %q", p)
	}
	return p, nil
}

func ensureBotGeneratedPathWithin(root, abs string) error {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("bot generated file: path escapes workspace")
	}
	resolvedRoot, rerr := filepath.EvalSymlinks(root)
	if rerr != nil {
		resolvedRoot = root
	}
	dir := filepath.Dir(abs)
	for {
		if resolved, serr := filepath.EvalSymlinks(dir); serr == nil {
			within, werr := filepath.Rel(resolvedRoot, resolved)
			if werr != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
				return fmt.Errorf("bot generated file: path escapes workspace via symlink")
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func writeBotGeneratedFile(path string, content []byte) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".niuniu-generated-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func cleanupStaleBotGeneratedMemoryFiles(memoryDir string, written map[string]bool) {
	info, err := os.Lstat(memoryDir)
	if err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(memoryDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		rel := botGeneratedMemoryDir + "/" + name
		if written[rel] {
			continue
		}
		path := filepath.Join(memoryDir, name)
		if data, rerr := os.ReadFile(path); rerr == nil && strings.HasPrefix(string(data), botGeneratedMarkerPrefix) {
			_ = os.Remove(path)
		}
	}
}
