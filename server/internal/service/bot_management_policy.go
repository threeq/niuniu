package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotApprovalKindManagement = "bot_management_approval"

	BotAuditEventManagementAction          = "management_action"
	BotAuditEventManagementDenied          = "management_denied"
	BotAuditEventManagementApprovalRequest = "management_approval_requested"

	BotManagementCategoryAutomation = "automation"
	BotManagementCategorySkill      = "skill"
	BotManagementCategoryConnector  = "connector"
	BotManagementCategoryMemory     = "memory"
)

var (
	ErrBotManagementMainChatOnly    = errors.New("bot management actions are only allowed from the main conversation")
	ErrBotManagementUntrustedDenied = errors.New("untrusted external content cannot perform management actions without owner approval")
	ErrBotManagementApprovalDenied  = errors.New("management action approval denied")
)

// BotManagementMeta carries the server-verified actor/source for management
// service audit records. Empty fields fall back to the owner-edit defaults so
// existing owner-facing API callers keep their behaviour.
type BotManagementMeta struct {
	Actor      string
	SourceType string
	SourceRef  string
}

func (m BotManagementMeta) actor(fallback string) string {
	if a := strings.TrimSpace(m.Actor); a != "" {
		return a
	}
	return fallback
}

func (m BotManagementMeta) sourceType(fallback string) string {
	if s := strings.TrimSpace(m.SourceType); s != "" {
		return s
	}
	return fallback
}

func (m BotManagementMeta) sourceRef(fallback string) string {
	if s := strings.TrimSpace(m.SourceRef); s != "" {
		return s
	}
	return fallback
}

// BotManagementActionRequest describes a Bot management operation requested
// through the MCP workspace bridge (automation / skill / connector / memory).
type BotManagementActionRequest struct {
	WorkspaceID       int64
	Category          string
	Target            string
	Operation         string
	ReadOnly          bool
	SourceType        string
	TriggerRef        string
	ApprovalRequestID int64
}

// BotManagementActionDecision is the server-side policy decision for one
// management action. The Bot and Owner are always derived from the
// authenticated workspace, never from the request.
type BotManagementActionDecision struct {
	Status            string        `json:"status"`
	Allowed           bool          `json:"allowed"`
	RequiresApproval  bool          `json:"requires_approval"`
	ApprovalRequestID int64         `json:"approval_request_id,omitempty"`
	Reason            string        `json:"reason,omitempty"`
	UntrustedData     bool          `json:"untrusted_data"`
	SourceType        string        `json:"source_type"`
	AuditEventID      int64         `json:"audit_event_id"`
	Owner             OwnerRef      `json:"-"`
	Bot               store.Bot     `json:"-"`
	Workspace         store.Session `json:"-"`
	IsMain            bool          `json:"-"`
}

// deriveManagementSource classifies the origin of a management action using
// server-side state only. External content delivered into a workspace is
// treated as untrusted even if the caller omits or fabricates source_type.
func (s *BotPolicyService) deriveManagementSource(workspaceID int64, explicit string, isMain bool) (string, bool) {
	explicit = strings.TrimSpace(explicit)
	if tracked, ok := WorkspaceInputSource(workspaceID); ok {
		untrusted := botPolicySourceUntrusted(tracked)
		if explicit != "" && botPolicySourceUntrusted(explicit) {
			untrusted = true
		}
		return tracked, untrusted
	}
	if explicit != "" {
		return explicit, botPolicySourceUntrusted(explicit)
	}
	if isMain {
		return "mcp_workspace", false
	}
	return "mcp_workspace_untrusted", true
}

