package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func latestMemoryVersion(t *testing.T, h http.Handler, base string) api.BotMemoryVersionResponse {
	t.Helper()
	w := botReq(t, h, http.MethodGet, base+"/memory-versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotMemoryVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	require.NotEmpty(t, versions)
	return versions[0]
}

func TestBotMemoryVersionsE2E_WriteUpdateSupersedeDeleteUndo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, _ := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"版本助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Write creates a version snapshot + audit event.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"Use pnpm for the frontend","confidence":0.7}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	memID := created.Memory.ID

	v1 := latestMemoryVersion(t, h, base)
	assert.Equal(t, int64(1), v1.Version)
	assert.Equal(t, service.BotMemoryVersionKindWrite, v1.Kind)
	assert.Equal(t, service.BotMemoryWriteSource, v1.SourceType)

	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(v1.ID)+"/diff", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var diff service.BotMemoryVersionDiff
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diff))
	assert.Contains(t, diff.Diff, "Use pnpm for the frontend")
	assert.Empty(t, diff.BeforeSnapshot)
	require.Len(t, diff.AfterSnapshot, 1)

	// Update snapshots the old content and diff shows replacement.
	w = botReq(t, h, http.MethodPatch, base+"/memories/"+itoa(memID),
		`{"content":"Use pnpm and uv for the frontend","source_type":"bot_reflection"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	v2 := latestMemoryVersion(t, h, base)
	assert.Equal(t, service.BotMemoryVersionKindUpdate, v2.Kind)
	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(v2.ID)+"/diff", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	diff = service.BotMemoryVersionDiff{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diff))
	assert.Contains(t, diff.Diff, "-  Use pnpm for the frontend")
	assert.Contains(t, diff.Diff, "+  Use pnpm and uv for the frontend")

	// Undo update restores previous content through a new version.
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(v2.ID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var undo api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	assert.Equal(t, 1, undo.Restored)
	require.NotNil(t, undo.Version)
	assert.Equal(t, service.BotMemoryVersionKindUndo, undo.Version.Kind)
	assert.Equal(t, int64(3), undo.Version.Version)

	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(memID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "Use pnpm for the frontend", got.Content)

	// Supersede creates a supersede version; undo reverts both rows.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"Use pnpm + uv and run lint before commit","supersedes_id":`+itoa(memID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var replaced api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &replaced))
	vSuper := latestMemoryVersion(t, h, base)
	assert.Equal(t, service.BotMemoryVersionKindSupersede, vSuper.Kind)
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(vSuper.ID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	undo = api.BotMemoryUpkeepResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	assert.Equal(t, 2, undo.Restored)
	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(memID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = api.BotMemoryResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Nil(t, got.SupersededBy)

	// Delete creates a delete version; undo restores the soft-deleted row.
	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(memID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	vDelete := latestMemoryVersion(t, h, base)
	assert.Equal(t, service.BotMemoryVersionKindDelete, vDelete.Kind)
	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(vDelete.ID)+"/diff", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	diff = service.BotMemoryVersionDiff{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diff))
	assert.Contains(t, diff.Diff, "status=deleted")
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(vDelete.ID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	undo = api.BotMemoryUpkeepResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(memID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = api.BotMemoryResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Nil(t, got.DeletedAt)

	// User memory undo requires explicit Owner confirmation.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"user","content":"用户偏好：先给结论"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var userResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &userResp))
	vUser := latestMemoryVersion(t, h, base)
	assert.Equal(t, service.BotMemoryVersionKindWrite, vUser.Kind)
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(vUser.ID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	undo = api.BotMemoryUpkeepResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.False(t, undo.Changed)
	assert.Equal(t, 1, undo.Skipped)
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(vUser.ID)+"/undo?confirm=1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	undo = api.BotMemoryUpkeepResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(userResp.Memory.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = api.BotMemoryResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.NotNil(t, got.DeletedAt)

	// Core memory creation can never be undone/deleted, even with confirmation.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"core","content":"CORE-BOUNDARY"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var coreResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &coreResp))
	vCore := latestMemoryVersion(t, h, base)
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(vCore.ID)+"/undo?confirm=1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	undo = api.BotMemoryUpkeepResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.False(t, undo.Changed)
	assert.Equal(t, 1, undo.Skipped)
	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(coreResp.Memory.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = api.BotMemoryResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Nil(t, got.DeletedAt)

	// Audit trail covers every operation, in addition to legacy delete/restore.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=200", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	counts := map[string]int{}
	for _, ev := range events {
		counts[ev.EventType]++
	}
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryWrite], 3)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryUpdate], 1)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemorySupersede], 1)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryDelete], 1)
	assert.GreaterOrEqual(t, counts[service.BotAuditEventMemoryUpkeepUndo], 4)
}

func TestBotMemoryUpkeepE2E_LLMSummaryWithMockEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		content := ""
		if len(body.Messages) > 0 {
			content = body.Messages[0].Content
		}
		var memories []service.BotMemoryUpkeepLLMMemory
		if idx := strings.Index(content, "["); idx >= 0 {
			_ = json.Unmarshal([]byte(strings.TrimSpace(content[idx:])), &memories)
		}
		resp := service.BotMemoryUpkeepLLMResponse{
			Summary: "index: consolidated deploy and test memories",
		}
		if len(memories) >= 2 {
			conf := 0.85
			resp.Summaries = []service.BotMemoryUpkeepSummarySuggestion{{
				MemberIDs:  []int64{memories[0].ID, memories[1].ID},
				Content:    "Deploy uses blue-green with canary checks; run pnpm lint before deploy.",
				Kind:       "summary",
				Confidence: &conf,
			}}
		}
		payload, _ := json.Marshal(resp)
		textJSON, _ := json.Marshal(string(payload))
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":` + string(textJSON) + `}]}`))
	}))
	defer mock.Close()
	t.Setenv("NIUNIU_BOT_MEMORY_LLM_ENDPOINT", mock.URL)

	srv, _ := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"摘要助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"Deploy uses blue-green with canary checks","confidence":0.7}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"Always run pnpm lint before deploying","confidence":0.6}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, base+"/memory-upkeep/run", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var res api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.True(t, res.LLMUsed)
	assert.False(t, res.Fallback)
	assert.Contains(t, res.LLMSummary, "consolidated")
	assert.Equal(t, 1, res.Summarized)
	require.NotNil(t, res.Version)
	assert.Equal(t, service.BotMemoryVersionKindUpkeep, res.Version.Kind)
	assert.Contains(t, res.Summary, "llm=used")

	w = botReq(t, h, http.MethodGet, base+"/memories", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var active []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	require.Len(t, active, 1)
	assert.Equal(t, "summary", active[0].Kind)
	assert.Contains(t, active[0].Content, "blue-green")
	assert.Contains(t, active[0].Content, "pnpm lint")
}
