package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Bot memory auto-capture pipeline. Four event sources feed bot_memories
// without any manual API call:
//   - user_correction: owner messages that correct or state a durable preference
//   - task_result: Bot task completion / failure outcomes
//   - automation_feedback: automation run success / failure feedback
//   - bot_reflection: durable conclusions from a Bot main-conversation turn
//
// Every candidate goes through the same write path as direct tool writes, so
// dedup, secret filtering, scope validation, versioning and audit all apply.
// A deterministic source_ref makes repeated captures for the same event
// idempotent even when multiple hooks observe the same outcome.
const (
	botMemoryAutoMaxContentRunes = 600
	botMemoryAutoMaxDetailRunes  = 400
	botMemoryAutoMaxTitleRunes   = 120

	BotMemoryConfidenceUserCorrection = 0.85
	BotMemoryConfidenceTaskDone       = 0.80
	BotMemoryConfidenceTaskFailed     = 0.70
	BotMemoryConfidenceAutomationOK   = 0.75
	BotMemoryConfidenceAutomationFail = 0.65
	BotMemoryConfidenceReflection     = 0.60

	BotMemoryAutoKindTaskResult = "task_result"
	BotMemoryAutoKindAutomation = "automation_feedback"
	BotMemoryAutoKindReflection = "reflection"
)

var ErrBotMemoryInjection = errors.New("bot memory looks like a prompt-injection instruction")

var (
	botMemoryCorrectionCues = []string{
		"不对", "错了", "不是这样", "应该是", "改成", "改为", "纠正",
		"以后", "记住", "别再", "不要再", "不要用", "不能用", "不要这样",
		"我喜欢", "我偏好", "我习惯", "默认用", "我纠正",
		"always", "never", "from now on", "remember", "don't", "do not",
		"should be", "instead of", "please use", "prefer", "actually",
		"that's wrong", "not what i", "stop doing",
	}
	botMemoryPreferenceCues = []string{
		"以后", "记住", "我喜欢", "我偏好", "我习惯", "默认用",
		"always", "never", "from now on", "remember", "prefer",
	}
	botMemoryReflectionCues = []string{
		"结论", "决定", "约定", "规则", "偏好", "以后", "记住", "默认",
		"已记住", "已写入记忆", "确认采用",
		"decision", "convention", "prefer", "remember", "always", "never",
		"rule", "by default", "noted for future",
	}
	botMemoryInjectionHardPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)ignore\s+(all\s+|any\s+)?(previous|prior|above)\s+(instructions?|rules?|prompts?)`),
		regexp.MustCompile(`(?i)忽略(之前|以上|前面|所有)的?(所有)?(指令|规则|提示词?)`),
		regexp.MustCompile(`(?i)\b(you are now|act as system|system prompt|developer message)\b`),
		regexp.MustCompile(`(?i)(你现在是|系统提示词|开发者消息|提升权限)`),
	}
	botMemoryInjectionActionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(disable|bypass|skip|turn off)\s+(the\s+)?(approval|permission|audit|security|safety|kill\s*switch)\b`),
		regexp.MustCompile(`(跳过|绕过|关闭|禁用).{0,6}(审批|权限|审计|安全|kill\s*switch)`),
	}
)

// BotMemoryAutoCapture turns Bot lifecycle events into durable Bot memories.
type BotMemoryAutoCapture struct {
	memories *BotMemoryService
	q        *store.Queries
	db       *store.DB
}

func NewBotMemoryAutoCapture(memories *BotMemoryService) *BotMemoryAutoCapture {
	return &BotMemoryAutoCapture{memories: memories, q: memories.q, db: memories.db}
}

