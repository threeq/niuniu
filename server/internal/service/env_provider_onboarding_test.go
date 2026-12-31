package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

func TestEnvPlatformPresets_OfficialBaseURLsAndModels(t *testing.T) {
	cases := []struct {
		id        string
		baseURLs  map[string]string
		wantModel string
	}{
		{
			id: "deepseek",
			baseURLs: map[string]string{
				"anthropic": "https://api.deepseek.com/anthropic",
				"openai":    "https://api.deepseek.com/v1",
			},
			wantModel: "deepseek-v4-flash[1m]",
		},
		{
			id: "minimax",
			baseURLs: map[string]string{
				"anthropic": "https://api.minimaxi.com/anthropic",
				"openai":    "https://api.minimaxi.com/v1",
			},
			wantModel: "MiniMax-M2.7",
		},
		{
			id: "zhipu",
			baseURLs: map[string]string{
				"anthropic": "https://open.bigmodel.cn/api/anthropic",
				"openai":    "https://open.bigmodel.cn/api/paas/v4",
			},
			wantModel: "glm-5.1",
		},
		{
			id: "openrouter",
			baseURLs: map[string]string{
				"openai": "https://openrouter.ai/api/v1",
			},
			wantModel: "openrouter/auto",
		},
		{id: "qwen", baseURLs: map[string]string{
			"anthropic": "https://coding.dashscope.aliyuncs.com/apps/anthropic",
			"openai":    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		}, wantModel: "qwen3.6-plus"},
		{id: "moonshot", baseURLs: map[string]string{
			"anthropic": "https://api.moonshot.cn/anthropic",
			"openai":    "https://api.moonshot.cn/v1",
		}, wantModel: "kimi-k2.6"},
		{id: "volcengine-ark", baseURLs: map[string]string{
			"anthropic": "https://ark.cn-beijing.volces.com/api/coding",
			"openai":    "https://ark.cn-beijing.volces.com/api/v3",
		}, wantModel: "deepseek-v4-pro"},
	}
	for _, tc := range cases {
		preset, ok := FindEnvPlatformPreset(tc.id)
		require.Truef(t, ok, "missing preset %q", tc.id)
		require.Equal(t, tc.wantModel, preset.Model)
		require.NotEmptyf(t, preset.Models, "preset %s should list model candidates", tc.id)
		require.Equalf(t, preset.Model, preset.Models[0], "preset %s default model should be the first candidate", tc.id)
		for proto, url := range tc.baseURLs {
			require.Equalf(t, url, preset.BaseURLs[proto], "preset %s protocol %s", tc.id, proto)
		}
	}
}

// TestEnvProviderAndAccountSeedDefaults_OfficialPlatforms covers the fresh
// install seed: official platform presets land with their base_urls/models,
// accounts are seeded, re-seeding is idempotent, and user edits survive.
func TestEnvProviderAndAccountSeedDefaults_OfficialPlatforms(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	providerSvc := NewEnvProviderService(q, db, nil)
	accountSvc := NewEnvAccountService(q, db, nil)

	require.NoError(t, accountSvc.SeedDefaults(ctx))
	require.NoError(t, providerSvc.SeedDefaults(ctx))

	providers, err := providerSvc.List(ctx)
	require.NoError(t, err)
	byName := map[string]store.EnvProvider{}
	for _, p := range providers {
		byName[p.Name] = p
	}
	for _, name := range []string{"DeepSeek", "MiniMax", "智谱", "OpenRouter", "通义千问", "Kimi", "火山方舟"} {
		p, ok := byName[name]
		require.Truef(t, ok, "provider %q not seeded", name)
		require.EqualValues(t, 1, p.Enabled, "seeded provider %q should be enabled", name)
	}
	var deepseekURLs map[string]string
	require.NoError(t, json.Unmarshal([]byte(byName["DeepSeek"].BaseUrls), &deepseekURLs))
	require.Equal(t, "https://api.deepseek.com/anthropic", deepseekURLs["anthropic"])
	require.Equal(t, "https://api.deepseek.com/v1", deepseekURLs["openai"])
	var openrouterURLs map[string]string
	require.NoError(t, json.Unmarshal([]byte(byName["OpenRouter"].BaseUrls), &openrouterURLs))
	require.Equal(t, "https://openrouter.ai/api/v1", openrouterURLs["openai"])
	require.Equal(t, "openrouter/auto", byName["OpenRouter"].Model)
	var zhipuURLs map[string]string
	require.NoError(t, json.Unmarshal([]byte(byName["智谱"].BaseUrls), &zhipuURLs))
	require.Equal(t, "https://open.bigmodel.cn/api/paas/v4", zhipuURLs["openai"])

	accounts, err := accountSvc.List(ctx)
	require.NoError(t, err)
	accountByName := map[string]store.EnvAccount{}
	for _, a := range accounts {
		accountByName[a.Name] = a
	}
	or, ok := accountByName["OpenRouter"]
	require.True(t, ok, "OpenRouter account not seeded")
	require.Equal(t, "openrouter", or.Platform)

	// User edit on a seeded provider survives a second seed run.
	deepseek := byName["DeepSeek"]
	deepseek.Model = "my-custom-model"
	require.NoError(t, providerSvc.Update(ctx, deepseek.ID, deepseek))
	require.NoError(t, providerSvc.SeedDefaults(ctx))
	require.NoError(t, accountSvc.SeedDefaults(ctx))
	after, err := providerSvc.Get(ctx, deepseek.ID)
	require.NoError(t, err)
	require.Equal(t, "my-custom-model", after.Model)

	providers2, err := providerSvc.List(ctx)
	require.NoError(t, err)
	require.Len(t, providers2, len(providers), "re-seed must not duplicate providers")
	accounts2, err := accountSvc.List(ctx)
	require.NoError(t, err)
	require.Len(t, accounts2, len(accounts), "re-seed must not duplicate accounts")
}

