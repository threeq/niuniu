package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNativeTaskEntriesShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"array", `[{"id":"a","cron":"0 9 * * *"},{"id":"b","cron":"0 10 * * *"}]`, 2},
		{"tasks key", `{"tasks":[{"id":"a","cron":"0 9 * * *"}]}`, 1},
		{"scheduled_tasks key", `{"scheduled_tasks":[{"id":"a","cron":"0 9 * * *"},{"id":"b","cron":"0 10 * * *"}]}`, 2},
		{"jobs key", `{"jobs":[{"id":"a","cron":"0 9 * * *"}]}`, 1},
		{"single object", `{"id":"a","cron":"0 9 * * *","prompt":"go"}`, 1},
		{"map keyed by id", `{"a":{"cron":"0 9 * * *","prompt":"go"},"b":{"cron":"0 10 * * *"}}`, 2},
		{"map under scheduled_tasks", `{"scheduled_tasks":{"a":{"cron":"0 9 * * *"},"b":{"cron":"0 10 * * *"}}}`, 2},
		{"invalid", `{not json`, 0},
		{"empty array", `[]`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := parseNativeTaskEntries([]byte(tc.body))
			assert.Len(t, entries, tc.want)
		})
	}
}

func TestDecodeNativeTaskFlexibleFields(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	t.Run("nested schedule object + title", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{
			"tasks":[{"id":"hb","title":"Heartbeat","schedule":{"type":"cron","expression":"*/5 * * * *"},"prompt":"check ci"}]
		}`))
		require.Len(t, entries, 1)
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "hb", task.ID)
		assert.Equal(t, "Heartbeat", task.Name)
		assert.Equal(t, "cron", task.ScheduleKind)
		assert.Equal(t, "*/5 * * * *", task.Expression)
		assert.True(t, task.Enabled)
		require.NotNil(t, task.NextRunAt)
		assert.Equal(t, time.Date(2026, 12, 26, 12, 5, 0, 0, time.UTC), task.NextRunAt.UTC())
	})

	t.Run("name falls back to prompt first line", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"tasks":[{"cron":"0 9 * * *","prompt":"Summarize overnight failures\nwith details"}]}`))
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "Summarize overnight failures", task.Name)
		assert.Equal(t, "#1", task.ID)
	})

	t.Run("paused status disables and clears next", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"tasks":[{"id":"p","name":"Paused","cron":"0 3 * * *","status":"paused","next_run_at":"2026-12-27T03:00:00Z"}]}`))
		task := decodeNativeTask(entries[0], 0, now)
		assert.False(t, task.Enabled)
		assert.Nil(t, task.NextRunAt)
	})

	t.Run("explicit timestamps and last error", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"tasks":[{
			"taskId":"t1","description":"run tests","cron_expr":"0 1 * * *",
			"lastRunAt":"2026-12-26T01:00:00Z","lastStatus":"failed","lastError":"exit 1",
			"session_id":"sess-9","enabled":false
		}]}`))
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "t1", task.ID)
		assert.Equal(t, "failed", task.LastRunStatus)
		assert.Equal(t, "exit 1", task.LastError)
		assert.Equal(t, "sess-9", task.SessionID)
		require.NotNil(t, task.LastRunAt)
		assert.Equal(t, time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC), task.LastRunAt.UTC())
	})

	t.Run("once schedule from run_at", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"tasks":[{"id":"o","name":"One off","run_at":"2026-12-27T08:00:00Z","prompt":"wake"}]}`))
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "once", task.ScheduleKind)
		assert.Equal(t, "2026-12-27T08:00:00Z", task.Expression)
		require.NotNil(t, task.NextRunAt)
	})

	t.Run("interval seconds", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"tasks":[{"id":"i","interval_seconds":300,"prompt":"poll"}]}`))
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "interval", task.ScheduleKind)
		assert.Equal(t, "5m", task.Expression)
		assert.Nil(t, task.NextRunAt)
	})

	t.Run("map keyed by id preserves key as id", func(t *testing.T) {
		entries := parseNativeTaskEntries([]byte(`{"job-42":{"cron":"0 9 * * *","prompt":"daily"}}`))
		require.Len(t, entries, 1)
		task := decodeNativeTask(entries[0], 0, now)
		assert.Equal(t, "job-42", task.ID)
	})
}