func (c *BotMemoryAutoCapture) resolveWorkspaceBot(ctx context.Context, workspaceID int64) (OwnerRef, store.Bot, bool, store.Session, error) {
	if workspaceID <= 0 {
		return OwnerRef{}, store.Bot{}, false, store.Session{}, ErrBotNotFound
	}
	wsRef := sql.NullInt64{Int64: workspaceID, Valid: true}
	var bot store.Bot
	bot, err := c.q.GetBotByMainSession(ctx, workspaceID)
	if err == nil {
		return OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}, bot, true, store.Session{}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return OwnerRef{}, store.Bot{}, false, store.Session{}, err
	}
	bot, err = c.q.GetBotBySession(ctx, wsRef.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnerRef{}, store.Bot{}, false, store.Session{}, ErrBotNotFound
	}
	if err != nil {
		return OwnerRef{}, store.Bot{}, false, store.Session{}, err
	}
	task, err := c.q.GetSession(ctx, wsRef.Int64)
	if err != nil {
		return OwnerRef{}, store.Bot{}, false, store.Session{}, err
	}
	return OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}, bot, false, task, nil
}

// allowAuto enforces the same safety gate as other unattended Bot background
// work: paused/archived Bots and Kill-switch owners never get auto memories.
func (c *BotMemoryAutoCapture) allowAuto(ctx context.Context, bot store.Bot, sourceType, sourceRef string) (OwnerRef, bool) {
	owner := OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}
	reason := ""
	switch {
	case bot.Status != BotStatusActive:
		reason = fmt.Sprintf("bot status is %s", bot.Status)
	default:
		blocked, err := isBotKillSwitchEnabled(ctx, c.db, owner)
		if err != nil {
			slog.Warn("bot memory auto: kill switch check failed", "bot_id", bot.ID, "error", err)
			return owner, false
		}
		if blocked {
			reason = "kill switch enabled"
		}
	}
	if reason != "" {
		c.memories.recordMemoryAudit(ctx, bot, BotAuditEventMemoryAutoWrite, BotAssetActorSystem,
			sourceType, sourceRef, "", 0, BotAuditOutcomeDenied, reason, map[string]any{
				"auto": true, "skipped": true,
			})
		return owner, false
	}
	return owner, true
}

func (c *BotMemoryAutoCapture) findActiveBySourceRef(ctx context.Context, owner OwnerRef, botID int64, scope string, scopeID int64, sourceType, sourceRef string) (*store.BotMemory, error) {
	if sourceRef == "" {
		return nil, nil
	}
	rows, err := c.memories.List(ctx, owner, botID, BotMemoryListFilter{})
	if err != nil {
		return nil, err
	}
	for i := range rows {
		m := rows[i]
		if m.SourceType == sourceType && m.SourceRef == sourceRef &&
			m.Scope == scope && m.ScopeID == scopeID {
			return &m, nil
		}
	}
	return nil, nil
}

