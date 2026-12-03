package dsh

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStartFallsBackToNewWhenCwdMismatch pins design §7.4 / §12: a persisted
// session that belongs to another cwd must not fail the start. The backend opens
// a fresh session instead and reports Resumed()==false so the host can warn that
// the prior context was not restored.
func TestStartFallsBackToNewWhenCwdMismatch(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "cwd-mismatch", func(o *Options) {
		o.ResumeSessionID = "sess-resume"
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	assert.False(t, be.Resumed(), "mismatched cwd must not resume the old session")
	require.Error(t, be.ResumeError(), "the failed resume must be surfaced for the banner")
	assert.Contains(t, be.ResumeError().Error(), "cwd")
	assert.Equal(t, "sess-fake-1", be.SessionID(), "a new session must be opened")
}

// TestStartFallsBackToNewWhenSessionMissing covers the other half of the
// fallback: a session id that no longer exists must also degrade to a new
// session rather than failing the turn.
func TestStartFallsBackToNewWhenSessionMissing(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "text-only", func(o *Options) {
		o.ResumeSessionID = "sess-tombstoned"
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	assert.False(t, be.Resumed())
	require.Error(t, be.ResumeError())
	assert.Contains(t, be.ResumeError().Error(), "not resumable")
	assert.Equal(t, "sess-fake-1", be.SessionID())
}

// TestDSHCleanup pins the workspace-delete boundary: only the target
// <BaseDir>/dsh/<workspaceID> tree is removed; sibling workspaces and unrelated
// files under the owner root survive, and a missing tree is success (idempotent).
func TestDSHCleanup(t *testing.T) {
	base := t.TempDir()
	providers := []sceneenv.DSHProvider{testProvider(1)}

	target, err := GenerateHome(HomeOptions{
		WorkspaceID: 42,
		BaseDir:     base,
		Providers:   providers,
	})
	require.NoError(t, err)
	sibling, err := GenerateHome(HomeOptions{
		WorkspaceID: 43,
		BaseDir:     base,
		Providers:   providers,
	})
	require.NoError(t, err)

	keepFile := filepath.Join(base, "keep.txt")
	require.NoError(t, os.WriteFile(keepFile, []byte("keep"), 0o600))

	require.Equal(t, filepath.Join(base, "dsh", "42"), WorkspaceHomeRoot(base, 42))

	require.NoError(t, RemoveWorkspaceHome(base, 42))
	_, statErr := os.Stat(filepath.Dir(target.Home))
	assert.True(t, os.IsNotExist(statErr), "target DSH home must be gone: %v", statErr)

	// Sibling workspace home and unrelated owner-root files stay intact.
	_, err = os.Stat(sibling.PatchFile)
	require.NoError(t, err, "sibling DSH home must not be deleted")
	_, err = os.Stat(keepFile)
	require.NoError(t, err, "unrelated files must not be deleted")

	// Idempotent: deleting a workspace whose home never existed is success.
	require.NoError(t, RemoveWorkspaceHome(base, 999))
}
