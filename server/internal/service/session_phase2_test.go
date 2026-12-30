package service_test

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

func TestSessionStateMachine_TransitionsAndKindRules(t *testing.T) {
	valid := [][3]string{
		{service.SessionKindAgent, service.SessionStatusQueued, service.SessionStatusRunning},
		{service.SessionKindAgent, service.SessionStatusRunning, service.SessionStatusNeedsReview},
		{service.SessionKindAgent, service.SessionStatusRunning, service.SessionStatusWaitingHuman},
		{service.SessionKindAgent, service.SessionStatusNeedsReview, service.SessionStatusDone},
		{service.SessionKindAgent, service.SessionStatusDone, service.SessionStatusQueued},
		{service.SessionKindAgent, service.SessionStatusFailed, service.SessionStatusQueued},
		{service.SessionKindAgent, service.SessionStatusCancelled, service.SessionStatusBlocked},
		{service.SessionKindAgent, service.SessionStatusArchived, service.SessionStatusQueued},
		{service.SessionKindTerminal, service.SessionStatusQueued, service.SessionStatusRunning},
		{service.SessionKindTerminal, service.SessionStatusWaitingHuman, service.SessionStatusRunning},
		{service.SessionKindMain, service.SessionStatusQueued, service.SessionStatusRunning},
		{service.SessionKindMain, service.SessionStatusRunning, service.SessionStatusAttention},
	}
	for _, tc := range valid {
		require.NoErrorf(t, service.ValidateSessionTransition(tc[0], tc[1], tc[2]), "%s %s->%s", tc[0], tc[1], tc[2])
	}

	invalid := [][3]string{
		{service.SessionKindAgent, service.SessionStatusQueued, service.SessionStatusFailed},
		{service.SessionKindAgent, service.SessionStatusBlocked, service.SessionStatusDone},
		{service.SessionKindAgent, service.SessionStatusBlocked, service.SessionStatusFailed},
		{service.SessionKindAgent, service.SessionStatusArchived, service.SessionStatusRunning},
		{service.SessionKindAgent, service.SessionStatusRunning, service.SessionStatusQueued},
		{service.SessionKindAgent, "bogus", service.SessionStatusRunning},
		{service.SessionKindTerminal, service.SessionStatusRunning, service.SessionStatusNeedsReview},
		{service.SessionKindTerminal, service.SessionStatusQueued, service.SessionStatusAttention},
		{service.SessionKindMain, service.SessionStatusRunning, service.SessionStatusFailed},
		{service.SessionKindMain, service.SessionStatusQueued, service.SessionStatusDone},
	}
	for _, tc := range invalid {
		err := service.ValidateSessionTransition(tc[0], tc[1], tc[2])
		require.Errorf(t, err, "%s %s->%s should be rejected", tc[0], tc[1], tc[2])
	}

	require.True(t, service.IsValidSessionKind(service.SessionKindAgent))
	require.False(t, service.IsValidSessionKind("task"))
	require.True(t, service.IsValidSessionStatus(service.SessionStatusWaitingHuman))
	require.False(t, service.IsValidSessionStatus("completed"))
	require.True(t, service.IsTerminalSessionStatus(service.SessionStatusFailed))
	require.False(t, service.IsTerminalSessionStatus(service.SessionStatusArchived))
	require.True(t, service.IsActiveSessionStatus(service.SessionStatusRunning))
	require.False(t, service.IsActiveSessionStatus(service.SessionStatusQueued))
}

func newSessionPhase2Env(t *testing.T) (*service.SessionService, *store.Queries, *sql.DB, int64, int64) {
	t.Helper()
	ctx := context.Background()
	db, q := setupMarkDoneDB(t)
	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	res, err := db.ExecContext(ctx, `INSERT INTO bots (name, owner_type, owner_id) VALUES ('b', 'user', 1)`)
	require.NoError(t, err)
	botID, err := res.LastInsertId()
	require.NoError(t, err)
	svc := service.NewSessionService(q, db, &config.WorkspaceConfig{BaseDir: t.TempDir()}, t.TempDir(), nil, nil)
	return svc, q, db, proj.ID, botID
}

