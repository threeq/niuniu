package service_test

import (
	"database/sql"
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
	require.True(t, bot.MainSessionID.Valid)
	ws, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
	require.NoError(t, err)
	require.True(t, ws.EnvProviderID.Valid)
	assert.Equal(t, provider.ID, ws.EnvProviderID.Int64)
	assert.Equal(t, "", ws.EnvProviderGroup)

	// Switching to a provider group updates the main workspace binding in place.
	settings := `{"cli_type":"claude","env_provider_group":"team-a"}`
	updated, err := e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &settings})
	require.NoError(t, err)
	ws, err = e.q.GetSession(e.ctx, updated.MainSessionID.Int64)
	require.NoError(t, err)
	assert.False(t, ws.EnvProviderID.Valid)
	assert.Equal(t, "team-a", ws.EnvProviderGroup)

	// Clearing the binding removes it from the main workspace.
	cleared := `{"cli_type":"claude"}`
	updated, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &cleared})
	require.NoError(t, err)
	ws, err = e.q.GetSession(e.ctx, updated.MainSessionID.Int64)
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
	require.True(t, task.ID != 0)
	taskWS, err := e.q.GetSession(e.ctx, task.ID)
	require.NoError(t, err)
	assert.False(t, taskWS.EnvProviderID.Valid)
	assert.Equal(t, "team-a", taskWS.EnvProviderGroup)
}

