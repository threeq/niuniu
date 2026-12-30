package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type botRuntimeTestEnv struct {
	db       *sql.DB
	q        *store.Queries
	svc      *service.BotService
	wsSvc    *service.WorkspaceService
	agentMgr *service.AgentManager
	dataDir  string
	ctx      context.Context
	owner1   service.OwnerRef
	owner2   service.OwnerRef
	p1       store.Project
	p2       store.Project
}

func newBotRuntimeTestEnv(t *testing.T) *botRuntimeTestEnv {
	t.Helper()
	db, q := testutil.SetupDBRaw(t)
	dataDir := t.TempDir()
	ctx := context.Background()
	authz := service.NewAuthz(q, db)
	wsSvc := service.NewWorkspaceService(q, db, &config.WorkspaceConfig{BaseDir: t.TempDir()}, dataDir, nil, authz)
	wsSvc.SetRepositoryService(service.NewRepositoryService(q, db, authz, dataDir))
	svc := service.NewBotService(q, db, authz)
	svc.SetWorkspaceService(wsSvc)
	svc.SetDataDir(dataDir)
	agentMgr := service.NewAgentManager(q, &config.AgentConfig{})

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
	_ = createProject("other", owner2)

	return &botRuntimeTestEnv{
		db: db, q: q, svc: svc, wsSvc: wsSvc, agentMgr: agentMgr,
		dataDir: dataDir, ctx: ctx, owner1: owner1, owner2: owner2,
		p1: p1, p2: p2,
	}
}

func (e *botRuntimeTestEnv) newBot(t *testing.T, owner service.OwnerRef, name string, mut ...func(*service.CreateBotInput)) store.Bot {
	t.Helper()
	in := service.CreateBotInput{Owner: owner, Name: name}
	for _, fn := range mut {
		fn(&in)
	}
	b, err := e.svc.CreateBot(e.ctx, in)
	require.NoError(t, err)
	return b
}

