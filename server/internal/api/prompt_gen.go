package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

// PromptGenHandler handles AI prompt generation endpoints.
type PromptGenHandler struct {
	Svc *service.PromptGenService
}

// GeneratePrompt generates an agent role's system prompt.
func (h *PromptGenHandler) GeneratePrompt(c *gin.Context) {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Context     string `json:"context"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.Name == "" || req.Description == "" {
		BadRequest(c, "name and description are required")
		return
	}

	result, err := h.Svc.GeneratePrompt(c.Request.Context(), req.Name, req.Description, req.Context)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// OptimizePrompt improves an existing prompt based on feedback.
func (h *PromptGenHandler) OptimizePrompt(c *gin.Context) {
	var req struct {
		CurrentPrompt string `json:"current_prompt"`
		Feedback      string `json:"feedback"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	if req.CurrentPrompt == "" || req.Feedback == "" {
		BadRequest(c, "current_prompt and feedback are required")
		return
	}

	result, err := h.Svc.OptimizePrompt(c.Request.Context(), req.CurrentPrompt, req.Feedback)
	if err != nil {
		InternalError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