func TestSessionServiceCreate_ConstraintsAndMainUniqueness(t *testing.T) {
	ctx := context.Background()
	svc, q, db, projectID, botID := newSessionPhase2Env(t)

	// project_id OR bot_id must be present.
	_, err := svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, Name: "none", NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionProjectRequired)

	// Invalid kind/source/metadata rejected.
	_, err = svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, ProjectID: &projectID, Kind: "bogus", NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionInvalidKind)
	_, err = svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, ProjectID: &projectID, Metadata: "[]", NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionInvalidMetadata)

	// kind=main requires bot_id and project_id NULL.
	_, err = svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, ProjectID: &projectID, Kind: service.SessionKindMain, NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionMainKindRule)
	_, err = svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, BotID: &botID, ProjectID: &projectID, Kind: service.SessionKindMain, NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionMainKindRule)

	// project_id+bot_id requires bot_projects hard ACL.
	_, err = svc.Create(ctx, service.CreateSessionInput{OwnerType: "user", OwnerID: 1, BotID: &botID, ProjectID: &projectID, Kind: service.SessionKindAgent, NoRepo: true})
	require.ErrorIs(t, err, service.ErrSessionBotProjectACL)
	_, err = db.ExecContext(ctx, `INSERT INTO bot_projects (bot_id, project_id) VALUES (?, ?)`, botID, projectID)
	require.NoError(t, err)

	created, err := svc.Create(ctx, service.CreateSessionInput{
		OwnerType: "user", OwnerID: 1, BotID: &botID, ProjectID: &projectID,
		Kind: service.SessionKindAgent, Name: "linked", Source: service.SessionSourceBot,
		SourceRef: "workspace:1", GoalCondition: "goal", ContractJSON: `{"goal":"g"}`,
		AutoStart: true, Metadata: `{"autohost":{"stop_on_decision":false}}`, NoRepo: true,
	})
	require.NoError(t, err)
	require.Equal(t, service.SessionKindAgent, created.Workspace.Kind)
	require.Equal(t, service.SessionStatusQueued, created.Workspace.Status)
	require.Equal(t, service.SessionSourceBot, created.Workspace.Source)
	require.Equal(t, "goal", created.Workspace.GoalCondition)
	got, err := q.GetSession(ctx, created.Workspace.ID)
	require.NoError(t, err)
	require.Equal(t, "goal", got.GoalCondition)
	require.Equal(t, `{"goal":"g"}`, got.ContractJson)
	require.Contains(t, got.Metadata, "autohost")

	// kind=main is unique per Bot.
	main, err := svc.Create(ctx, service.CreateSessionInput{
		OwnerType: "user", OwnerID: 1, BotID: &botID, Kind: service.SessionKindMain,
		Name: "main", Source: service.SessionSourceBot, NoRepo: true,
	})
	require.NoError(t, err)
	require.Equal(t, service.SessionKindMain, main.Workspace.Kind)
	require.False(t, main.Workspace.ProjectID.Valid)
	_, err = svc.Create(ctx, service.CreateSessionInput{
		OwnerType: "user", OwnerID: 1, BotID: &botID, Kind: service.SessionKindMain,
		Name: "main2", NoRepo: true,
	})
	require.Error(t, err)
}

func TestMarkSessionDone_ConcurrentFinalize(t *testing.T) {
	ctx := context.Background()
	ops, _, q, wsID := setupMarkDoneTest(t, service.SessionStatusNeedsReview)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ops.MarkSessionDone(ctx, wsID)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	ws, err := q.GetSession(ctx, wsID)
	require.NoError(t, err)
	require.Equal(t, service.SessionStatusDone, ws.Status)
}