func (e *botRuntimeTestEnv) newRawWorkspace(t *testing.T, owner service.OwnerRef, name, path string) store.Workspace {
	t.Helper()
	w, err := e.q.CreateSessionWorkspace(e.ctx, store.CreateSessionWorkspaceParams{
		ProjectID: sql.NullInt64{Int64: e.p1.ID, Valid: true},
		Name:      name, Path: path, Status: "created",
		OwnerType: owner.Type, OwnerID: owner.ID, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	return w
}

func TestBotService_TaskWorkspaceProvisioningAndVisibility(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})

	// Agent task auto-provisions an owner-scoped project workspace.
	agentTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "fix login", Source: service.BotTaskSourceBot, SourceRef: "chat:1",
	})
	require.NoError(t, err)
	require.True(t, agentTask.WorkspaceID.Valid)
	agentWS, err := e.q.GetWorkspace(e.ctx, agentTask.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, e.owner1.Type, agentWS.OwnerType)
	assert.Equal(t, e.owner1.ID, agentWS.OwnerID)
	assert.Equal(t, e.owner1.WorkspacePath(e.dataDir, agentWS.ID), agentWS.Path)
	assert.DirExists(t, agentWS.Path)
	assert.Equal(t, e.p1.ID, agentTask.ProjectID.Int64)

	// Same workspace visible from the project side (no data copy).
	projectTasks, err := e.svc.ListBotTasksByProject(e.ctx, e.owner1, e.p1.ID)
	require.NoError(t, err)
	require.Len(t, projectTasks, 1)
	assert.Equal(t, agentTask.ID, projectTasks[0].ID)
	assert.Equal(t, agentTask.WorkspaceID, projectTasks[0].WorkspaceID)
	assert.Equal(t, agentTask.Status, projectTasks[0].Status)

	// Status change is immediately reflected on both sides because both point
	// at the same bot_tasks row / workspace row.
	running := service.BotTaskStatusRunning
	_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, agentTask.ID, service.UpdateBotTaskInput{Status: &running})
	require.NoError(t, err)
	got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, agentTask.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, got.Status)
	projectTasks, err = e.svc.ListBotTasksByProject(e.ctx, e.owner1, e.p1.ID)
	require.NoError(t, err)
	require.Len(t, projectTasks, 1)
	assert.Equal(t, service.BotTaskStatusRunning, projectTasks[0].Status)
	assert.Equal(t, agentWS.ID, projectTasks[0].WorkspaceID.Int64)

	// Generic workspace sidebar meta exposes the bot task linkage and project.
	metas, err := e.wsSvc.ListWithSidebarMeta(e.ctx)
	require.NoError(t, err)
	found := false
	for _, m := range metas {
		if m.Workspace.ID == agentWS.ID {
			found = true
			assert.Equal(t, bot.ID, m.BotID)
			assert.Equal(t, agentTask.ID, m.BotTaskID)
			assert.Equal(t, service.BotTaskTypeAgent, m.BotTaskType)
			assert.Equal(t, service.BotTaskStatusRunning, m.BotTaskStatus)
			assert.Equal(t, e.p1.ID, m.BotTaskProjectID)
			assert.Equal(t, e.p1.Name, m.ProjectName)
		}
	}
	assert.True(t, found)

	// Terminal task without a project gets an owner-scoped sandbox workspace.
	plain := e.newBot(t, e.owner1, "plain")
	termSandbox, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plain.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "check disk", Source: service.BotTaskSourceUser,
		Metadata: `{"suggested_commands":["df -h"]}`,
	})
	require.NoError(t, err)
	assert.False(t, termSandbox.ProjectID.Valid)
	require.True(t, termSandbox.WorkspaceID.Valid)
	sandboxWS, err := e.q.GetWorkspace(e.ctx, termSandbox.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, e.owner1.WorkspacePath(e.dataDir, sandboxWS.ID), sandboxWS.Path)
	assert.DirExists(t, sandboxWS.Path)
	assert.JSONEq(t, `{"suggested_commands":["df -h"]}`, termSandbox.Metadata)
	// Default Bot behavior: creating the task must not start an agent/shell.
	proc, exists := e.agentMgr.GetProcess(sandboxWS.ID)
	assert.False(t, exists)
	assert.Nil(t, proc)

	// An unbound terminal sandbox workspace appears only under the Bot, never
	// in the generic workspace/sidebar lists; direct lookup still exposes its
	// bot task linkage.
	metas, err = e.wsSvc.ListWithSidebarMeta(e.ctx)
	require.NoError(t, err)
	assert.False(t, sidebarIDs(metas)[sandboxWS.ID])
	forUser, err := e.wsSvc.ListForUser(e.ctx, e.owner1.ID, service.WorkspaceListFilter{})
	require.NoError(t, err)
	assert.False(t, workspaceIDs(forUser)[sandboxWS.ID])
	sandboxMeta, err := e.wsSvc.GetWithSidebarMeta(e.ctx, sandboxWS.ID)
	require.NoError(t, err)
	assert.Equal(t, plain.ID, sandboxMeta.BotID)
	assert.Equal(t, termSandbox.ID, sandboxMeta.BotTaskID)
	assert.Equal(t, service.BotTaskTypeTerminal, sandboxMeta.BotTaskType)

	// Terminal task bound to a project uses a project workspace.
	termProject, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: plain.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "run tests", ProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	require.True(t, termProject.ProjectID.Valid)
	assert.Equal(t, e.p2.ID, termProject.ProjectID.Int64)
	require.True(t, termProject.WorkspaceID.Valid)
	termWS, err := e.q.GetWorkspace(e.ctx, termProject.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.Equal(t, e.owner1.WorkspacePath(e.dataDir, termWS.ID), termWS.Path)

	// Owner isolation on the project-side query.
	_, err = e.svc.ListBotTasksByProject(e.ctx, e.owner2, e.p1.ID)
	assert.ErrorIs(t, err, service.ErrBotOwnerMismatch)
}

