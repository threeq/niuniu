package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeWorkflowToolInvoker struct {
	mu      sync.Mutex
	calls   []service.BotWorkflowToolInvocation
	failOps map[string]int
	results map[string]any
}

func (f *fakeWorkflowToolInvoker) InvokeBotWorkflowTool(_ context.Context, in service.BotWorkflowToolInvocation) (service.BotWorkflowToolResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	key := in.Tool + ":" + in.Operation
	if f.failOps != nil && f.failOps[key] > 0 {
		f.failOps[key]--
		return service.BotWorkflowToolResult{}, errors.New("transient tool failure for " + key)
	}
	out := any(map[string]any{"status": "ok", "tool": in.Tool, "operation": in.Operation})
	if f.results != nil {
		if v, ok := f.results[key]; ok {
			out = v
		}
	}
	return service.BotWorkflowToolResult{Output: out}, nil
}

func (f *fakeWorkflowToolInvoker) inputs(op string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, c := range f.calls {
		if c.Operation == op {
			out = append(out, c.Input)
		}
	}
	return out
}

func (f *fakeWorkflowToolInvoker) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if op == "" || c.Operation == op {
			n++
		}
	}
	return n
}

func TestBotWorkflow_MultiStepWaitRetrySkillAndResume(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	tools := &fakeWorkflowToolInvoker{
		failOps: map[string]int{"read_file:publish": 1},
		results: map[string]any{
			"read_file:read":    map[string]any{"status": "ok", "content": "raw-data"},
			"read_file:publish": map[string]any{"status": "published"},
		},
	}
	e.autos.SetToolInvoker(tools)

	bot := e.newBot(t, e.owner1, "workflow-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["skill:report","read_file"]}`
	})
	skillContent := `{
		"name":"日报",
		"inputs":{"date":{"required":true,"type":"string"}},
		"steps":[
			{"id":"fetch","type":"tool","tool":"read_file","operation":"read","input":{"path":"report/{{input.date}}.md"}},
			{"id":"summarize","type":"instruction","instruction":"总结 {{input.date}}: {{steps.fetch.output.status}}"}
		],
		"outputs":{"report":"{{steps.summarize.output}}","char_count":"{{input.date}}"}
	}`
	_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindSkill,
		Key: "report", Content: skillContent,
	})
	require.NoError(t, err)

	workflowAction := `{
		"type":"workflow",
		"steps":[
			{"id":"prepare","action":{"type":"call_skill","skill_key":"report","input":{"date":"2026-12-26"}}},
			{"id":"pause","type":"wait","wait":"1h"},
			{"id":"publish","type":"tool","tool":"read_file","operation":"publish",
			 "input":{"report":"{{steps.prepare.outputs.report}}","date":"{{input.date}}"},
			 "retry":{"max_attempts":3,"backoff":"fixed","initial_delay_ms":1000}},
			{"id":"finish","type":"instruction","instruction":"done: {{steps.publish.output.status}}"}
		]
	}`
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Daily report workflow", "", `{}`, workflowAction, nil)

	t0 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	e.setNow(t0)

	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunRunning, res.Run.Status, "waiting workflow keeps automation run active")
	var rid map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Run.Details), &rid))
	wfRunID := int64(rid["workflow_run_id"].(float64))
	require.Greater(t, wfRunID, int64(0))

	// Step 1 (Skill) ran; step 2 entered waiting; steps 3-4 not started.
	runs, err := e.autos.ListWorkflowRuns(e.ctx, e.owner1, bot.ID, service.BotWorkflowRunFilter{AutomationID: &auto.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	view := runs[0]
	assert.Equal(t, service.BotWorkflowStatusWaiting, view.Run.Status)
	assert.NotNil(t, view.Run.WakeAt)
	assert.Equal(t, t0.Add(time.Hour).UnixNano(), view.Run.WakeAt.Time.UnixNano())
	assert.Equal(t, "pause", view.Run.CurrentStepID)
	stepByID := map[string]service.BotWorkflowStepState{}
	for _, s := range view.Steps {
		stepByID[s.StepID] = s
	}
	require.Contains(t, stepByID, "prepare")
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, stepByID["prepare"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusWaiting, stepByID["pause"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusPending, stepByID["publish"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusPending, stepByID["finish"].Status)
	require.Contains(t, stepByID, "prepare.fetch")
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, stepByID["prepare.fetch"].Status)
	require.Contains(t, stepByID, "prepare.summarize")
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, stepByID["prepare.summarize"].Status)
	assert.Equal(t, "总结 2026-12-26: ok", stepByID["prepare.summarize"].Output)
	assert.Equal(t, 1, tools.count("read"), "skill tool step executed once")
	assert.Equal(t, "report/2026-12-26.md", tools.calls[0].Input["path"])
	assert.Equal(t, 0, tools.count("publish"))

	// Resuming before the wake time is a no-op and must not re-run completed steps.
	before, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusWaiting, before.Run.Status)
	assert.Equal(t, 1, tools.count("read"), "completed skill step must not re-execute")

	// Advance past the wait: wait completes, publish fails once and schedules retry.
	e.setNow(t0.Add(time.Hour))
	afterWait, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusWaitingRetry, afterWait.Run.Status)
	steps := map[string]service.BotWorkflowStepState{}
	for _, s := range afterWait.Steps {
		steps[s.StepID] = s
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["pause"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusWaitRetry, steps["publish"].Status)
	assert.Equal(t, int64(1), steps["publish"].Attempt)
	require.NotNil(t, steps["publish"].NextAttemptAt)
	assert.Equal(t, int64(1), steps["publish"].Attempt)
	assert.Equal(t, 1, tools.count("publish"), "first publish attempt failed")
	assert.Equal(t, 1, tools.count("read"), "skill not re-executed after wait resume")
	publishInputs := tools.inputs("publish")
	require.Len(t, publishInputs, 1)
	assert.Equal(t, "总结 2026-12-26: ok", publishInputs[0]["report"])

	// Retry backoff: not due yet after 500ms.
	e.setNow(t0.Add(time.Hour + 500*time.Millisecond))
	notDue, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusWaitingRetry, notDue.Run.Status)
	assert.Equal(t, 1, tools.count("publish"))

	// Due after 1s: second attempt succeeds and finish step runs.
	e.setNow(t0.Add(time.Hour + time.Second))
	done, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusSuccess, done.Run.Status)
	assert.NotEmpty(t, done.Run.Outputs)
	steps = map[string]service.BotWorkflowStepState{}
	for _, s := range done.Steps {
		steps[s.StepID] = s
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["publish"].Status)
	assert.Equal(t, int64(2), steps["publish"].Attempt)
	assert.Equal(t, "done: published", steps["finish"].Output)
	assert.Equal(t, 2, tools.count("publish"))
	assert.Equal(t, 1, tools.count("read"), "completed skill step never re-executed")

	// Automation run finished successfully and surfaces workflow/skill outputs.
	arun, err := e.autos.GetRun(e.ctx, e.owner1, bot.ID, auto.ID, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, arun.Status)
	assert.Contains(t, arun.Details, `"workflow_status":"success"`)
	assert.Contains(t, arun.Details, `"skill_key":"report"`)
	assert.Contains(t, arun.Details, `"workflow_run_id":`)

	// Re-resuming a terminal workflow is idempotent: no step runs again.
	again, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{Force: true})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusSuccess, again.Run.Status)
	assert.Equal(t, 2, tools.count("publish"))
	assert.Equal(t, 1, tools.count("read"))

	// Audit trail contains workflow lifecycle events.
	audit, err := d.assets.ListAuditEvents(e.ctx, e.owner1, bot.ID, 200)
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, ev := range audit {
		seen[ev.EventType] = true
	}
	for _, evt := range []string{
		service.BotAuditEventWorkflowStart, service.BotAuditEventWorkflowStep,
		service.BotAuditEventWorkflowWait, service.BotAuditEventWorkflowRetry,
		service.BotAuditEventWorkflowComplete,
	} {
		assert.True(t, seen[evt], "missing audit event %s", evt)
	}
}

