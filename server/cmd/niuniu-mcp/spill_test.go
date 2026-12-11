package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSpillToolResultSmallUnchanged(t *testing.T) {
	text := "small result"
	if got := spillToolResult(nil, text); got != text {
		t.Fatalf("small result changed: %q", got)
	}
}

func TestBuildSpillPreview(t *testing.T) {
	text := "HEAD-" + strings.Repeat("x", spillMinBytes) + "-TAIL"
	locator := "spill://0123456789abcdef01234567"
	got := buildSpillPreview(text, locator)

	if !strings.HasPrefix(got, "HEAD-") {
		t.Fatalf("preview missing head: %q", got[:40])
	}
	if !strings.HasSuffix(got, "-TAIL") {
		t.Fatalf("preview missing tail")
	}
	if !strings.Contains(got, locator) || !strings.Contains(got, "spill_read") {
		t.Fatalf("preview missing locator/read hint")
	}
	if len(got) >= len(text) {
		t.Fatalf("preview (%d bytes) should be smaller than the payload (%d bytes)", len(got), len(text))
	}
}

func TestSpillPreviewUTF8(t *testing.T) {
	text := strings.Repeat("中文内容测试", 4000) // 72KB, 3 bytes per rune
	got := buildSpillPreview(text, "spill://0123456789abcdef01234567")
	if !utf8.ValidString(got) {
		t.Fatal("preview splits a multi-byte rune")
	}
}

func TestSpillToolResultStoresAndPreviews(t *testing.T) {
	var stored string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp/spill" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var req struct {
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		stored = req.Content
		_, _ = w.Write([]byte(`{"id":"0123456789abcdef01234567","locator":"spill://0123456789abcdef01234567","bytes":9000}`))
	}))
	defer ts.Close()

	api := &apiClient{base: ts.URL, client: ts.Client()}
	text := strings.Repeat("a", spillMinBytes+500)
	got := spillToolResult(api, text)

	if stored != text {
		t.Fatal("server did not receive the full payload")
	}
	if !strings.Contains(got, "spill://0123456789abcdef01234567") {
		t.Fatalf("preview missing locator: %q", got)
	}
}

func TestSpillToolResultFallbackOnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer ts.Close()

	api := &apiClient{base: ts.URL, client: ts.Client()}
	text := strings.Repeat("a", spillMinBytes+500)
	got := spillToolResult(api, text)

	if !strings.Contains(got, "spill 存储不可用") {
		t.Fatalf("fallback notice missing: %q", got)
	}
	if len(got) >= len(text) {
		t.Fatalf("fallback should bound the result, got %d bytes", len(got))
	}
}

func TestSpillToolResultOversizeDegradesLocally(t *testing.T) {
	text := strings.Repeat("a", spillMaxBytes+1)
	got := spillToolResult(nil, text)
	if !strings.Contains(got, "spill 存储不可用") {
		t.Fatalf("oversized fallback missing notice: %q", got)
	}
	if len(got) >= len(text) {
		t.Fatalf("oversized result should be bounded, got %d bytes", len(got))
	}
}

func TestFormatSpillChunk(t *testing.T) {
	more := formatSpillChunk(spillChunkResponse{
		Locator: "spill://x", NextOffset: 100, Total: 300, Content: "abc",
	})
	if !strings.Contains(more, "offset=100") || !strings.Contains(more, "100/300") {
		t.Fatalf("missing next hint: %q", more)
	}
	end := formatSpillChunk(spillChunkResponse{
		Locator: "spill://x", NextOffset: 300, Total: 300, Content: "abc",
	})
	if !strings.Contains(end, "已到末尾") {
		t.Fatalf("missing end marker: %q", end)
	}
}