func TestBotService_TerminalWorkspacePathBoundaries(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot")

	// A workspace pointing at an arbitrary host path is rejected.
	evilPath := filepath.Join(t.TempDir(), "host-etc")
	require.NoError(t, os.MkdirAll(evilPath, 0o755))
	evilWS := e.newRawWorkspace(t, e.owner1, "evil", evilPath)
	_, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "escape", WorkspaceID: int64Ptr(evilWS.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// Also rejected through the explicit workspace-linking endpoint.
	term, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "sandbox",
	})
	require.NoError(t, err)
	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, term.ID, int64Ptr(evilWS.ID))
	assert.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// The auto-provisioned workspace passes terminal validation.
	require.True(t, term.WorkspaceID.Valid)
	ws, err := e.q.GetWorkspace(e.ctx, term.WorkspaceID.Int64)
	require.NoError(t, err)
	require.NoError(t, e.svc.ValidateTerminalWorkspace(e.ctx, ws))
	assert.False(t, errors.Is(e.svc.EnsureAgentAllowedOnWorkspace(e.ctx, ws.ID), nil))

	// If the stored path is tampered to escape the owner root, terminal
	// validation fails closed.
	tampered := evilPath
	_, err = e.db.Exec(`UPDATE sessions SET path = ? WHERE id = ?`, tampered, ws.ID)
	require.NoError(t, err)
	ws, err = e.q.GetWorkspace(e.ctx, ws.ID)
	require.NoError(t, err)
	err = e.svc.ValidateTerminalWorkspace(e.ctx, ws)
	assert.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// A workspace whose canonical owner-scoped path is a symlink pointing at an
	// arbitrary host directory is rejected even though the path string matches.
	symlinkWS := e.newRawWorkspace(t, e.owner1, "symlink", "/tmp/placeholder")
	canonical := e.owner1.WorkspacePath(e.dataDir, symlinkWS.ID)
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Dir(canonical), 0o755))
	require.NoError(t, os.Symlink(outside, canonical))
	_, err = e.db.Exec(`UPDATE sessions SET path = ? WHERE id = ?`, canonical, symlinkWS.ID)
	require.NoError(t, err)
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "symlink escape", WorkspaceID: int64Ptr(symlinkWS.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotWorkspacePathNotAllowed)

	// An existing terminal task workspace whose directory is swapped for an
	// escaping symlink also fails closed when a terminal session is validated.
	swapTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "symlink swap",
	})
	require.NoError(t, err)
	require.True(t, swapTask.WorkspaceID.Valid)
	swapWS, err := e.q.GetWorkspace(e.ctx, swapTask.WorkspaceID.Int64)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(swapWS.Path))
	require.NoError(t, os.Symlink(outside, swapWS.Path))
	assert.ErrorIs(t, e.svc.ValidateTerminalWorkspace(e.ctx, swapWS), service.ErrBotWorkspacePathNotAllowed)
}

func TestBotService_TerminalTaskRejectsAgentSession(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot")

	agentTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "agent", ProjectID: int64Ptr(e.p1.ID),
	})
	require.NoError(t, err)
	require.True(t, agentTask.WorkspaceID.Valid)
	assert.NoError(t, e.svc.EnsureAgentAllowedOnWorkspace(e.ctx, agentTask.WorkspaceID.Int64))

	termTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "terminal",
	})
	require.NoError(t, err)
	require.True(t, termTask.WorkspaceID.Valid)
	termWS, err := e.q.GetWorkspace(e.ctx, termTask.WorkspaceID.Int64)
	require.NoError(t, err)

	// Terminal task workspaces refuse agent starts at the service layer.
	err = e.agentMgr.Start(e.ctx, termWS.ID, termWS.Path, "", 1)
	assert.ErrorIs(t, err, service.ErrBotTerminalAgentDisabled)
	assert.True(t, errors.Is(e.svc.EnsureAgentAllowedOnWorkspace(e.ctx, termWS.ID), service.ErrBotTerminalAgentDisabled))
}