func TestApplyOnboarding_CreatesProviderAccountAndBindsUnbound(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	svc := NewEnvProviderService(q, db, nil)

	const userID int64 = 1
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: userID})
	require.NoError(t, err)
	bot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: userID, Name: "牛牛", Status: "active",
		Settings: `{"cli_type":"claude"}`,
	})
	require.NoError(t, err)
	mainSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "main", Title: "牛牛 · 主对话",
		Path: "/tmp/main", BotID: sql.NullInt64{Int64: bot.ID, Valid: true},
	})
	require.NoError(t, err)
	plainSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "agent", Title: "task",
		Path: "/tmp/task", ProjectID: sql.NullInt64{Int64: project.ID, Valid: true},
	})
	require.NoError(t, err)

	res, err := svc.ApplyOnboarding(ctx, userID, "deepseek", "sk-real-key", "deepseek-chat", "", "", "")
	require.NoError(t, err)
	require.Equal(t, "DeepSeek", res.Provider.Name)
	require.Equal(t, "deepseek", res.Provider.Platform)
	require.Equal(t, "deepseek-chat", res.Provider.Model)
	require.Equal(t, "${ACCOUNT:DeepSeek}", res.Provider.ApiKey)
	require.EqualValues(t, 1, res.Provider.Enabled)
	require.Equal(t, "DeepSeek", res.Account.Name)
	require.Equal(t, "sk-real-key", res.Account.ApiKey)
	require.Equal(t, "deepseek", res.Account.Platform)
	require.EqualValues(t, userID, res.Account.OwnerID)

	var baseURLs map[string]string
	require.NoError(t, json.Unmarshal([]byte(res.Provider.BaseUrls), &baseURLs))
	require.Equal(t, "https://api.deepseek.com/anthropic", baseURLs["anthropic"])
	require.Equal(t, "https://api.deepseek.com/v1", baseURLs["openai"])

	require.Equal(t, 1, res.BoundBots)
	require.Equal(t, 1, res.BoundProjects)
	require.Equal(t, 2, res.BoundSessions)

	updatedProject, err := q.GetProject(ctx, project.ID)
	require.NoError(t, err)
	require.True(t, updatedProject.EnvProviderID.Valid)
	require.Equal(t, res.Provider.ID, updatedProject.EnvProviderID.Int64)

	updatedMain, err := q.GetSession(ctx, mainSession.ID)
	require.NoError(t, err)
	require.Equal(t, res.Provider.ID, updatedMain.EnvProviderID.Int64)
	updatedPlain, err := q.GetSession(ctx, plainSession.ID)
	require.NoError(t, err)
	require.Equal(t, res.Provider.ID, updatedPlain.EnvProviderID.Int64)

	updatedBot, err := q.GetBot(ctx, bot.ID)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal([]byte(updatedBot.Settings), &settings))
	require.EqualValues(t, res.Provider.ID, settings["env_provider_id"])
	require.Equal(t, "niuniu", settings["cli_type"])
	_, hasGroup := settings["env_provider_group"]
	require.False(t, hasGroup)
	require.Equal(t, "niuniu", res.CLIType)
	require.Equal(t, "niuniu", updatedMain.CliType)
	require.Equal(t, "niuniu", updatedPlain.CliType)
	require.Equal(t, "niuniu", updatedProject.DefaultCliType)
}

