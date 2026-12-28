package store_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/pgtest"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// TestMigrateBotTaskIMOriginDelegatedBackfill covers task #47: historical
// tasks created by an IM-triggered Bot main conversation get
// metadata.im_origin.delegated=true / main_workspace_id, while direct IM task
// binding tasks, non-main workspace tasks and plain tasks are left untouched.
// Runs on both SQLite and PostgreSQL and is idempotent across re-runs.
func TestMigrateBotTaskIMOriginDelegatedBackfill(t *testing.T) {
	pgtest.ForEachDriver(t, func(t *testing.T, drv string) {
		db := openSchemaOnly(t, drv)
		w := store.Wrap(db)
		ctx := context.Background()

		mustExec(t, w, ctx, `INSERT INTO workspaces (id, name, path, owner_type, owner_id) VALUES
			(10, 'main-a', '/w/10', 'user', 1),
			(11, 'other-a', '/w/11', 'user', 1),
			(12, 'main-b', '/w/12', 'user', 1),
			(13, 'main-c', '/w/13', 'user', 1)`)
		mustExec(t, w, ctx, `INSERT INTO bots (id, owner_type, owner_id, name, main_workspace_id) VALUES
			(1, 'user', 1, 'bot-a', 10),
			(2, 'user', 1, 'bot-b', 12),
			(3, 'user', 1, 'bot-no-main', NULL)`)

		const (
			originMain = `{"channel_id":1,"channel_type":"lark","chat_id":"oc_main","external_message_id":"om_old","binding_id":5,"sender_id":"u1","sender_name":"Legacy","reply_policy":"final_only","custom_origin_field":{"kept":true}}`
			originIM   = `{"channel_id":1,"chat_id":"oc_task","external_message_id":"om_task","binding_id":6,"reply_policy":"final_only"}`
			// malformed JSON that still matches the LIKE prefilter.
			malformed = `{"im_origin":`
		)
		type seed struct {
			id        int64
			botID     int64
			status    string
			source    string
			sourceRef string
			metadata  string
		}
		seeds := []seed{
			{1, 1, "running", "bot", "workspace:10", `{"description":"keep me","other":{"n":1},"im_origin":` + originMain + `}`},
			{2, 1, "running", "im", "im:1:evt-1", `{"im_origin":` + originIM + `}`},
			{3, 1, "running", "bot", "workspace:11", `{"im_origin":` + originMain + `}`},
			{4, 1, "queued", "user", "", `{"description":"plain task"}`},
			{5, 1, "running", "bot", "workspace:10", `{"im_origin":{"channel_id":1,"chat_id":"oc_main","delegated":true,"main_workspace_id":10}}`},
			{6, 1, "done", "bot", "workspace:10", `{"im_origin":` + originMain + `}`},
			{7, 1, "cancelled", "bot", "workspace:10", `{"im_origin":` + originMain + `}`},
			{8, 2, "running", "bot", "workspace:10", `{"im_origin":` + originMain + `}`},
			{9, 1, "waiting_human", "bot", "", `{"source_ref":"workspace:10","im_origin":` + originMain + `}`},
			{10, 1, "running", "bot", "", `{"main_workspace_id":10,"im_origin":` + originMain + `}`},
			{11, 3, "running", "bot", "workspace:13", `{"im_origin":` + originMain + `}`},
			{12, 1, "running", "im", "", `{"binding_id":5,"channel_id":1,"chat_ext_id":"oc_flat","thread_ext_id":"","actor_ext_id":"u1","actor_name":"Flat","reply_policy":"final_only"}`},
			{13, 1, "running", "bot", "workspace:10", `{"im_origin":{"channel_id":1,"chat_id":"oc_main","delegated":false,"external_message_id":"om_13"}}`},
			{14, 1, "running", "bot", "workspace:10", malformed},
			{15, 1, "running", "bot", "workspace:abc", `{"im_origin":` + originMain + `}`},
		}
		for _, s := range seeds {
			mustExec(t, w, ctx,
				`INSERT INTO bot_tasks (id, bot_id, owner_type, owner_id, task_type, title, status, source, source_ref, metadata)
				 VALUES (?, ?, 'user', 1, 'agent', ?, ?, ?, ?, ?)`,
				s.id, s.botID, "task-"+string(rune('0'+s.id%10)), s.status, s.source, s.sourceRef, s.metadata)
		}

		store.Migrate(db)

		readMetadata := func(id int64) string {
			var raw string
			mustScan(t, w, ctx, `SELECT metadata FROM bot_tasks WHERE id = ?`, []any{id}, &raw)
			return raw
		}
		readStatus := func(id int64) string {
			var status string
			mustScan(t, w, ctx, `SELECT status FROM bot_tasks WHERE id = ?`, []any{id}, &status)
			return status
		}
		decode := func(id int64) map[string]any {
			var m map[string]any
			if err := json.Unmarshal([]byte(readMetadata(id)), &m); err != nil {
				t.Fatalf("task %d metadata is not valid JSON: %v", id, err)
			}
			return m
		}
		assertDelegated := func(id int64, wantMain float64) {
			t.Helper()
			m := decode(id)
			origin, ok := m["im_origin"].(map[string]any)
			if !ok {
				t.Fatalf("task %d missing im_origin object: %s", id, readMetadata(id))
			}
			if origin["delegated"] != true {
				t.Fatalf("task %d im_origin.delegated = %v, want true (%s)", id, origin["delegated"], readMetadata(id))
			}
			if origin["main_workspace_id"] != wantMain {
				t.Fatalf("task %d im_origin.main_workspace_id = %v, want %v (%s)", id, origin["main_workspace_id"], wantMain, readMetadata(id))
			}
		}
		assertUnchanged := func(id int64, want string) {
			t.Helper()
			if got := readMetadata(id); got != want {
				t.Fatalf("task %d metadata changed unexpectedly:\n got: %s\nwant: %s", id, got, want)
			}
		}

		// 1. Legacy main-conversation delegated task: marker added, all other
		// metadata / im_origin fields preserved, status untouched.
		assertDelegated(1, 10)
		m1 := decode(1)
		if m1["description"] != "keep me" {
			t.Fatalf("task 1 description lost: %v", m1["description"])
		}
		if other, ok := m1["other"].(map[string]any); !ok || other["n"] != float64(1) {
			t.Fatalf("task 1 unknown top-level field lost: %v", m1["other"])
		}
		o1 := m1["im_origin"].(map[string]any)
		if o1["external_message_id"] != "om_old" || o1["reply_policy"] != "final_only" || o1["sender_name"] != "Legacy" {
			t.Fatalf("task 1 legacy im_origin fields lost: %v", o1)
		}
		if u, ok := o1["custom_origin_field"].(map[string]any); !ok || u["kept"] != true {
			t.Fatalf("task 1 unknown im_origin field lost: %v", o1["custom_origin_field"])
		}
		if readStatus(1) != "running" {
			t.Fatalf("task 1 status changed: %s", readStatus(1))
		}

		// 2. Direct IM task binding task must NOT be marked delegated.
		assertUnchanged(2, `{"im_origin":`+originIM+`}`)
		// 3. Non-main workspace source_ref must NOT be marked.
		assertUnchanged(3, `{"im_origin":`+originMain+`}`)
		// 4. Plain task without im_origin untouched.
		assertUnchanged(4, `{"description":"plain task"}`)
		// 5. Already delegated task skipped verbatim.
		assertUnchanged(5, `{"im_origin":{"channel_id":1,"chat_id":"oc_main","delegated":true,"main_workspace_id":10}}`)
		// 6/7. Terminal historical tasks are backfilled (no messages emitted) and
		// keep their status.
		assertDelegated(6, 10)
		assertDelegated(7, 10)
		if readStatus(6) != "done" || readStatus(7) != "cancelled" {
			t.Fatalf("terminal statuses changed: done=%s cancelled=%s", readStatus(6), readStatus(7))
		}
		// 8. Bot main workspace mismatch must NOT be marked.
		assertUnchanged(8, `{"im_origin":`+originMain+`}`)
		// 9/10. Empty source_ref falls back to metadata workspace evidence.
		assertDelegated(9, 10)
		assertDelegated(10, 10)
		// 11. Bot without main workspace skipped.
		assertUnchanged(11, `{"im_origin":`+originMain+`}`)
		// 12. Legacy flat direct IM metadata untouched.
		assertUnchanged(12, `{"binding_id":5,"channel_id":1,"chat_ext_id":"oc_flat","thread_ext_id":"","actor_ext_id":"u1","actor_name":"Flat","reply_policy":"final_only"}`)
		// 13. Explicit delegated=false gets marked true.
		assertDelegated(13, 10)
		// 14. Malformed metadata skipped without failing the migration.
		assertUnchanged(14, malformed)
		// 15. Unparseable workspace ref skipped.
		assertUnchanged(15, `{"im_origin":`+originMain+`}`)

		// Migration marker recorded.
		var marked int
		mustScan(t, w, ctx, `SELECT COUNT(*) FROM schema_migrations WHERE key = 'bot_task_im_origin_delegated_backfill_v1'`, nil, &marked)
		if marked != 1 {
			t.Fatalf("migration marker count = %d, want 1", marked)
		}

		// Idempotent: clearing the marker and re-running leaves every row's
		// metadata byte-for-byte identical.
		before := map[int64]string{}
		for _, s := range seeds {
			before[s.id] = readMetadata(s.id)
		}
		mustExec(t, w, ctx, `DELETE FROM schema_migrations WHERE key = 'bot_task_im_origin_delegated_backfill_v1'`)
		store.Migrate(db)
		for _, s := range seeds {
			if got := readMetadata(s.id); got != before[s.id] {
				t.Fatalf("re-run changed task %d metadata:\n got: %s\nwant: %s", s.id, got, before[s.id])
			}
		}
	})
}
