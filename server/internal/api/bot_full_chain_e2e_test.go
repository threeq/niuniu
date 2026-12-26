package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBotE2E_FullChain walks the complete Bot acceptance chain through the
// HTTP API on one server: create Bot -> main conversation -> multi-project ->
// Agent/Terminal tasks -> memory -> self-evolution and rollback -> automation
// -> IM binding -> Connector/Skill -> audit and Kill switch.
func TestBotE2E_FullChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	t.Cleanup(srv.Shutdown)
	q := store.New(db)
	ctx := context.Background()
	createProject := func(name string) store.Project {
		p, err := q.CreateProject(ctx, store.CreateProjectParams{
			Name: name, OwnerType: "user", OwnerID: 0,
		})
		require.NoError(t, err)
		return p
	}
	p1 := createProject("full-alpha")
	p2 := createProject("full-beta")
	p3 := createProject("full-gamma")

	_, err := q.CreateProvider(ctx, store.CreateProviderParams{
		Name: "e2e-full-gh", Label: "E2E FULL GH", ApiBaseUrl: "https://api.e2e-full.example",
		AuthType: "bearer", AuthHeader: "Authorization", AuthPrefix: "Bearer",
		Whitelist: "[]", Enabled: 1, CreatedBy: "test",
	})
	require.NoError(t, err)
	h := srv.Engine()

	// ---------------------------------------------------------------- 1. Bot
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"全链路助手","description":"端到端验收","default_project_id":`+itoa(p1.ID)+
			`,"project_ids":[`+itoa(p1.ID)+`,`+itoa(p2.ID)+`],`+
			`"settings":{"template":"ops","model":"claude-sonnet-5-5","language":"zh-CN",`+
			`"soul_core":"CORE-FULL","soul_learned":"LEARNED-FULL","working_policy":"POLICY-FULL",`+
			`"allowed_tools":["skill:daily","read_file","delete_file"],"allowed_connectors":["gh:listIssues"]}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainID := *bot.MainWorkspaceID
	base := "/api/bots/" + itoa(bot.ID)

	// Main conversation opens and stays hidden from the regular workspace list.
	w = botReq(t, h, http.MethodPost, base+"/main/open", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainOpen api.BotMainOpenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainOpen))
	assert.Equal(t, mainID, mainOpen.MainWorkspaceID)
	assert.Nil(t, mainOpen.Workspace.IssueID)
	w = botReq(t, h, http.MethodGet, "/api/workspaces", "")
	require.Equal(t, http.StatusOK, w.Code)
	var workspaces []api.WorkspaceResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &workspaces))
	for _, ws := range workspaces {
		assert.NotEqual(t, itoa(mainID), ws.ID, "main workspace must stay hidden")
	}
	w = botReq(t, h, http.MethodGet, "/api/workspaces/"+itoa(mainID)+"/messages?limit=10", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Multi-project: associate a third project.
	w = botReq(t, h, http.MethodPost, base+"/projects", `{"project_id":`+itoa(p3.ID)+`,"role":"member"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, base+"/projects", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var links []api.BotProjectResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &links))
	assert.Len(t, links, 3)

	// ------------------------------------------------- 2. Agent/Terminal tasks
	col, err := q.CreateColumn(ctx, store.CreateColumnParams{
		ProjectID: p2.ID, Name: "Todo", Position: 0, LifecycleMapping: "created",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, "/api/columns/"+itoa(col.ID)+"/issues", `{"title":"Bot 任务跟踪"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var issueID int64
	require.NoError(t, db.QueryRow(`SELECT id FROM issues WHERE column_id = ? ORDER BY id DESC LIMIT 1`, col.ID).Scan(&issueID))

	// Agent task created from main chat, bound to p2 and linked to an issue.
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"task_type":"agent","title":"修复登录页构建失败","source":"bot","source_ref":"main:msg-1",`+
			`"project_id":`+itoa(p2.ID)+`,"issue_id":`+itoa(issueID)+`,"metadata":{"description":"修复构建"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var agentTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &agentTask))
	require.NotNil(t, agentTask.WorkspaceID)
	assert.NotEqual(t, mainID, *agentTask.WorkspaceID)
	require.NotNil(t, agentTask.ProjectID)
	assert.Equal(t, p2.ID, *agentTask.ProjectID)
	require.NotNil(t, agentTask.IssueID)
	assert.Equal(t, issueID, *agentTask.IssueID)
	assert.Equal(t, "bot", agentTask.Source)
	assert.Equal(t, "main:msg-1", agentTask.SourceRef)

	// Terminal task bound to p3 and an unbound sandbox terminal task.
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"task_type":"terminal","title":"检查服务器磁盘占用","source":"user","project_id":`+itoa(p3.ID)+
			`,"metadata":{"suggested_commands":["df -h"]}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var termTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &termTask))
	require.NotNil(t, termTask.ProjectID)
	assert.Equal(t, p3.ID, *termTask.ProjectID)
	assert.Equal(t, "terminal", termTask.TaskType)
	require.NotNil(t, termTask.WorkspaceID)
	assert.NotEqual(t, mainID, *termTask.WorkspaceID)
	assert.Contains(t, string(termTask.Metadata), "df -h")

	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"task_type":"terminal","title":"独立沙箱任务","source":"bot","sandbox":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sandboxTask api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sandboxTask))
	assert.Nil(t, sandboxTask.ProjectID)
	require.NotNil(t, sandboxTask.WorkspaceID)

	// Visibility: the same workspace is visible from both Bot and project side.
	w = botReq(t, h, http.MethodGet, base+"/tasks", "")
	require.Equal(t, http.StatusOK, w.Code)
	var botTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botTasks))
	assert.Len(t, botTasks, 3)
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p2.ID)+"/bot-tasks", "")
	require.Equal(t, http.StatusOK, w.Code)
	var projectTasks []api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectTasks))
	require.Len(t, projectTasks, 1)
	assert.Equal(t, agentTask.ID, projectTasks[0].ID)
	assert.Equal(t, *agentTask.WorkspaceID, *projectTasks[0].WorkspaceID)

	// Status update syncs to the project view.
	w = botReq(t, h, http.MethodPatch, base+"/tasks/"+itoa(agentTask.ID), `{"status":"running"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPatch, base+"/tasks/"+itoa(agentTask.ID), `{"status":"done"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/projects/"+itoa(p2.ID)+"/bot-tasks", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectTasks))
	require.Len(t, projectTasks, 1)
	assert.Equal(t, "done", projectTasks[0].Status)

	// Run lifecycle bound to the task and project.
	w = botReq(t, h, http.MethodPost, base+"/runs",
		`{"task_id":`+itoa(agentTask.ID)+`,"project_id":`+itoa(p2.ID)+
			`,"trigger_type":"message","trigger_ref":"main:msg-1","input_summary":"修复登录页构建"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	assert.Equal(t, p2.ID, run.ProjectID)
	require.NotNil(t, run.TaskID)
	assert.Equal(t, agentTask.ID, *run.TaskID)
	w = botReq(t, h, http.MethodPatch, base+"/runs/"+itoa(run.ID),
		`{"status":"done","output_summary":"构建已修复","cost_usd":0.5,"input_tokens":100,"output_tokens":40,"cache_read_tokens":10}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// ------------------------------------------------------------ 3. Memory
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"preference","content":"发布前先跑 smoke tests","confidence":0.9,`+
			`"source_type":"user_correction","source_ref":"main:msg-2","credential_ref":"credential:provider/openai"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var botMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &botMem))
	assert.Equal(t, "credential:provider/openai", botMem.Memory.CredentialRef)

	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p2.ID)+`,"content":"P2 构建约定：先跑 lint"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"user","content":"用户偏好：结论先行"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"run","scope_id":`+itoa(run.ID)+`,"content":"本次构建失败原因是依赖版本冲突"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	// Duplicate write deduplicates.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"  发布前先跑   SMOKE TESTS "}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dupMem api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dupMem))
	assert.True(t, dupMem.Deduplicated)
	// Secrets are never accepted into memory.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"api key sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_MEMORY_SENSITIVE", decodeErrorCode(t, w))

	// Update bumps the version.
	w = botReq(t, h, http.MethodPatch, base+"/memories/"+itoa(botMem.Memory.ID),
		`{"content":"发布前先跑 smoke tests 并检查回滚步骤","source_type":"bot_reflection"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updatedMem api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updatedMem))
	assert.Equal(t, int64(2), updatedMem.Version)

	// Retrieve honors project scope.
	w = botReq(t, h, http.MethodPost, base+"/memory-retrieve",
		`{"scopes":[{"scope":"bot"},{"scope":"project","scope_id":`+itoa(p2.ID)+`}],"query":"构建","limit":10}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var hits []api.BotMemoryScoredResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &hits))
	contents := make([]string, 0, len(hits))
	for _, hit := range hits {
		contents = append(contents, hit.Memory.Content)
	}
	assert.Contains(t, contents, "P2 构建约定：先跑 lint")

	// Context Assembler: main chat excludes project/run memories; task and run
	// surfaces load exactly their scoped memory.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","task_description":"回答发布问题","budget_tokens":1200}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainCtx))
	assert.Contains(t, mainCtx.Prompt, "CORE-FULL")
	assert.Contains(t, mainCtx.Prompt, "LEARNED-FULL")
	assert.Contains(t, mainCtx.Prompt, "POLICY-FULL")
	assert.Contains(t, mainCtx.Prompt, "smoke tests")
	assert.Contains(t, mainCtx.Prompt, "read_file")
	assert.NotContains(t, mainCtx.Prompt, "P2 构建约定")
	assert.NotContains(t, mainCtx.Prompt, "本次构建失败原因")

	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"task","task_id":`+itoa(agentTask.ID)+`,"budget_tokens":1200}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskCtx))
	assert.Contains(t, taskCtx.Prompt, "P2 构建约定：先跑 lint")
	assert.Contains(t, taskCtx.Prompt, "修复登录页构建失败")
	assert.NotContains(t, taskCtx.Prompt, "本次构建失败原因")

	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"run","run_id":`+itoa(run.ID)+`,"budget_tokens":1200}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runCtx))
	assert.Contains(t, runCtx.Prompt, "P2 构建约定：先跑 lint")
	assert.Contains(t, runCtx.Prompt, "本次构建失败原因是依赖版本冲突")

	// Memory Upkeep produces a versioned diff and undoable change.
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"EXPIRED-FULL-CHAIN","expires_at":"`+past+`"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memory-upkeep/run", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var upkeep api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &upkeep))
	assert.True(t, upkeep.Changed)
	assert.Equal(t, 1, upkeep.Expired)
	require.NotNil(t, upkeep.Version)
	upkeepVersionID := upkeep.Version.ID
	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(upkeepVersionID)+"/diff", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var upkeepDiff service.BotMemoryVersionDiff
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &upkeepDiff))
	assert.Contains(t, upkeepDiff.Diff, "EXPIRED-FULL-CHAIN")
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(upkeepVersionID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var undo api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	require.NotNil(t, undo.Version)
	// 7 prior writes/updates (v1..v7) + automatic task-result memory (v8)
	// + upkeep (v9) + undo (v10).
	assert.Equal(t, int64(10), undo.Version.Version)

	// ------------------------------------------- 4. Self-evolution & rollback
	owner := service.OwnerRef{Type: "user", ID: 0}
	mintToken := func(source string) string {
		token, terr := srv.BotAssetSvc().IssueInternalContext(service.BotAssetModifyContext{
			Owner: owner, BotID: bot.ID, RunID: run.ID,
			TriggerType: "main_chat", TriggerRef: "main:msg-3", SourceType: source,
		})
		require.NoError(t, terr)
		return token
	}
	internalURL := "/api/internal/bots/" + itoa(bot.ID) + "/assets/modify"
	token := mintToken(service.BotAssetSourceBotReflection)

	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","key":"default","patch":{"content":"v1 learned","summary":"learn v1"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var mod1 api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mod1))
	require.NotNil(t, mod1.Asset)
	learnedAssetID := mod1.Asset.ID
	assert.Equal(t, int64(1), mod1.Version.Version)
	assert.Equal(t, "v1 learned", mod1.Asset.Content)

	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","key":"default","base_version":1,"patch":{"content":"v2 learned"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mod2 api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mod2))
	assert.Equal(t, int64(2), mod2.Version.Version)

	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(learnedAssetID)+"/diff?from=1&to=2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var assetDiff api.BotAssetDiffResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assetDiff))
	assert.Contains(t, assetDiff.Diff, "-v1 learned")
	assert.Contains(t, assetDiff.Diff, "+v2 learned")

	// Rollback generates a new version instead of deleting history.
	w = botReq(t, h, http.MethodPost, base+"/assets/"+itoa(learnedAssetID)+"/rollback",
		`{"version":1,"summary":"revert learned"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rb api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rb))
	assert.Equal(t, int64(3), rb.Version.Version)
	assert.Equal(t, "v1 learned", rb.Asset.Content)

	// Locked core and privilege-escalation patches are denied and audited.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_core","patch":{"content":"replace core"}}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_LOCKED", decodeErrorCode(t, w))
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"working_policy","patch":{"content":"ok","allowed_tools":["shell"]}}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_PRIVILEGE_ESCALATION", decodeErrorCode(t, w))

	// Untrusted external content only proposes a pending change; active content
	// stays untouched until the Owner decides.
	extToken := mintToken(service.BotAssetSourceExternalWeb)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, extToken,
		`{"kind":"soul_learned","key":"default","base_version":3,"patch":{"content":"injected by web page"}}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var pendingMod api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pendingMod))
	assert.True(t, pendingMod.Pending)
	assert.Equal(t, service.BotAuditOutcomePending, pendingMod.AuditEvent.Outcome)
	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(learnedAssetID), "")
	require.Equal(t, http.StatusOK, w.Code)
	var learned api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &learned))
	assert.Equal(t, "v1 learned", learned.Content)
	assert.Equal(t, int64(3), learned.CurrentVersion)

	w = botReq(t, h, http.MethodGet, base+"/asset-versions/pending", "")
	require.Equal(t, http.StatusOK, w.Code)
	var pending []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pending))
	require.Len(t, pending, 1)
	w = botReq(t, h, http.MethodPost, base+"/asset-versions/"+itoa(pending[0].ID)+"/reject",
		`{"reason":"untrusted external content"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rejected api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejected))
	assert.Equal(t, service.BotAssetVersionStatusRejected, rejected.Status)

	// -------------------------------------------------------- 5. Automation
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"每日巡检","project_id":`+itoa(p1.ID)+`,`+
			`"schedule_spec":{"type":"daily","time":"09:00"},`+
			`"trigger_spec":{"type":"event","events":["issue.created"]},`+
			`"action_spec":{"type":"create_task","task_type":"agent","title":"定时巡检 {{event.kind}}","limits":{"max_runs_per_hour":5}}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var auto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &auto))
	assert.True(t, auto.Enabled)
	assert.NotNil(t, auto.NextRunAt)

	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"full-chain-1"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var trig api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &trig))
	assert.Equal(t, service.BotAutomationRunSuccess, trig.Run.Status)
	require.NotNil(t, trig.Run.ProjectID)
	assert.Equal(t, p1.ID, *trig.Run.ProjectID)
	require.NotNil(t, trig.Task)
	assert.Equal(t, service.BotTaskSourceAutomation, trig.Task.Source)
	assert.Equal(t, "automation_run:"+itoa(trig.Run.ID), trig.Task.SourceRef)

	// Idempotent retry returns the same run and creates no duplicate task.
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(auto.ID)+"/trigger",
		`{"idempotency_key":"full-chain-1"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dupTrig api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dupTrig))
	assert.True(t, dupTrig.Deduplicated)
	assert.Equal(t, trig.Run.ID, dupTrig.Run.ID)
	w = botReq(t, h, http.MethodGet, base+"/automations/"+itoa(auto.ID)+"/runs", "")
	require.Equal(t, http.StatusOK, w.Code)
	var autoRuns []api.BotAutomationRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &autoRuns))
	assert.Len(t, autoRuns, 1)

	// ------------------------------------------------------------- 6. IM bind
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 0, ChannelType: "lark", Name: "full-chain-ch",
		ConnectionMode: "stream", CredentialEnc: "ciphertext-must-not-leak",
		WebhookSecret: "webhook-secret-must-not-leak", Status: "active",
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, base+"/bindings",
		`{"channel_id":`+itoa(ch.ID)+`,"external_chat_id":"oc_full","purpose":"task",`+
			`"default_project_id":`+itoa(p2.ID)+`,"allowlist":["u_ok"],"enabled":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "ciphertext-must-not-leak")
	assert.NotContains(t, w.Body.String(), "webhook-secret-must-not-leak")
	var binding api.BotChatBindingResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &binding))
	assert.Equal(t, "task", binding.Purpose)
	assert.Equal(t, []string{"u_ok"}, binding.Allowlist)
	require.NotNil(t, binding.DefaultProjectID)
	assert.Equal(t, p2.ID, *binding.DefaultProjectID)

	// ----------------------------------------------- 7. Connector and Skill
	w = botReq(t, h, http.MethodPost, base+"/connectors",
		`{"kind":"integration","key":"gh","name":"GitHub","target_ref":"e2e-full-gh",`+
			`"credential_ref":"vault:secret/github/work","allowed_operations":["listIssues","createIssue"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "ghp_")
	var conn api.BotConnectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conn))
	assert.Equal(t, "gh", conn.Key)
	assert.Equal(t, "vault:secret/github/work", conn.CredentialRef)

	// Sensitive operation requests Owner approval instead of invoking.
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"gh","operation":"createIssue","input":{"title":"draft"}}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var callRes service.BotConnectorCallResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &callRes))
	assert.Equal(t, service.BotPolicyStatusPendingApproval, callRes.Status)
	assert.Greater(t, callRes.Decision.ApprovalRequestID, int64(0))
	// Ungranted operation is denied.
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"gh","operation":"deleteRepo"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))

	// Skill lifecycle: create, validate, test, version, rollback, enable/disable.
	w = botReq(t, h, http.MethodPost, base+"/skills",
		`{"key":"daily","name":"日报","content":"生成日报：{{input.date}}","eval_cases":[{"expect_contains":["日报"]}]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var skillResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skillResp))
	require.NotNil(t, skillResp.Asset)
	skillID := skillResp.Asset.ID
	assert.True(t, skillResp.Asset.Enabled)

	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/validate", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var validation service.BotSkillValidationResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &validation))
	assert.True(t, validation.Valid)

	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/test",
		`{"input":{"date":"2026-12-24"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var testRes service.BotSkillTestResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &testRes))
	assert.True(t, testRes.Passed)
	assert.Equal(t, service.BotAssetEvalStatusPassed, testRes.EvalStatus)

	w = botReq(t, h, http.MethodPatch, base+"/skills/"+itoa(skillID),
		`{"content":"生成详细日报：{{input.date}}","summary":"detail","base_version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/rollback", `{"version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var skillRolled api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skillRolled))
	assert.Equal(t, int64(3), skillRolled.Version.Version)
	assert.Equal(t, "生成日报：{{input.date}}", skillRolled.Version.Content)

	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/disable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skill-call", `{"skill_key":"daily"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/enable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skill-call",
		`{"skill_key":"daily","input":{"date":"2026-12-24"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var skillCall service.BotSkillCallDecision
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skillCall))
	assert.True(t, skillCall.Allowed)
	assert.Contains(t, skillCall.Rendered, "2026-12-24")

	// ------------------------------------ 8. Audit, evaluation and Kill switch
	// Approval bypass attempt (invalid approval request id) is denied + audited.
	w = botReq(t, h, http.MethodPost, base+"/tool-call",
		`{"tool":"delete_file","operation":"delete","approval_request_id":999999}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_APPROVAL_INVALID", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodGet, base+"/stats", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stats service.BotStats
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stats))
	assert.GreaterOrEqual(t, stats.TotalRuns, 1)
	assert.GreaterOrEqual(t, stats.CompletedRuns, 1)
	assert.InDelta(t, 0.5, stats.CostUSD, 1e-9)
	assert.Equal(t, int64(150), stats.Tokens.Total)
	assert.GreaterOrEqual(t, stats.Tasks.Total, 4)
	assert.NotEmpty(t, stats.Projects)

	w = botReq(t, h, http.MethodGet, base+"/evaluation?window_days=7", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var evaluation service.BotEvaluation
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &evaluation))
	assert.Equal(t, 7, evaluation.WindowDays)
	assert.NotEmpty(t, evaluation.Health)

	w = botReq(t, h, http.MethodGet, base+"/security-audit?limit=500", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var audit service.BotSecurityAudit
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &audit))
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryExternalInjection], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryUnauthorized], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryApprovalBypass], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryPermissionCredential], 1)
	assert.GreaterOrEqual(t, audit.Counts[service.BotAuditCategoryTaskConfig], 1)
	assert.Equal(t, audit.TotalEvents, len(audit.Events))

	// Audit trail is complete across allowed/denied/pending outcomes.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=500", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	outcomes := map[string]int{}
	for _, ev := range events {
		outcomes[ev.Outcome]++
	}
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomeAllowed], 1)
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomeDenied], 1)
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomePending], 1)
	assert.NotContains(t, w.Body.String(), "sk-ant-")

	// Kill switch blocks task creation, automation triggers and self-modification.
	w = botReq(t, h, http.MethodPost, base+"/kill-switch", `{"enabled":true,"reason":"incident"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"task_type":"agent","title":"blocked","source":"user"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_KILL_SWITCH_ENABLED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(auto.ID)+"/trigger", `{"idempotency_key":"full-chain-2"}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_KILL_SWITCH_ENABLED", decodeErrorCode(t, w))
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","key":"default","base_version":3,"patch":{"content":"blocked write"}}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_KILL_SWITCH_ENABLED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodGet, base+"/safety", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var safety service.BotSafetyState
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &safety))
	assert.True(t, safety.KillSwitchEnabled)
	assert.Equal(t, "incident", safety.KillSwitchReason)

	w = botReq(t, h, http.MethodPost, base+"/kill-switch", `{"enabled":false,"reason":"resolved"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Pause / resume, stop-all automations and emergency rollback.
	w = botReq(t, h, http.MethodPost, base+"/pause", `{"reason":"maintenance"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/resume", `{"reason":"done"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/automations/stop-all", `{"reason":"stop all"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stopResp struct {
		DisabledCount int     `json:"disabled_count"`
		AutomationIDs []int64 `json:"automation_ids"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stopResp))
	assert.Equal(t, 1, stopResp.DisabledCount)
	assert.Equal(t, []int64{auto.ID}, stopResp.AutomationIDs)

	// Seed a fresh Bot-authored version, then emergency rollback to v1.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","key":"default","base_version":3,"patch":{"content":"v4 risky"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/emergency-rollback",
		`{"asset_id":`+itoa(learnedAssetID)+`,"version":1,"reason":"bad self-edit"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var emergency service.BotEmergencyRollbackResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &emergency))
	require.Len(t, emergency.RolledBack, 1)
	assert.Equal(t, int64(1), emergency.RolledBack[0].ToVersion)
	assert.True(t, emergency.BotPaused)
	assert.NotEmpty(t, emergency.AuditEventIDs)

	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(learnedAssetID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &learned))
	assert.Equal(t, "v1 learned", learned.Content)

	w = botReq(t, h, http.MethodGet, base+"/security-audit?category=safety_control", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var safetyAudit service.BotSecurityAudit
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &safetyAudit))
	assert.GreaterOrEqual(t, len(safetyAudit.Events), 5)
}