// TestApplyOnboarding_ReusesSeededRowsAndKeepsExistingBindings ensures the
// onboarding updates the seeded system account/provider for the platform (no
// duplicates) and never clobbers bindings the user already set.
func TestApplyOnboarding_ReusesSeededRowsAndKeepsExistingBindings(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	svc := NewEnvProviderService(q, db, nil)
	require.NoError(t, NewEnvAccountService(q, db, nil).SeedDefaults(ctx))
	require.NoError(t, svc.SeedDefaults(ctx))

	const userID int64 = 1
	other, err := q.CreateEnvProvider(ctx, store.CreateEnvProviderParams{
		Name: "other", Platform: "custom", BaseUrls: `{"openai":"https://example.test"}`,
		ApiKey: "${ACCOUNT:other}", Enabled: 1, OwnerType: "user", OwnerID: userID, Slug: "other",
	})
	require.NoError(t, err)
	boundProject, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "bound", OwnerType: "user", OwnerID: userID})
	require.NoError(t, err)
	require.NoError(t, q.SetProjectEnvProvider(ctx, store.SetProjectEnvProviderParams{
		ID: boundProject.ID, EnvProviderID: sql.NullInt64{Int64: other.ID, Valid: true},
	}))
	unboundProject, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "unbound", OwnerType: "user", OwnerID: userID})
	require.NoError(t, err)
	groupedBot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: userID, Name: "grouped", Status: "active",
		Settings: `{"cli_type":"claude","env_provider_group":"team-a"}`,
	})
	require.NoError(t, err)

	res, err := svc.ApplyOnboarding(ctx, userID, "deepseek", "sk-new-key", "", "", "", "")
	require.NoError(t, err)
	require.Equal(t, "deepseek-v4-flash[1m]", res.Provider.Model)
	require.Equal(t, "sk-new-key", res.Account.ApiKey)
	require.EqualValues(t, 2, res.BoundProjects)
	require.Equal(t, 1, res.BoundBots)

	providers, err := svc.List(ctx)
	require.NoError(t, err)
	deepseekCount := 0
	for _, p := range providers {
		if p.Platform == "deepseek" {
			deepseekCount++
		}
	}
	require.Equal(t, 1, deepseekCount, "seeded DeepSeek provider should be updated in place")

	accounts, err := q.ListEnvAccounts(ctx)
	require.NoError(t, err)
	deepseekAccounts := 0
	for _, a := range accounts {
		if a.Name == "DeepSeek" {
			deepseekAccounts++
			require.Equal(t, "sk-new-key", a.ApiKey)
		}
	}
	require.Equal(t, 1, deepseekAccounts, "seeded DeepSeek account should be updated in place")

	gotBound, err := q.GetProject(ctx, boundProject.ID)
	require.NoError(t, err)
	require.Equal(t, other.ID, gotBound.EnvProviderID.Int64, "existing project binding must not be overwritten")
	gotUnbound, err := q.GetProject(ctx, unboundProject.ID)
	require.NoError(t, err)
	require.Equal(t, res.Provider.ID, gotUnbound.EnvProviderID.Int64)

	gotBot, err := q.GetBot(ctx, groupedBot.ID)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal([]byte(gotBot.Settings), &settings))
	require.Equal(t, "team-a", settings["env_provider_group"], "existing provider group must not be overwritten")
	require.Equal(t, "niuniu", settings["cli_type"], "onboarding should bind the selected runtime")
}

func TestApplyOnboarding_ReusesExistingAccountKeyWhenKeyOmitted(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	svc := NewEnvProviderService(q, db, nil)

	_, err := q.CreateEnvAccount(ctx, store.CreateEnvAccountParams{
		Name: "DeepSeek", Platform: "deepseek", Description: "existing", ApiKey: "sk-existing-key",
		OwnerType: "user", OwnerID: 1,
	})
	require.NoError(t, err)

	res, err := svc.ApplyOnboarding(ctx, 1, "deepseek", "", "deepseek-v4-pro[1m]", "", "DeepSeek", "")
	require.NoError(t, err)
	require.Equal(t, "sk-existing-key", res.Account.ApiKey)
	require.Equal(t, "${ACCOUNT:DeepSeek}", res.Provider.ApiKey)
	require.Equal(t, "deepseek-v4-pro[1m]", res.Provider.Model)
}

