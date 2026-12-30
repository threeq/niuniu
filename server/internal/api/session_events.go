package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// BotTaskMessageSummary is the compact latest-progress summary embedded in
// BotTaskResponse.
type BotTaskMessageSummary struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	SenderRole string    `json:"sender_role"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"created_at"`
}

// BotTaskMessageResponse is the API representation of one task-channel message.
type BotTaskMessageResponse struct {
	ID              int64           `json:"id"`
	BotID           int64           `json:"bot_id"`
	OwnerType       string          `json:"owner_type"`
	OwnerID         int64           `json:"owner_id"`
	TaskID          int64           `json:"session_id"`
	TaskRunID       *int64          `json:"run_id"`
	Kind            string          `json:"kind"`
	SenderRole      string          `json:"sender_role"`
	Content         string          `json:"content"`
	Payload         json.RawMessage `json:"payload"`
	MessageID       *string         `json:"message_id"`
	ThreadID        *string         `json:"thread_id"`
	ParentMessageID *string         `json:"parent_message_id"`
	IdempotencyKey  string          `json:"idempotency_key"`
	DeliveredAt     *time.Time      `json:"delivered_at"`
	ReadAt          *time.Time      `json:"read_at"`
	CreatedAt       time.Time       `json:"created_at"`
}

func toBotTaskMessageResponse(m store.SessionEvent) BotTaskMessageResponse {
	return BotTaskMessageResponse{
		ID:              m.ID,
		BotID:           nullInt64Int(m.BotID),
		OwnerType:       m.OwnerType,
		OwnerID:         m.OwnerID,
		TaskID:          m.SessionID,
		TaskRunID:       nullableInt64(m.RunID),
		Kind:            m.Kind,
		SenderRole:      m.SenderRole,
		Content:         m.Content,
		Payload:         rawJSONOrEmpty(m.Payload),
		MessageID:       nullableString(m.MessageID),
		ThreadID:        nullableString(m.ThreadID),
		ParentMessageID: nullableString(m.ParentMessageID),
		IdempotencyKey:  m.IdempotencyKey,
		DeliveredAt:     nullableTime(m.DeliveredAt),
		ReadAt:          nullableTime(m.ReadAt),
		CreatedAt:       m.CreatedAt,
	}
}

func nullableString(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	v := n.String
	return &v
}

func toBotTaskMessageResponses(msgs []store.SessionEvent) []BotTaskMessageResponse {
	out := make([]BotTaskMessageResponse, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, toBotTaskMessageResponse(m))
	}
	return out
}

func parseSinceIDQuery(c *gin.Context) (int64, bool) {
	raw := strings.TrimSpace(c.Query("since_id"))
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		BadRequest(c, "invalid since_id")
		return 0, false
	}
	return id, true
}

type postTaskMessageRequest struct {
	Kind           string          `json:"kind"`
	Text           string          `json:"text"`
	Content        string          `json:"content"`
	Message        string          `json:"message"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotency_key"`
}

func (r postTaskMessageRequest) content() string {
	if v := strings.TrimSpace(r.Text); v != "" {
		return v
	}
	if v := strings.TrimSpace(r.Content); v != "" {
		return v
	}
	return r.Message
}

// ListTaskMessages GET /api/bots/:id/sessions/:sessionId/messages
func (h *BotHandler) ListTaskMessages(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, false)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	sinceID, ok := parseSinceIDQuery(c)
	if !ok {
		return
	}
	msgs, err := h.svc.ListTaskMessages(c.Request.Context(), owner, botID, taskID, sinceID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotTaskMessageResponses(msgs))
}