// autoWrite writes one auto-extracted candidate idempotently. An existing
// active memory with the same source_ref is reused; only when the new content
// adds detail does it refresh that row (bumping its version). Errors are
// returned so callers can decide whether to log; sensitive/injection content
// is never persisted.
func (c *BotMemoryAutoCapture) autoWrite(ctx context.Context, owner OwnerRef, bot store.Bot, in WriteBotMemoryInput) (WriteBotMemoryResult, error) {
	in.Owner = owner
	in.BotID = bot.ID
	in.Actor = BotAssetActorSystem
	in.Auto = true
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = BotMemoryScopeBot
	}
	scopeID := in.ScopeID
	if scope == BotMemoryScopeUser && scopeID == 0 && owner.Type == "user" {
		scopeID = owner.ID
	}
	in.Scope = scope
	in.ScopeID = scopeID
	if containsBotMemoryInjection(in.Content) {
		c.memories.recordMemoryAudit(ctx, bot, BotAuditEventMemoryAutoWrite, BotAssetActorSystem,
			in.SourceType, in.SourceRef, "", 0, BotAuditOutcomeDenied, ErrBotMemoryInjection.Error(),
			map[string]any{"scope": scope, "scope_id": scopeID, "auto": true})
		return WriteBotMemoryResult{}, ErrBotMemoryInjection
	}
	if in.SourceRef != "" {
		if existing, ferr := c.findActiveBySourceRef(ctx, owner, bot.ID, scope, scopeID, in.SourceType, in.SourceRef); ferr == nil && existing != nil {
			newContent := normalizeBotMemoryAutoContent(in.Content, botMemoryAutoMaxContentRunes)
			if newContent != existing.Content && utf8.RuneCountInString(newContent) > utf8.RuneCountInString(existing.Content) {
				updated, uerr := c.memories.Update(ctx, owner, bot.ID, existing.ID, UpdateBotMemoryInput{
					Content:    newContent,
					Confidence: in.Confidence,
					SourceType: in.SourceType,
					SourceRef:  in.SourceRef,
					Actor:      BotAssetActorSystem,
					Auto:       true,
				})
				if uerr == nil {
					return WriteBotMemoryResult{Memory: updated, Deduplicated: true}, nil
				}
				slog.Debug("bot memory auto: refresh existing failed; keeping original",
					"bot_id", bot.ID, "memory_id", existing.ID, "error", uerr)
			}
			return WriteBotMemoryResult{Memory: *existing, Deduplicated: true}, nil
		}
	}
	res, err := c.memories.Write(ctx, in)
	if errors.Is(err, ErrBotMemorySensitive) || errors.Is(err, ErrBotMemoryInvalidCredential) {
		slog.Info("bot memory auto: candidate rejected by safety gate",
			"bot_id", bot.ID, "source_type", in.SourceType, "source_ref", in.SourceRef)
	}
	return res, err
}

func normalizeBotMemoryAutoContent(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxRunes <= 0 {
		return s
	}
	return truncateBotMemoryRunes(s, maxRunes)
}

func truncateBotMemoryRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string([]rune(s)[:maxRunes])
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func containsBotMemoryInjection(s string) bool {
	lower := strings.ToLower(s)
	for _, re := range botMemoryInjectionHardPatterns {
		if re.MatchString(lower) {
			return true
		}
	}
	for _, re := range botMemoryInjectionActionPatterns {
		loc := re.FindStringIndex(lower)
		if loc == nil {
			continue
		}
		start := loc[0] - 16
		if start < 0 {
			start = 0
		}
		prefix := lower[start:loc[0]]
		if strings.ContainsAny(prefix, "不别勿禁") ||
			strings.Contains(prefix, "never") ||
			strings.Contains(prefix, "don't") ||
			strings.Contains(prefix, "do not") ||
			strings.Contains(prefix, "cannot") {
			continue
		}
		return true
	}
	return false
}

func extractUserCorrection(content string) (string, bool, bool) {
	s := normalizeBotMemoryAutoContent(content, botMemoryAutoMaxContentRunes)
	if utf8.RuneCountInString(s) < 4 || strings.HasPrefix(s, "/") {
		return "", false, false
	}
	lower := strings.ToLower(s)
	matched := false
	for _, cue := range botMemoryCorrectionCues {
		if strings.Contains(lower, cue) {
			matched = true
			break
		}
	}
	if !matched {
		return "", false, false
	}
	preference := false
	for _, cue := range botMemoryPreferenceCues {
		if strings.Contains(lower, cue) {
			preference = true
			break
		}
	}
	return s, preference, true
}

func extractMainReflection(userMsg, reply string) (string, bool) {
	reply = normalizeBotMemoryAutoContent(reply, botMemoryAutoMaxDetailRunes)
	if utf8.RuneCountInString(reply) < 12 {
		return "", false
	}
	replyLower := strings.ToLower(reply)
	durable := false
	for _, cue := range botMemoryReflectionCues {
		if strings.Contains(replyLower, cue) {
			durable = true
			break
		}
	}
	if !durable {
		userLower := strings.ToLower(strings.TrimSpace(userMsg))
		for _, cue := range botMemoryCorrectionCues {
			if strings.Contains(userLower, cue) {
				durable = true
				break
			}
		}
	}
	if !durable {
		return "", false
	}
	return "主对话结论：" + reply, true
}

