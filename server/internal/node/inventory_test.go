package node

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
)

func newTestIdentity() (*StoredIdentity, error) {
	id, err := pairingcrypto.GenerateIdentity()
	if err != nil {
		return nil, err
	}
	return &StoredIdentity{Identity: id, Fingerprint: ComputeFingerprint(id.EdPub), Path: "memory"}, nil
}

func TestCollectInventory_ReadOnlySummary(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "niuniu.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE bots (id INTEGER PRIMARY KEY, name TEXT, status TEXT)`,
		`CREATE TABLE sessions (id INTEGER PRIMARY KEY, kind TEXT, title TEXT, status TEXT, bot_id INTEGER)`,
		`INSERT INTO bots (id, name, status) VALUES (1, 'alpha', 'active')`,
		`INSERT INTO bots (id, name, status) VALUES (2, 'beta', 'archived')`,
		`INSERT INTO sessions (id, kind, title, status, bot_id) VALUES (10, 'main', 'main session', 'idle', 1)`,
		`INSERT INTO sessions (id, kind, title, status, bot_id) VALUES (11, 'agent', 'build feature', 'running', 1)`,
		`INSERT INTO sessions (id, kind, title, status, bot_id) VALUES (12, 'terminal', 'run tests', 'queued', 2)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	inv := CollectInventory(dir, dbPath)
	if inv.Source != "local_db" {
		t.Fatalf("source = %q, want local_db", inv.Source)
	}
	if inv.BotCount != 2 || inv.TaskCount != 2 {
		t.Fatalf("counts = bots:%d tasks:%d, want 2/2", inv.BotCount, inv.TaskCount)
	}
	if len(inv.Bots) != 2 || inv.Bots[0].Name != "alpha" || inv.Bots[1].Status != "archived" {
		t.Fatalf("unexpected bots: %+v", inv.Bots)
	}
	if len(inv.Tasks) != 2 || inv.Tasks[0].Title != "run tests" || inv.Tasks[1].Kind != "agent" {
		t.Fatalf("unexpected tasks: %+v", inv.Tasks)
	}
	if inv.GeneratedAt.IsZero() {
		t.Fatal("generated_at should be set")
	}

	// Default path under data dir is discovered when explicit path is empty.
	invDefault := CollectInventory(dir, "")
	if invDefault.Source != "local_db" || invDefault.BotCount != 2 {
		t.Fatalf("default path inventory = %+v", invDefault)
	}
}

func TestCollectInventory_MissingAndCorruptDB(t *testing.T) {
	dir := t.TempDir()
	inv := CollectInventory(dir, filepath.Join(dir, "missing.db"))
	if inv.Source != "empty" || inv.BotCount != 0 || inv.TaskCount != 0 || len(inv.Bots) != 0 || len(inv.Tasks) != 0 {
		t.Fatalf("missing db inventory = %+v", inv)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); !os.IsNotExist(err) {
		t.Fatal("inventory collection must not create the database file")
	}

	bad := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(bad, []byte("not a sqlite database at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	invBad := CollectInventory(dir, bad)
	if invBad.Source != "empty" || invBad.BotCount != 0 || invBad.TaskCount != 0 {
		t.Fatalf("corrupt db inventory = %+v", invBad)
	}
}