func TestBotWorkflow_BranchingSubWorkflowAndFailureRouting(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	tools := &fakeWorkflowToolInvoker{
		results: map[string]any{
			"status:check": map[string]any{"result": "ok"},
		},
		failOps: map[string]int{"flaky:boom": 1},
	}
	e.autos.SetToolInvoker(tools)
	bot := e.newBot(t, e.owner1, "branch-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["status","flaky"]}`
	})
	_ = d

	action := `{
		"type":"workflow",
		"steps":[
			{"id":"check","type":"tool","tool":"status","operation":"check","when":"true"},
			{"id":"left","type":"instruction","instruction":"left ok","needs":["check"],
			 "when":"steps.check.output.result == \"ok\""},
			{"id":"right","type":"instruction","instruction":"right fallback","needs":["check"],
			 "when":"steps.check.output.result != \"ok\""},
			{"id":"sub","type":"sub_workflow","needs":["left"],"input":{"who":"{{payload.name}}"},
			 "sub_workflow":{"steps":[{"id":"c1","type":"instruction","instruction":"child {{input.who}}"}]},
			 "outputs":{"child":"{{steps.sub.c1.output}}"}},
			{"id":"flaky","type":"tool","tool":"flaky","operation":"boom","needs":["sub"],
			 "on_failure":"recover"},
			{"id":"recover","type":"instruction","instruction":"recovered","needs":["flaky"]}
		]
	}`
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Branch workflow", "", `{}`, action, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{
		EventPayload: map[string]any{"name": "Niuniu"},
	})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	var rid map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Run.Details), &rid))
	wfRunID := int64(rid["workflow_run_id"].(float64))
	view, err := e.autos.GetWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID)
	require.NoError(t, err)
	steps := map[string]service.BotWorkflowStepState{}
	for _, s := range view.Steps {
		steps[s.StepID] = s
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["check"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["left"].Status)
	assert.Equal(t, "left ok", steps["left"].Output)
	assert.Equal(t, service.BotWorkflowStepStatusSkipped, steps["right"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["sub"].Status)
	assert.Equal(t, "child Niuniu", steps["sub.c1"].Output)
	assert.Equal(t, service.BotWorkflowStepStatusFailed, steps["flaky"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["recover"].Status)
	assert.Equal(t, "recovered", steps["recover"].Output)
}

func TestBotWorkflow_InputValidationFailureHasClearReason(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "invalid-input-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["skill:strict"]}`
	})
	_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindSkill, Key: "strict",
		Content: `{"inputs":{"date":{"required":true}},"steps":[{"id":"s","instruction":"date {{input.date}}"}]}`,
	})
	require.NoError(t, err)
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Strict skill", "", `{}`,
		`{"type":"call_skill","skill_key":"strict","input":{}}`, nil)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), `input "date" is required`), err.Error())
	var execErr *service.BotAutomationExecutionError
	require.True(t, errors.As(err, &execErr))
	assert.Equal(t, service.BotAutomationRunFailed, execErr.Run.Status)
	assert.Contains(t, execErr.Run.Error, "input \"date\" is required")
}

