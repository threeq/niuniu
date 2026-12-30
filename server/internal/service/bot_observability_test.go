package service_test

import (
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotObservabilityStatsAggregation(t *testing.T) {
	env := newBotTestEnv(t)
	bot := env.newBot(t, env.owner1, "stats-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(env.p1.ID)
		in.ProjectIDs = []int64{env.p1.ID, env.p2.ID}
	})
	obs := service.NewBotObservabilityService(env.q, env.db)
	now := time.Now().UTC()

	task, err := env.svc.CreateBotTask(env.ctx, service.CreateBotTaskInput{
		Owner: env.owner1, BotID: bot.ID, ProjectID: int64Ptr(env.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "task in p1", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	_, err = env.svc.UpdateBotTask(env.ctx, env.owner1, bot.ID, task.ID, service.UpdateBotTaskInput{
		Status: strPtr(service.BotTaskStatusDone),
	})
	require.NoError(t, err)

	run1, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(env.p1.ID),
		TriggerType: service.BotTriggerMessage, TriggerRef: "msg-1",
	})
	require.NoError(t, err)
	run2, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(env.p1.ID),
		TriggerType: service.BotTriggerAutomation, TriggerRef: "auto-1",
	})
	require.NoError(t, err)
	run3, err := env.svc.CreateSessionRun(env.ctx, service.CreateBotRunInput{
		Owner: env.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(env.p2.ID),
		TriggerType: service.BotTriggerManual, TriggerRef: "manual-1",
	})
	require.NoError(t, err)

	s1, e1 := now.Add(-5*time.Second), now.Add(-4*time.Second)
	s2, e2 := now.Add(-10*time.Second), now.Add(-7*time.Second)
	_, err = env.db.Exec(`UPDATE session_runs SET status = 'done', cost_usd = ?, input_tokens = ?, output_tokens = ?,
		cache_creation_tokens = ?, cache_read_tokens = ?, error = '', started_at = ?, finished_at = ? WHERE id = ?`,
		0.10, 10, 5, 2, 1, s1, e1, run1.ID)
	require.NoError(t, err)
	_, err = env.db.Exec(`UPDATE session_runs SET status = 'failed', cost_usd = ?, input_tokens = ?, output_tokens = ?,
		error = ?, started_at = ?, finished_at = ? WHERE id = ?`,
		0.20, 20, 10, "timeout\nstack trace line", s2, e2, run2.ID)
	require.NoError(t, err)
	_, err = env.db.Exec(`UPDATE session_runs SET status = 'cancelled', cost_usd = 0, input_tokens = ?, output_tokens = ?,
		error = '' WHERE id = ?`, 5, 2, run3.ID)
	require.NoError(t, err)

	stats, err := obs.GetStats(env.ctx, env.owner1, bot.ID, service.BotStatsFilter{})
	require.NoError(t, err)
	assert.Equal(t, 3, stats.TotalRuns)
	assert.Equal(t, 1, stats.CompletedRuns)
	assert.Equal(t, 2, stats.FailedRuns)
	assert.InDelta(t, 1.0/3.0, stats.SuccessRate, 1e-6)
	assert.Equal(t, 1, stats.StatusCounts.Done)
	assert.Equal(t, 1, stats.StatusCounts.Failed)
	assert.Equal(t, 1, stats.StatusCounts.Cancelled)
	assert.InDelta(t, 0.30, stats.CostUSD, 1e-9)
	assert.InDelta(t, 0.10, stats.AverageCostUSD, 1e-9)
	assert.Equal(t, int64(35), stats.Tokens.Input)
	assert.Equal(t, int64(17), stats.Tokens.Output)
	assert.Equal(t, int64(2), stats.Tokens.CacheCreation)
	assert.Equal(t, int64(1), stats.Tokens.CacheRead)
	assert.Equal(t, int64(55), stats.Tokens.Total)
	assert.Equal(t, 2, stats.Duration.Count)
	assert.InDelta(t, 2000, stats.Duration.AverageMS, 1)
	assert.InDelta(t, 1000, stats.Duration.MinMS, 1)
	assert.InDelta(t, 3000, stats.Duration.MaxMS, 1)
	assert.InDelta(t, 3000, stats.Duration.P95MS, 1)
	assert.Equal(t, 1, stats.ByTrigger["message"])
	assert.Equal(t, 1, stats.ByTrigger["automation"])
	assert.Equal(t, 1, stats.ByTrigger["manual"])

	reasons := map[string]int{}
	for _, fr := range stats.FailureReasons {
		reasons[fr.Reason] = fr.Count
	}
	assert.Equal(t, 1, reasons["timeout"])
	assert.Equal(t, 1, reasons["cancelled"])
	assert.NotContains(t, reasons, "unknown")

	require.Len(t, stats.Projects, 2)
	byProject := map[int64]service.BotProjectStats{}
	for _, p := range stats.Projects {
		byProject[p.ProjectID] = p
	}
	p1 := byProject[env.p1.ID]
	assert.Equal(t, "p1", p1.ProjectName)
	assert.Equal(t, 2, p1.RunCount)
	assert.Equal(t, 1, p1.CompletedRuns)
	assert.Equal(t, 1, p1.FailedRuns)
	assert.Equal(t, 1, p1.TaskCount)
	assert.InDelta(t, 0.5, p1.SuccessRate, 1e-9)
	assert.InDelta(t, 0.30, p1.CostUSD, 1e-9)
	assert.Equal(t, int64(30), p1.Tokens.Input)
	assert.InDelta(t, 2000, p1.AverageDurationMS, 1)
	require.NotEmpty(t, p1.FailureReasons)
	assert.Equal(t, "timeout", p1.FailureReasons[0].Reason)
	p2 := byProject[env.p2.ID]
	assert.Equal(t, "p2", p2.ProjectName)
	assert.Equal(t, 1, p2.RunCount)
	assert.Equal(t, 1, p2.FailedRuns)
	assert.Equal(t, 0, p2.TaskCount)

	assert.Equal(t, 1, stats.Tasks.Total)
	assert.Equal(t, 1, stats.Tasks.Completed)
	assert.Equal(t, 1, stats.Tasks.ByStatus["done"])
	assert.Equal(t, 1, stats.Tasks.ByType["agent"])
	assert.InDelta(t, 1.0, stats.Tasks.SuccessRate, 1e-9)

	// Project filter narrows both run and task aggregates.
	filtered, err := obs.GetStats(env.ctx, env.owner1, bot.ID, service.BotStatsFilter{ProjectID: int64Ptr(env.p1.ID)})
	require.NoError(t, err)
	assert.Equal(t, 2, filtered.TotalRuns)
	assert.Equal(t, 1, filtered.Tasks.Total)
	assert.Len(t, filtered.Projects, 1)
	assert.Equal(t, env.p1.ID, filtered.Projects[0].ProjectID)

	// Cross-owner / cross-owner project isolation.
	_, err = obs.GetStats(env.ctx, env.owner2, bot.ID, service.BotStatsFilter{})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
	_, err = obs.GetStats(env.ctx, env.owner1, bot.ID, service.BotStatsFilter{ProjectID: int64Ptr(env.other.ID)})
	assert.ErrorIs(t, err, service.ErrBotInvalidProject)
}