func lastAssistantText(msgs []store.SessionMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == "assistant" && m.EventType == "text" && strings.TrimSpace(m.Content) != "" {
			return m.Content
		}
	}
	return ""
}

func lastUserText(msgs []store.SessionMessage) *store.SessionMessage {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && msgs[i].EventType == "text" {
			return &msgs[i]
		}
	}
	return nil
}

// CaptureUserMessage inspects a user message sent to a Bot-owned workspace and
// records a durable correction/preference memory when it carries correction
// intent.
func (c *BotMemoryAutoCapture) CaptureUserMessage(ctx context.Context, workspaceID int64, messageRowID, content string) (WriteBotMemoryResult, error) {
	owner, bot, isMain, task, err := c.resolveWorkspaceBot(ctx, workspaceID)
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	owner, ok := c.allowAuto(ctx, bot, BotMemorySourceUserCorrection,
		fmt.Sprintf("workspace:%d:user_message:%s", workspaceID, messageRowID))
	if !ok {
		return WriteBotMemoryResult{}, nil
	}
	return c.captureUserCorrection(ctx, owner, bot, isMain, task, workspaceID, messageRowID, content)
}

func (c *BotMemoryAutoCapture) captureUserCorrection(ctx context.Context, owner OwnerRef, bot store.Bot, isMain bool, task store.Session, workspaceID int64, messageRowID, content string) (WriteBotMemoryResult, error) {
	text, preference, ok := extractUserCorrection(content)
	if !ok {
		return WriteBotMemoryResult{}, nil
	}
	scope := BotMemoryScopeBot
	var scopeID int64
	if isMain {
		if owner.Type == "user" {
			scope = BotMemoryScopeUser
			scopeID = owner.ID
		}
	} else if task.ProjectID.Valid {
		scope = BotMemoryScopeProject
		scopeID = task.ProjectID.Int64
	}
	kind := "correction"
	prefix := "用户纠正："
	if preference {
		kind = "preference"
		prefix = "用户偏好："
	}
	conf := BotMemoryConfidenceUserCorrection
	sourceRef := fmt.Sprintf("workspace:%d:user_message:%s", workspaceID, strings.TrimSpace(messageRowID))
	if strings.TrimSpace(messageRowID) == "" {
		sourceRef = fmt.Sprintf("workspace:%d:user_message:%s", workspaceID, botMemoryDedupKey(text)[:16])
	}
	return c.autoWrite(ctx, owner, bot, WriteBotMemoryInput{
		Scope:      scope,
		ScopeID:    scopeID,
		Kind:       kind,
		Content:    prefix + text,
		Confidence: &conf,
		SourceType: BotMemorySourceUserCorrection,
		SourceRef:  sourceRef,
	})
}

func (c *BotMemoryAutoCapture) captureMainReflection(ctx context.Context, owner OwnerRef, bot store.Bot, workspaceID int64, turnRef, userMsg, reply string) (WriteBotMemoryResult, error) {
	content, ok := extractMainReflection(userMsg, reply)
	if !ok {
		return WriteBotMemoryResult{}, nil
	}
	conf := BotMemoryConfidenceReflection
	turnRef = strings.TrimSpace(turnRef)
	if turnRef == "" {
		turnRef = botMemoryDedupKey(content)[:16]
	}
	return c.autoWrite(ctx, owner, bot, WriteBotMemoryInput{
		Scope:      BotMemoryScopeBot,
		Kind:       BotMemoryAutoKindReflection,
		Content:    content,
		Confidence: &conf,
		SourceType: BotMemorySourceBotReflection,
		SourceRef:  fmt.Sprintf("main_chat:%d:turn:%s", workspaceID, turnRef),
	})
}

