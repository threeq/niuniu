package service

import (
	"context"
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestSetStrictMCP(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)
	q := store.New(db)

	// seed a minimal project/column/issue/workspace
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p-strict-mcp", OwnerType: "user"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	ws, err := q.CreateSession(ctx, store.CreateSessionParams{
		Kind:      "agent",
		ProjectID: sql.NullInt64{Int64: proj.ID, Valid: true},
		Title:     "ws-strict-mcp",
		Path:      t.TempDir(),
		Status:    "queued",
		OwnerType: "user",
		OwnerID:   0,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svc := NewSessionService(q, db, nil, t.TempDir(), nil, nil)

	if err := svc.SetStrictMCP(ctx, ws.ID, true); err != nil {
		t.Fatalf("SetStrictMCP: %v", err)
	}
	got, err := q.GetSession(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.StrictMcpConfig != 1 {
		t.Fatalf("strict_mcp_config = %d, want 1", got.StrictMcpConfig)
	}
	if err := svc.SetStrictMCP(ctx, ws.ID, false); err != nil {
		t.Fatal(err)
	}
	got, _ = q.GetSession(ctx, ws.ID)
	if got.StrictMcpConfig != 0 {
		t.Fatalf("strict_mcp_config = %d, want 0", got.StrictMcpConfig)
	}
}