func TestBotService_ArchiveDeletePreserveRunsAndMultiRun(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	bot := e.newBot(t, e.owner1, "bot")
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "multi-run", ProjectID: int64Ptr(e.p1.ID),
	})
	require.NoError(t, err)

	run1, err := e.svc.CreateBotRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, TaskID: int64Ptr(task.ID), TriggerType: service.BotTriggerMessage,
	})
	require.NoError(t, err)
	run2, err := e.svc.CreateBotRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, TaskID: int64Ptr(task.ID), TriggerType: service.BotTriggerBot,
	})
	require.NoError(t, err)
	assert.NotEqual(t, run1.ID, run2.ID)

	runs, err := e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: int64Ptr(task.ID)})
	require.NoError(t, err)
	assert.Len(t, runs, 2)

	// User archives the task: runs stay linked and queryable.
	archived := service.BotTaskStatusArchived
	gotTask, err := e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{Status: &archived})
	require.NoError(t, err)
	require.True(t, gotTask.ArchivedAt.Valid)
	runs, err = e.svc.ListBotRuns(e.ctx, e.owner1, bot.ID, service.BotRunListFilter{TaskID: int64Ptr(task.ID)})
	require.NoError(t, err)
	assert.Len(t, runs, 2)

	// Deleting the task removes the task row but retains run history rows.
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	_, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	assert.ErrorIs(t, err, service.ErrBotTaskNotFound)
	var runCount int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM session_runs WHERE bot_id = ?`, bot.ID).Scan(&runCount))
	assert.Equal(t, 2, runCount)
}

func TestAgentManager_TerminalManualReconnectRestart(t *testing.T) {
	_, q := testutil.SetupDBRaw(t)
	ctx := context.Background()
	dir := t.TempDir()
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "term", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	ws, err := q.CreateSessionWorkspace(ctx, store.CreateSessionWorkspaceParams{
		ProjectID: sql.NullInt64{Int64: p.ID, Valid: true},
		Name:      "term-ws", Path: dir, Status: "created",
		OwnerType: "user", OwnerID: 1, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)

	mgr := service.NewAgentManager(q, &config.AgentConfig{})
	proc1, cleanup1, err := mgr.StartTerminal(ctx, ws.ID)
	require.NoError(t, err)
	require.NotNil(t, proc1)
	pid1 := proc1.Pid()

	// Reconnect reuses the live shell process.
	proc2, cleanup2, err := mgr.StartTerminal(ctx, ws.ID)
	require.NoError(t, err)
	assert.Equal(t, pid1, proc2.Pid())
	assert.Equal(t, "running", mgr.Status(ws.ID))
	cleanup1()
	cleanup2()

	// Restart replaces the shell with a fresh process in the same workspace.
	require.NoError(t, mgr.RestartTerminal(ctx, ws.ID))
	proc3, ok := mgr.GetProcess(ws.ID)
	require.True(t, ok)
	assert.NotEqual(t, pid1, proc3.Pid())
	assert.Equal(t, "running", mgr.Status(ws.ID))

	require.NoError(t, mgr.StopTerminal(ctx, ws.ID))
	assert.Equal(t, "idle", mgr.Status(ws.ID))
}

func TestBotService_ProjectTaskWorkspaceUsesProjectWorktrees(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644))
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	repo, err := e.q.CreateRepository(e.ctx, store.CreateRepositoryParams{
		Name: "repo", Path: repoDir,
		GitRemote:     sql.NullString{},
		DefaultBranch: sql.NullString{String: "main", Valid: true},
		OwnerType:     e.owner1.Type, OwnerID: e.owner1.ID,
	})
	require.NoError(t, err)
	_, err = e.db.Exec(`INSERT INTO project_repositories (project_id, repository_id, default_branch) VALUES (?, ?, '')`,
		e.p1.ID, repo.ID)
	require.NoError(t, err)

	bot := e.newBot(t, e.owner1, "project-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
		Title: "worktree task",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	ws, err := e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	worktrees, err := e.q.ListWorktrees(e.ctx, ws.ID)
	require.NoError(t, err)
	require.Len(t, worktrees, 1)
	assert.Equal(t, repo.ID, worktrees[0].RepositoryID)
	assert.True(t, filepath.IsAbs(worktrees[0].WorktreePath))
	assert.DirExists(t, worktrees[0].WorktreePath)

	// A workspace with worktrees from p1 cannot be linked to a task for p2.
	termTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "terminal", ProjectID: int64Ptr(e.p2.ID), WorkspaceID: int64Ptr(ws.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotWorkspaceInUse)
	_ = termTask

	// Reusing the p1 workspace is rejected as already linked; project mismatch
	// is caught on a fresh task with no workspace when trying a p2 link.
	otherTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "other", ProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, otherTask.ID, int64Ptr(ws.ID))
	assert.ErrorIs(t, err, service.ErrBotWorkspaceInUse)
	// Switch the task project to p1 so availability check passes and the
	// project-mismatch guard is reached on a fresh p1 workspace.
	p1Other, err := e.wsSvc.Create(e.ctx, service.CreateWorkspaceInput{
		ProjectID: int64Ptr(e.p1.ID), Name: "p1-other",
		Repos:     []service.RepoBranch{{RepoID: repo.ID, Branch: "main"}},
		OwnerType: e.owner1.Type, OwnerID: e.owner1.ID,
	})
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))
	mismatchTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "mismatch", ProjectID: int64Ptr(e.p2.ID),
	})
	require.NoError(t, err)
	_, err = e.svc.SetBotTaskWorkspace(e.ctx, e.owner1, bot.ID, mismatchTask.ID, int64Ptr(p1Other.Workspace.ID))
	assert.ErrorIs(t, err, service.ErrBotWorkspaceProjectMismatch)

	// DeleteBotTask cleaned up the task's worktree, branch, workspace row and directory.
	_, err = e.q.GetWorkspace(e.ctx, ws.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	remainingWorktrees, err := e.q.ListWorktrees(e.ctx, ws.ID)
	require.NoError(t, err)
	assert.Empty(t, remainingWorktrees)
	assert.NoDirExists(t, ws.Path)
	wantBranch := fmt.Sprintf("ws-%d/main", ws.ID)
	branchOut, err := exec.Command("git", "-C", repoDir, "branch", "--list", wantBranch).CombinedOutput()
	require.NoError(t, err, string(branchOut))
	assert.Empty(t, strings.TrimSpace(string(branchOut)), "task workspace branch must be deleted")
}

func TestWorkspaceService_SidebarExcludesNilDBBotTaskQuery(t *testing.T) {
	_, q := testutil.SetupDBRaw(t)
	svc := service.NewWorkspaceService(q, nil, &config.WorkspaceConfig{}, t.TempDir(), nil, nil)
	ctx := context.Background()
	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "sidebar", OwnerType: "user", OwnerID: 1})
	require.NoError(t, err)
	_, err = q.CreateSessionWorkspace(ctx, store.CreateSessionWorkspaceParams{
		ProjectID: sql.NullInt64{Int64: p.ID, Valid: true},
		Name:      "ws", Path: "/tmp/ws-sidebar", Status: "created",
		OwnerType: "user", OwnerID: 1, CliType: "claude", Language: "en",
	})
	require.NoError(t, err)
	metas, err := svc.ListWithSidebarMeta(ctx)
	require.NoError(t, err)
	require.Len(t, metas, 1)
}

func TestBotService_TerminalConnectionStatusSync(t *testing.T) {
	e := newBotRuntimeTestEnv(t)
	bot := e.newBot(t, e.owner1, "term-bot")
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "manual shell", ProjectID: int64Ptr(e.p1.ID),
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	wsID := task.WorkspaceID.Int64

	// Connecting a manual terminal moves queued -> running; disconnecting
	// moves running -> waiting_human. Both sides point at the same row.
	e.svc.NoteTerminalConnection(e.ctx, wsID, true)
	got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusRunning, got.Status)
	projectTasks, err := e.svc.ListBotTasksByProject(e.ctx, e.owner1, e.p1.ID)
	require.NoError(t, err)
	require.Len(t, projectTasks, 1)
	assert.Equal(t, service.BotTaskStatusRunning, projectTasks[0].Status)

	e.svc.NoteTerminalConnection(e.ctx, wsID, false)
	got, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, got.Status)
	projectTasks, err = e.svc.ListBotTasksByProject(e.ctx, e.owner1, e.p1.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusWaitingHuman, projectTasks[0].Status)

	// Archived tasks are not mutated by terminal connection events.
	archived := service.BotTaskStatusArchived
	_, err = e.svc.UpdateBotTask(e.ctx, e.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{Status: &archived})
	require.NoError(t, err)
	e.svc.NoteTerminalConnection(e.ctx, wsID, true)
	got, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotTaskStatusArchived, got.Status)
}

func TestBotService_TaskWorkspaceInheritsBotCliType(t *testing.T) {
	for _, cliType := range []string{"claude", "codex", "qwen", "omp", "goose", "cursor", "niuniu", "dsh"} {
		t.Run(cliType, func(t *testing.T) {
			e := newBotRuntimeTestEnv(t)
			bot := e.newBot(t, e.owner1, "cli-"+cliType, func(in *service.CreateBotInput) {
				in.DefaultProjectID = int64Ptr(e.p1.ID)
				in.Settings = `{"cli_type":"` + cliType + `"}`
			})
			mainWS, err := e.q.GetWorkspace(e.ctx, bot.MainWorkspaceID.Int64)
			require.NoError(t, err)
			assert.Equal(t, cliType, mainWS.CliType)

			task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
				Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeAgent,
				Title: "task-" + cliType, Source: service.BotTaskSourceBot, SourceRef: "chat:1",
			})
			require.NoError(t, err)
			require.True(t, task.WorkspaceID.Valid)
			taskWS, err := e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
			require.NoError(t, err)
			assert.Equal(t, cliType, taskWS.CliType, "task workspace must inherit Bot settings.cli_type")
		})
	}
}