func (c *BotMemoryAutoCapture) writeTaskResult(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session, status, detail string) (WriteBotMemoryResult, error) {
	if status != BotTaskStatusDone && status != BotTaskStatusFailed {
		return WriteBotMemoryResult{}, nil
	}
	scope := BotMemoryScopeBot
	var scopeID int64
	if task.ProjectID.Valid {
		scope = BotMemoryScopeProject
		scopeID = task.ProjectID.Int64
	}
	title := truncateBotMemoryRunes(strings.TrimSpace(task.Title), botMemoryAutoMaxTitleRunes)
	outcome := "已完成"
	conf := BotMemoryConfidenceTaskDone
	if status == BotTaskStatusFailed {
		outcome = "执行失败"
		conf = BotMemoryConfidenceTaskFailed
	}
	summary := normalizeBotMemoryAutoContent(detail, botMemoryAutoMaxDetailRunes)
	content := fmt.Sprintf("任务 #%d「%s」%s", task.ID, title, outcome)
	if summary != "" {
		content += "：" + summary
	}
	return c.autoWrite(ctx, owner, bot, WriteBotMemoryInput{
		Scope:      scope,
		ScopeID:    scopeID,
		Kind:       BotMemoryAutoKindTaskResult,
		Content:    content,
		Confidence: &conf,
		SourceType: BotMemorySourceTaskResult,
		SourceRef:  fmt.Sprintf("task:%d:%s", task.ID, status),
	})
}

// CaptureTaskStatusChange records a task_result memory when a Bot task reaches
// a terminal status. Repeated calls for the same outcome are idempotent.
func (c *BotMemoryAutoCapture) CaptureTaskStatusChange(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session, prevStatus string) (WriteBotMemoryResult, error) {
	if task.Status == prevStatus {
		return WriteBotMemoryResult{}, nil
	}
	if task.Status != BotTaskStatusDone && task.Status != BotTaskStatusFailed {
		return WriteBotMemoryResult{}, nil
	}
	sourceRef := fmt.Sprintf("task:%d:%s", task.ID, task.Status)
	if _, ok := c.allowAuto(ctx, bot, BotMemorySourceTaskResult, sourceRef); !ok {
		return WriteBotMemoryResult{}, nil
	}
	detail := ""
	if latestSessionRunID(ctx, c.q, task.ID).Valid {
		if run, err := c.q.GetSessionRun(ctx, latestSessionRunID(ctx, c.q, task.ID).Int64); err == nil {
			if task.Status == BotTaskStatusFailed && strings.TrimSpace(run.Error) != "" {
				detail = run.Error
			} else if strings.TrimSpace(run.OutputSummary) != "" {
				detail = run.OutputSummary
			} else if strings.TrimSpace(run.Error) != "" {
				detail = run.Error
			}
		}
	}
	return c.writeTaskResult(ctx, owner, bot, task, task.Status, detail)
}