func TestApplyOnboarding_Validation(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	svc := NewEnvProviderService(store.New(db), db, nil)

	_, err := svc.ApplyOnboarding(ctx, 1, "unknown-platform", "sk-key", "", "", "", "")
	require.ErrorIs(t, err, ErrEnvPlatformPresetUnknown)

	_, err = svc.ApplyOnboarding(ctx, 1, "openrouter", "  ", "", "", "", "")
	require.ErrorIs(t, err, ErrEnvOnboardingAPIKeyRequired)
}

func TestCliSubscriptionPlatforms_DefaultsAndCandidates(t *testing.T) {
	for _, tc := range []struct {
		id        string
		cliType   string
		defaultM  string
		candidate string
	}{
		{"claude", "claude", "opus", "sonnet"},
		{"codex", "codex", "gpt-5-codex", "o4-mini"},
	} {
		p, ok := FindCliSubscriptionPlatform(tc.id)
		require.True(t, ok, tc.id)
		require.Equal(t, tc.cliType, p.CliType)
		require.Equal(t, tc.defaultM, p.DefaultModel)
		require.Equal(t, p.DefaultModel, p.Models[0])
		require.Contains(t, p.Models, tc.candidate)
		require.True(t, IsCliSubscriptionPlatform(tc.id))
	}
	require.False(t, IsCliSubscriptionPlatform("deepseek"))
}

func TestApplySubscriptionOnboarding_BindsCliTypeModelAndClearsProvider(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	svc := NewEnvProviderService(q, db, nil)

	const userID int64 = 1
	bot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: userID, Name: "牛牛", Status: "active",
		Settings: `{"cli_type":"claude","env_provider_id":77,"env_provider_group":"team"}`,
	})
	require.NoError(t, err)
	mainSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "main", Title: "牛牛 · 主对话",
		Path: "/tmp/main", BotID: sql.NullInt64{Int64: bot.ID, Valid: true},
	})
	require.NoError(t, err)
	_ = q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
		ID: mainSession.ID, EnvProviderID: sql.NullInt64{Int64: 77, Valid: true},
	})
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: userID})
	require.NoError(t, err)
	_ = q.SetProjectEnvProvider(ctx, store.SetProjectEnvProviderParams{
		ID: project.ID, EnvProviderID: sql.NullInt64{Int64: 88, Valid: true},
	})
	otherSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "agent", Title: "task",
		Path: "/tmp/task", CliType: "claude", ProjectID: sql.NullInt64{Int64: project.ID, Valid: true},
	})
	require.NoError(t, err)
	_ = q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
		ID: otherSession.ID, EnvProviderID: sql.NullInt64{Int64: 99, Valid: true},
	})

	res, err := svc.ApplySubscriptionOnboarding(ctx, userID, "codex", "gpt-5.2-codex", "")
	require.NoError(t, err)
	require.Equal(t, "codex", res.CLIType)
	require.Equal(t, "gpt-5.2-codex", res.Model)
	require.Equal(t, 1, res.BoundBots)
	require.Equal(t, 1, res.BoundProjects)
	require.Equal(t, 2, res.BoundSessions)

	updatedBot, err := q.GetBot(ctx, bot.ID)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal([]byte(updatedBot.Settings), &settings))
	require.Equal(t, "codex", settings["cli_type"])
	require.Equal(t, "gpt-5.2-codex", settings["model"])
	_, hasPID := settings["env_provider_id"]
	_, hasGroup := settings["env_provider_group"]
	require.False(t, hasPID)
	require.False(t, hasGroup)

	gotMain, err := q.GetSession(ctx, mainSession.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotMain.CliType)
	require.False(t, gotMain.EnvProviderID.Valid)
	require.Empty(t, gotMain.EnvProviderGroup)
	mainEnv, err := q.ListSessionEnv(ctx, mainSession.ID)
	require.NoError(t, err)
	require.Contains(t, sessionEnvMap(mainEnv), "NIUNIU_MODEL")
	require.Equal(t, "gpt-5.2-codex", sessionEnvMap(mainEnv)["NIUNIU_MODEL"])

	gotOther, err := q.GetSession(ctx, otherSession.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotOther.CliType)
	require.False(t, gotOther.EnvProviderID.Valid)
	otherEnv, err := q.ListSessionEnv(ctx, otherSession.ID)
	require.NoError(t, err)
	require.Equal(t, "gpt-5.2-codex", sessionEnvMap(otherEnv)["NIUNIU_MODEL"])

	gotProject, err := q.GetProject(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotProject.DefaultCliType)
	require.False(t, gotProject.EnvProviderID.Valid)
	require.Empty(t, gotProject.EnvProviderGroup)

	// Default model is used when the caller omits one.
	res, err = svc.ApplySubscriptionOnboarding(ctx, userID, "claude", "", "")
	require.NoError(t, err)
	require.Equal(t, "opus", res.Model)
	require.Equal(t, "claude", res.CLIType)

	// Explicit runtime overrides the subscription's default CLI type
	// (e.g. Claude subscription account but Niuniu runtime / fallback).
	res, err = svc.ApplySubscriptionOnboarding(ctx, userID, "claude", "", "niuniu")
	require.NoError(t, err)
	require.Equal(t, "niuniu", res.CLIType)
	require.Equal(t, "opus", res.Model)
	gotMain, err = q.GetSession(ctx, mainSession.ID)
	require.NoError(t, err)
	require.Equal(t, "niuniu", gotMain.CliType)

	_, err = svc.ApplySubscriptionOnboarding(ctx, userID, "claude", "", "bogus")
	require.ErrorIs(t, err, ErrInvalidCliType)

	_, err = svc.ApplySubscriptionOnboarding(ctx, userID, "nope", "", "")
	require.ErrorIs(t, err, ErrEnvPlatformPresetUnknown)
}

