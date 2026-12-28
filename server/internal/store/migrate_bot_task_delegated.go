package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
)

const botTaskIMOriginDelegatedBackfillKey = "bot_task_im_origin_delegated_backfill_v1"

// migrateBotTaskIMOriginDelegated backfills the delegated marker on historical
// tasks created by an IM-triggered Bot main conversation (task #47). Before
// task #46 such tasks stored metadata.im_origin without delegated=true, so
// their terminal outcome was still pushed directly to IM; after the backfill
// they route through the main conversation like newly created delegated tasks.
// Tasks created directly from an IM task binding (source_ref im:..., or any
// workspace other than the Bot's main workspace) are left untouched so they
// keep replying directly to IM. Runs once per database via schema_migrations;
// re-running is a no-op.
func migrateBotTaskIMOriginDelegated(db *sql.DB) {
	w := Wrap(db)
	if migrationApplied(w, botTaskIMOriginDelegatedBackfillKey) {
		return
	}
	ctx := context.Background()

	mainWorkspaces := map[int64]int64{}
	botRows, err := w.QueryContext(ctx,
		`SELECT id, main_workspace_id FROM bots WHERE main_workspace_id IS NOT NULL`)
	if err != nil {
		slog.Warn("migrateBotTaskIMOriginDelegated: load bots failed", "error", err)
		return
	}
	for botRows.Next() {
		var botID, wsID int64
		if err := botRows.Scan(&botID, &wsID); err != nil {
			slog.Warn("migrateBotTaskIMOriginDelegated: scan bot failed", "error", err)
			continue
		}
		if wsID > 0 {
			mainWorkspaces[botID] = wsID
		}
	}
	if err := botRows.Err(); err != nil {
		_ = botRows.Close()
		slog.Warn("migrateBotTaskIMOriginDelegated: iterate bots failed", "error", err)
		return
	}
	_ = botRows.Close()

	type taskRow struct {
		id        int64
		botID     int64
		sourceRef string
		metadata  string
	}
	taskRows, err := w.QueryContext(ctx,
		`SELECT id, bot_id, source_ref, metadata FROM bot_tasks WHERE metadata LIKE '%im_origin%'`)
	if err != nil {
		slog.Warn("migrateBotTaskIMOriginDelegated: load tasks failed", "error", err)
		return
	}
	var tasks []taskRow
	for taskRows.Next() {
		var t taskRow
		if err := taskRows.Scan(&t.id, &t.botID, &t.sourceRef, &t.metadata); err != nil {
			slog.Warn("migrateBotTaskIMOriginDelegated: scan task failed", "error", err)
			continue
		}
		tasks = append(tasks, t)
	}
	if err := taskRows.Err(); err != nil {
		_ = taskRows.Close()
		slog.Warn("migrateBotTaskIMOriginDelegated: iterate tasks failed", "error", err)
		return
	}
	_ = taskRows.Close()

	updated := 0
	failed := 0
	for _, t := range tasks {
		mainWS, ok := mainWorkspaces[t.botID]
		if !ok {
			continue
		}
		nextMetadata, changed := backfillTaskIMOriginDelegated(mainWS, t.sourceRef, t.metadata)
		if !changed {
			continue
		}
		if _, err := w.ExecContext(ctx,
			`UPDATE bot_tasks SET metadata = ? WHERE id = ?`, nextMetadata, t.id); err != nil {
			failed++
			slog.Warn("migrateBotTaskIMOriginDelegated: update task failed", "task", t.id, "error", err)
			continue
		}
		updated++
	}
	if failed > 0 {
		// Leave the marker unset so the next startup retries (already-updated
		// rows are skipped because they carry delegated=true).
		return
	}
	markMigration(w, botTaskIMOriginDelegatedBackfillKey)
	slog.Info("migrateBotTaskIMOriginDelegated: backfill complete",
		"scanned", len(tasks), "updated", updated)
}

