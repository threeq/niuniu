package service

import (
	"context"
	"testing"
)

func TestWorkspaceService_AlertableUserIDs(t *testing.T) {
	svc, db := newWorkspaceServiceForTest(t)
	ctx := context.Background()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}

	mustExec(`INSERT INTO users (id, username, password_hash, display_name) VALUES
		(1, 'alice', 'x', 'Alice'),
		(2, 'bob',   'x', 'Bob')`)
	mustExec(`INSERT INTO projects (id, name, owner_type, owner_id) VALUES (10, 'p', 'org', 5)`)
	mustExec(`INSERT INTO sessions (id, project_id, title, path, owner_type, owner_id, created_by, kind) VALUES
		(101, 10, 'w1', '/w1', 'org', 5, 1, 'agent'),
		(102, 10, 'w2', '/w2', 'org', 5, NULL, 'agent'),
		(103, 10, 'w3', '/w3', 'org', 5, 2, 'agent')`)

	cases := []struct {
		name string
		wsID int64
		want []int64
	}{
		{"creator only", 101, []int64{1}},
		{"no creator", 102, []int64{}},
		{"creator bob", 103, []int64{2}},
		{"workspaceID <= 0", 0, []int64{}},
		{"unknown workspace", 999, []int64{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.AlertableUserIDs(ctx, tc.wsID)
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if got == nil {
				t.Errorf("got nil, want []int64{} (use empty slice not nil)")
				got = []int64{}
			}
			if !setEq(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func setEq(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[int64]int{}
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		seen[v]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}
