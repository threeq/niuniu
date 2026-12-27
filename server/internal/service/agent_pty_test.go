package service

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgentManager_StartRejectsUnsupportedPTYCliTypes asserts niuniu and dsh
// are refused with a clear capability error instead of silently falling
// through to the Claude command. No CLI process is spawned.
func TestAgentManager_StartRejectsUnsupportedPTYCliTypes(t *testing.T) {
	ctx := context.Background()
	db := setupSceneTestDB(t)
	q := store.New(db)
	dataDir := t.TempDir()

	for _, cliType := range []string{"niuniu", "dsh"} {
		t.Run(cliType, func(t *testing.T) {
			ws := createTestWorkspace(t, db, dataDir)
			setWorkspaceCliType(t, db, ws.ID, cliType)

			// A configured claude command proves the rejection happens before
			// any command resolution/spawn.
			m := NewAgentManager(q, &config.AgentConfig{
				ClaudeCode: config.ClaudeCodeConfig{Command: "false"},
			})

			err := m.Start(ctx, ws.ID, ws.Path, "", 0)
			require.ErrorIs(t, err, ErrAgentPTYUnsupported)
			assert.Contains(t, err.Error(), cliType)
			assert.Contains(t, err.Error(), "chat")

			_, running := m.GetProcess(ws.ID)
			assert.False(t, running, "no PTY process may be started")

			cur, gerr := q.GetWorkspace(ctx, ws.ID)
			require.NoError(t, gerr)
			assert.NotEqual(t, "running", cur.AgentStatus.String)
		})
	}
}