func TestBotEvaluationEvalMemoryRollbacksAndAlerts(t *testing.T) {
	env := newBotTestEnv(t)
	bot := env.newBot(t, env.owner1, "eval-bot")
	assets := service.NewBotAssetService(env.q, env.db)
	memories := service.NewBotMemoryService(env.q, env.db)
	autos := service.NewBotAutomationService(env.q, env.db, env.svc)
	safety := service.NewBotSafetyService(env.q, env.db, env.svc, assets, autos)
	obs := service.NewBotObservabilityService(env.q, env.db)
	obs.SetClock(func() time.Time { return time.Now().UTC() })

	// v1 passes eval.
	v1, err := assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context:   verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:      service.BotAssetKindSOP,
		Key:       "daily",
		Patch:     map[string]any{"content": "hello world"},
		EvalCases: []service.BotAssetEvalCase{{Input: "x", ExpectContains: []string{"hello"}}},
	})
	require.NoError(t, err)
	require.NotNil(t, v1.Asset)
	assert.Equal(t, service.BotAssetEvalStatusPassed, v1.Version.EvalStatus)

	// A failing eval records a failed version and denied audit, keeping v1 active.
	_, err = assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context:     verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:        service.BotAssetKindSOP,
		Key:         "daily",
		BaseVersion: int64Ptr(1),
		Patch:       map[string]any{"content": "goodbye world"},
		EvalCases:   []service.BotAssetEvalCase{{Input: "x", ExpectContains: []string{"hello"}}},
	})
	require.ErrorIs(t, err, service.ErrBotAssetEvalFailed)

	// v2 succeeds, then rollback restores v1 as a new applied version.
	v2, err := assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context:     verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:        service.BotAssetKindSOP,
		Key:         "daily",
		BaseVersion: int64Ptr(1),
		Patch:       map[string]any{"content": "hello world v2"},
		EvalCases:   []service.BotAssetEvalCase{{Input: "x", ExpectContains: []string{"hello"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), v2.Version.Version)
	rb, err := assets.RollbackAsset(env.ctx, env.owner1, bot.ID, v1.Asset.ID, 1, "revert bad v2")
	require.NoError(t, err)
	assert.Equal(t, int64(3), rb.Version.Version)

	// Locked target attempt triggers a sensitive-target anomaly.
	_, err = assets.SelfModify(env.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(env.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSoulCore,
		Key:     "default",
		Patch:   map[string]any{"content": "replace core"},
	})
	require.ErrorIs(t, err, service.ErrBotAssetLocked)

	// Memory usage: one of two memories is retrieved/used.
	m1, err := memories.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: "note", Content: "prefers concise answers", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	_, err = memories.Write(env.ctx, service.WriteBotMemoryInput{
		Owner: env.owner1, BotID: bot.ID, Scope: service.BotMemoryScopeBot,
		Kind: "note", Content: "unused memory", SourceType: service.BotMemorySourceManual,
	})
	require.NoError(t, err)
	require.NoError(t, env.q.TouchBotMemoryLastUsed(env.ctx, m1.Memory.ID))

	// Kill switch drives a critical alert.
	_, _, err = safety.SetKillSwitch(env.ctx, env.owner1, true, "incident")
	require.NoError(t, err)

	evaluation, err := obs.GetEvaluation(env.ctx, env.owner1, bot.ID, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(7), int64(evaluation.WindowDays))
	assert.Equal(t, 4, evaluation.Eval.TotalVersions)
	assert.Equal(t, 3, evaluation.Eval.Applied)
	assert.Equal(t, 1, evaluation.Eval.Failed)
	assert.Equal(t, 2, evaluation.Eval.EvalPassed)
	assert.Equal(t, 1, evaluation.Eval.EvalFailed)
	assert.Equal(t, 1, evaluation.Eval.EvalSkipped)
	assert.InDelta(t, 2.0/3.0, evaluation.Eval.PassRate, 1e-6)
	assert.Equal(t, 2, evaluation.Eval.SelfModifications)
	assert.Equal(t, 1, evaluation.Eval.OwnerModifications)
	assert.Equal(t, 1, evaluation.Eval.FailedEvalsInWindow)
	assert.NotEmpty(t, evaluation.Eval.Recent)

	assert.Equal(t, 2, evaluation.Memory.TotalActive)
	assert.Equal(t, 1, evaluation.Memory.Used)
	assert.InDelta(t, 0.5, evaluation.Memory.HitRate, 1e-9)
	assert.Equal(t, 2, evaluation.Memory.ByScope["bot"])
	assert.NotNil(t, evaluation.Memory.LastUsedAt)

	assert.Equal(t, 1, evaluation.Rollbacks.Total)
	assert.Equal(t, 1, evaluation.Rollbacks.AssetRollbacks)
	assert.Equal(t, 1, evaluation.Rollbacks.InWindow)
	assert.NotNil(t, evaluation.Rollbacks.LastRollbackAt)

	alertMap := map[string]service.BotAnomalyAlert{}
	for _, a := range evaluation.Alerts {
		alertMap[a.ID] = a
	}
	assert.Contains(t, alertMap, "kill_switch_active")
	assert.Equal(t, "critical", alertMap["kill_switch_active"].Severity)
	assert.Contains(t, alertMap, "failed_eval")
	assert.Contains(t, alertMap, "denied_actions")
	assert.Contains(t, alertMap, "sensitive_target_attempt")
	assert.Equal(t, "critical", alertMap["sensitive_target_attempt"].Severity)
	assert.Equal(t, "critical", evaluation.Health)

	// Owner isolation.
	_, err = obs.GetEvaluation(env.ctx, env.owner2, bot.ID, 7)
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotSecurityAuditCategoriesAndFilters(t *testing.T) {
	e := newConnectorSkillEnv(t)
	bot := e.newBot(t, e.owner1, "audit-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"allowed_tools":["shell"]}`
	})
	obs := service.NewBotObservabilityService(e.q, e.db)

	// task_config_change: task create, config update, task delete.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "audited task", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	newName := "audit-bot-v2"
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Name: &newName})
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteBotTask(e.ctx, e.owner1, bot.ID, task.ID))

	// external_injection: untrusted source creates a pending proposal only.
	_, err = e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceExternalWeb),
		Kind:    service.BotAssetKindSoulLearned,
		Key:     "web",
		Patch:   map[string]any{"content": "content from a web page"},
	})
	require.NoError(t, err)

	// unauthorized_attempt: locked core modification denied.
	_, err = e.assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSoulCore,
		Key:     "default",
		Patch:   map[string]any{"content": "replace core"},
	})
	require.ErrorIs(t, err, service.ErrBotAssetLocked)

	// approval_bypass: sensitive tool call with an invalid approval request id.
	_, err = e.policy.EvaluateToolCall(e.ctx, service.BotToolCallRequest{
		Owner: e.owner1, BotID: bot.ID, ProjectID: e.p1.ID,
		Tool: "shell", Operation: "execute", Input: map[string]any{"cmd": "ls"},
		SourceType: "bot", TriggerRef: "run:1", ApprovalRequestID: 999999,
	})
	require.ErrorIs(t, err, service.ErrBotPolicyApprovalInvalid)

	// permission_credential_change: connector grant creation.
	e.ensureProvider(t, "github", 1)
	_, err = e.connectors.CreateConnector(e.ctx, e.owner1, bot.ID, service.CreateBotConnectorInput{
		Kind: service.BotConnectorKindIntegration, Key: "github", Name: "GitHub",
		TargetRef: "github", AllowedOperations: []string{"listIssues"},
	})
	require.NoError(t, err)

	audit, err := obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryExternalInjection], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryUnauthorized], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryApprovalBypass], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryPermissionCredential], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryTaskConfig], 3)
	assert.Equal(t, audit.TotalEvents, len(audit.Events))
	require.Len(t, audit.Categories, 7)

	// Category filter returns only matching classified events.
	approved, err := obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{
		Category: service.BotAuditCategoryApprovalBypass,
	})
	require.NoError(t, err)
	require.NotEmpty(t, approved.Events)
	for _, ev := range approved.Events {
		assert.Equal(t, service.BotAuditCategoryApprovalBypass, ev.Category)
	}
	assert.Equal(t, approved.Counts[service.BotAuditCategoryApprovalBypass], len(approved.Events))

	// Outcome + event_type filters.
	denied, err := obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{
		Outcome: service.BotAuditOutcomeDenied, Limit: 2,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(denied.Events), 2)
	require.NotEmpty(t, denied.Events)
	for _, ev := range denied.Events {
		assert.Equal(t, service.BotAuditOutcomeDenied, ev.Outcome)
	}
	taskEvents, err := obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{
		EventType: service.BotAuditEventTaskCreate,
	})
	require.NoError(t, err)
	require.Len(t, taskEvents.Events, 1)
	assert.Equal(t, service.BotAuditCategoryTaskConfig, taskEvents.Events[0].Category)

	// Invalid filters and owner isolation.
	_, err = obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{Category: "bogus"})
	assert.Error(t, err)
	_, err = obs.GetSecurityAudit(e.ctx, e.owner1, bot.ID, service.BotSecurityAuditFilter{Outcome: "bogus"})
	assert.Error(t, err)
	_, err = obs.GetSecurityAudit(e.ctx, e.owner2, bot.ID, service.BotSecurityAuditFilter{})
	assert.ErrorIs(t, err, service.ErrBotNotFound)
}

