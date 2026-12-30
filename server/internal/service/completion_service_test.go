package service

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/completion"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompletionService_SessionMetadataPolicyResolution(t *testing.T) {
	ctx := context.Background()
	db := openOrgTestDB(t)
	q := store.New(db)
	kanban := NewKanbanService(db, q, NewIssueActivityService(q), nil, nil)
	project, err := kanban.CreateProjectWithDefaults(ctx, "seeded", "", "user", 1)
	require.NoError(t, err)

	svc := NewCompletionService(db, q)
	res, err := db.ExecContext(ctx,
		`INSERT INTO sessions (project_id, kind, title, status, metadata) VALUES (?, 'agent', 'fresh', 'queued', ?)`,
		project.ID, `{"autohost":{"max_rounds":12}}`)
	require.NoError(t, err)
	sessionID, err := res.LastInsertId()
	require.NoError(t, err)
	effective, err := svc.ResolveSessionPolicy(ctx, sessionID)
	require.NoError(t, err)
	assert.Equal(t, completion.SourceSessionMetadata, effective.Source)
	assert.Equal(t, int64(12), effective.MaxRounds)

	plain, err := db.ExecContext(ctx,
		`INSERT INTO sessions (project_id, kind, title, status) VALUES (?, 'agent', 'plain', 'queued')`, project.ID)
	require.NoError(t, err)
	plainID, err := plain.LastInsertId()
	require.NoError(t, err)
	effective, err = svc.ResolveSessionPolicy(ctx, plainID)
	require.NoError(t, err)
	assert.Equal(t, completion.SourceDefault, effective.Source)
	assert.Equal(t, int64(20), effective.MaxRounds)
}

func TestCompletionService_ProjectCreationSucceedsWithDefaults(t *testing.T) {
	ctx := context.Background()
	db := openOrgTestDB(t)
	q := store.New(db)
	kanban := NewKanbanService(db, q, NewIssueActivityService(q), nil, nil)

	project, err := kanban.CreateProjectWithDefaults(ctx, "seeded", "", "user", 1)
	require.NoError(t, err)
	require.NotZero(t, project.ID)
}
