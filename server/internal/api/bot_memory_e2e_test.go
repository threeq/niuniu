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

func TestBotMemoryE2E_FourScopesAndContextAssembler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	createProject := func(name string) store.Project {
		p, err := q.CreateProject(ctx, store.CreateProjectParams{
			Name: name, OwnerType: "user", OwnerID: 0,
		})
		require.NoError(t, err)
		return p
	}
	p1 := createProject("alpha")
	p2 := createProject("beta")
	h := srv.Engine()

	// Create Bot with operational context in settings.
	w := botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"记忆助手","settings":{"soul_core":"CORE-API","soul_learned":"LEARNED-API","working_policy":"POLICY-API","allowed_tools":["read_file"],"allowed_connectors":["github"]}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// 1. Write bot-scope memory.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"preference","content":"发布前先跑 smoke tests","confidence":0.8,"source_type":"user_correction","source_ref":"msg:1","credential_ref":"credential:provider/openai"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var writeResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &writeResp))
	botMem := writeResp.Memory
	assert.Equal(t, "bot", botMem.Scope)
	assert.Equal(t, int64(0), botMem.ScopeID)
	assert.Equal(t, 0.8, botMem.Confidence)
	assert.Equal(t, "user_correction", botMem.SourceType)
	assert.Equal(t, "msg:1", botMem.SourceRef)
	assert.Equal(t, "credential:provider/openai", botMem.CredentialRef)
	assert.Equal(t, int64(1), botMem.Version)
	assert.False(t, writeResp.Deduplicated)

	// 2. Duplicate write deduplicates.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"  发布前先跑   SMOKE TESTS "}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var dupResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dupResp))
	assert.True(t, dupResp.Deduplicated)
	assert.Equal(t, botMem.ID, dupResp.Memory.ID)

	// 3. Sensitive content is rejected; credential refs are fine.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"api key is sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_SENSITIVE", decodeErrorCode(t, w))

	// 4. Project / user / run scope memories.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p1.ID)+`,"content":"PROJECT-P1-API"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":`+itoa(p2.ID)+`,"content":"PROJECT-P2-API"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"user","scope_id":0,"content":"USER-API-PREFERENCE"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, base+"/runs", `{"project_id":`+itoa(p1.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var run api.BotRunResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &run))
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"run","scope_id":`+itoa(run.ID)+`,"content":"RUN-API-TEMP"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Project scope cannot point at another owner's project or a bad id.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"project","scope_id":99999,"content":"bad project"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"run","scope_id":99999,"content":"bad run"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 5. List and get.
	w = botReq(t, h, http.MethodGet, base+"/memories?scope=project&scope_id="+itoa(p1.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, "PROJECT-P1-API", list[0].Content)

	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(botMem.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 6. Update bumps version.
	w = botReq(t, h, http.MethodPatch, base+"/memories/"+itoa(botMem.ID),
		`{"content":"发布前先跑 smoke tests 并检查回滚步骤","source_type":"bot_reflection"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, int64(2), updated.Version)
	assert.Equal(t, "bot_reflection", updated.SourceType)

	// 7. Supersede chain.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"发布前跑 smoke tests 并确认回滚","supersedes_id":`+itoa(botMem.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var supResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &supResp))
	require.NotNil(t, supResp.SupersededID)
	assert.Equal(t, botMem.ID, *supResp.SupersededID)
	assert.Equal(t, int64(3), supResp.Memory.Version)

	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(botMem.ID)+"/chain", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var chain []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chain))
	require.Len(t, chain, 2)
	assert.Equal(t, botMem.ID, chain[0].ID)
	assert.Equal(t, supResp.Memory.ID, chain[1].ID)

	// 8. Retrieval API honors the explicit scope list.
	w = botReq(t, h, http.MethodPost, base+"/memory-retrieve",
		`{"scopes":[{"scope":"bot"},{"scope":"project","scope_id":`+itoa(p1.ID)+`}],"query":"smoke tests","limit":10}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var hits []api.BotMemoryScoredResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &hits))
	contents := make([]string, 0, len(hits))
	for _, hit := range hits {
		contents = append(contents, hit.Memory.Content)
	}
	assert.Contains(t, contents, "发布前跑 smoke tests 并确认回滚")
	assert.Contains(t, contents, "PROJECT-P1-API")
	assert.NotContains(t, contents, "PROJECT-P2-API")
	assert.NotContains(t, contents, "RUN-API-TEMP")

	// 9. Context Assembler API: main chat vs project task vs run.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"main_chat","task_description":"回答发布问题","budget_tokens":800}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var mainCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mainCtx))
	assert.LessOrEqual(t, mainCtx.UsedTokens, 800)
	assert.Contains(t, mainCtx.Prompt, "CORE-API")
	assert.Contains(t, mainCtx.Prompt, "LEARNED-API")
	assert.Contains(t, mainCtx.Prompt, "POLICY-API")
	assert.Contains(t, mainCtx.Prompt, "read_file")
	assert.Contains(t, mainCtx.Prompt, "github")
	assert.Contains(t, mainCtx.Prompt, "USER-API-PREFERENCE")
	assert.Contains(t, mainCtx.Prompt, "发布前跑 smoke tests 并确认回滚")
	assert.NotContains(t, mainCtx.Prompt, "PROJECT-P1-API")
	assert.NotContains(t, mainCtx.Prompt, "PROJECT-P2-API")
	assert.NotContains(t, mainCtx.Prompt, "RUN-API-TEMP")

	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"task","project_id":`+itoa(p1.ID)+`,"task_description":"处理 p1 任务","budget_tokens":800}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskCtx))
	assert.Contains(t, taskCtx.Prompt, "发布前跑 smoke tests 并确认回滚")
	assert.Contains(t, taskCtx.Prompt, "PROJECT-P1-API")
	assert.Contains(t, taskCtx.Prompt, "处理 p1 任务")
	assert.NotContains(t, taskCtx.Prompt, "PROJECT-P2-API")
	assert.NotContains(t, taskCtx.Prompt, "USER-API-PREFERENCE")
	assert.NotContains(t, taskCtx.Prompt, "RUN-API-TEMP")

	w = botReq(t, h, http.MethodPost, base+"/context/assemble",
		`{"surface":"run","run_id":`+itoa(run.ID)+`,"budget_tokens":800}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runCtx service.AssembledBotContext
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runCtx))
	assert.Contains(t, runCtx.Prompt, "PROJECT-P1-API")
	assert.Contains(t, runCtx.Prompt, "RUN-API-TEMP")
	assert.NotContains(t, runCtx.Prompt, "PROJECT-P2-API")
	assert.NotContains(t, runCtx.Prompt, "USER-API-PREFERENCE")

	// Invalid context request is rejected.
	w = botReq(t, h, http.MethodPost, base+"/context/assemble", `{"surface":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 10. Expiry via API.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"EXPIRED-API","expires_at":"`+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)+`"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var expResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &expResp))

	w = botReq(t, h, http.MethodPost, base+"/memory-expire", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var expireResult struct {
		Expired int64 `json:"expired"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &expireResult))
	assert.Equal(t, int64(1), expireResult.Expired)

	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(expResp.Memory.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var expiredMem api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &expiredMem))
	require.NotNil(t, expiredMem.ExpiredAt)

	// 11. Delete via API removes from active listing.
	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(supResp.Memory.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, base+"/memories?scope=bot", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var active []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	for _, m := range active {
		assert.NotEqual(t, supResp.Memory.ID, m.ID)
	}

	// 12. Owner isolation: default owner cannot read or write another owner's Bot.
	w = botReq(t, h, http.MethodPost, "/api/bots",
		`{"name":"owner2-bot","owner":{"type":"user","id":2}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var otherBot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &otherBot))
	assert.Equal(t, int64(2), otherBot.OwnerID)
	w = botReq(t, h, http.MethodPost, "/api/bots/"+itoa(otherBot.ID)+"/memories",
		`{"scope":"bot","content":"cross owner write"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(otherBot.ID)+"/memories", "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
