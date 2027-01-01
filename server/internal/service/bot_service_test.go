package service_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type botTestEnv struct {
	db      *sql.DB
	q       *store.Queries
	svc     *service.BotService
	wsSvc   *service.SessionService
	dataDir string
	ctx     context.Context
	owner1  service.OwnerRef
	owner2  service.OwnerRef
	p1      store.Project
	p2      store.Project
	p3      store.Project
	other   store.Project
}

func newBotTestEnv(t *testing.T) *botTestEnv {
	t.Helper()
	db, q := testutil.SetupDBRaw(t)
	ctx := context.Background()
	owner1 := service.OwnerRef{Type: "user", ID: 1}
	owner2 := service.OwnerRef{Type: "user", ID: 2}

	createProject := func(name string, owner service.OwnerRef) store.Project {
		p, err := q.CreateProject(ctx, store.CreateProjectParams{
			Name: name, OwnerType: owner.Type, OwnerID: owner.ID,
		})
		require.NoError(t, err)
		return p
	}
	p1 := createProject("p1", owner1)
	p2 := createProject("p2", owner1)
	p3 := createProject("p3", owner1)
	other := createProject("other", owner2)

	authz := service.NewAuthz(q, db)
	dataDir := t.TempDir()
	wsSvc := service.NewSessionService(q, db, &config.WorkspaceConfig{
		BaseDir: filepath.Join(dataDir, "workspaces"),
	}, dataDir, nil, authz)
	svc := service.NewBotService(q, db, authz)
	svc.SetWorkspaceService(wsSvc)
	return &botTestEnv{
		db: db, q: q, svc: svc, wsSvc: wsSvc, dataDir: dataDir, ctx: ctx,
		owner1: owner1, owner2: owner2,
		p1: p1, p2: p2, p3: p3, other: other,
	}
}

