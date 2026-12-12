package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SpillService stores oversized MCP tool results outside the conversation and
// hands back a short locator ("spill://<id>") that an agent can page through
// with the spill_read tool. A tool result that would otherwise flood the
// context window is replaced by a head/tail preview plus that locator, so the
// full payload stays retrievable without re-running the tool.
//
// Content is scoped per workspace (<DataDir>/spill/<workspace_id>/), never
// shared across owners, and is never persisted to the database: it is a cache
// with a TTL and a per-workspace file cap. Screen/document contents are not
// special-cased here — callers decide what is safe to spill.
type SpillService struct {
	root string

	mu sync.Mutex // serializes opportunistic cleanup
}

const (
	// SpillMaxBytes bounds a single stored payload. Larger results are rejected
	// rather than silently truncated; the MCP tool then degrades to its own
	// truncation notice.
	SpillMaxBytes = 8 << 20 // 8 MiB

	// SpillDefaultReadBytes / SpillMaxReadBytes bound one spill_read call.
	SpillDefaultReadBytes = 32 << 10
	SpillMaxReadBytes     = 256 << 10

	// spillRetention and spillMaxFiles bound the on-disk cache.
	spillRetention = 7 * 24 * time.Hour
	spillMaxFiles  = 200
)

var (
	// ErrSpillNotFound is returned when the locator is unknown, expired, or
	// belongs to another workspace (indistinguishable by design).
	ErrSpillNotFound = errors.New("spill content not found")

	// ErrSpillTooLarge is returned when a payload exceeds SpillMaxBytes.
	ErrSpillTooLarge = errors.New("spill content too large")

	// ErrSpillInvalidID is returned for a malformed locator id.
	ErrSpillInvalidID = errors.New("invalid spill id")
)

// SpillRef identifies a stored payload.
type SpillRef struct {
	ID      string `json:"id"`
	Locator string `json:"locator"`
	Bytes   int    `json:"bytes"`
}

// SpillChunk is one paged read of a stored payload.
type SpillChunk struct {
	Locator    string `json:"locator"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset"`
	Total      int    `json:"total"`
	Content    string `json:"content"`
}

// NewSpillService roots the cache under <dataDir>/spill.
func NewSpillService(dataDir string) *SpillService {
	return &SpillService{root: filepath.Join(dataDir, "spill")}
}

// SpillLocator is the stable, human-readable handle for a spill id.
func SpillLocator(id string) string { return "spill://" + id }

func (s *SpillService) workspaceDir(workspaceID int64) string {
	return filepath.Join(s.root, strconv.FormatInt(workspaceID, 10))
}

// Save stores content for a workspace and returns its locator.
func (s *SpillService) Save(workspaceID int64, content []byte) (SpillRef, error) {
	if workspaceID <= 0 {
		return SpillRef{}, fmt.Errorf("spill: workspace id is required")
	}
	if len(content) == 0 {
		return SpillRef{}, fmt.Errorf("spill: empty content")
	}
	if len(content) > SpillMaxBytes {
		return SpillRef{}, ErrSpillTooLarge
	}

	id, err := newSpillID()
	if err != nil {
		return SpillRef{}, err
	}
	dir := s.workspaceDir(workspaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SpillRef{}, fmt.Errorf("spill: create dir: %w", err)
	}
	path := filepath.Join(dir, id+".txt")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return SpillRef{}, fmt.Errorf("spill: create file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		os.Remove(path)
		return SpillRef{}, fmt.Errorf("spill: write file: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return SpillRef{}, fmt.Errorf("spill: close file: %w", err)
	}

	s.cleanup(dir)

	return SpillRef{ID: id, Locator: SpillLocator(id), Bytes: len(content)}, nil
}

// Read returns a UTF-8-safe slice of a stored payload. offset < 0 is treated as
// 0; limit <= 0 uses SpillDefaultReadBytes and is clamped to SpillMaxReadBytes.
func (s *SpillService) Read(workspaceID int64, id string, offset, limit int) (SpillChunk, error) {
	if !IsValidSpillID(id) {
		return SpillChunk{}, ErrSpillInvalidID
	}
	if workspaceID <= 0 {
		return SpillChunk{}, ErrSpillNotFound
	}
	data, err := os.ReadFile(filepath.Join(s.workspaceDir(workspaceID), id+".txt"))
	if err != nil {
		if os.IsNotExist(err) {
			return SpillChunk{}, ErrSpillNotFound
		}
		return SpillChunk{}, fmt.Errorf("spill: read file: %w", err)
	}

	total := len(data)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	if limit <= 0 {
		limit = SpillDefaultReadBytes
	}
	if limit > SpillMaxReadBytes {
		limit = SpillMaxReadBytes
	}
	end := offset + limit
	if end > total {
		end = total
	}
	start, end := utf8SafeBounds(data, offset, end)
	return SpillChunk{
		Locator:    SpillLocator(id),
		Offset:     start,
		NextOffset: end,
		Total:      total,
		Content:    string(data[start:end]),
	}, nil
}

// IsValidSpillID reports whether id has the shape produced by newSpillID.
func IsValidSpillID(id string) bool {
	if len(id) != 24 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func newSpillID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("spill: generate id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// cleanup drops expired files and trims the directory to its newest
// spillMaxFiles entries. Best-effort: any error just leaves more files behind,
// which the next save retries.
func (s *SpillService) cleanup(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		name    string
		modTime time.Time
	}
	files := make([]fileInfo, 0, len(entries))
	cutoff := time.Now().Add(-spillRetention)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(dir, e.Name()))
			continue
		}
		files = append(files, fileInfo{name: e.Name(), modTime: info.ModTime()})
	}
	if len(files) <= spillMaxFiles {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	for _, f := range files[spillMaxFiles:] {
		os.Remove(filepath.Join(dir, f.name))
	}
}

// utf8SafeBounds widens/narrows a byte range so it never splits a rune.
func utf8SafeBounds(data []byte, start, end int) (int, int) {
	if start < 0 {
		start = 0
	}
	if end > len(data) {
		end = len(data)
	}
	if start > end {
		start = end
	}
	for start < len(data) && data[start]&0xC0 == 0x80 {
		start++
	}
	for end > start && end < len(data) && data[end]&0xC0 == 0x80 {
		end--
	}
	if end <= start && start < len(data) {
		// A limit smaller than one rune would otherwise return nothing; include
		// one whole rune so paging can always make progress.
		end = start + 1
		for end < len(data) && data[end]&0xC0 == 0x80 {
			end++
		}
	}
	return start, end
}