func TestBotWorkflow_SpecValidation(t *testing.T) {
	cases := []string{
		`{"type":"workflow","steps":[]}`,
		`{"type":"workflow","steps":[{"id":"a","needs":["missing"],"instruction":"x"}]}`,
		`{"type":"workflow","steps":[{"id":"a","needs":["b"],"instruction":"x"},{"id":"b","needs":["a"],"instruction":"y"}]}`,
		`{"type":"workflow","steps":[{"id":"a","instruction":"x","on_success":"nope"}]}`,
		`{"type":"workflow","steps":[{"id":"a","instruction":"x","branches":[{"when":"true","next":"nope"}]}]}`,
		`{"type":"workflow","steps":[{"id":"a","type":"wait"}]}`,
		`{"type":"workflow","steps":[{"id":"a","type":"wait","wait":"not-a-duration"}]}`,
		`{"type":"workflow","steps":[{"id":"a","type":"tool","tool":"x","retry":{"max_attempts":0,"backoff":"weird"}}]}`,
		`{"type":"workflow","steps":[{"id":"bad id!","instruction":"x"}]}`,
	}
	for _, action := range cases {
		_, err := service.ParseBotActionSpec(action)
		assert.Error(t, err, action)
		assert.ErrorIs(t, err, service.ErrBotAutomationInvalidAction, action)
	}
	valid := `{"type":"workflow","retry":{"max_attempts":2,"backoff":"exponential","initial_delay_ms":10},
		"steps":[
			{"id":"a","type":"wait","wait":{"duration":"5s"}},
			{"id":"b","action":{"type":"send_main_message","message":"hi {{steps.a.output}}"},"branches":[{"when":"true","next":"c"}]},
			{"id":"c","needs":[],"instruction":"done","output":"{{output}}"}
		]}`
	spec, err := service.ParseBotActionSpec(valid)
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationActionWorkflow, spec.Type)
	require.Len(t, spec.Steps, 3)
	assert.Equal(t, int64(1), int64(len(*spec.Steps[1].Needs)))
	assert.Equal(t, "a", (*spec.Steps[1].Needs)[0])
	assert.Len(t, *spec.Steps[2].Needs, 0)
	require.NotNil(t, spec.Retry)
	assert.Equal(t, 2, spec.Retry.MaxAttempts)
}

