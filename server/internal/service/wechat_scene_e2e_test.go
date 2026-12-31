package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestWechatMPScene_Projects is the end-to-end composition check for the
// 微信公众号运营 scene: parsing its builtin YAML and projecting it (the same
// MergeFrom path used at workspace-enable) yields a no_repo-friendly bundle with
// NO external MCP dependency (official API / 后台导出 are the source of truth),
// the phase-aligned quick actions, and the scheduling/notify + compliance
// guidance prompts.
func TestWechatMPScene_Projects(t *testing.T) {
	doc, def := loadBuiltinSceneDef(t, "wechat-mp.yaml")
	assert.Equal(t, "wechat-mp", doc.Slug)
	assert.Equal(t, "微信公众号运营", doc.DisplayName)

	p := NewProjection()
	p.MergeFrom(def, BaseLayerOrigin)

	// No external MCP: publishing follows the official API / 后台导出 path, so
	// the scene must not project a third-party server.
	assert.Empty(t, p.MCPNames, "the WeChat scene must not require an external MCP")
	assert.Empty(t, doc.MCP, "the WeChat scene declares no MCP servers")

	// Phase-aligned quick actions cover the whole 选题→…→复盘 loop.
	qaSlugs := map[string]bool{}
	for _, qa := range p.Assets.QuickActions {
		qaSlugs[qa.Slug] = true
	}
	for _, want := range []string{"topic-angle", "draft-article", "format-layout", "pre-publish-review", "publish-schedule", "data-recap"} {
		assert.Truef(t, qaSlugs[want], "quick action %q missing", want)
	}

	// Compliance + scheduling/notify guidance prompts are present.
	promptIDs := map[string]bool{}
	for _, pr := range p.Prompts {
		promptIDs[pr.ID] = true
	}
	assert.True(t, promptIDs["wechat-mp-compliance"], "compliance red-line prompt missing")
	assert.True(t, promptIDs["wechat-mp-scheduling-notify"], "scheduling/notify guidance prompt missing")

	// No scene-level credential: AppID/AppSecret are supplied by the user and
	// never declared in the scene.
	assert.Empty(t, def.RequiredCredentials, "the WeChat scene declares no credential slots")

	// Single-agent no_repo focus: cross-agent tools hidden.
	assert.Contains(t, p.DisableToolGroups, "multi-agent")
}
