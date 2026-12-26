package service_test

import (
	"fmt"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotService_ProviderBindingAppliedToMainAndTaskWorkspaces(t *testing.T) {
	e := newBotTestEnv(t)
	provider, err := e.q.CreateEnvProvider(e.ctx, store.CreateEnvProviderParams{
		Name: "deepseek", Platform: "custom", BaseUrls: `{"anthropic":"https://example.test"}`,
		ApiKey: "sk-test", Model: "deepseek-chat", GroupName: "team-a", Enabled: 1,
		OwnerType: "user", OwnerID: e.owner1.ID, Slug: "deepseek",
	})
	require.NoError(t, err)

	bot := e.newBot(t, e.owner1, "provider-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude","env_provider_id":` + fmt.Sprintf("%d", provider.ID) + `}`
	})
	require.True(t, bot.MainWorkspaceID.Valid)
	ws, err := e.q.GetWorkspace(e.ctx, bot.MainWorkspaceID.Int64)
	require.NoError(t, err)
	require.True(t, ws.EnvProviderID.Valid)
	assert.Equal(t, provider.ID, ws.EnvProviderID.Int64)
	assert.Equal(t, "", ws.EnvProviderGroup)

	// Switching to a provider group updates the main workspace binding in place.
	settings := `{"cli_type":"claude","env_provider_group":"team-a"}`
	updated, err := e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &settings})
	require.NoError(t, err)
	ws, err = e.q.GetWorkspace(e.ctx, updated.MainWorkspaceID.Int64)
	require.NoError(t, err)
	assert.False(t, ws.EnvProviderID.Valid)
	assert.Equal(t, "team-a", ws.EnvProviderGroup)

	// Clearing the binding removes it from the main workspace.
	cleared := `{"cli_type":"claude"}`
	updated, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &cleared})
	require.NoError(t, err)
	ws, err = e.q.GetWorkspace(e.ctx, updated.MainWorkspaceID.Int64)
	require.NoError(t, err)
	assert.False(t, ws.EnvProviderID.Valid)
	assert.Equal(t, "", ws.EnvProviderGroup)

	// Task workspaces created under a Bot inherit its provider group binding.
	groupSettings := `{"cli_type":"claude","env_provider_group":"team-a"}`
	grouped := e.newBot(t, e.owner1, "grouped-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = groupSettings
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: grouped.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "provider task",
	})
	require.NoError(t, err)
	require.True(t, task.WorkspaceID.Valid)
	taskWS, err := e.q.GetWorkspace(e.ctx, task.WorkspaceID.Int64)
	require.NoError(t, err)
	assert.False(t, taskWS.EnvProviderID.Valid)
	assert.Equal(t, "team-a", taskWS.EnvProviderGroup)
}