func TestBotWorkflow_NestedSkillWaitResumeAndCapabilityPolicy(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "nested-skill-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["skill:outer","skill:inner"]}`
	})
	inner := `{"name":"inner","inputs":{"name":{"default":"world"}},
		"steps":[
			{"id":"gate","type":"wait","wait":"10m"},
			{"id":"make","type":"instruction","instruction":"hi {{input.name}}"}
		],"outputs":{"msg":"{{steps.make.output}}"}}`
	outer := `{"name":"outer","inputs":{"name":{"default":"world"}},
		"steps":[
			{"id":"nested","action":"call_skill","skill_key":"inner","input":{"name":"{{input.name}}"}},
			{"id":"end","type":"instruction","instruction":"outer {{steps.nested.outputs.msg}}"}
		]}`
	for key, content := range map[string]string{"inner": inner, "outer": outer} {
		_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
			Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindSkill, Key: key, Content: content,
		})
		require.NoError(t, err, key)
	}
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Nested skill", "", `{}`,
		`{"type":"call_skill","skill_key":"outer","input":{"name":"Alice"}}`, nil)
	t0 := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	e.setNow(t0)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunRunning, res.Run.Status)
	runs, err := e.autos.ListWorkflowRuns(e.ctx, e.owner1, bot.ID, service.BotWorkflowRunFilter{AutomationID: &auto.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	wfRunID := runs[0].Run.ID
	assert.Equal(t, service.BotWorkflowStatusWaiting, runs[0].Run.Status)

	// Nested wait is persisted as a real step checkpoint.
	steps := map[string]service.BotWorkflowStepState{}
	for _, s := range runs[0].Steps {
		steps[s.StepID] = s
	}
	require.Contains(t, steps, "nested.gate")
	assert.Equal(t, service.BotWorkflowStepStatusWaiting, steps["nested.gate"].Status)

	e.setNow(t0.Add(10 * time.Minute))
	done, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusSuccess, done.Run.Status)
	steps = map[string]service.BotWorkflowStepState{}
	for _, s := range done.Steps {
		steps[s.StepID] = s
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["nested.gate"].Status)
	assert.Equal(t, "hi Alice", steps["nested.make"].Output)
	assert.Equal(t, "outer hi Alice", steps["end"].Output)

	// Capability policy still applies to Skill calls inside workflow steps.
	narrow := e.newBot(t, e.owner1, "narrow-skill-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["skill:outer"]}`
	})
	for key, content := range map[string]string{"inner": inner, "outer": outer} {
		_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
			Owner: e.owner1, BotID: narrow.ID, Kind: service.BotAssetKindSkill, Key: key, Content: content,
		})
		require.NoError(t, err, key)
	}
	wfAuto := e.createAuto(t, e.owner1, narrow.ID, nil, "Narrow workflow", "", `{}`,
		`{"type":"workflow","steps":[{"id":"s","action":{"type":"call_skill","skill_key":"inner"}}]}`, nil)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, narrow.ID, wfAuto.ID, service.TriggerBotAutomationInput{})
	require.Error(t, err)
	assert.ErrorIs(t, err, service.ErrBotAutomationCapabilityDenied)
	var execErr *service.BotAutomationExecutionError
	require.True(t, errors.As(err, &execErr))
	assert.Equal(t, service.BotAutomationRunBlocked, execErr.Run.Status)
	runs, err = e.autos.ListWorkflowRuns(e.ctx, e.owner1, narrow.ID, service.BotWorkflowRunFilter{AutomationID: &wfAuto.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, service.BotWorkflowStatusBlocked, runs[0].Run.Status)
}