func TestNativeFilesForWorkspacePathSafety(t *testing.T) {
	dataDir := t.TempDir()
	owner := OwnerRef{Type: "user", ID: 7}
	ws := store.Session{ID: 11, OwnerType: "user", OwnerID: 7}
	ws.Path = owner.WorkspacePath(dataDir, ws.ID)
	require.NoError(t, os.MkdirAll(filepath.Join(ws.Path, ".claude"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws.Path, ".claude", "scheduled_tasks.json"), []byte(`{"tasks":[]}`), 0o644))

	// Worktree-local native file.
	wtDir := filepath.Join(ws.Path, ".worktrees", "repo-a", ".claude")
	require.NoError(t, os.MkdirAll(wtDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "scheduled_tasks.json"), []byte(`{"tasks":[]}`), 0o644))

	// niuniu-agent native file.
	require.NoError(t, os.MkdirAll(filepath.Join(ws.Path, ".niuniu"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws.Path, ".niuniu", "scheduled_tasks.json"), []byte(`{"tasks":[]}`), 0o644))

	// Symlinked file escaping the workspace must be skipped.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "scheduled_tasks.json")
	require.NoError(t, os.WriteFile(outsideFile, []byte(`{"tasks":[{"id":"leak"}]}`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(ws.Path, ".qwen"), 0o755))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(ws.Path, ".qwen", "scheduled_tasks.json")))

	// Symlinked engine dir escaping the workspace must be skipped.
	require.NoError(t, os.Symlink(outside, filepath.Join(ws.Path, ".codex")))

	svc := NewScheduleOverviewService(nil, nil, dataDir)

	refs := svc.nativeFilesForWorkspace(owner, ws)
	got := make([]string, 0, len(refs))
	for _, ref := range refs {
		got = append(got, ref.relPath)
	}
	assert.ElementsMatch(t, []string{
		".claude/scheduled_tasks.json",
		".worktrees/repo-a/.claude/scheduled_tasks.json",
		".niuniu/scheduled_tasks.json",
	}, got)

	// A workspace path outside the owner workspace root is rejected.
	poisoned := ws
	poisoned.Path = outside
	_, ok := svc.validatedWorkspaceRoot(owner, poisoned)
	assert.False(t, ok)

	// A workspace path belonging to a different owner is rejected.
	foreign := store.Session{ID: ws.ID, OwnerType: "user", OwnerID: 8, Path: ws.Path}
	_, ok = svc.validatedWorkspaceRoot(owner, foreign)
	assert.False(t, ok)

	// An archived workspace (path cleared) is rejected.
	archived := ws
	archived.Status = SessionStatusArchived
	_, ok = svc.validatedWorkspaceRoot(owner, archived)
	assert.False(t, ok)
}

func TestBuildScheduleOverviewOrdersGroupsAndComputesStats(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	next := now.Add(time.Hour)
	items := []ScheduleOverviewItem{
		{Key: "sys", Source: ScheduleSourceProjectSystem, Enabled: true, Status: ScheduleStatusActive, LastRunStatus: "success"},
		{Key: "native", Source: ScheduleSourceAgentNative, Enabled: true, Status: ScheduleStatusActive, NextRunAt: &next},
		{Key: "auto-ok", Source: ScheduleSourceBotAutomation, Enabled: true, Status: ScheduleStatusActive, NextRunAt: &next},
		{Key: "auto-fail", Source: ScheduleSourceBotAutomation, Enabled: true, Status: ScheduleStatusActive, LastRunStatus: "failed"},
		{Key: "ws-paused", Source: ScheduleSourceWorkspace, Enabled: false, Status: ScheduleStatusPaused},
	}
	ov := buildScheduleOverview("bot", nil, nil, items, now)
	assert.Equal(t, 5, ov.Stats.Total)
	assert.Equal(t, 4, ov.Stats.Enabled)
	assert.Equal(t, 2, ov.Stats.Upcoming)
	assert.Equal(t, 1, ov.Stats.Failed)
	require.Len(t, ov.Groups, 4)
	assert.Equal(t, ScheduleSourceBotAutomation, ov.Groups[0].Source)
	assert.Equal(t, ScheduleSourceWorkspace, ov.Groups[1].Source)
	assert.Equal(t, ScheduleSourceAgentNative, ov.Groups[2].Source)
	assert.Equal(t, ScheduleSourceProjectSystem, ov.Groups[3].Source)
	assert.Equal(t, 2, ov.Groups[0].Count)
}