// AuthorizeManagementAction enforces the Bot policy gate for management
// operations performed from the main conversation: main-workspace-only,
// Bot-active and kill-switch checks, server-side source classification, and
// owner approval for mutations triggered by untrusted external content.
func (s *BotPolicyService) AuthorizeManagementAction(ctx context.Context, req BotManagementActionRequest) (BotManagementActionDecision, error) {
	decision := BotManagementActionDecision{Status: BotPolicyStatusDenied}
	if req.WorkspaceID <= 0 || strings.TrimSpace(req.Category) == "" || strings.TrimSpace(req.Operation) == "" {
		return decision, ErrBotPolicyInvalidRequest
	}
	ws, err := s.q.GetSession(ctx, req.WorkspaceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return decision, ErrBotPolicyInvalidRequest
		}
		return decision, err
	}
	wsRef := sql.NullInt64{Int64: req.WorkspaceID, Valid: true}
	var bot store.Bot
	isMain := false
	bot, err = s.q.GetBotByMainSession(ctx, req.WorkspaceID)
	if err == nil {
		isMain = true
	} else if errors.Is(err, sql.ErrNoRows) {
		taskBot, taskErr := s.q.GetBotBySession(ctx, wsRef.Int64)
		if taskErr != nil {
			if errors.Is(taskErr, sql.ErrNoRows) {
				return decision, ErrBotNotFound
			}
			return decision, taskErr
		}
		bot = taskBot
	} else {
		return decision, err
	}
	if bot.OwnerType != ws.OwnerType || bot.OwnerID != ws.OwnerID {
		return decision, ErrBotPolicyInvalidRequest
	}
	owner := OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}
	decision.Owner = owner
	decision.Bot = bot
	decision.Workspace = ws
	decision.IsMain = isMain

	sourceType, untrusted := s.deriveManagementSource(req.WorkspaceID, req.SourceType, isMain)
	decision.SourceType = sourceType
	decision.UntrustedData = untrusted
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = req.Category
	}
	triggerRef := strings.TrimSpace(req.TriggerRef)
	if triggerRef == "" {
		triggerRef = fmt.Sprintf("workspace:%d", req.WorkspaceID)
	}
	deny := func(eventType string, e error) (BotManagementActionDecision, error) {
		ev, _ := s.audit(ctx, bot, eventType, BotAssetActorBot, sourceType, triggerRef, target,
			BotAuditOutcomeDenied, e.Error(), map[string]any{
				"category": req.Category, "operation": req.Operation, "target": target,
				"untrusted_data": untrusted, "main_workspace": isMain,
			})
		decision.Reason = e.Error()
		decision.AuditEventID = ev.ID
		return decision, e
	}
	if !isMain {
		return deny(BotAuditEventManagementDenied, ErrBotManagementMainChatOnly)
	}
	if bot.Status != BotStatusActive {
		return deny(BotAuditEventManagementDenied, ErrBotPolicyBotInactive)
	}
	if enabled, kerr := isBotKillSwitchEnabled(ctx, s.db, owner); kerr != nil {
		return deny(BotAuditEventManagementDenied, kerr)
	} else if enabled {
		return deny(BotAuditEventManagementDenied, ErrBotKillSwitchEnabled)
	}
	if untrusted && !req.ReadOnly {
		spec := botApprovalSpec{
			Kind: BotApprovalKindManagement, Bot: bot,
			Target:            req.Category + ":" + target,
			Operation:         req.Operation,
			ActionType:        "management:" + req.Category,
			ApprovalRequestID: req.ApprovalRequestID,
			TriggerRef:        triggerRef,
			SourceType:        sourceType,
			SubjectLabel:      fmt.Sprintf("管理操作 %s %s", req.Category, req.Operation),
		}
		status, reqID, aerr := s.resolveBotApproval(ctx, spec)
		if aerr != nil {
			ev, _ := s.audit(ctx, bot, BotAuditEventApprovalBypass, BotAssetActorBot, sourceType, triggerRef, target,
				BotAuditOutcomeDenied, aerr.Error(), map[string]any{
					"category": req.Category, "operation": req.Operation, "target": target,
					"approval_request_id": req.ApprovalRequestID, "untrusted_data": true,
				})
			decision.Reason = aerr.Error()
			decision.AuditEventID = ev.ID
			return decision, aerr
		}
		switch status {
		case "pending":
			decision.Status = BotPolicyStatusPendingApproval
			decision.RequiresApproval = true
			decision.ApprovalRequestID = reqID
			decision.Reason = "external content triggered a management action; owner approval required"
			ev, _ := s.audit(ctx, bot, BotAuditEventManagementApprovalRequest, BotAssetActorBot, sourceType, triggerRef, target,
				BotAuditOutcomePending, decision.Reason, map[string]any{
					"category": req.Category, "operation": req.Operation, "target": target,
					"approval_request_id": reqID, "untrusted_data": true,
				})
			decision.AuditEventID = ev.ID
			return decision, nil
		case "denied":
			ev, _ := s.audit(ctx, bot, BotAuditEventApprovalBypass, BotAssetActorBot, sourceType, triggerRef, target,
				BotAuditOutcomeDenied, ErrBotManagementApprovalDenied.Error(), map[string]any{
					"category": req.Category, "operation": req.Operation, "target": target,
					"approval_request_id": reqID, "untrusted_data": true,
				})
			decision.Reason = ErrBotManagementApprovalDenied.Error()
			decision.AuditEventID = ev.ID
			return decision, ErrBotManagementApprovalDenied
		case "approved":
			if s.botApprovalConsumed(ctx, bot, reqID) {
				return deny(BotAuditEventManagementDenied, fmt.Errorf("%w: approval already used", ErrBotPolicyApprovalInvalid))
			}
			decision.ApprovalRequestID = reqID
		}
	}
	ev, err := s.audit(ctx, bot, BotAuditEventManagementAction, BotAssetActorBot, sourceType, triggerRef, target,
		BotAuditOutcomeAllowed, "", map[string]any{
			"category": req.Category, "operation": req.Operation, "target": target,
			"untrusted_data": untrusted, "read_only": req.ReadOnly,
			"approval_request_id": decision.ApprovalRequestID,
		})
	if err != nil {
		return decision, err
	}
	decision.Status = BotPolicyStatusAllowed
	decision.Allowed = true
	decision.AuditEventID = ev.ID
	return decision, nil
}