// backfillTaskIMOriginDelegated returns metadata with im_origin.delegated=true
// and im_origin.main_workspace_id set when the task originates from the Bot's
// main conversation and is not already marked delegated. Every other metadata
// field and unknown im_origin field is preserved verbatim via RawMessage.
func backfillTaskIMOriginDelegated(mainWS int64, sourceRef, metadata string) (string, bool) {
	if mainWS <= 0 || strings.TrimSpace(metadata) == "" {
		return metadata, false
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal([]byte(metadata), &meta); err != nil || meta == nil {
		return metadata, false
	}
	rawOrigin, ok := meta["im_origin"]
	if !ok || len(rawOrigin) == 0 || strings.TrimSpace(string(rawOrigin)) == "null" {
		return metadata, false
	}
	var origin map[string]json.RawMessage
	if err := json.Unmarshal(rawOrigin, &origin); err != nil || origin == nil {
		return metadata, false
	}
	if rawDelegated, ok := origin["delegated"]; ok && len(rawDelegated) > 0 {
		var delegated bool
		if err := json.Unmarshal(rawDelegated, &delegated); err == nil && delegated {
			return metadata, false
		}
	}
	if !taskSourceIsBotMainWorkspace(mainWS, sourceRef, meta, origin) {
		return metadata, false
	}
	origin["delegated"] = json.RawMessage("true")
	origin["main_workspace_id"] = json.RawMessage(strconv.FormatInt(mainWS, 10))
	encodedOrigin, err := json.Marshal(origin)
	if err != nil {
		return metadata, false
	}
	meta["im_origin"] = encodedOrigin
	encodedMeta, err := json.Marshal(meta)
	if err != nil {
		return metadata, false
	}
	return string(encodedMeta), true
}

// taskSourceIsBotMainWorkspace decides whether a task was created by the Bot's
// main conversation. An explicit source_ref is authoritative: workspace:<id>
// must equal the Bot main workspace, and any other non-empty source_ref (e.g.
// im:... from a direct IM task binding) is rejected. Only when source_ref is
// empty do we fall back to workspace evidence recorded in metadata.
func taskSourceIsBotMainWorkspace(mainWS int64, sourceRef string, meta, origin map[string]json.RawMessage) bool {
	ref := strings.TrimSpace(sourceRef)
	if ref != "" {
		wsID, ok := parseBotTaskWorkspaceSourceRef(ref)
		return ok && wsID == mainWS
	}
	if wsID, ok := metadataWorkspaceEvidence(origin); ok {
		return wsID == mainWS
	}
	if wsID, ok := metadataWorkspaceEvidence(meta); ok {
		return wsID == mainWS
	}
	return false
}

func parseBotTaskWorkspaceSourceRef(ref string) (int64, bool) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "workspace:") {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(ref, "workspace:"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// metadataWorkspaceEvidence looks for an originating workspace id recorded in
// metadata (known layouts only; avoids guessing from unrelated fields).
func metadataWorkspaceEvidence(obj map[string]json.RawMessage) (int64, bool) {
	if obj == nil {
		return 0, false
	}
	for _, key := range []string{"source_ref", "workspace_ref", "source_workspace_ref", "origin_source_ref"} {
		raw, ok := obj[key]
		if !ok || len(raw) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			continue
		}
		if id, ok := parseBotTaskWorkspaceSourceRef(s); ok {
			return id, true
		}
	}
	for _, key := range []string{"main_workspace_id", "source_workspace_id", "workspace_id"} {
		raw, ok := obj[key]
		if !ok || len(raw) == 0 {
			continue
		}
		var n int64
		if err := json.Unmarshal(raw, &n); err == nil && n > 0 {
			return n, true
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			s = strings.TrimSpace(s)
			if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
				return id, true
			}
			if id, ok := parseBotTaskWorkspaceSourceRef(s); ok {
				return id, true
			}
		}
	}
	return 0, false
}
