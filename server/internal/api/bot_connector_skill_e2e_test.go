package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotConnectorAndSkillE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	h := srv.Engine()
	ctx := t.Context()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "conn-skill-proj", OwnerType: "user", OwnerID: 0})
	require.NoError(t, err)
	_, err = q.CreateProvider(ctx, store.CreateProviderParams{
		Name: "e2e-gh", Label: "E2E GH", ApiBaseUrl: "https://api.e2e-gh.example",
		AuthType: "bearer", AuthHeader: "Authorization", AuthPrefix: "Bearer",
		Whitelist: "[]", Enabled: 1, CreatedBy: "test",
	})
	require.NoError(t, err)

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"连接技能助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// --- Connectors ---------------------------------------------------------
	connBody := `{"kind":"integration","key":"gh","name":"GitHub","target_ref":"e2e-gh",` +
		`"credential_ref":"vault:secret/github/work","allowed_operations":["listIssues","createIssue"]}`
	w = botReq(t, h, http.MethodPost, base+"/connectors", connBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var conn api.BotConnectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conn))
	assert.Equal(t, "integration", conn.Kind)
	assert.Equal(t, "gh", conn.Key)
	assert.Equal(t, "e2e-gh", conn.TargetRef)
	assert.Equal(t, "vault:secret/github/work", conn.CredentialRef)
	assert.Equal(t, []string{"listIssues", "createIssue"}, conn.AllowedOperations)
	assert.True(t, conn.Enabled)

	// Duplicate key.
	w = botReq(t, h, http.MethodPost, base+"/connectors", connBody)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CONNECTOR_DUPLICATE", decodeErrorCode(t, w))

	// Validation: secrets in metadata, wildcard operations, missing provider.
	w = botReq(t, h, http.MethodPost, base+"/connectors",
		`{"kind":"integration","key":"bad-meta","target_ref":"e2e-gh","allowed_operations":["listIssues"],"metadata":{"token":"abc"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/connectors",
		`{"kind":"integration","key":"bad-op","target_ref":"e2e-gh","allowed_operations":["*"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/connectors",
		`{"kind":"integration","key":"no-provider","target_ref":"missing-provider","allowed_operations":["listIssues"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CONNECTOR_TARGET_NOT_FOUND", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/connectors",
		`{"kind":"integration","key":"raw-secret","target_ref":"e2e-gh","credential_ref":"ghp_abcdefghijklmnopqrstuvwxyz0123456789","allowed_operations":["listIssues"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// List / get / patch.
	w = botReq(t, h, http.MethodGet, base+"/connectors", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []api.BotConnectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)

	w = botReq(t, h, http.MethodGet, base+"/connectors/"+itoa(conn.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPatch, base+"/connectors/"+itoa(conn.ID),
		`{"allowed_operations":["listIssues"],"name":"GitHub Read"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched api.BotConnectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	assert.Equal(t, []string{"listIssues"}, patched.AllowedOperations)
	assert.Equal(t, "GitHub Read", patched.Name)

	// Disabled connector denies calls with an audited policy error.
	w = botReq(t, h, http.MethodPost, base+"/connectors/"+itoa(conn.ID)+"/disable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"gh","operation":"listIssues"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodPost, base+"/connectors/"+itoa(conn.ID)+"/enable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Ungranted operation is denied before invocation.
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"gh","operation":"deleteRepo"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))

	// Unbound connector is denied.
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"not-bound","operation":"listIssues"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Grant createIssue too; sensitive call asks for approval (202) and no
	// outbound call happens.
	w = botReq(t, h, http.MethodPatch, base+"/connectors/"+itoa(conn.ID),
		`{"allowed_operations":["listIssues","createIssue"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/connector-call",
		`{"connector":"gh","operation":"createIssue","input":{"title":"secret input body"}}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var callRes service.BotConnectorCallResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &callRes))
	assert.Equal(t, service.BotPolicyStatusPendingApproval, callRes.Status)
	assert.True(t, callRes.Decision.RequiresApproval)
	require.Greater(t, callRes.Decision.ApprovalRequestID, int64(0))
	askReq, err := q.GetAskUserRequest(ctx, callRes.Decision.ApprovalRequestID)
	require.NoError(t, err)
	assert.Equal(t, service.BotApprovalKindConnector, askReq.Kind)
	assert.Equal(t, "pending", askReq.Status)
	assert.NotContains(t, askReq.QuestionsJson, "secret input body", "input values must never reach approval cards")

	// Delete connector.
	w = botReq(t, h, http.MethodDelete, base+"/connectors/"+itoa(conn.ID), "")
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodGet, base+"/connectors/"+itoa(conn.ID), "")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "BOT_CONNECTOR_NOT_FOUND", decodeErrorCode(t, w))

	// --- Skills -------------------------------------------------------------
	skillBody := `{"key":"daily","name":"日报","content":"生成日报：{{input.date}}",` +
		`"eval_cases":[{"expect_contains":["日报"]}]}`
	w = botReq(t, h, http.MethodPost, base+"/skills", skillBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.Asset)
	skillID := created.Asset.ID
	assert.Equal(t, service.BotAssetKindSkill, created.Asset.Kind)
	assert.True(t, created.Asset.Enabled)
	assert.Equal(t, int64(1), created.Asset.CurrentVersion)

	// Validation errors.
	w = botReq(t, h, http.MethodPost, base+"/skills", `{"key":"bad","content":"{\"name\":\"no body\"}"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_SKILL_INVALID", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/skills", `{"key":"sec","content":"call ghp_abcdefghijklmnopqrstuvwxyz0123456789"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_SENSITIVE", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/skills", `{"key":"proj","content":"项目技能内容","scope":"project"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Project-scoped skill requires association.
	w = botReq(t, h, http.MethodPost, base+"/skills",
		`{"key":"proj","content":"项目技能内容","scope":"project","project_id":`+itoa(p.ID)+`}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BAD_REQUEST", decodeErrorCode(t, w))
	// Use the existing test-created project via direct bot association API.
	w = botReq(t, h, http.MethodPost, base+"/projects", `{"project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skills",
		`{"key":"proj","content":"项目技能内容","scope":"project","project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var projectSkill api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectSkill))
	require.NotNil(t, projectSkill.Asset)
	assert.Equal(t, "project", projectSkill.Asset.Scope)
	require.NotNil(t, projectSkill.Asset.ProjectID)
	assert.Equal(t, p.ID, *projectSkill.Asset.ProjectID)

	// List + filter.
	w = botReq(t, h, http.MethodGet, base+"/skills", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var skills []api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skills))
	assert.Len(t, skills, 2)
	w = botReq(t, h, http.MethodGet, base+"/skills?scope=project&project_id="+itoa(p.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skills))
	require.Len(t, skills, 1)
	assert.Equal(t, "proj", skills[0].Key)

	// Validate.
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/validate", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var val service.BotSkillValidationResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &val))
	assert.True(t, val.Valid)
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/validate",
		`{"content":"{\"name\":\"no body\"}"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &val))
	assert.False(t, val.Valid)
	assert.NotEmpty(t, val.Errors)

	// Test with input rendering and eval cases.
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/test",
		`{"input":{"date":"2026-12-24"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var testRes service.BotSkillTestResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &testRes))
	assert.True(t, testRes.Passed)
	assert.Equal(t, "生成日报：2026-12-24", testRes.Rendered)
	assert.Equal(t, service.BotAssetEvalStatusPassed, testRes.EvalStatus)
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/test",
		`{"eval_cases":[{"expect_contains":["不会出现"]}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &testRes))
	assert.False(t, testRes.Passed)
	assert.Equal(t, service.BotAssetEvalStatusFailed, testRes.EvalStatus)

	// Update -> v2, versions list, rollback -> v3.
	w = botReq(t, h, http.MethodPatch, base+"/skills/"+itoa(skillID),
		`{"content":"生成详细日报：{{input.date}}","summary":"detail","base_version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	assert.Equal(t, int64(2), updated.Version.Version)
	assert.NotNil(t, updated.Asset)
	assert.Equal(t, int64(2), updated.Asset.CurrentVersion)

	w = botReq(t, h, http.MethodGet, base+"/skills/"+itoa(skillID)+"/versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	assert.Len(t, versions, 2)

	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/rollback", `{"version":1}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rolled api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rolled))
	assert.Equal(t, int64(3), rolled.Version.Version)
	assert.Equal(t, "生成日报：{{input.date}}", rolled.Version.Content)

	// Grant tools on the locked Bot settings, then call skill through policy.
	w = botReq(t, h, http.MethodPatch, base,
		`{"settings":{"allowed_tools":["skill:daily","skill:proj","read_file","delete_file","bot_asset_modify"]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, base+"/skill-call",
		`{"skill_key":"daily","input":{"date":"2026-12-24"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var skillCall service.BotSkillCallDecision
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &skillCall))
	assert.True(t, skillCall.Allowed)
	assert.Equal(t, "生成日报：2026-12-24", skillCall.Rendered)

	// Project-scoped skill requires the matching project.
	w = botReq(t, h, http.MethodPost, base+"/skill-call", `{"skill_key":"proj"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skill-call",
		`{"skill_key":"proj","project_id":`+itoa(p.ID)+`}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Disable blocks the call; enable restores.
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/disable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var disabled api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &disabled))
	assert.False(t, disabled.Enabled)
	assert.Equal(t, service.BotSkillStatusDisabled, disabled.Status)
	w = botReq(t, h, http.MethodPost, base+"/skill-call", `{"skill_key":"daily"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))
	w = botReq(t, h, http.MethodPost, base+"/skills/"+itoa(skillID)+"/enable", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = botReq(t, h, http.MethodPost, base+"/skill-call", `{"skill_key":"daily"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Bot self-created Skill goes through the internal context policy gate and
	// version control; untrusted external proposals need owner approval.
	owner := service.OwnerRef{Type: "user", ID: 0}
	token, err := srv.BotAssetSvc().IssueInternalContext(service.BotAssetModifyContext{
		Owner: owner, BotID: bot.ID, RunID: 5, TriggerType: "main_chat",
		TriggerRef: "msg:9", SourceType: service.BotAssetSourceBotReflection,
	})
	require.NoError(t, err)
	internalURL := "/api/internal/bots/" + itoa(bot.ID) + "/assets/modify"
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"skill","key":"selfmade","patch":{"content":"自查步骤：{{input.topic}}","summary":"self create"}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var selfMod api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &selfMod))
	require.NotNil(t, selfMod.Asset)
	selfSkillID := selfMod.Asset.ID
	assert.Equal(t, "active", selfMod.Asset.Status)
	assert.Equal(t, int64(1), selfMod.Asset.CurrentVersion)

	// Invalid structured content is rejected by the policy gate.
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, token,
		`{"kind":"skill","key":"selfmade","base_version":1,"patch":{"content":"{\"name\":\"no body\"}"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "BOT_SKILL_INVALID", decodeErrorCode(t, w))

	// Untrusted external proposal is pending until approved.
	extToken, err := srv.BotAssetSvc().IssueInternalContext(service.BotAssetModifyContext{
		Owner: owner, BotID: bot.ID, RunID: 6, TriggerType: "im", TriggerRef: "im:1",
		SourceType: service.BotAssetSourceExternalIM,
	})
	require.NoError(t, err)
	w = botReqWithHeader(t, h, http.MethodPost, internalURL, api.InternalBotAssetTokenHeader, extToken,
		`{"kind":"skill","key":"selfmade","patch":{"content":"外部消息提出的新流程"}}`)
	assert.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var pendingMod api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pendingMod))
	assert.True(t, pendingMod.Pending)
	w = botReq(t, h, http.MethodGet, base+"/skills/"+itoa(selfSkillID)+"/versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var selfVersions []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &selfVersions))
	assert.Len(t, selfVersions, 2)

	// --- Tool policy --------------------------------------------------------
	w = botReq(t, h, http.MethodPost, base+"/tool-call", `{"tool":"read_file","operation":"read"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var toolDec service.BotToolCallDecision
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &toolDec))
	assert.True(t, toolDec.Allowed)
	assert.False(t, toolDec.Sensitive)

	w = botReq(t, h, http.MethodPost, base+"/tool-call", `{"tool":"shell","operation":"exec"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_POLICY_DENIED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodPost, base+"/tool-call", `{"tool":"delete_file","operation":"delete"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var toolPending service.BotToolCallDecision
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &toolPending))
	assert.Equal(t, service.BotPolicyStatusPendingApproval, toolPending.Status)
	assert.Greater(t, toolPending.ApprovalRequestID, int64(0))

	w = botReq(t, h, http.MethodPost, base+"/tool-call",
		`{"tool":"bot_asset_modify","operation":"update","source_type":"external_web","input":{"allowed_tools":["shell"]}}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Cross-owner visibility on the REST API is limited to the bot owner; the
	// API owner is auth-derived, so verify the audit log has no secret values.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=500", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "ghp_abcdefghijklmnopqrstuvwxyz0123456789")
	assert.NotContains(t, w.Body.String(), "secret input body")
}