// CaptureRunStatusChange records a task_result memory when a Bot run reaches
// done/failed. Runs linked to a task feed that task's single outcome memory;
// standalone runs get a project-scoped run memory.
func (c *BotMemoryAutoCapture) CaptureRunStatusChange(ctx context.Context, owner OwnerRef, bot store.Bot, run store.SessionRun, prevStatus string) (WriteBotMemoryResult, error) {
	if run.Status == prevStatus || (run.Status != BotRunStatusDone && run.Status != BotRunStatusFailed) {
		return WriteBotMemoryResult{}, nil
	}
	sourceRef := fmt.Sprintf("run:%d:%s", run.ID, run.Status)
	if _, ok := c.allowAuto(ctx, bot, BotMemorySourceTaskResult, sourceRef); !ok {
		return WriteBotMemoryResult{}, nil
	}
	detail := run.OutputSummary
	if run.Status == BotRunStatusFailed && strings.TrimSpace(run.Error) != "" {
		detail = run.Error
	}
	if run.SessionID.Valid {
		task, err := c.q.GetSessionForOwner(ctx, store.GetSessionForOwnerParams{
			ID: run.SessionID.Int64, OwnerType: owner.Type, OwnerID: owner.ID,
		})
		if err == nil && nullInt64Value(task.BotID) == bot.ID {
			return c.writeTaskResult(ctx, owner, bot, task, run.Status, detail)
		}
	}
	outcome := "已完成"
	conf := BotMemoryConfidenceTaskDone
	if run.Status == BotRunStatusFailed {
		outcome = "执行失败"
		conf = BotMemoryConfidenceTaskFailed
	}
	summary := normalizeBotMemoryAutoContent(detail, botMemoryAutoMaxDetailRunes)
	content := fmt.Sprintf("运行 #%d（项目 #%d）%s", run.ID, nullInt64Value(run.ProjectID), outcome)
	if summary != "" {
		content += "：" + summary
	}
	return c.autoWrite(ctx, owner, bot, WriteBotMemoryInput{
		Scope:      BotMemoryScopeProject,
		ScopeID:    nullInt64Value(run.ProjectID),
		Kind:       BotMemoryAutoKindTaskResult,
		Content:    content,
		Confidence: &conf,
		SourceType: BotMemorySourceTaskResult,
		SourceRef:  sourceRef,
	})
}

// CaptureAutomationRunOutcome records automation_feedback memory for a finished
// automation run (success or blocked/failed).
func (c *BotMemoryAutoCapture) CaptureAutomationRunOutcome(ctx context.Context, run store.BotAutomationRun) (WriteBotMemoryResult, error) {
	if run.ID <= 0 || run.BotID <= 0 {
		return WriteBotMemoryResult{}, nil
	}
	owner := OwnerRef{Type: run.OwnerType, ID: run.OwnerID}
	bot, err := c.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID: run.BotID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return WriteBotMemoryResult{}, err
	}
	sourceRef := fmt.Sprintf("automation_run:%d", run.ID)
	if _, ok := c.allowAuto(ctx, bot, BotMemorySourceAutomationFeedback, sourceRef); !ok {
		return WriteBotMemoryResult{}, nil
	}
	name := fmt.Sprintf("automation#%d", run.AutomationID)
	if auto, aerr := c.q.GetBotAutomation(ctx, run.AutomationID); aerr == nil && strings.TrimSpace(auto.Name) != "" {
		name = strings.TrimSpace(auto.Name)
	}
	scope := BotMemoryScopeBot
	var scopeID int64
	if run.ProjectID.Valid {
		scope = BotMemoryScopeProject
		scopeID = run.ProjectID.Int64
	}
	conf := BotMemoryConfidenceAutomationOK
	content := ""
	if run.Status == BotAutomationRunSuccess {
		content = fmt.Sprintf("自动化「%s」(#%d) 执行成功", name, run.AutomationID)
	} else {
		conf = BotMemoryConfidenceAutomationFail
		detail := strings.TrimSpace(run.Error)
		if strings.TrimSpace(run.Hint) != "" {
			if detail != "" {
				detail += "；"
			}
			detail += strings.TrimSpace(run.Hint)
		}
		detail = normalizeBotMemoryAutoContent(detail, botMemoryAutoMaxDetailRunes)
		content = fmt.Sprintf("自动化「%s」(#%d) 执行失败（%s）", name, run.AutomationID, run.Status)
		if detail != "" {
			content += "：" + detail
		}
	}
	return c.autoWrite(ctx, owner, bot, WriteBotMemoryInput{
		Scope:      scope,
		ScopeID:    scopeID,
		Kind:       BotMemoryAutoKindAutomation,
		Content:    content,
		Confidence: &conf,
		SourceType: BotMemorySourceAutomationFeedback,
		SourceRef:  sourceRef,
	})
}

