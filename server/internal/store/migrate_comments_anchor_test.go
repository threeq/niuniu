package store

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// Session unification: comments moved to session_comments with session_id.
func TestSchema_SessionCommentsHasAnchorAndResolvedColumns(t *testing.T) {
	db := openSchemaSeededDB(t)

	rows, err := db.Query(`SELECT name FROM pragma_table_info('session_comments')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		have[name] = true
	}
	for _, col := range []string{
		"session_id", "side", "commit_sha", "blob_sha", "context_lines",
		"resolved", "resolved_at", "resolved_by",
	} {
		if !have[col] {
			t.Errorf("fresh schema.sql is missing session_comments.%s", col)
		}
	}
}

// resolved and sent_to_agent are ORTHOGONAL: delivery is not a verdict.
func TestComments_ResolvedAndSentToAgentAreIndependent(t *testing.T) {
	db := openSchemaSeededDB(t)
	Migrate(db)
	if _, err := db.Exec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (1, 'p', 'user', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, title, path, kind, project_id, owner_type, owner_id) VALUES (1, 'ws', '/ws', 'agent', 1, 'user', 1)`); err != nil {
		t.Fatal(err)
	}
	q := New(db)
	ctx := t.Context()

	c, err := q.CreateSessionComment(ctx, CreateSessionCommentParams{
		SessionID: 1, Repo: "niuniu", FilePath: "a.go",
		LineNumber: sql.NullInt64{Int64: 42, Valid: true},
		Content:    "fix this", Side: "new",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Delivering must NOT resolve.
	if err := q.MarkSessionCommentSent(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	var sent, resolved bool
	if err := db.QueryRow(`SELECT sent_to_agent, resolved FROM session_comments WHERE id = ?`, c.ID).Scan(&sent, &resolved); err != nil {
		t.Fatal(err)
	}
	if !sent || resolved {
		t.Fatalf("after send: sent=%v resolved=%v, want true/false", sent, resolved)
	}

	if _, err := q.ResolveSessionComment(ctx, ResolveSessionCommentParams{ResolvedBy: "alice", ID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT sent_to_agent, resolved FROM session_comments WHERE id = ?`, c.ID).Scan(&sent, &resolved); err != nil {
		t.Fatal(err)
	}
	if !sent || !resolved {
		t.Fatalf("after resolve: sent=%v resolved=%v, want true/true", sent, resolved)
	}

	if _, err := q.UnresolveSessionComment(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT resolved FROM session_comments WHERE id = ?`, c.ID).Scan(&resolved); err != nil {
		t.Fatal(err)
	}
	if resolved {
		t.Fatalf("after unresolve: resolved=true, want false")
	}
}
