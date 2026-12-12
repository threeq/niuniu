package service

import (
	"errors"
	"strings"
	"testing"
)

func TestSpillSaveReadRoundTrip(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	content := []byte("hello spill world")

	ref, err := svc.Save(7, content)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if ref.Bytes != len(content) {
		t.Fatalf("Bytes = %d, want %d", ref.Bytes, len(content))
	}
	if ref.Locator != "spill://"+ref.ID || !IsValidSpillID(ref.ID) {
		t.Fatalf("bad ref: %+v", ref)
	}

	chunk, err := svc.Read(7, ref.ID, 0, 0)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if chunk.Content != string(content) {
		t.Fatalf("Content = %q, want %q", chunk.Content, content)
	}
	if chunk.Offset != 0 || chunk.NextOffset != len(content) || chunk.Total != len(content) {
		t.Fatalf("chunk offsets = %d/%d/%d", chunk.Offset, chunk.NextOffset, chunk.Total)
	}
}

func TestSpillReadPagination(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	content := []byte("0123456789abcdefghij")
	ref, err := svc.Save(1, content)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	first, err := svc.Read(1, ref.ID, 0, 8)
	if err != nil {
		t.Fatalf("Read first: %v", err)
	}
	if first.Content != "01234567" || first.NextOffset != 8 {
		t.Fatalf("first = %q next=%d", first.Content, first.NextOffset)
	}
	second, err := svc.Read(1, ref.ID, first.NextOffset, 8)
	if err != nil {
		t.Fatalf("Read second: %v", err)
	}
	if second.Content != "89abcdef" || second.NextOffset != 16 {
		t.Fatalf("second = %q next=%d", second.Content, second.NextOffset)
	}
	last, err := svc.Read(1, ref.ID, 32, 8)
	if err != nil {
		t.Fatalf("Read past end: %v", err)
	}
	if last.Content != "" || last.NextOffset != len(content) {
		t.Fatalf("past end = %q next=%d", last.Content, last.NextOffset)
	}
}

func TestSpillUTF8Boundary(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	content := []byte("中文内容测试") // 3 bytes per rune
	ref, err := svc.Save(1, content)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Byte offset 1 and limit 4 both land mid-rune; the slice must stay valid.
	chunk, err := svc.Read(1, ref.ID, 1, 4)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !strings.Contains(string(content), chunk.Content) || chunk.Content == "" {
		t.Fatalf("chunk %q is not a clean substring", chunk.Content)
	}
	if chunk.Offset%3 != 0 || chunk.NextOffset%3 != 0 {
		t.Fatalf("offsets split a rune: %d/%d", chunk.Offset, chunk.NextOffset)
	}
}

func TestSpillWorkspaceIsolation(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	ref, err := svc.Save(1, []byte("secret"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := svc.Read(2, ref.ID, 0, 0); !errors.Is(err, ErrSpillNotFound) {
		t.Fatalf("cross-workspace read err = %v, want ErrSpillNotFound", err)
	}
}

func TestSpillInvalidAndMissing(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	if _, err := svc.Read(1, "not-an-id", 0, 0); !errors.Is(err, ErrSpillInvalidID) {
		t.Fatalf("invalid id err = %v", err)
	}
	if _, err := svc.Read(1, strings.Repeat("a", 24), 0, 0); !errors.Is(err, ErrSpillNotFound) {
		t.Fatalf("missing id err = %v", err)
	}
	if _, err := svc.Save(0, []byte("x")); err == nil {
		t.Fatal("Save with workspace 0 must fail")
	}
	if _, err := svc.Save(1, nil); err == nil {
		t.Fatal("Save with empty content must fail")
	}
}

func TestSpillTooLarge(t *testing.T) {
	svc := NewSpillService(t.TempDir())
	if _, err := svc.Save(1, make([]byte, SpillMaxBytes+1)); !errors.Is(err, ErrSpillTooLarge) {
		t.Fatalf("err = %v, want ErrSpillTooLarge", err)
	}
}
