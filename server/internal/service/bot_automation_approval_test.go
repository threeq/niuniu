package service_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newWaitingApprovalEnv(t *testing.T) (*botAutomationTestEnv, *actionTestDeps, store.Bot) {
	t.Helper()
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "approval-flow-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	return e, d, bot
}

func assertAuditEvent(t *testing.T, e *botAutomationTestEnv, botID int64, eventType, outcome string) store.BotAuditEvent {
	t.Helper()
	events, err := e.q.ListBotAuditEvents(e.ctx, store.ListBotAuditEventsParams{
		BotID: botID, OwnerType: e.owner1.Type, OwnerID: e.owner1.ID, Limit: 200,
	})
	require.NoError(t, err)
	for _, ev := range events {
		if ev.EventType == eventType && ev.Outcome == outcome {
			return ev
		}
	}
	assert.Failf(t, "audit event not found", "event_type=%s outcome=%s", eventType, outcome)
	return store.BotAuditEvent{}
}

func TestBotAutomationApproval_ApproveContinuesWorkflowOnce(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Approve deploy", "", `{}`,
		`{"type":"send_im_approval","title":"发布审批","message":"是否发布 {{event.kind}}？","on_approve":{"type":"send_main_message","message":"已批准 {{automation.name}} {{event.kind}}"}}`, nil)

	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{EventKind: "issue.created"})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	assert.True(t, res.Run.ApprovalRequestID.Valid)
	assert.False(t, res.Run.FinishedAt.Valid)
	assert.Contains(t, res.Run.ResumeContext, `"action_spec"`)
	assert.Contains(t, res.Run.ResumeContext, `"trigger"`)
	assert.Contains(t, res.Run.Details, `"approval_request_id"`)
	assert.Contains(t, res.Run.Details, `"approval_kind":"im_approval"`)
	assert.Equal(t, 0, d.main.count(), "on_approve must not run before approval")

	reqID := res.Run.ApprovalRequestID.Int64
	require.Len(t, d.im.calls, 1)
	require.Len(t, d.im.calls[0].Buttons, 2)
	assert.Equal(t, "askuser:"+autoItoa(reqID)+":0", d.im.calls[0].Buttons[0].Value)

	// Pending automation approval survives a boot-time ask-user recovery pass.
	require.NoError(t, d.ask.OnStartup(e.ctx))
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "pending", req.Status)

	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalRequested, service.BotAuditOutcomePending)

	require.NoError(t, d.ask.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Question: "是否发布 issue.created？", Labels: []string{"批准"}}},
	}))
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.True(t, runs[0].FinishedAt.Valid)
	details := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(runs[0].Details), &details))
	assert.Equal(t, "approved", details["approval_decision"])
	assert.Equal(t, "issue.created", details["event_kind"])
	require.Equal(t, 1, d.main.count())
	assert.Equal(t, "已批准 Approve deploy issue.created", d.main.calls[0].Content)

	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalDecided, service.BotAuditOutcomeAllowed)

	// Duplicate decision and repeated reconciliation never re-execute the action.
	err = d.ask.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Question: "是否发布 issue.created？", Labels: []string{"批准"}}},
	})
	assert.ErrorIs(t, err, service.ErrAskUserAlreadyDecided)
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	assert.Equal(t, 1, d.main.count())
}

func TestBotAutomationApproval_RejectTerminatesOrRunsOnReject(t *testing.T) {
	t.Run("reject terminates without branch", func(t *testing.T) {
		e, d, bot := newWaitingApprovalEnv(t)
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Reject terminate", "", `{}`,
			`{"type":"send_im_approval","message":"是否继续？","on_approve":{"type":"send_main_message","message":"不会执行"}}`, nil)
		res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err)
		assert.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)

		require.NoError(t, d.ask.Decide(e.ctx, res.Run.ApprovalRequestID.Int64, service.AskUserDecision{
			Answers: []service.AskUserAnswer{{Question: "是否继续？", Labels: []string{"拒绝"}}},
		}))
		runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
		require.NoError(t, err)
		require.Len(t, runs, 1)
		assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
		assert.Equal(t, "approval rejected", runs[0].Hint)
		assert.True(t, runs[0].FinishedAt.Valid)
		assert.Contains(t, runs[0].Details, `"approval_decision":"rejected"`)
		assert.Equal(t, 0, d.main.count())
		assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalDecided, service.BotAuditOutcomeDenied)
	})

	t.Run("reject runs on_reject branch", func(t *testing.T) {
		e, d, bot := newWaitingApprovalEnv(t)
		auto := e.createAuto(t, e.owner1, bot.ID, nil, "Reject alternative", "", `{}`,
			`{"type":"send_im_approval","message":"是否发布？","on_approve":{"type":"send_main_message","message":"approved"},"on_reject":{"type":"send_main_message","message":"rejected: {{automation.name}}"}}`, nil)
		res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
		require.NoError(t, err)
		require.NoError(t, d.ask.Decide(e.ctx, res.Run.ApprovalRequestID.Int64, service.AskUserDecision{
			Answers: []service.AskUserAnswer{{Question: "是否发布？", Labels: []string{"拒绝"}}},
		}))
		runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
		require.NoError(t, err)
		require.Len(t, runs, 1)
		assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
		require.Equal(t, 1, d.main.count())
		assert.Equal(t, "rejected: Reject alternative", d.main.calls[0].Content)
	})
}