func TestBotService_ProviderBindingModes(t *testing.T) {
	e := newBotTestEnv(t)
	createProvider := func(name, group string) store.EnvProvider {
		p, err := e.q.CreateEnvProvider(e.ctx, store.CreateEnvProviderParams{
			Name: name, Platform: "custom", BaseUrls: `{"anthropic":"https://example.test"}`,
			ApiKey: "sk-test", Model: "model-" + name, GroupName: group, Enabled: 1,
			OwnerType: "user", OwnerID: e.owner1.ID, Slug: name,
		})
		require.NoError(t, err)
		return p
	}
	projectProvider := createProvider("project-default", "")
	explicitProvider := createProvider("explicit", "")
	groupMember := createProvider("group-member", "team-a")

	// p1 inherits a single provider, p2 a provider group, p3 a single provider.
	require.NoError(t, e.q.SetProjectEnvProvider(e.ctx, store.SetProjectEnvProviderParams{
		ID: e.p1.ID, EnvProviderID: sql.NullInt64{Int64: projectProvider.ID, Valid: true},
	}))
	require.NoError(t, e.q.SetProjectEnvProviderGroup(e.ctx, store.SetProjectEnvProviderGroupParams{
		ID: e.p2.ID, EnvProviderGroup: "project-group",
	}))
	require.NoError(t, e.q.SetProjectEnvProvider(e.ctx, store.SetProjectEnvProviderParams{
		ID: e.p3.ID, EnvProviderID: sql.NullInt64{Int64: projectProvider.ID, Valid: true},
	}))

	newBotWithSettings := func(name, settings string, projects ...int64) store.Bot {
		return e.newBot(t, e.owner1, name, func(in *service.CreateBotInput) {
			in.ProjectIDs = projects
			in.DefaultProjectID = int64Ptr(projects[0])
			in.Settings = settings
		})
	}
	createTask := func(botID, projectID int64) store.Session {
		task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
			Owner: e.owner1, BotID: botID, ProjectID: int64Ptr(projectID),
			TaskType: service.BotTaskTypeAgent, Title: "provider task",
		})
		require.NoError(t, err)
		ws, err := e.q.GetSession(e.ctx, task.ID)
		require.NoError(t, err)
		return ws
	}
	assertUnbound := func(ws store.Session) {
		t.Helper()
		assert.False(t, ws.EnvProviderID.Valid, "provider should be unbound")
		assert.Equal(t, "", ws.EnvProviderGroup, "group should be unbound")
	}
	assertProvider := func(ws store.Session, want int64) {
		t.Helper()
		require.True(t, ws.EnvProviderID.Valid)
		assert.Equal(t, want, ws.EnvProviderID.Int64)
		assert.Equal(t, "", ws.EnvProviderGroup)
	}

	t.Run("inherit uses the project default provider", func(t *testing.T) {
		bot := newBotWithSettings("inherit-default", `{"cli_type":"claude","env_provider_mode":"inherit"}`, e.p1.ID, e.p2.ID)
		assertProvider(createTask(bot.ID, e.p1.ID), projectProvider.ID)

		// Main workspace has no project, so it stays unbound.
		mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
		require.NoError(t, err)
		assertUnbound(mainWS)
	})

	t.Run("missing mode without binding behaves as inherit", func(t *testing.T) {
		bot := newBotWithSettings("legacy-inherit", `{"cli_type":"claude"}`, e.p1.ID)
		assertProvider(createTask(bot.ID, e.p1.ID), projectProvider.ID)
	})

	t.Run("inherit uses the project default group", func(t *testing.T) {
		bot := newBotWithSettings("inherit-group", `{"cli_type":"claude"}`, e.p2.ID)
		ws := createTask(bot.ID, e.p2.ID)
		assert.False(t, ws.EnvProviderID.Valid)
		assert.Equal(t, "project-group", ws.EnvProviderGroup)
	})

	t.Run("inherit leaves a project without default unbound", func(t *testing.T) {
		noDefault, err := e.q.CreateProject(e.ctx, store.CreateProjectParams{
			Name: "no-default", OwnerType: "user", OwnerID: e.owner1.ID,
		})
		require.NoError(t, err)
		bot := newBotWithSettings("inherit-none", `{"cli_type":"claude","env_provider_mode":"inherit"}`, noDefault.ID)
		assertUnbound(createTask(bot.ID, noDefault.ID))
	})

	t.Run("explicit provider overrides the project default", func(t *testing.T) {
		bot := newBotWithSettings("explicit-provider",
			fmt.Sprintf(`{"cli_type":"claude","env_provider_mode":"provider","env_provider_id":%d}`, explicitProvider.ID),
			e.p1.ID, e.p3.ID)
		assertProvider(createTask(bot.ID, e.p1.ID), explicitProvider.ID)
		mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
		require.NoError(t, err)
		assertProvider(mainWS, explicitProvider.ID)
	})

	t.Run("legacy provider settings override the project default", func(t *testing.T) {
		bot := newBotWithSettings("legacy-provider",
			fmt.Sprintf(`{"cli_type":"claude","env_provider_id":%d}`, explicitProvider.ID), e.p1.ID)
		assertProvider(createTask(bot.ID, e.p1.ID), explicitProvider.ID)
	})

	t.Run("explicit group overrides the project default provider", func(t *testing.T) {
		bot := newBotWithSettings("explicit-group",
			`{"cli_type":"claude","env_provider_mode":"group","env_provider_group":"team-a"}`, e.p1.ID)
		ws := createTask(bot.ID, e.p1.ID)
		assert.False(t, ws.EnvProviderID.Valid)
		assert.Equal(t, "team-a", ws.EnvProviderGroup)
		assert.NotZero(t, groupMember.ID)
		mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
		require.NoError(t, err)
		assert.False(t, mainWS.EnvProviderID.Valid)
		assert.Equal(t, "team-a", mainWS.EnvProviderGroup)
	})

	t.Run("legacy group settings override the project default", func(t *testing.T) {
		bot := newBotWithSettings("legacy-group",
			`{"cli_type":"claude","env_provider_group":"team-a"}`, e.p1.ID)
		ws := createTask(bot.ID, e.p1.ID)
		assert.False(t, ws.EnvProviderID.Valid)
		assert.Equal(t, "team-a", ws.EnvProviderGroup)
	})

	t.Run("none clears the inherited project default", func(t *testing.T) {
		bot := newBotWithSettings("none-mode", `{"cli_type":"claude","env_provider_mode":"none"}`, e.p1.ID, e.p2.ID)
		assertUnbound(createTask(bot.ID, e.p1.ID))
		assertUnbound(createTask(bot.ID, e.p2.ID))
		mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
		require.NoError(t, err)
		assertUnbound(mainWS)
	})

	t.Run("none wins over stray provider fields", func(t *testing.T) {
		bot := newBotWithSettings("none-with-fields",
			fmt.Sprintf(`{"cli_type":"claude","env_provider_mode":"none","env_provider_id":%d,"env_provider_group":"team-a"}`, explicitProvider.ID),
			e.p1.ID)
		assertUnbound(createTask(bot.ID, e.p1.ID))
	})

	t.Run("updating to none clears the main workspace binding", func(t *testing.T) {
		bot := newBotWithSettings("update-to-none",
			fmt.Sprintf(`{"cli_type":"claude","env_provider_mode":"provider","env_provider_id":%d}`, explicitProvider.ID), e.p1.ID)
		mainWS, err := e.q.GetSession(e.ctx, bot.MainSessionID.Int64)
		require.NoError(t, err)
		assertProvider(mainWS, explicitProvider.ID)

		noneSettings := `{"cli_type":"claude","env_provider_mode":"none"}`
		updated, err := e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &noneSettings})
		require.NoError(t, err)
		mainWS, err = e.q.GetSession(e.ctx, updated.MainSessionID.Int64)
		require.NoError(t, err)
		assertUnbound(mainWS)

		providerSettings := fmt.Sprintf(`{"cli_type":"claude","env_provider_mode":"provider","env_provider_id":%d}`, explicitProvider.ID)
		updated, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Settings: &providerSettings})
		require.NoError(t, err)
		mainWS, err = e.q.GetSession(e.ctx, updated.MainSessionID.Int64)
		require.NoError(t, err)
		assertProvider(mainWS, explicitProvider.ID)
	})
}
