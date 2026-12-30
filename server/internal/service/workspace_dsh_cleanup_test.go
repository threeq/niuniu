package service

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

// TestWorkspaceDeleteCleansDSHHome pins the runtime cleanup boundary at the
// service layer (design §7.3 / §12): deleting a workspace removes only its
// <data dir>/users/<owner>/dsh/<workspaceID> tree and leaves sibling DSH homes
// and unrelated owner files alone. Archive must NOT delete the home (it only
// stops the process and keeps the data resumable).
func TestWorkspaceDeleteCleansDSHHome(t *testing.T) {
	ctx := context.Background()
	svc, db := newWorkspaceServiceForTest(t)
	db.SetMaxOpenConns(1)

	proj, err := svc.q.CreateProject(ctx, store.CreateProjectParams{Name: "dsh-p", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	create := func(name string) int64 {
		res, err := svc.Create(ctx, CreateWorkspaceInput{
			ProjectID: &proj.ID,
			Name:      name,
			OwnerType: "user",
			OwnerID:   1,
			NoRepo:    true,
		})
		require.NoError(t, err)
		return res.Workspace.ID
	}
	targetID := create("ws-dsh-target")
	siblingID := create("ws-dsh-sibling")

	ownerRoot := filepath.Join(svc.dataDir, "users", "1")
	targetHome := filepath.Join(ownerRoot, "dsh", strconv.FormatInt(targetID, 10))
	siblingHome := filepath.Join(ownerRoot, "dsh", strconv.FormatInt(siblingID, 10))
	require.NoError(t, os.MkdirAll(filepath.Join(targetHome, "home"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(targetHome, "patch.yml"), []byte("x"), 0o600))
	require.NoError(t, os.MkdirAll(siblingHome, 0o700))
	keep := filepath.Join(ownerRoot, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))

	// Archive keeps the DSH home: only the process/session stops.
	require.NoError(t, svc.Archive(ctx, targetID))
	_, err = os.Stat(targetHome)
	require.NoError(t, err, "archive must not delete the DSH home")

	// A real delete removes it (archived rows still go through performDelete).
	require.NoError(t, svc.Delete(ctx, targetID))
	_, err = os.Stat(targetHome)
	require.True(t, os.IsNotExist(err), "delete must remove the DSH home: %v", err)
	_, err = os.Stat(siblingHome)
	require.NoError(t, err, "sibling DSH home must survive")
	_, err = os.Stat(keep)
	require.NoError(t, err, "unrelated owner files must survive")
}