func TestBotAutomationApproval_TimeoutTerminatesAndAudits(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Timeout approval", "", `{}`,
		`{"type":"send_im_approval","message":"是否继续？"}`, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	reqID := res.Run.ApprovalRequestID.Int64

	// Move the persisted request's expiry into the past and advance the
	// service clock past it.
	past := time.Now().UTC().Add(-time.Minute)
	_, err = e.db.ExecContext(e.ctx, `UPDATE agent_ask_user_requests SET expires_at = ? WHERE id = ?`, past, reqID)
	require.NoError(t, err)
	e.setNow(time.Now().UTC().Add(time.Minute))

	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, "timeout", req.Status)

	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
	assert.Equal(t, "approval timed out", runs[0].Hint)
	assert.Contains(t, runs[0].Details, `"approval_decision":"timeout"`)
	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalTimeout, service.BotAuditOutcomeDenied)

	// Late approval after timeout is a rejected no-op.
	err = d.ask.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Question: "是否继续？", Labels: []string{"批准"}}},
	})
	assert.ErrorIs(t, err, service.ErrAskUserAlreadyDecided)
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
}

func TestBotAutomationApproval_CancelTerminatesAndAudits(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Cancel approval", "", `{}`,
		`{"type":"send_im_approval","message":"是否继续？"}`, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	require.Equal(t, int64(e.p1.ID), res.Run.ProjectID.Int64, "sanity: run project resolved")

	require.NoError(t, d.ask.CancelByWorkspace(e.ctx, bot.MainWorkspaceID.Int64, "workspace_archived"))

	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunBlocked, runs[0].Status)
	assert.Equal(t, "approval cancelled", runs[0].Hint)
	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalCancelled, service.BotAuditOutcomeDenied)
}

func TestBotAutomationApproval_ConnectorPendingWaitsAndResumes(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	if _, err := e.q.GetProviderByName(e.ctx, "github"); err != nil {
		_, err = e.q.CreateProvider(e.ctx, store.CreateProviderParams{
			Name: "github", Label: "github", ApiBaseUrl: "https://api.github.example",
			AuthType: "bearer", AuthHeader: "Authorization", AuthPrefix: "Bearer",
			Whitelist: "[]", Enabled: 1, CreatedBy: "test",
		})
		require.NoError(t, err)
	}
	assets := service.NewBotAssetService(e.q, e.db)
	connectors := service.NewBotConnectorService(e.q, e.db)
	skills := service.NewBotSkillService(assets)
	policy := service.NewBotPolicyService(e.q, e.db, connectors, assets, skills)
	policy.SetApprovalService(d.ask)
	fakeInvoker := &fakePolicyConnectorInvoker{res: service.BotPolicyConnectorResult{
		Output: map[string]any{"ok": true}, Details: map[string]any{"http_status": 200},
	}}
	policy.SetConnectorInvoker(fakeInvoker)
	e.autos.SetPolicyService(policy)
	_, err := connectors.CreateConnector(e.ctx, e.owner1, bot.ID, service.CreateBotConnectorInput{
		Kind: service.BotConnectorKindIntegration, Key: "github", TargetRef: "github",
		AllowedOperations: []string{"createIssue"},
	})
	require.NoError(t, err)

	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Create issue", "", `{}`,
		`{"type":"call_connector","connector":"github","operation":"createIssue","input":{"title":"bug"}}`, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "conn-pending-1"})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	assert.True(t, res.Run.ApprovalRequestID.Valid)
	reqID := res.Run.ApprovalRequestID.Int64
	assert.Contains(t, res.Run.Details, `"approval_request_id":`)
	assert.Contains(t, res.Run.Details, `"approval_kind":"connector"`)
	assert.Contains(t, res.Run.ResumeContext, `"call_connector"`)
	assert.Equal(t, 0, fakeInvoker.count(), "connector must not run while awaiting approval")
	req, err := e.q.GetAskUserRequest(e.ctx, reqID)
	require.NoError(t, err)
	assert.Equal(t, service.BotApprovalKindConnector, req.Kind)
	assert.Equal(t, "pending", req.Status)

	require.NoError(t, d.ask.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"批准"}}},
	}))
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	assert.Equal(t, 1, fakeInvoker.count())
	assert.Contains(t, runs[0].Details, `"approval_decision":"approved"`)
	assert.Contains(t, runs[0].Details, `"result_trust":"untrusted"`)

	// Repeated sweep / duplicate decision must not call the connector again.
	err = d.ask.Decide(e.ctx, reqID, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"批准"}}},
	})
	assert.ErrorIs(t, err, service.ErrAskUserAlreadyDecided)
	require.NoError(t, e.autos.SweepApprovals(e.ctx))
	assert.Equal(t, 1, fakeInvoker.count())

	// Rejected connector approval terminates the run without invoking.
	res2, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{IdempotencyKey: "conn-pending-2"})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res2.Run.Status)
	require.NoError(t, d.ask.Decide(e.ctx, res2.Run.ApprovalRequestID.Int64, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Labels: []string{"拒绝"}}},
	}))
	runs, err = e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 2)
	byID := map[int64]store.BotAutomationRun{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	assert.Equal(t, service.BotAutomationRunSuccess, byID[res.Run.ID].Status)
	assert.Equal(t, service.BotAutomationRunBlocked, byID[res2.Run.ID].Status)
	assert.Equal(t, "approval rejected", byID[res2.Run.ID].Hint)
	assert.Equal(t, 1, fakeInvoker.count())
}