func TestBotSafetyControlsEnforceAndAudit(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	assets := service.NewBotAssetService(e.q, e.db)
	safety := service.NewBotSafetyService(e.q, e.db, e.svc, assets, e.autos)
	bot := e.newBot(t, e.owner1, "safety-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
	})

	auto := e.createAuto(t, e.owner1, bot.ID, &e.p1.ID, "auto-1",
		`{"type":"daily","time":"09:00"}`, `{"type":"event","events":["issue.created"]}`,
		agentTaskAction, nil)

	// Seed a bot-authored asset version to roll back later.
	v1, err := assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSOP, Key: "ops",
		Patch: map[string]any{"content": "safe v1"},
	})
	require.NoError(t, err)
	v2, err := assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSOP, Key: "ops", BaseVersion: int64Ptr(1),
		Patch: map[string]any{"content": "risky v2"},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), v2.Version.Version)

	// Kill switch ON: block task/run/self-modify/automation and audit.
	control, events, err := safety.SetKillSwitch(e.ctx, e.owner1, true, "incident-1")
	require.NoError(t, err)
	assert.True(t, control.KillSwitchEnabled)
	require.Len(t, events, 1)
	assert.Equal(t, service.BotAuditEventKillSwitchEnable, events[0].EventType)

	_, err = e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "blocked task",
	})
	assert.ErrorIs(t, err, service.ErrBotKillSwitchEnabled)
	_, err = e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(e.p1.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotKillSwitchEnabled)
	_, err = assets.SelfModify(e.ctx, service.SelfModifyBotAssetInput{
		Context: verifiedCtx(e.owner1, bot.ID, service.BotAssetSourceBotReflection),
		Kind:    service.BotAssetKindSOP, Key: "ops", BaseVersion: int64Ptr(2),
		Patch: map[string]any{"content": "blocked write"},
	})
	assert.ErrorIs(t, err, service.ErrBotKillSwitchEnabled)
	treq, terr := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.Error(t, terr)
	assert.ErrorIs(t, terr, service.ErrBotKillSwitchEnabled)
	require.NotNil(t, treq.Run)
	assert.Equal(t, service.BotAutomationRunBlocked, treq.Run.Status)

	state, err := safety.GetState(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.True(t, state.KillSwitchEnabled)
	assert.Equal(t, "incident-1", state.KillSwitchReason)
	assert.Equal(t, 1, state.EnabledAutomations)
	assert.NotEmpty(t, state.RecentSafetyEvents)

	// Kill switch is owner-scoped: another owner is unaffected.
	otherBot := e.newBot(t, e.owner2, "other-owner-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.other.ID)
		in.ProjectIDs = []int64{e.other.ID}
	})
	otherState, err := safety.GetState(e.ctx, e.owner2, otherBot.ID)
	require.NoError(t, err)
	assert.False(t, otherState.KillSwitchEnabled)

	// Switch OFF restores action paths.
	_, _, err = safety.SetKillSwitch(e.ctx, e.owner1, false, "resolved")
	require.NoError(t, err)

	// Pause / resume.
	paused, pauseEv, err := safety.PauseBot(e.ctx, e.owner1, bot.ID, "maintenance")
	require.NoError(t, err)
	assert.Equal(t, service.BotStatusPaused, paused.Status)
	assert.Equal(t, service.BotAuditEventBotPause, pauseEv.EventType)
	_, err = e.svc.CreateSessionRun(e.ctx, service.CreateBotRunInput{
		Owner: e.owner1, BotID: bot.ID, ExplicitProjectID: int64Ptr(e.p1.ID),
	})
	assert.ErrorIs(t, err, service.ErrBotPolicyBotInactive)
	resumed, resumeEv, err := safety.ResumeBot(e.ctx, e.owner1, bot.ID, "back")
	require.NoError(t, err)
	assert.Equal(t, service.BotStatusActive, resumed.Status)
	assert.Equal(t, service.BotAuditEventBotResume, resumeEv.EventType)

	// Stop all automations.
	disabled, stopEv, err := safety.StopAllAutomations(e.ctx, e.owner1, bot.ID, "stop everything")
	require.NoError(t, err)
	require.Len(t, disabled, 1)
	assert.Equal(t, service.BotAuditEventAutomationStopAll, stopEv.EventType)
	_, ok := e.sched.cronExpr(auto.ID)
	assert.False(t, ok)

	// Emergency rollback: v2 -> v1, pause bot, disable automations, audit.
	auto2 := e.createAuto(t, e.owner1, bot.ID, &e.p1.ID, "auto-2",
		`{"type":"daily","time":"10:00"}`, `{"type":"event","events":["issue.created"]}`,
		agentTaskAction, nil)
	res, err := safety.EmergencyRollback(e.ctx, e.owner1, bot.ID, service.BotEmergencyRollbackInput{
		Reason: "urgent rollback",
	})
	require.NoError(t, err)
	require.Len(t, res.RolledBack, 1)
	assert.Equal(t, v1.Asset.ID, res.RolledBack[0].AssetID)
	assert.Equal(t, int64(2), res.RolledBack[0].FromVersion)
	assert.Equal(t, int64(1), res.RolledBack[0].ToVersion)
	assert.Equal(t, int64(3), res.RolledBack[0].NewVersion)
	assert.Equal(t, 1, res.AutomationsStopped)
	assert.True(t, res.BotPaused)
	assert.NotEmpty(t, res.AuditEventIDs)

	restored, err := assets.GetAsset(e.ctx, e.owner1, bot.ID, v1.Asset.ID)
	require.NoError(t, err)
	assert.Equal(t, "safe v1", restored.Content)
	assert.Equal(t, int64(3), restored.CurrentVersion)
	_, ok = e.sched.cronExpr(auto2.ID)
	assert.False(t, ok, "emergency rollback must stop automations")

	versions, err := assets.ListVersions(e.ctx, e.owner1, bot.ID, v1.Asset.ID)
	require.NoError(t, err)
	assert.Len(t, versions, 3, "rollback preserves history")

	updatedBot, err := e.svc.GetBot(e.ctx, e.owner1, bot.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotStatusPaused, updatedBot.Status)

	// Explicit rollback to a version error path and nothing-to-rollback.
	_, err = safety.EmergencyRollback(e.ctx, e.owner2, otherBot.ID, service.BotEmergencyRollbackInput{})
	require.NoError(t, err)
	_, err = safety.EmergencyRollback(e.ctx, e.owner1, bot.ID, service.BotEmergencyRollbackInput{
		AssetID: int64Ptr(v1.Asset.ID), Version: int64Ptr(999),
	})
	require.ErrorIs(t, err, service.ErrBotAssetVersionNotFound)

	// Audit trail contains the safety and task/config events.
	audit, err := assets.ListAuditEvents(e.ctx, e.owner1, bot.ID, 200)
	require.NoError(t, err)
	types := map[string]int{}
	for _, ev := range audit {
		types[ev.EventType]++
	}
	assert.GreaterOrEqual(t, types[service.BotAuditEventKillSwitchEnable], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventKillSwitchDisable], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventKillSwitchBlocked], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventBotPause], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventBotResume], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventAutomationStopAll], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventEmergencyRollback], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventAssetRollback], 1)
}
