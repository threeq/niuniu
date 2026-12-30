package testing

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// tempDirOnce caches a per-env temp directory so repeated TempPath calls
// land siblings in the same directory. The directory is allocated lazily
// from the *first* testing.T that calls TempPath, and reused for all
// subsequent calls — t.TempDir() registers cleanup on the original t.
var (
	tempDirMu   sync.Mutex
	tempDirsFor = map[*IsolationEnv]string{}
)

// Queries returns a sqlc *Queries bound to e.DB. Convenience wrapper so
// fixture helpers and tests don't need to import store.New everywhere.
func (e *IsolationEnv) Queries() *store.Queries {
	return store.New(e.DB)
}

// TempPath returns a path under a per-env temp directory with the given
// basename. The directory is created lazily on first call (via t.TempDir(),
// so cleanup is automatic) and reused for subsequent calls — keeping
// related fixture files (e.g. "secret", "secret.bak") under one root.
func (e *IsolationEnv) TempPath(t *testing.T, name string) string {
	t.Helper()
	tempDirMu.Lock()
	defer tempDirMu.Unlock()
	dir, ok := tempDirsFor[e]
	if !ok {
		dir = t.TempDir()
		tempDirsFor[e] = dir
		t.Cleanup(func() {
			tempDirMu.Lock()
			delete(tempDirsFor, e)
			tempDirMu.Unlock()
		})
	}
	return filepath.Join(dir, name)
}

// NewProject creates a project owned by ownerUserID (owner_type='user') and
// returns the inserted row. Status defaults to 'active' (per CreateProject).
func (e *IsolationEnv) NewProject(t *testing.T, ownerUserID int64, name string) store.Project {
	t.Helper()
	p, err := e.Queries().CreateProject(context.Background(), store.CreateProjectParams{
		Name:      name,
		OwnerType: "user",
		OwnerID:   ownerUserID,
	})
	if err != nil {
		t.Fatalf("NewProject(%q): %v", name, err)
	}
	return p
}
