package service_test

import (
	"database/sql"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotService_OverviewAggregatesProjectProgressAndTasks(t *testing.T) {
	e := newBotTestEnv(t)
	todo, err := e.q.CreateColumn(e.ctx, store.CreateColumnParams{ProjectID: e.p1.ID, Name: "待办", Position: 0})
	require.NoError(t, err)
	doing, err := e.q.CreateColumn(e.ctx, store.CreateColumnParams{ProjectID: e.p1.ID, Name: "进行中", Position: 1})
	require.NoError(t, err)
	done, err := e.q.CreateColumn(e.ctx, store.CreateColumnParams{ProjectID: e.p1.ID, Name: "已完成", Position: 2})
	require.NoError(t, err)

	mkIssue := func(colID int64, title, lifecycle string) store.Issue {
		iss, ierr := e.q.CreateIssue(e.ctx, store.CreateIssueParams{
			ColumnID: colID, Title: title, Description: sql.NullString{String: "desc", Valid: true},
			Priority: sql.NullInt64{Int64: 1, Valid: true}, Position: int64(len(title)),
		})
		require.NoError(t, ierr)
		if lifecycle != "" {
			iss, ierr = e.q.UpdateIssueLifecycle(e.ctx, store.UpdateIssueLifecycleParams{LifecycleStatus: lifecycle, ID: iss.ID})
			require.NoError(t, ierr)
		}
		return iss
	}
	mkIssue(todo.ID, "待办一", "created")
	mkIssue(doing.ID, "进行中一", "implement")
	mkIssue(done.ID, "已完成一", "completed")

	bot := e.newBot(t, e.owner1, "概览 Bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude"}`
	})
	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "概览任务",
	})
	require.NoError(t, err)

	overview, err := e.svc.GetBotOverview(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, bot.Name, overview.Bot.Name)
	assert.Equal(t, "claude", overview.Bot.CliType)
	require.NotNil(t, overview.Bot.DefaultProjectID)
	assert.Equal(t, e.p1.ID, *overview.Bot.DefaultProjectID)
	require.Len(t, overview.Projects, 1)
	proj := overview.Projects[0]
	assert.Equal(t, e.p1.ID, proj.ProjectID)
	assert.Equal(t, "p1", proj.ProjectName)
	assert.Equal(t, 3, proj.TotalIssues)
	assert.Equal(t, 2, proj.OpenIssues)
	assert.Equal(t, 1, proj.CompletedIssues)
	assert.Equal(t, map[string]int{"created": 1, "implement": 1, "completed": 1}, proj.IssuesByLifecycle)
	require.Len(t, proj.Columns, 3)
	assert.Equal(t, "待办", proj.Columns[0].Name)
	assert.Equal(t, 1, proj.Columns[0].Count)
	assert.Len(t, proj.ActiveIssues, 2)
	assert.Len(t, proj.RecentIssues, 3)
	assert.Equal(t, 1, overview.Tasks.Total)
	assert.Equal(t, 1, overview.Tasks.Active)
	assert.Equal(t, 1, overview.Tasks.ByType["agent"])

	progress, err := e.svc.GetBotProjectProgress(e.ctx, e.owner1, bot.ID, e.p1.ID, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, 3, progress.TotalIssues)
	assert.Len(t, progress.ActiveIssues, 1)
	assert.Len(t, progress.RecentIssues, 2)

	_, err = e.svc.GetBotProjectProgress(e.ctx, e.owner1, bot.ID, e.p2.ID, 0, 0)
	assert.ErrorIs(t, err, service.ErrBotInvalidProject)
}