func (e *botTestEnv) newWorkspace(t *testing.T, owner service.OwnerRef, name string) store.Session {
	t.Helper()
	projectID := e.p1.ID
	if owner != e.owner1 {
		projectID = e.other.ID
	}
	w, err := e.q.CreateSession(e.ctx, store.CreateSessionParams{
		ProjectID: sql.NullInt64{Int64: projectID, Valid: true},
		Title:     name, Path: "/tmp/" + name, Status: "queued",
		OwnerType: owner.Type, OwnerID: owner.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	return w
}

func (e *botTestEnv) newBot(t *testing.T, owner service.OwnerRef, name string, mut ...func(*service.CreateBotInput)) store.Bot {
	t.Helper()
	in := service.CreateBotInput{Owner: owner, Name: name}
	for _, fn := range mut {
		fn(&in)
	}
	b, err := e.svc.CreateBot(e.ctx, in)
	require.NoError(t, err)
	return b
}

func TestBotService_CRUDAndSettings(t *testing.T) {
	e := newBotTestEnv(t)

	bot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner:            e.owner1,
		Name:             " 运营助手 ",
		Description:      "desc",
		Avatar:           "avatar.png",
		DefaultProjectID: int64Ptr(e.p1.ID),
		Settings:         `{"model":"claude-sonnet-5-5","language":"zh-CN"}`,
		ProjectIDs:       []int64{e.p1.ID, e.p2.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, "运营助手", bot.Name)
	assert.Equal(t, "active", bot.Status)
	assert.Equal(t, e.owner1.Type, bot.OwnerType)
	assert.Equal(t, e.owner1.ID, bot.OwnerID)
	assert.True(t, bot.DefaultProjectID.Valid)
	assert.Equal(t, e.p1.ID, bot.DefaultProjectID.Int64)
	assert.True(t, bot.MainSessionID.Valid)
	mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
	require.NoError(t, err)
	assert.False(t, mainWS.ProjectID.Valid, "main workspace must not be bound to a project")
	assert.Equal(t, "main", mainWS.Kind)
	assert.Equal(t, e.owner1.Type, mainWS.OwnerType)
	assert.Equal(t, e.owner1.ID, mainWS.OwnerID)
	assert.Contains(t, mainWS.Title, "主对话")
	assert.NotEqual(t, mainWS.Path, "")
	assert.Contains(t, bot.Settings, `"model":"claude-sonnet-5-5"`)

	links, err := e.svc.ListBotProjects(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	require.Len(t, links, 2)
	defaultCount := 0
	for _, l := range links {
		if l.IsDefault == 1 {
			defaultCount++
			assert.Equal(t, e.p1.ID, l.ProjectID)
		}
	}
	assert.Equal(t, 1, defaultCount)

	// Update partial fields, status and settings.
	name := "新名字"
	status := service.BotStatusPaused
	settings := `{"model":"claude-opus-5-5"}`
	updated, err := e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{
		Name: &name, Status: &status, Settings: &settings,
	})
	require.NoError(t, err)
	assert.Equal(t, "新名字", updated.Name)
	assert.Equal(t, service.BotStatusPaused, updated.Status)
	assert.Contains(t, updated.Settings, "claude-opus-5-5")

	// Reject secret-looking settings.
	badSettings := `{"api_key":"sk-123"}`
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &badSettings})
	assert.ErrorIs(t, err, service.ErrBotSensitiveSetting)
	_, err = e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: e.owner1, Name: "bad", Settings: `{"nested":{"password":"x"}}`,
	})
	assert.ErrorIs(t, err, service.ErrBotSensitiveSetting)
	// Secret-shaped values are rejected even under benign keys (soul/policy
	// values are injected into Chat contexts).
	for _, badValue := range []string{
		`{"model":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}`,
		`{"soul_core":"token ghp_abcdefghijklmnopqrstuvwxyz0123456789"}`,
		`{"working_policy":"password=hunter2"}`,
	} {
		_, err = e.svc.CreateBot(e.ctx, service.CreateBotInput{
			Owner: e.owner1, Name: "bad-value", Settings: badValue,
		})
		assert.ErrorIs(t, err, service.ErrBotSensitiveSetting, badValue)
	}
	_, err = e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: e.owner1, Name: "bad", Settings: `["not","an","object"]`,
	})
	assert.ErrorIs(t, err, service.ErrBotInvalidSettings)

	// Invalid status.
	badStatus := "bogus"
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Status: &badStatus})
	assert.ErrorIs(t, err, service.ErrBotInvalidStatus)

	// Owner isolation: another owner cannot read, update, list or delete.
	_, err = e.svc.GetBot(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.UpdateBot(e.ctx, e.owner2, bot.ID, service.UpdateBotInput{Status: &status})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	err = e.svc.DeleteBot(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	owner2Bots, err := e.svc.ListBots(e.ctx, e.owner2, service.BotListFilter{})
	require.NoError(t, err)
	assert.Empty(t, owner2Bots)
	owner1Bots, err := e.svc.ListBots(e.ctx, e.owner1, service.BotListFilter{})
	require.NoError(t, err)
	assert.Len(t, owner1Bots, 1)

	// Delete succeeds for the owner.
	require.NoError(t, e.svc.DeleteBot(e.ctx, e.owner1, bot.ID))
	_, err = e.svc.GetBot(e.ctx, e.owner1, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotService_ProjectAssociations(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot")

	// Add multiple projects.
	_, err := e.svc.AddBotProject(e.ctx, e.owner1, bot.ID, service.AddBotProjectInput{ProjectID: e.p1.ID, Role: "primary"})
	require.NoError(t, err)
	_, err = e.svc.AddBotProject(e.ctx, e.owner1, bot.ID, service.AddBotProjectInput{ProjectID: e.p2.ID})
	require.NoError(t, err)
	links, err := e.svc.ListBotProjects(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.Len(t, links, 2)

	// Default project switch moves is_default to exactly one row.
	bp, err := e.svc.AddBotProject(e.ctx, e.owner1, bot.ID, service.AddBotProjectInput{ProjectID: e.p2.ID, IsDefault: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), bp.IsDefault)
	got, err := e.svc.GetBot(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.True(t, got.DefaultProjectID.Valid)
	assert.Equal(t, e.p2.ID, got.DefaultProjectID.Int64)

	bp, err = e.svc.AddBotProject(e.ctx, e.owner1, bot.ID, service.AddBotProjectInput{ProjectID: e.p1.ID, IsDefault: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), bp.IsDefault)
	links, err = e.svc.ListBotProjects(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	for _, l := range links {
		if l.ProjectID == e.p1.ID {
			assert.Equal(t, int64(1), l.IsDefault)
		} else {
			assert.Equal(t, int64(0), l.IsDefault)
		}
	}

	// Set default via dedicated helper.
	got, err = e.svc.SetBotProjectDefault(e.ctx, e.owner1, bot.ID, e.p2.ID)
	require.NoError(t, err)
	assert.Equal(t, e.p2.ID, got.DefaultProjectID.Int64)

	// Removing the default clears bots.default_project_id.
	require.NoError(t, e.svc.RemoveBotProject(e.ctx, e.owner1, bot.ID, e.p2.ID))
	got, err = e.svc.GetBot(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.False(t, got.DefaultProjectID.Valid)

	// Cross-owner project is rejected.
	_, err = e.svc.AddBotProject(e.ctx, e.owner1, bot.ID, service.AddBotProjectInput{ProjectID: e.other.ID})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// Cross-owner bot access fails.
	_, err = e.svc.ListBotProjects(e.ctx, e.owner2, bot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	// Removing an unlinked project returns not found.
	require.NoError(t, e.svc.RemoveBotProject(e.ctx, e.owner1, bot.ID, e.p1.ID))
	err = e.svc.RemoveBotProject(e.ctx, e.owner1, bot.ID, e.p1.ID)
	assert.ErrorIs(t, err, service.ErrBotProjectNotFound)
}

func TestBotService_ProjectResolutionOrder(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		// Bound default wins over bot default even though not linked.
	})
	_ = bot

	// 1. explicit wins over binding and bot default.
	res, err := e.svc.ResolveProject(e.ctx, e.owner1, bot.ID, service.ResolveProjectInput{
		ExplicitProjectID:     int64Ptr(e.p3.ID),
		BoundDefaultProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	assert.False(t, res.NeedsClarification)
	assert.Equal(t, service.ProjectResolutionExplicit, res.Source)
	require.NotNil(t, res.ProjectID)
	assert.Equal(t, e.p3.ID, *res.ProjectID)

	// 2. automation/IM bound default wins over bot default.
	res, err = e.svc.ResolveProject(e.ctx, e.owner1, bot.ID, service.ResolveProjectInput{
		BoundDefaultProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	assert.Equal(t, service.ProjectResolutionBinding, res.Source)
	require.NotNil(t, res.ProjectID)
	assert.Equal(t, e.p2.ID, *res.ProjectID)

	// 3. Bot default.
	res, err = e.svc.ResolveProject(e.ctx, e.owner1, bot.ID, service.ResolveProjectInput{})
	require.NoError(t, err)
	assert.Equal(t, service.ProjectResolutionBotDefault, res.Source)
	require.NotNil(t, res.ProjectID)
	assert.Equal(t, e.p1.ID, *res.ProjectID)

	// 4. Clarification when no project can be resolved.
	plain := e.newBot(t, e.owner1, "plain", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{e.p2.ID, e.p3.ID}
	})
	res, err = e.svc.ResolveProject(e.ctx, e.owner1, plain.ID, service.ResolveProjectInput{})
	require.NoError(t, err)
	assert.True(t, res.NeedsClarification)
	assert.Equal(t, service.ProjectResolutionClarification, res.Source)
	assert.Nil(t, res.ProjectID)
	assert.ElementsMatch(t, []int64{e.p2.ID, e.p3.ID}, res.CandidateProjectIDs)

	// Explicit project from another owner is rejected, never silently used.
	_, err = e.svc.ResolveProject(e.ctx, e.owner1, bot.ID, service.ResolveProjectInput{
		ExplicitProjectID: int64Ptr(e.other.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)
}

func TestBotService_RunsRequireResolvedProject(t *testing.T) {
	e := newBotTestEnv(t)
	plain := e.newBot(t, e.owner1, "plain", func(in *service.CreateBotInput) {
		in.ProjectIDs = []int64{e.p1.ID}
	})

	// No project resolvable: clarification, and NO run row is created.
	_, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: plain.ID, TriggerType: service.BotTriggerMessage,
	})
	var clar *service.ProjectClarificationError
	require.True(t, errors.As(err, &clar))
	assert.True(t, clar.Resolution.NeedsClarification)
	assert.ElementsMatch(t, []int64{e.p1.ID}, clar.Resolution.CandidateProjectIDs)

	var count int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM session_runs WHERE bot_id = ?`, plain.ID).Scan(&count))
	assert.Equal(t, 0, count)

	// Session unification: session_runs.project_id is nullable (main runs have no project).
	_, err = e.db.Exec(`INSERT INTO session_runs (bot_id, session_id, project_id, trigger_type, status) VALUES (?, NULL, NULL, 'manual', 'queued')`, plain.ID)
	assert.NoError(t, err, "session_runs.project_id allows NULL")

	// Explicit project creates an executable run.
	run, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: plain.ID,
		ExplicitProjectID:  int64Ptr(e.p2.ID),
		TriggerType:        service.BotTriggerMessage,
		TriggerRef:         "msg-1",
		InputSummary:       "do work",
		AssetVersionDigest: "digest-1",
		TraceID:            "trace-1",
	})
	require.NoError(t, err)
	assert.Equal(t, e.p2.ID, run.ProjectID.Int64)
	assert.Equal(t, service.BotRunStatusQueued, run.Status)
	assert.Equal(t, "msg-1", run.TriggerRef)
	assert.Equal(t, "do work", run.InputSummary)
	assert.Equal(t, "digest-1", run.AssetVersionDigest)
	assert.Equal(t, "trace-1", run.TraceID)

	// Bound default resolves before bot default.
	boundRun, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: plain.ID,
		BoundDefaultProjectID: int64Ptr(e.p3.ID),
		TriggerType:           service.BotTriggerAutomation,
	})
	require.NoError(t, err)
	assert.Equal(t, e.p3.ID, boundRun.ProjectID.Int64)

	// Bot default resolves when nothing else is given.
	withDefault := e.newBot(t, e.owner1, "with-default", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	defRun, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: withDefault.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, e.p1.ID, defRun.ProjectID.Int64)
	assert.Equal(t, service.BotTriggerManual, defRun.TriggerType)

	// Invalid trigger type.
	_, err = e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: withDefault.ID, TriggerType: "nope",
	})
	assert.ErrorIs(t, err, service.ErrBotInvalidTrigger)

	// DB-level NOT NULL constraint verified in CreateBotRun too.
	_ = run
}

func TestBotService_RunLifecycleAndIsolation(t *testing.T) {
	e := newBotTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "build feature", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)

	run, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, TaskID: int64Ptr(task.ID),
		TriggerType: service.BotTriggerMessage,
	})
	require.NoError(t, err)
	assert.Equal(t, e.p1.ID, run.ProjectID.Int64)
	assert.True(t, run.SessionID.Valid)
	assert.Equal(t, task.ID, run.SessionID.Int64)

	// Creating a run links the run to the task session.
	runs, err := e.q.ListSessionRunsBySession(e.ctx, task.ID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)

	// queued -> running sets started_at.
	running, err := e.svc.UpdateBotRunStatus(e.ctx, e.owner1, bot.ID, run.ID, service.UpdateBotRunInput{
		Status: service.BotRunStatusRunning,
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotRunStatusRunning, running.Status)
	assert.True(t, running.StartedAt.Valid)
	assert.False(t, running.FinishedAt.Valid)

	// running -> done sets finished_at, summary, error, cost, tokens.
	finished, err := e.svc.UpdateBotRunStatus(e.ctx, e.owner1, bot.ID, run.ID, service.UpdateBotRunInput{
		Status:              service.BotRunStatusDone,
		OutputSummary:       strPtr("all good"),
		Error:               strPtr(""),
		CostUSD:             floatPtr(1.25),
		InputTokens:         int64Ptr(100),
		OutputTokens:        int64Ptr(50),
		CacheCreationTokens: int64Ptr(10),
		CacheReadTokens:     int64Ptr(20),
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotRunStatusDone, finished.Status)
	assert.True(t, finished.FinishedAt.Valid)
	assert.Equal(t, "all good", finished.OutputSummary)
	assert.Equal(t, 1.25, finished.CostUsd)
	assert.Equal(t, int64(100), finished.InputTokens)
	assert.Equal(t, int64(50), finished.OutputTokens)
	assert.Equal(t, int64(10), finished.CacheCreationTokens)
	assert.Equal(t, int64(20), finished.CacheReadTokens)

	// failed run records error.
	run2, err := e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, TaskID: int64Ptr(task.ID),
	})
	require.NoError(t, err)
	failed, err := e.svc.UpdateBotRunStatus(e.ctx, e.owner1, bot.ID, run2.ID, service.UpdateBotRunInput{
		Status: service.BotRunStatusFailed,
		Error:  strPtr("boom"),
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotRunStatusFailed, failed.Status)
	assert.Equal(t, "boom", failed.Error)
	assert.True(t, failed.FinishedAt.Valid)

	// List and filter runs.
	runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{})
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: int64Ptr(task.ID), Status: service.BotRunStatusDone})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)

	// Owner isolation.
	_, err = e.svc.GetSessionRun(e.ctx, e.owner2, bot.ID, run.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.UpdateBotRunStatus(e.ctx, e.owner2, bot.ID, run.ID, service.UpdateBotRunInput{Status: service.BotRunStatusRunning})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = e.svc.ListBotRuns(e.ctx, e.owner2, bot.ID, service.BotRunListFilter{})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotService_TasksAndWorkspaceBoundaries(t *testing.T) {
	e := newBotTestEnv(t)
	wsTask := e.newWorkspace(t, e.owner1, "task-ws")
	wsOther := e.newWorkspace(t, e.owner2, "other-ws")

	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})

	// Agent task requires a resolved project: clear default first to test clarification.
	plain := e.newBot(t, e.owner1, "plain")
	_, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plain.ID, TaskType: service.BotTaskTypeAgent,
		Title: "agent task", Source: service.BotTaskSourceBot, SourceRef: "chat:1",
	})
	var clar *service.ProjectClarificationError
	require.True(t, errors.As(err, &clar))
	var taskCount int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE bot_id = ? AND kind IN ('agent','terminal')`, plain.ID).Scan(&taskCount))
	assert.Equal(t, 0, taskCount)

	// Terminal task may exist without a project (bot sandbox).
	terminal, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plain.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "terminal sandbox", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	assert.False(t, terminal.ProjectID.Valid)
	assert.Equal(t, service.BotTaskTypeTerminal, terminal.Kind)
	assert.Equal(t, service.BotTaskStatusQueued, terminal.Status)

	// Explicit project on terminal task is honored.
	terminalWithProject, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plain.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "terminal project", ProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	assert.True(t, terminalWithProject.ProjectID.Valid)
	assert.Equal(t, e.p2.ID, terminalWithProject.ProjectID.Int64)

	// Agent task with resolved Bot default project.
	agent, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "agent task", Source: service.BotTaskSourceAutomation, SourceRef: "auto:7",
		Metadata: `{"priority":"high"}`,
	})
	require.NoError(t, err)
	assert.True(t, agent.ProjectID.Valid)
	assert.Equal(t, e.p1.ID, agent.ProjectID.Int64)
	assert.Equal(t, service.BotTaskSourceAutomation, agent.Source)
	assert.Equal(t, "auto:7", agent.SourceRef)
	assert.JSONEq(t, `{"priority":"high","scene_selection":{"mode":"auto","items":[],"fallback_used":false}}`, agent.Metadata)

	// Workspace linking: unique across tasks, main workspace rejected, cross-owner rejected.
	linked, err := e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, agent.ID, int64Ptr(wsTask.ID))
	require.NoError(t, err)
	assert.True(t, linked.ID != 0)
	assert.Equal(t, wsTask.ID, linked.ID)

	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, agent.ID, int64Ptr(bot.MainSessionID.Int64))
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceUsed)

	// A second task cannot reuse the same workspace.
	other, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "second", ProjectID: int64Ptr(e.p1.ID), WorkspaceID: int64Ptr(wsTask.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotWorkspaceInUse)
	assert.Equal(t, store.Session{}, other)

	// Cross-owner workspace.
	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, agent.ID, int64Ptr(wsOther.ID))
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// Create with workspace directly works too.
	withWS, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "with ws", ProjectID: int64Ptr(e.p1.ID), WorkspaceID: int64Ptr(e.newWorkspace(t, e.owner1, "ws3").ID),
	})
	require.NoError(t, err)
	assert.True(t, withWS.ID != 0)

	// Status transitions, archive and restore.
	status := service.BotTaskStatusRunning
	running, err := e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, agent.ID, service.UpdateBotTaskInput{Status: &status})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, running.Status)
	assert.False(t, running.ArchivedAt.Valid)

	archivedStatus := service.BotTaskStatusArchived
	archived, err := e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, agent.ID, service.UpdateBotTaskInput{Status: &archivedStatus})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusArchived, archived.Status)
	assert.True(t, archived.ArchivedAt.Valid)

	doneStatus := service.BotTaskStatusDone
	restored, err := e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, agent.ID, service.UpdateBotTaskInput{Status: &doneStatus})
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusDone, restored.Status)
	assert.False(t, restored.ArchivedAt.Valid)

	// Ensure the other terminal task visible in project-side query and scoped to owner.
	projectTasks, err := e.svc.ListBotTasksByProject(e.ctx, e.owner1, e.p2.ID)
	require.NoError(t, err)
	require.Len(t, projectTasks, 1)
	assert.Equal(t, terminalWithProject.ID, projectTasks[0].ID)
	_, err = e.svc.ListBotTasksByProject(e.ctx, e.owner2, e.p2.ID)
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)

	// List filters exclude archived by default.
	tasks, err := e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{})
	require.NoError(t, err)
	for _, tk := range tasks {
		assert.NotEqual(t, service.BotTaskStatusArchived, tk.Status)
	}
	tasks, err = e.svc.ListBotTasks(e.ctx, e.owner1, bot.ID, service.BotTaskListFilter{TaskType: service.BotTaskTypeAgent})
	require.NoError(t, err)
	assert.NotEmpty(t, tasks)

	// Owner isolation for task endpoints.
	_, err = e.svc.GetBotTask(e.ctx, e.owner2, bot.ID, agent.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	err = e.svc.DeleteBotTask(e.ctx, e.owner2, bot.ID, agent.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	// Delete task.
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, agent.ID))
	_, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, agent.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)

	// Invalid task type/title/source.
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: "bogus", Title: "x",
	})
	assert.ErrorIs(t, err, service.ErrBotInvalidTaskType)
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal, Title: "  ",
	})
	assert.ErrorIs(t, err, service.ErrBotTaskTitleRequired)
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal, Title: "x", Source: "bogus",
	})
	assert.ErrorIs(t, err, service.ErrBotInvalidSource)
}

