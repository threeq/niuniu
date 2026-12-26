package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotAssetRuntimeE2E_AssetsConsumedAndContextRefreshed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	p1, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "p1", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"运行时助手","default_project_id":`+itoa(p1.ID)+`,"project_ids":[`+itoa(p1.ID)+`]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	require.NotNil(t, bot.MainWorkspaceID)
	mainWS, err := q.GetWorkspace(ctx, *bot.MainWorkspaceID)
	require.NoError(t, err)
	base := "/api/bots/" + itoa(bot.ID)
	instructionPath := filepath.Join(mainWS.Path, "CLAUDE.md")

	// 1. Creating an SOP asset immediately refreshes the main workspace
	// instruction file and enters the assembled runtime context.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"sop","key":"deploy","name":"发布SOP","content":"SOP-E2E: 发布前验证"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sopResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sopResp))
	sopID := sopResp.Asset.ID
	raw, err := os.ReadFile(instructionPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "SOP-E2E: 发布前验证")

	w = botReq(t, h, http.MethodPost, base+"/context/assemble", `{"surface":"main_chat"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var assembled service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assembled))
	assert.Contains(t, assembled.Prompt, "SOP-E2E: 发布前验证")
	assert.NotEmpty(t, assembled.Digest)

	// 2. prompt_template renders into task metadata.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"prompt_template","key":"task-tpl","content":"E2E {{project.name}} {{task.title}} {{input.x}}"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/tasks",
		`{"title":"任务A","task_type":"agent","project_id":`+itoa(p1.ID)+`,"prompt_template_key":"task-tpl","template_input":{"x":"值"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var task api.BotTaskResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	assert.Contains(t, string(task.Metadata), `"description":"E2E p1 任务A 值"`)
	assert.Contains(t, string(task.Metadata), `"prompt_template_key":"task-tpl"`)
	require.NotNil(t, task.WorkspaceID)
	taskWS, err := q.GetWorkspace(ctx, *task.WorkspaceID)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(taskWS.Path, "CLAUDE.md"))

	// 3. ops_config is read at runtime (budget + SOP toggle) and triggers refresh.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"ops_config","key":"default","content":"{\"context_include_sops\":false,\"context_budget_tokens\":700}"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var opsResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &opsResp))
	opsID := opsResp.Asset.ID

	w = botReq(t, h, http.MethodPost, base+"/context/assemble", `{"surface":"main_chat"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var assembledOff service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assembledOff))
	assert.Equal(t, 700, assembledOff.BudgetTokens)
	assert.NotContains(t, assembledOff.Prompt, "SOP-E2E")

	// 4. Editing SOP + ops_config refresh once more: the next assemble uses v2.
	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(sopID),
		`{"content":"SOP-E2E-V2: 新增回滚检查","base_version":1,"summary":"v2"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(opsID),
		`{"content":"{\"context_include_sops\":true}","base_version":1,"summary":"re-enable sops"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	raw, err = os.ReadFile(instructionPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "SOP-E2E-V2: 新增回滚检查")
	assert.NotContains(t, string(raw), "SOP-E2E: 发布前验证")
	taskRaw, err := os.ReadFile(filepath.Join(taskWS.Path, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(taskRaw), "SOP-E2E-V2: 新增回滚检查", "task workspace instruction file must refresh too")
	w = botReq(t, h, http.MethodPost, base+"/context/assemble", `{"surface":"main_chat"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var assembledV2 service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &assembledV2))
	assert.Contains(t, assembledV2.Prompt, "SOP-E2E-V2: 新增回滚检查")
	assert.NotEqual(t, assembled.Digest, assembledV2.Digest)

	// 5. automation_draft promotes to a formal automation (idempotently).
	draft := `{"name":"E2E 周报","project_id":` + itoa(p1.ID) + `,` +
		`"schedule_spec":{"type":"cron","cron":"0 9 * * 1"},` +
		`"action_spec":{"type":"send_main_message","message":"周报 {{event.kind}}"},"enabled":true}`
	payload, err := json.Marshal(map[string]any{
		"kind": "automation_draft", "key": "weekly", "name": "weekly", "content": draft,
	})
	require.NoError(t, err)
	w = botReq(t, h, http.MethodPost, base+"/assets", string(payload))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var draftResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &draftResp))
	draftID := draftResp.Asset.ID

	w = botReq(t, h, http.MethodPost, base+"/assets/"+itoa(draftID)+"/promote-automation", `{}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var promoteResp struct {
		Automation   api.BotAutomationResponse `json:"automation"`
		Created      bool                      `json:"created"`
		DraftVersion int64                     `json:"draft_version"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &promoteResp))
	assert.True(t, promoteResp.Created)
	assert.Equal(t, "E2E 周报", promoteResp.Automation.Name)
	assert.Equal(t, bot.ID, promoteResp.Automation.BotID)
	promoted := promoteResp.Automation

	w = botReq(t, h, http.MethodPost, base+"/assets/"+itoa(draftID)+"/promote-automation", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var promoteAgain struct {
		Automation api.BotAutomationResponse `json:"automation"`
		Created    bool                      `json:"created"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &promoteAgain))
	assert.False(t, promoteAgain.Created)
	assert.Equal(t, promoted.ID, promoteAgain.Automation.ID)
	w = botReq(t, h, http.MethodGet, base+"/automations", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var automations []api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &automations))
	assert.Len(t, automations, 1)
	assert.Equal(t, promoted.ID, automations[0].ID)

	// 6. Prompt template used by an automation trigger is resolved at runtime.
	w = botReq(t, h, http.MethodPost, base+"/automations",
		`{"name":"模板自动化","action_spec":{"type":"create_task","task_type":"agent","title":"模板自动化任务","prompt_template_key":"task-tpl","input":{"x":"自动"}}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var tplAuto api.BotAutomationResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tplAuto))
	w = botReq(t, h, http.MethodPost, base+"/automations/"+itoa(tplAuto.ID)+"/trigger", `{}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var triggered api.BotAutomationTriggerResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &triggered))
	assert.Equal(t, service.BotAutomationRunSuccess, triggered.Run.Status)
	require.NotNil(t, triggered.Task)
	assert.Contains(t, string(triggered.Task.Metadata), `"description":"E2E p1 模板自动化任务 自动"`)
	assert.Contains(t, string(triggered.Task.Metadata), `"automation_prompt_template_key":"task-tpl"`)
	assert.Contains(t, string(triggered.Task.Metadata), `"automation_prompt_template_version":1`)
	assert.False(t, strings.Contains(string(triggered.Run.Details), "error"))
}
