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

func botReqWithHeader(t *testing.T, h http.Handler, method, path, header, value, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(header, value)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestBotAssetE2E_InternalGateVersionsAuditAndRollback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, _ := testutil.SetupTestServer(t)
	h := srv.Engine()
	assetSvc := srv.BotAssetSvc()
	require.NotNil(t, assetSvc)
	owner := service.OwnerRef{Type: "user", ID: 0}

	// Create a Bot through the owner API.
	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"运营助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)
	internalURL := "/api/internal/bots/" + itoa(bot.ID) + "/assets/modify"

	mint := func(source string, botID int64) string {
		token, err := assetSvc.IssueInternalContext(service.BotAssetModifyContext{
			Owner: owner, BotID: botID, RunID: 21,
			TriggerType: "main_chat", TriggerRef: "msg:42", SourceType: source,
		})
		require.NoError(t, err)
		return token
	}

	// 1. Missing/forged token cannot write configuration.
	w = botReq(t, h, http.MethodPost, internalURL,
		`{"kind":"soul_learned","patch":{"content":"hijack"}}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, "forged.token",
		`{"kind":"soul_learned","patch":{"content":"hijack"}}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	// Token bound to another bot id is rejected.
	otherToken := mint(service.BotAssetSourceBotReflection, bot.ID+99)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, otherToken,
		`{"kind":"soul_learned","patch":{"content":"hijack"}}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// 2. Bot self-modification via internal API succeeds and takes effect.
	token := mint(service.BotAssetSourceBotReflection, bot.ID)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","patch":{"content":"回答保持简洁","summary":"learn style"},"source_type":"owner_edit"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var modResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &modResp))
	require.NotNil(t, modResp.Asset)
	assert.Equal(t, "回答保持简洁", modResp.Asset.Content)
	assert.False(t, modResp.Pending)
	assert.Equal(t, service.BotAssetSourceBotReflection, modResp.Version.SourceType, "body cannot override provenance")
	assert.Equal(t, service.BotAssetActorBot, modResp.Version.Author)
	assert.Equal(t, service.BotAuditOutcomeAllowed, modResp.AuditEvent.Outcome)
	assetID := modResp.Asset.ID

	// Second edit updates to v2.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","base_version":1,"patch":{"content":"回答简明扼要"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var modResp2 api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &modResp2))
	assert.Equal(t, int64(2), modResp2.Version.Version)
	assert.Contains(t, modResp2.Version.Diff, "-回答保持简洁")
	assert.Contains(t, modResp2.Version.Diff, "+回答简明扼要")

	// Concurrency: stale base version conflicts.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_learned","base_version":1,"patch":{"content":"stale write"}}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_VERSION_CONFLICT", decodeErrorCode(t, w))

	// 3. Locked core is rejected with audit.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"soul_core","patch":{"content":"replace core"}}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_LOCKED", decodeErrorCode(t, w))

	// 4. Privilege escalation field is rejected.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"working_policy","patch":{"content":"ok","allowed_tools":["shell"]}}`)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_PRIVILEGE_ESCALATION", decodeErrorCode(t, w))

	// 5. External web injection only creates a pending, audited proposal.
	extToken := mint(service.BotAssetSourceExternalWeb, bot.ID)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, extToken,
		`{"kind":"soul_learned","base_version":2,"patch":{"content":"from untrusted web"}}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var pendingResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pendingResp))
	assert.True(t, pendingResp.Pending)
	assert.Equal(t, service.BotAuditOutcomePending, pendingResp.AuditEvent.Outcome)

	// Active content is unchanged.
	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var asset api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &asset))
	assert.Equal(t, "回答简明扼要", asset.Content)
	assert.Equal(t, int64(2), asset.CurrentVersion)

	// Pending list exposes it; owner can approve -> v3.
	w = botReq(t, h, http.MethodGet, base+"/asset-versions/pending", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var pending []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pending))
	require.Len(t, pending, 1)
	w = botReq(t, h, http.MethodPost, base+"/asset-versions/"+itoa(pending[0].ID)+"/approve", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var approved api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &approved))
	assert.Equal(t, int64(3), approved.Version.Version)
	assert.Equal(t, "from untrusted web", approved.Asset.Content)

	// 6. Owner can create and edit SOUL-core (locked to bot) and roll back.
	w = botReq(t, h, http.MethodPost, base+"/assets",
		`{"kind":"soul_core","content":"owner locked core","source_ref":"settings"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var coreResp api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &coreResp))
	assert.True(t, coreResp.Asset.Locked)
	coreID := coreResp.Asset.ID

	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(coreID),
		`{"content":"owner core v2","base_version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/assets/"+itoa(coreID)+"/rollback", `{"version":1,"summary":"revert"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rb api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rb))
	assert.Equal(t, int64(3), rb.Version.Version)
	assert.Equal(t, "owner locked core", rb.Asset.Content)

	// Stale owner edit conflicts.
	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(coreID),
		`{"content":"stale","base_version":1}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	// Diff and version history endpoints.
	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID)+"/diff?from=1&to=2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var diffResp api.BotAssetDiffResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diffResp))
	assert.Contains(t, diffResp.Diff, "-回答保持简洁")
	assert.Contains(t, diffResp.Diff, "+回答简明扼要")

	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID)+"/versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	assert.GreaterOrEqual(t, len(versions), 3)

	// Audit trail includes allowed, denied, pending and rollback events.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=100", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	outcomes := map[string]int{}
	types := map[string]int{}
	for _, ev := range events {
		outcomes[ev.Outcome]++
		types[ev.EventType]++
	}
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomeAllowed], 1)
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomeDenied], 1)
	assert.GreaterOrEqual(t, outcomes[service.BotAuditOutcomePending], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventAssetPendingPropose], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventAssetRollback], 1)
}