func TestBotService_MainWorkspaceUnique(t *testing.T) {
	e := newBotTestEnv(t)
	b1 := e.newBot(t, e.owner1, "b1")
	b2 := e.newBot(t, e.owner1, "b2")
	require.True(t, b1.MainSessionID.Valid)
	require.True(t, b2.MainSessionID.Valid)
	assert.NotEqual(t, b1.MainSessionID.Int64, b2.MainSessionID.Int64,
		"each bot must get its own main workspace")

	// Main workspace is managed automatically and cannot be reassigned/cleared.
	_, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: e.owner1, Name: "b3", MainSessionID: int64Ptr(b1.MainSessionID.Int64),
	})
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceManaged)
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, b2.ID, service.UpdateBotInput{
		MainSessionID: int64Ptr(b1.MainSessionID.Int64),
	})
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceManaged)
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, b2.ID, service.UpdateBotInput{ClearMainWorkspace: true})
	assert.ErrorIs(t, err, service.ErrBotMainWorkspaceManaged)
}

func TestBotService_OrgSharedBotsAndOwnerProjectMatching(t *testing.T) {
	e := newBotTestEnv(t)
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role) VALUES (1,'u1','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (2,'u2','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (3,'u3','x','member')`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (10,'org-a','Org A',1)`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (11,'org-b','Org B',3)`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,1,'owner')`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,2,'member')`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (11,3,'owner')`,
	} {
		_, err := e.db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	orgA := service.OwnerRef{Type: "org", ID: 10}
	orgB := service.OwnerRef{Type: "org", ID: 11}
	orgProject, err := e.q.CreateProject(e.ctx, store.CreateProjectParams{
		Name: "org-project", OwnerType: "org", OwnerID: 10,
	})
	require.NoError(t, err)

	// Org Bot accepts an org project and rejects a mismatched personal project.
	_, err = e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: orgA, Name: "bad", DefaultProjectID: int64Ptr(e.p1.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)
	orgBot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: orgA, Name: "org-bot", DefaultProjectID: int64Ptr(orgProject.ID),
		ProjectIDs: []int64{orgProject.ID},
	})
	require.NoError(t, err)
	assert.Equal(t, "org", orgBot.OwnerType)
	assert.Equal(t, int64(10), orgBot.OwnerID)

	// A plain org member sees the org Bot via ListAccessibleBots and can write.
	u2Bot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{Owner: e.owner2, Name: "u2-personal"})
	require.NoError(t, err)
	u1Bot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{Owner: e.owner1, Name: "u1-personal"})
	require.NoError(t, err)
	orgBBot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{Owner: orgB, Name: "orgB-bot"})
	require.NoError(t, err)

	accessible, err := e.svc.ListAccessibleBots(e.ctx, 2, service.BotListFilter{})
	require.NoError(t, err)
	ids := make(map[int64]bool, len(accessible))
	for _, b := range accessible {
		ids[b.ID] = true
	}
	assert.True(t, ids[orgBot.ID], "org member must see shared org bot")
	assert.True(t, ids[u2Bot.ID], "member must see own personal bot")
	assert.False(t, ids[u1Bot.ID], "member must not see another user's personal bot")
	assert.False(t, ids[orgBBot.ID], "member must not see another org's bot")

	// Cross-org caller cannot access org A's bot.
	_, err = e.svc.GetBot(e.ctx, orgA, orgBot.ID)
	require.NoError(t, err)
	_, err = e.svc.GetBot(e.ctx, service.OwnerRef{Type: "user", ID: 3}, orgBot.ID)
	assert.ErrorIs(t, err, service.ErrBotNotFound)

	// Auth-disabled / uid 0 fallback keeps legacy personal scope.
	legacy, err := e.svc.ListAccessibleBots(e.ctx, 0, service.BotListFilter{})
	require.NoError(t, err)
	assert.Empty(t, legacy)
}

func floatPtr(v float64) *float64 { return &v }
func int64Ptr(v int64) *int64     { return &v }
