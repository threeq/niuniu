package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotAssetEvalE2E_RealTemplateEvalReportFailedVersionAndDiff(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, _ := testutil.SetupTestServer(t)
	h := srv.Engine()

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"eval-e2e"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Create an SOP with an input-rendering regression case.
	createBody := `{"kind":"sop","key":"release","name":"发布 SOP",` +
		`"content":"按 {{input.topic}} 发布前必须审批",` +
		`"eval_cases":[{"input":"{\"topic\":\"版本\"}","expect_contains":["版本","必须审批"],"must_not_contain":["{{input.topic}}"],"expect_regex":["按 .+ 发布"]}]}`
	w = botReq(t, h, http.MethodPost, base+"/assets", createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created api.BotAssetModifyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotNil(t, created.Asset)
	assetID := created.Asset.ID
	assert.Equal(t, service.BotAssetEvalStatusPassed, created.Version.EvalStatus)
	require.NotNil(t, created.EvalReport)
	assert.True(t, created.EvalReport.Passed)
	require.Len(t, created.EvalReport.Cases, 1)
	assert.Contains(t, created.EvalReport.Cases[0].Output, "版本")
	assert.Equal(t, service.BotAssetEvalModeTemplate, created.EvalReport.Cases[0].Mode)

	// Candidate update failing the regression keeps v1 and returns 422.
	w = botReq(t, h, http.MethodPatch, base+"/assets/"+itoa(assetID),
		`{"content":"直接发布","base_version":1}`)
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_EVAL_FAILED", decodeErrorCode(t, w))

	// Active asset is still v1.
	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var active api.BotAssetResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	assert.Equal(t, int64(1), active.CurrentVersion)
	assert.Equal(t, "按 {{input.topic}} 发布前必须审批", active.Content)

	// Failed version is recorded and its diff is viewable.
	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID)+"/versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotAssetVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	foundFailed := false
	for _, v := range versions {
		if v.Status == service.BotAssetVersionStatusFailed {
			foundFailed = true
			assert.Equal(t, int64(2), v.Version)
			assert.Equal(t, service.BotAssetEvalStatusFailed, v.EvalStatus)
			assert.Contains(t, v.EvalResult, "missing required text")
			assert.Contains(t, v.Diff, "+直接发布")
		}
	}
	assert.True(t, foundFailed)

	w = botReq(t, h, http.MethodGet, base+"/assets/"+itoa(assetID)+"/diff?from=1&to=2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var diff api.BotAssetDiffResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diff))
	assert.Contains(t, diff.Diff, "-按 {{input.topic}} 发布前必须审批")
	assert.Contains(t, diff.Diff, "+直接发布")

	// On-demand evaluate returns a structured report without mutating the asset.
	w = botReq(t, h, http.MethodPost, base+"/assets/"+itoa(assetID)+"/evaluate",
		`{"content":"直接发布"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var report service.BotAssetEvalReport
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &report))
	assert.False(t, report.Passed)
	assert.Equal(t, int64(assetID), report.AssetID)
	require.Len(t, report.Cases, 1)

	// Skill create goes through the same evaluator.
	w = botReq(t, h, http.MethodPost, base+"/skills",
		`{"key":"daily","name":"日报","content":"生成日报：{{input.date}}","eval_cases":[{"input":"{\"date\":\"2026-12-24\"}","expect_contains":["2026-12-24"]}]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = botReq(t, h, http.MethodPost, base+"/skills",
		`{"key":"broken","name":"坏技能","content":"生成周报内容","eval_cases":[{"expect_contains":["必须存在"]}]}`)
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Equal(t, "BOT_ASSET_EVAL_FAILED", decodeErrorCode(t, w))
}