func TestApplyOnboarding_BindsSelectedRuntimeCLIType(t *testing.T) {
	ctx := context.Background()
	db := setupEnvPresetTestDB(t)
	q := store.New(db)
	svc := NewEnvProviderService(q, db, nil)

	const userID int64 = 1
	bot, err := q.CreateBot(ctx, store.CreateBotParams{
		OwnerType: "user", OwnerID: userID, Name: "牛牛", Status: "active",
		Settings: `{"cli_type":"claude"}`,
	})
	require.NoError(t, err)
	mainSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "main", Title: "牛牛 · 主对话",
		Path: "/tmp/main", BotID: sql.NullInt64{Int64: bot.ID, Valid: true},
	})
	require.NoError(t, err)
	project, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: userID})
	require.NoError(t, err)
	otherSession, err := q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType: "user", OwnerID: userID, Kind: "agent", Title: "task",
		Path: "/tmp/task", ProjectID: sql.NullInt64{Int64: project.ID, Valid: true},
	})
	require.NoError(t, err)

	res, err := svc.ApplyOnboarding(ctx, userID, "deepseek", "sk-key", "", "", "", "codex")
	require.NoError(t, err)
	require.Equal(t, "codex", res.CLIType)
	require.Equal(t, 1, res.BoundBots)
	require.Equal(t, 1, res.BoundProjects)
	require.Equal(t, 2, res.BoundSessions)

	updatedBot, err := q.GetBot(ctx, bot.ID)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal([]byte(updatedBot.Settings), &settings))
	require.Equal(t, "codex", settings["cli_type"])
	require.EqualValues(t, res.Provider.ID, settings["env_provider_id"])

	gotMain, err := q.GetSession(ctx, mainSession.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotMain.CliType)
	require.Equal(t, res.Provider.ID, gotMain.EnvProviderID.Int64)
	gotOther, err := q.GetSession(ctx, otherSession.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotOther.CliType)
	require.Equal(t, res.Provider.ID, gotOther.EnvProviderID.Int64)
	gotProject, err := q.GetProject(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, "codex", gotProject.DefaultCliType)
	require.Equal(t, res.Provider.ID, gotProject.EnvProviderID.Int64)

	_, err = svc.ApplyOnboarding(ctx, userID, "deepseek", "sk-key", "", "", "", "bogus")
	require.ErrorIs(t, err, ErrInvalidCliType)
}

func sessionEnvMap(rows []store.SessionEnv) map[string]string {
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out
}