func TestBotAutomationApproval_DeliveryFailureKeepsWaitingContext(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Bad IM", "", `{}`,
		`{"type":"send_im_approval","message":"是否继续？","on_approve":{"type":"send_main_message","message":"approved {{automation.name}}"}}`, nil)
	d.im.err = errors.New("push failed")
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	assert.True(t, res.Run.ApprovalRequestID.Valid)
	assert.Contains(t, res.Run.Details, `"delivery_failed":true`)
	assert.NotEmpty(t, res.Run.ResumeContext)

	var pending int
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT COUNT(*) FROM agent_ask_user_requests WHERE kind = 'bot_automation_approval' AND status = 'pending'`).Scan(&pending))
	assert.Equal(t, 1, pending)

	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalDeliveryFailed, service.BotAuditOutcomeDenied)

	// The owner can still approve via the UI decision path: the workflow resumes.
	require.NoError(t, d.ask.Decide(e.ctx, res.Run.ApprovalRequestID.Int64, service.AskUserDecision{
		Answers: []service.AskUserAnswer{{Question: "是否继续？", Labels: []string{"批准"}}},
	}))
	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	require.Equal(t, 1, d.main.count())
	assert.Equal(t, "approved Bad IM", d.main.calls[0].Content)
}

func TestBotAutomationApproval_SweepReconcilesAfterRestart(t *testing.T) {
	e, d, bot := newWaitingApprovalEnv(t)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Restart resume", "", `{}`,
		`{"type":"send_im_approval","message":"是否继续？","on_approve":{"type":"send_main_message","message":"恢复执行 {{automation.name}}"}}`, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	require.Equal(t, service.BotAutomationRunWaitingHuman, res.Run.Status)
	reqID := res.Run.ApprovalRequestID.Int64

	// Simulate a crash between the approval commit and the in-process resume:
	// the request is answered on disk, the run is still waiting_human.
	_, err = e.db.ExecContext(e.ctx,
		`UPDATE agent_ask_user_requests SET status='answered', decision_source='user', answers_json=?, decided_at=CURRENT_TIMESTAMP WHERE id=?`,
		`[{"question":"是否继续？","labels":["批准"]}]`, reqID)
	require.NoError(t, err)

	// A fresh service instance (no in-memory state) reconciles from the DB.
	restarted := service.NewBotAutomationService(e.q, e.db, e.svc)
	restarted.SetApprovalService(d.ask)
	restarted.SetMainChatDeliverer(d.main)
	restarted.SetAssetService(d.assets)
	restarted.SetIMDeliverer(d.im)
	restarted.SetConnectorInvoker(d.conn)
	require.NoError(t, restarted.SweepApprovals(e.ctx))

	runs, err := e.autos.ListRuns(e.ctx, e.owner1, bot.ID, auto.ID, service.BotAutomationRunListFilter{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotAutomationRunSuccess, runs[0].Status)
	require.Equal(t, 1, d.main.count())
	assert.Equal(t, "恢复执行 Restart resume", d.main.calls[0].Content)
	assertAuditEvent(t, e, bot.ID, service.BotAuditEventAutomationApprovalDecided, service.BotAuditOutcomeAllowed)

	// Sweeping again is idempotent.
	require.NoError(t, restarted.SweepApprovals(e.ctx))
	assert.Equal(t, 1, d.main.count())
}
