package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// ListSkills GET /api/bots/:id/skills
func (h *BotHandler) ListSkills(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	filter := service.BotSkillFilter{
		Scope:  strings.TrimSpace(c.Query("scope")),
		Status: strings.TrimSpace(c.Query("status")),
	}
	if raw := strings.TrimSpace(c.Query("project_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			BadRequest(c, "invalid project_id")
			return
		}
		filter.ProjectID = id
	}
	skills, err := svc.ListSkills(c.Request.Context(), owner, botID, filter)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetResponse, 0, len(skills))
	for _, a := range skills {
		out = append(out, toBotAssetResponse(a))
	}
	c.JSON(http.StatusOK, out)
}

type createBotSkillRequest struct {
	Key         string                     `json:"key"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Content     string                     `json:"content" binding:"required"`
	Scope       string                     `json:"scope"`
	ProjectID   *int64                     `json:"project_id"`
	EvalCases   []service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                     `json:"source_ref"`
	Enabled     *bool                      `json:"enabled"`
}

// CreateSkill POST /api/bots/:id/skills
func (h *BotHandler) CreateSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var req createBotSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.CreateSkill(c.Request.Context(), owner, botID, service.CreateBotSkillInput{
		Key: req.Key, Name: req.Name, Description: req.Description, Content: req.Content,
		Scope: req.Scope, ProjectID: req.ProjectID, EvalCases: req.EvalCases,
		SourceRef: req.SourceRef, Enabled: req.Enabled,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotAssetModifyResponse(res))
}

// GetSkill GET /api/bots/:id/skills/:skillId
func (h *BotHandler) GetSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	skill, err := svc.GetSkill(c.Request.Context(), owner, botID, skillID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetResponse(skill))
}

type updateBotSkillRequest struct {
	Content     string                      `json:"content" binding:"required"`
	Name        *string                     `json:"name"`
	Description *string                     `json:"description"`
	Summary     string                      `json:"summary"`
	BaseVersion *int64                      `json:"base_version"`
	EvalCases   *[]service.BotAssetEvalCase `json:"eval_cases"`
	SourceRef   string                      `json:"source_ref"`
}

// UpdateSkill PATCH /api/bots/:id/skills/:skillId
func (h *BotHandler) UpdateSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var req updateBotSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.UpdateSkill(c.Request.Context(), owner, botID, skillID, service.UpdateBotSkillInput{
		Content: req.Content, Name: req.Name, Description: req.Description, Summary: req.Summary,
		BaseVersion: req.BaseVersion, EvalCases: req.EvalCases, SourceRef: req.SourceRef,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

// ValidateSkill POST /api/bots/:id/skills/:skillId/validate
func (h *BotHandler) ValidateSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var req struct {
		Content *string `json:"content"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	res, err := svc.ValidateSkill(c.Request.Context(), owner, botID, skillID, req.Content)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// TestSkill POST /api/bots/:id/skills/:skillId/test
func (h *BotHandler) TestSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var req struct {
		Content   string                      `json:"content"`
		Input     map[string]any              `json:"input"`
		EvalCases *[]service.BotAssetEvalCase `json:"eval_cases"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			BadRequest(c, err.Error())
			return
		}
	}
	res, err := svc.TestSkill(c.Request.Context(), owner, botID, skillID, service.BotSkillTestInput{
		Content: req.Content, Input: req.Input, EvalCases: req.EvalCases,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *BotHandler) setSkillEnabled(c *gin.Context, enabled bool) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	updated, err := svc.SetSkillEnabled(c.Request.Context(), owner, botID, skillID, enabled)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetResponse(updated))
}

// EnableSkill POST /api/bots/:id/skills/:skillId/enable
func (h *BotHandler) EnableSkill(c *gin.Context) { h.setSkillEnabled(c, true) }

// DisableSkill POST /api/bots/:id/skills/:skillId/disable
func (h *BotHandler) DisableSkill(c *gin.Context) { h.setSkillEnabled(c, false) }

// ListSkillVersions GET /api/bots/:id/skills/:skillId/versions
func (h *BotHandler) ListSkillVersions(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	versions, err := svc.ListSkillVersions(c.Request.Context(), owner, botID, skillID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	out := make([]BotAssetVersionResponse, 0, len(versions))
	for _, v := range versions {
		out = append(out, toBotAssetVersionResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

// RollbackSkill POST /api/bots/:id/skills/:skillId/rollback
func (h *BotHandler) RollbackSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	skillID, ok := parsePositiveIDParam(c, "skillId")
	if !ok {
		return
	}
	svc, ok := h.skillSvc(c)
	if !ok {
		return
	}
	var req rollbackBotAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.RollbackSkill(c.Request.Context(), owner, botID, skillID, req.Version, req.Summary)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotAssetModifyResponse(res))
}

type botSkillCallRequest struct {
	SkillKey   string         `json:"skill_key" binding:"required"`
	Input      map[string]any `json:"input"`
	SourceType string         `json:"source_type"`
	TriggerRef string         `json:"trigger_ref"`
	ProjectID  int64          `json:"project_id"`
	RunID      int64          `json:"run_id"`
	Actor      string         `json:"actor"`
}

// CallSkill POST /api/bots/:id/skill-call
func (h *BotHandler) CallSkill(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	svc, ok := h.policySvc(c)
	if !ok {
		return
	}
	var req botSkillCallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	res, err := svc.EvaluateSkillCall(c.Request.Context(), service.BotSkillCallRequest{
		Owner: owner, BotID: botID, ProjectID: req.ProjectID, SkillKey: req.SkillKey,
		Input: req.Input, SourceType: req.SourceType, TriggerRef: req.TriggerRef,
		RunID: req.RunID, Actor: req.Actor,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