func TestBotWorkflow_OnSuccessBranchAndResumeSafety(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	wireAutomationActions(t, e)
	bot := e.newBot(t, e.owner1, "route-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
	})
	action := `{"type":"workflow","steps":[
		{"id":"a","type":"instruction","instruction":"a","on_success":"c"},
		{"id":"b","type":"instruction","instruction":"b","needs":["a"]},
		{"id":"c","type":"instruction","instruction":"c","needs":["a"]}
	]}`
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Route", "", `{}`, action, nil)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunSuccess, res.Run.Status)
	var rid map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Run.Details), &rid))
	view, err := e.autos.GetWorkflowRun(e.ctx, e.owner1, bot.ID, int64(rid["workflow_run_id"].(float64)))
	require.NoError(t, err)
	steps := map[string]service.BotWorkflowStepState{}
	for _, s := range view.Steps {
		steps[s.StepID] = s
	}
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["a"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusSkipped, steps["b"].Status)
	assert.Equal(t, service.BotWorkflowStepStatusSuccess, steps["c"].Status)

	// A workflow waiting when the Bot is paused is blocked instead of resumed.
	waitAction := `{"type":"workflow","steps":[{"id":"w","type":"wait","wait":"1h"},{"id":"done","type":"instruction","instruction":"done"}]}`
	waitAuto := e.createAuto(t, e.owner1, bot.ID, nil, "Wait safe", "", `{}`, waitAction, nil)
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	e.setNow(t0)
	_, err = e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, waitAuto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	runs, err := e.autos.ListWorkflowRuns(e.ctx, e.owner1, bot.ID, service.BotWorkflowRunFilter{AutomationID: &waitAuto.ID})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	wfRunID := runs[0].Run.ID
	paused := service.BotStatusPaused
	_, err = e.svc.UpdateBot(e.ctx, e.owner1, bot.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	e.setNow(t0.Add(2 * time.Hour))
	blocked, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.Error(t, err)
	assert.ErrorIs(t, err, service.ErrBotAutomationBotInactive)
	assert.Equal(t, service.BotWorkflowStatusBlocked, blocked.Run.Status)
	assert.NotEmpty(t, blocked.Run.Hint)
}

func TestBotWorkflow_RetryCallSkillStepResetsOnlyFailedChild(t *testing.T) {
	e := newBotAutomationTestEnv(t)
	d := wireAutomationActions(t, e)
	tools := &fakeWorkflowToolInvoker{
		failOps: map[string]int{"flaky:run": 1},
		results: map[string]any{"flaky:run": map[string]any{"status": "ok"}},
	}
	e.autos.SetToolInvoker(tools)
	bot := e.newBot(t, e.owner1, "retry-skill-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.Settings = `{"allowed_tools":["skill:flaky-skill","flaky"]}`
	})
	skill := `{"steps":[
		{"id":"first","type":"instruction","instruction":"prepared"},
		{"id":"call","type":"tool","tool":"flaky","operation":"run"}
	],"outputs":{"result":"{{steps.call.output.status}}"}}`
	_, err := d.assets.CreateOwnerAsset(e.ctx, service.CreateBotAssetInput{
		Owner: e.owner1, BotID: bot.ID, Kind: service.BotAssetKindSkill, Key: "flaky-skill", Content: skill,
	})
	require.NoError(t, err)
	action := `{"type":"workflow","steps":[
		{"id":"use","action":{"type":"call_skill","skill_key":"flaky-skill"},
		 "retry":{"max_attempts":2,"backoff":"fixed","initial_delay_ms":100}},
		{"id":"done","type":"instruction","instruction":"result={{steps.use.outputs.result}}"}
	]}`
	auto := e.createAuto(t, e.owner1, bot.ID, nil, "Retry skill step", "", `{}`, action, nil)
	t0 := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	e.setNow(t0)
	res, err := e.autos.TriggerManual(e.ctx, e.owner1, bot.ID, auto.ID, service.TriggerBotAutomationInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotAutomationRunRunning, res.Run.Status)
	var rid map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Run.Details), &rid))
	wfRunID := int64(rid["workflow_run_id"].(float64))
	view, err := e.autos.GetWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID)
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusWaitingRetry, view.Run.Status)
	assert.Equal(t, 1, tools.count("run"))

	e.setNow(t0.Add(100 * time.Millisecond))
	done, err := e.autos.ResumeWorkflowRun(e.ctx, e.owner1, bot.ID, wfRunID, service.BotWorkflowResumeInput{})
	require.NoError(t, err)
	assert.Equal(t, service.BotWorkflowStatusSuccess, done.Run.Status)
	assert.Equal(t, 2, tools.count("run"))
	for _, s := range done.Steps {
		if s.StepID == "done" {
			assert.Equal(t, "result=ok", s.Output)
		}
		if s.StepID == "use.first" {
			assert.Equal(t, int64(1), s.Attempt, "completed child step is not re-executed on parent retry")
		}
	}
}
