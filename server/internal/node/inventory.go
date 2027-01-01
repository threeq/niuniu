package node

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const inventorySampleLimit = 50

// InventoryDBPath resolves the read-only niuniu database used for inventory.
// An explicit path wins; otherwise <dataDir>/niuniu.db is used when present.
func InventoryDBPath(dataDir, explicit string) string {
	if explicit != "" {
		return explicit
	}
	return filepath.Join(dataDir, "niuniu.db")
}

// CollectInventory builds a read-only summary of Bots and tasks present in the
// local niuniu database. Missing, unreadable or incompatible databases yield an
// empty inventory rather than an error so inventory reporting never blocks the
// node. Existing Bots/tasks are limited to names/status/counts.
func CollectInventory(dataDir, explicitDBPath string) Inventory {
	inv := Inventory{
		GeneratedAt: time.Now().UTC(),
		Source:      "empty",
		Bots:        []InventoryBot{},
		Tasks:       []InventoryTask{},
	}
	dbPath := InventoryDBPath(dataDir, explicitDBPath)
	if dbPath == "" {
		return inv
	}
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return inv
	}
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return inv
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	u.RawQuery = "mode=ro&_pragma=busy_timeout(1000)"
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return inv
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	succeeded := false
	if rows, err := db.QueryContext(ctx, `SELECT id, name, status FROM bots ORDER BY id LIMIT ?`, inventorySampleLimit); err == nil {
		succeeded = true
		for rows.Next() {
			var b InventoryBot
			if err := rows.Scan(&b.ID, &b.Name, &b.Status); err != nil {
				break
			}
			b.Name = truncateName(b.Name)
			inv.Bots = append(inv.Bots, b)
		}
		_ = rows.Close()
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bots`).Scan(&inv.BotCount); err != nil {
		// bots table missing/unreadable: keep zero count
	}

	if rows, err := db.QueryContext(ctx,
		`SELECT id, COALESCE(title, ''), COALESCE(status, ''), COALESCE(kind, ''), COALESCE(bot_id, 0)
		 FROM sessions WHERE kind IN ('agent','terminal') ORDER BY id DESC LIMIT ?`,
		inventorySampleLimit); err == nil {
		succeeded = true
		for rows.Next() {
			var t InventoryTask
			if err := rows.Scan(&t.ID, &t.Title, &t.Status, &t.Kind, &t.BotID); err != nil {
				break
			}
			t.Title = truncateName(t.Title)
			inv.Tasks = append(inv.Tasks, t)
		}
		_ = rows.Close()
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE kind IN ('agent','terminal')`).Scan(&inv.TaskCount); err != nil {
		// sessions table missing/unreadable: keep zero count
	}
	if succeeded {
		inv.Source = "local_db"
	}
	return inv
}

func truncateName(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200])
	}
	return s
}