// PostTaskMessage POST /api/bots/:id/sessions/:sessionId/messages
func (h *BotHandler) PostTaskMessage(c *gin.Context) {
	owner, _, ok := h.resolveOwner(c, true)
	if !ok {
		return
	}
	botID, ok := parseBotIDParam(c, "id")
	if !ok {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	var req postTaskMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	msg, err := h.svc.SendTaskMessageFromMain(c.Request.Context(), owner, botID, taskID, service.BotTaskMainMessageInput{
		Kind:           req.Kind,
		Text:           req.content(),
		Payload:        req.Payload,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotTaskMessageResponse(msg))
}

// MCPBotTaskMessages GET /mcp/sessions/:id/bot/tasks/:taskId/messages
func (h *BotHandler) MCPBotTaskMessages(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	sinceID, ok := parseSinceIDQuery(c)
	if !ok {
		return
	}
	msgs, err := h.svc.ListTaskMessagesFromWorkspace(c.Request.Context(), wsID, taskID, sinceID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, toBotTaskMessageResponses(msgs))
}

// MCPBotTaskSendMessage POST /mcp/sessions/:id/bot/tasks/:taskId/messages
// Main-conversation side only: appends an instruction or answer and delivers
// it to the task workspace.
func (h *BotHandler) MCPBotTaskSendMessage(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	taskID, ok := parseBotIDParam(c, "sessionId")
	if !ok {
		return
	}
	owner, bot, ws, err := h.svc.ResolveBotForWorkspace(c.Request.Context(), wsID)
	if err != nil {
		writeBotError(c, err)
		return
	}
	if !bot.MainSessionID.Valid || bot.MainSessionID.Int64 != ws.ID {
		writeBotError(c, service.ErrBotTaskMainChatOnly)
		return
	}
	var req postTaskMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	msg, err := h.svc.SendTaskMessageFromMain(c.Request.Context(), owner, bot.ID, taskID, service.BotTaskMainMessageInput{
		Kind:           req.Kind,
		Text:           req.content(),
		Payload:        req.Payload,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotTaskMessageResponse(msg))
}

type mcpTaskProgressRequest struct {
	TaskID         *int64          `json:"session_id"`
	Text           string          `json:"text"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// MCPBotTaskProgress POST /mcp/sessions/:id/bot/task/progress
// Task-workspace side only: records progress and delivers it to the main
// conversation workspace (never directly to IM).
func (h *BotHandler) MCPBotTaskProgress(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpTaskProgressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	msg, err := h.svc.PostTaskProgress(c.Request.Context(), wsID, service.BotTaskProgressInput{
		TaskID:         req.TaskID,
		Text:           req.Text,
		Payload:        req.Payload,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotTaskMessageResponse(msg))
}

type mcpTaskQuestionRequest struct {
	TaskID         *int64          `json:"session_id"`
	Question       string          `json:"question"`
	Text           string          `json:"text"`
	Options        []string        `json:"options"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// MCPBotTaskAskMain POST /mcp/sessions/:id/bot/task/question
func (h *BotHandler) MCPBotTaskAskMain(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpTaskQuestionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	question := strings.TrimSpace(req.Question)
	if question == "" {
		question = strings.TrimSpace(req.Text)
	}
	msg, err := h.svc.AskMainFromTask(c.Request.Context(), wsID, service.BotTaskQuestionInput{
		TaskID:         req.TaskID,
		Question:       question,
		Options:        req.Options,
		Payload:        req.Payload,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotTaskMessageResponse(msg))
}

type mcpTaskResultRequest struct {
	TaskID         *int64          `json:"session_id"`
	Summary        string          `json:"summary"`
	Status         string          `json:"status"`
	Artifacts      []string        `json:"artifacts"`
	ChangedFiles   []string        `json:"changed_files"`
	TestEvidence   []string        `json:"test_evidence"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// MCPBotTaskReportResult POST /mcp/sessions/:id/bot/task/result
func (h *BotHandler) MCPBotTaskReportResult(c *gin.Context) {
	wsID, ok := parsePositiveIDParam(c, "id")
	if !ok {
		return
	}
	if !mcpWorkspaceMatchesToken(c, wsID) {
		return
	}
	var req mcpTaskResultRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}
	msg, err := h.svc.ReportTaskResult(c.Request.Context(), wsID, service.BotTaskResultInput{
		TaskID:         req.TaskID,
		Summary:        req.Summary,
		Status:         req.Status,
		Artifacts:      req.Artifacts,
		ChangedFiles:   req.ChangedFiles,
		TestEvidence:   req.TestEvidence,
		Payload:        req.Payload,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toBotTaskMessageResponse(msg))
}