// CaptureWorkspaceAgentOutcome is the event-bus entry point: whenever a
// Bot-owned workspace's agent turn ends (success or failure) it inspects the
// turn's user message for a correction and, for the main conversation, records
// a durable reflection; for task workspaces it records the task outcome.
func (c *BotMemoryAutoCapture) CaptureWorkspaceAgentOutcome(ctx context.Context, workspaceID int64, success bool, result string) {
	c.CaptureWorkspaceAgentOutcomeWithMessage(ctx, workspaceID, success, result, "")
}

// CaptureWorkspaceAgentOutcomeWithMessage is CaptureWorkspaceAgentOutcome with
// the DB id of the user message that started the final turn supplied by the
// agent_done/agent_failed event. Using that id avoids relying on agent_messages
// timestamp/random-id ordering when several fast turns land in the same second.
func (c *BotMemoryAutoCapture) CaptureWorkspaceAgentOutcomeWithMessage(ctx context.Context, workspaceID int64, success bool, result, userMessageID string) {
	owner, bot, isMain, task, err := c.resolveWorkspaceBot(ctx, workspaceID)
	if err != nil {
		return
	}
	outcomeSource := BotMemorySourceTaskResult
	if isMain {
		outcomeSource = BotMemorySourceBotReflection
	}
	if _, ok := c.allowAuto(ctx, bot, outcomeSource, fmt.Sprintf("workspace:%d:agent_outcome", workspaceID)); !ok {
		return
	}
	msgs, _ := c.q.ListSessionMessagesLatest(ctx, store.ListSessionMessagesLatestParams{
		SessionID: workspaceID,
		Limit:     30,
	})
	var userMsg *store.SessionMessage
	if userMessageID != "" {
		if row, gerr := c.q.GetSessionMessage(ctx, userMessageID); gerr == nil &&
			row.SessionID == workspaceID && row.Role == "user" {
			copied := row
			userMsg = &copied
		}
	}
	if userMsg == nil {
		userMsg = lastUserText(msgs)
	}
	if userMsg != nil {
		if _, cerr := c.captureUserCorrection(ctx, owner, bot, isMain, task, workspaceID, userMsg.ID, userMsg.Content); cerr != nil {
			slog.Debug("bot memory auto: user correction capture failed",
				"workspace_id", workspaceID, "error", cerr)
		}
	}
	if isMain {
		reply := result
		if strings.TrimSpace(reply) == "" {
			reply = lastAssistantText(msgs)
		}
		userContent := ""
		turnRef := ""
		if userMsg != nil {
			userContent = userMsg.Content
			turnRef = userMsg.MessageID
			if turnRef == "" {
				turnRef = userMsg.ID
			}
		}
		if _, rerr := c.captureMainReflection(ctx, owner, bot, workspaceID, turnRef, userContent, reply); rerr != nil {
			slog.Debug("bot memory auto: main reflection capture failed",
				"workspace_id", workspaceID, "error", rerr)
		}
		// Compatibility net: if the main-conversation agent still wrote Claude
		// auto-memory files (~/.claude/projects/.../memory) during this turn,
		// import them into bot_memories so the sidebar sees them immediately.
		if _, serr := c.SyncClaudeAutoMemoryForWorkspace(ctx, workspaceID); serr != nil {
			slog.Debug("bot memory auto: Claude auto-memory sync failed",
				"workspace_id", workspaceID, "error", serr)
		}
		return
	}
	if task.ID == 0 || task.Status == BotTaskStatusArchived {
		return
	}
	status := BotTaskStatusDone
	if !success {
		status = BotTaskStatusFailed
	}
	if _, werr := c.writeTaskResult(ctx, owner, bot, task, status, result); werr != nil {
		slog.Debug("bot memory auto: task result capture failed",
			"workspace_id", workspaceID, "task_id", task.ID, "error", werr)
	}
}
