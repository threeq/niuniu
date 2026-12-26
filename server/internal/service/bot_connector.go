package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotConnectorKindIntegration     = "integration"
	BotConnectorKindMCP             = "mcp"
	BotConnectorKindCredentialProxy = "credential_proxy"

	BotConnectorApprovalSensitive = "sensitive"
	BotConnectorApprovalAlways    = "always"

	BotConnectorMaxOperations = 50
	BotConnectorMaxOpLen      = 200
	BotConnectorMaxMetadata   = 4 * 1024
)

const (
	BotAuditEventConnectorCreate          = "connector_create"
	BotAuditEventConnectorUpdate          = "connector_update"
	BotAuditEventConnectorDelete          = "connector_delete"
	BotAuditEventConnectorEnable          = "connector_enable"
	BotAuditEventConnectorDisable         = "connector_disable"
	BotAuditEventConnectorCallDenied      = "connector_call_denied"
	BotAuditEventConnectorCall            = "connector_call"
	BotAuditEventConnectorApprovalRequest = "connector_approval_requested"
	BotAuditEventConnectorApprovalDecided = "connector_approval_decided"
	BotAuditEventToolCall                 = "tool_call"
	BotAuditEventToolCallDenied           = "tool_call_denied"
)

var (
	ErrBotConnectorNotFound           = errors.New("bot connector not found")
	ErrBotConnectorDuplicate          = errors.New("bot connector key already exists")
	ErrBotConnectorInvalidKind        = errors.New("invalid bot connector kind")
	ErrBotConnectorInvalidKey         = errors.New("invalid bot connector key")
	ErrBotConnectorInvalidTarget      = errors.New("invalid bot connector target")
	ErrBotConnectorTargetNotFound     = errors.New("bot connector target not found")
	ErrBotConnectorTargetDisabled     = errors.New("bot connector target is disabled")
	ErrBotConnectorInvalidCredRef     = errors.New("invalid bot connector credential reference")
	ErrBotConnectorCredentialNotFound = errors.New("bot connector credential reference not found")
	ErrBotConnectorCredentialDenied   = errors.New("bot connector credential reference belongs to another owner")
	ErrBotConnectorCredentialMismatch = errors.New("bot connector credential reference does not match the target")
	ErrBotConnectorInvalidOperations  = errors.New("bot connector must grant at least one explicit operation")
	ErrBotConnectorInvalidOperation   = errors.New("invalid bot connector operation")
	ErrBotConnectorInvalidApproval    = errors.New("invalid bot connector approval mode")
	ErrBotConnectorInvalidMetadata    = errors.New("invalid bot connector metadata")
	ErrBotConnectorSensitiveMetadata  = errors.New("bot connector metadata must not contain secret values")
	ErrBotConnectorDisabled           = errors.New("bot connector is disabled")
	ErrBotConnectorNotGranted         = errors.New("connector is not granted to this bot")
	ErrBotConnectorOperationDenied    = errors.New("connector operation is not granted to this bot")
	ErrBotConnectorUntrustedDenied    = errors.New("untrusted external content cannot trigger this connector operation")
	ErrBotConnectorApprovalDenied     = errors.New("connector approval request was denied or invalid")
	ErrBotConnectorApprovalRequired   = errors.New("connector approval is required")
	ErrBotConnectorInvokeUnavailable  = errors.New("bot connector invoker is unavailable")
)

var (
	botConnectorTargetRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/{}-]{0,255}$`)
	botConnectorCredentialRefPat = regexp.MustCompile(`^(?:credential|external_credential|credential_ref|credential_proxy|provider_credential|vault|secret_ref|alias|env):[A-Za-z0-9._:/@-]{1,200}$`)
	botConnectorOperationPattern = regexp.MustCompile(`^[A-Za-z0-9_./:{}*?=&+ -]{1,200}$`)
	botConnectorNumericalRefPat  = regexp.MustCompile(`^(?:credential|external_credential|credential_ref):([0-9]{1,18})$`)
)

func IsValidBotConnectorKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case BotConnectorKindIntegration, BotConnectorKindMCP, BotConnectorKindCredentialProxy:
		return true
	}
	return false
}

func IsValidBotConnectorApprovalMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case BotConnectorApprovalSensitive, BotConnectorApprovalAlways:
		return true
	}
	return false
}

// NormalizeBotConnectorOperations validates and canonicalizes the explicit
// least-privilege operation allowlist. Empty lists and catch-all wildcards are
// rejected: a connector must be granted specific operations.
func NormalizeBotConnectorOperations(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, ErrBotConnectorInvalidOperations
	}
	if len(items) > BotConnectorMaxOperations {
		return nil, ErrBotConnectorInvalidOperations
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		op := strings.TrimSpace(raw)
		if op == "" || len(op) > BotConnectorMaxOpLen {
			return nil, ErrBotConnectorInvalidOperation
		}
		lower := strings.ToLower(op)
		if lower == "*" || lower == "all" || lower == "any" || lower == "connector:*" {
			return nil, ErrBotConnectorInvalidOperation
		}
		if !botConnectorOperationPattern.MatchString(op) {
			return nil, ErrBotConnectorInvalidOperation
		}
		if containsSensitiveMemoryValue(op) {
			return nil, ErrBotConnectorInvalidOperation
		}
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, op)
	}
	if len(out) == 0 {
		return nil, ErrBotConnectorInvalidOperations
	}
	return out, nil
}

// DecodeBotConnectorOperations returns the stored operation allowlist. A
// malformed stored value yields an empty slice (fail closed).
func DecodeBotConnectorOperations(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var ops []string
	if err := json.Unmarshal([]byte(trimmed), &ops); err != nil {
		return []string{}
	}
	if ops == nil {
		return []string{}
	}
	out := make([]string, 0, len(ops))
	for _, op := range ops {
		if s := strings.TrimSpace(op); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// BotConnectorOperationAllowed matches an operation against the binding's
// explicit operation grant. A trailing '*' acts as a prefix match only; bare
// wildcards are rejected at write time.
func BotConnectorOperationAllowed(allowed []string, operation string) bool {
	op := strings.ToLower(strings.TrimSpace(operation))
	if op == "" {
		return false
	}
	for _, raw := range allowed {
		pattern := strings.ToLower(strings.TrimSpace(raw))
		if pattern == "" {
			continue
		}
		if pattern == op {
			return true
		}
		if strings.HasSuffix(pattern, "*") {
			prefix := strings.TrimSuffix(pattern, "*")
			if prefix != "" && strings.HasPrefix(op, prefix) {
				return true
			}
		}
	}
	return false
}

func validateBotConnectorMetadata(meta map[string]any) (string, error) {
	if len(meta) == 0 {
		return "{}", nil
	}
	if containsBotConnectorSensitiveKey(meta) {
		return "", ErrBotConnectorSensitiveMetadata
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return "", ErrBotConnectorInvalidMetadata
	}
	if len(b) > BotConnectorMaxMetadata {
		return "", ErrBotConnectorInvalidMetadata
	}
	if containsSensitiveMemoryValue(string(b)) {
		return "", ErrBotConnectorSensitiveMetadata
	}
	return string(b), nil
}

func containsBotConnectorSensitiveKey(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if isSensitiveSettingKey(k) || containsBotConnectorSensitiveKey(child) {
				return true
			}
		}
	case []any:
		for _, child := range t {
			if containsBotConnectorSensitiveKey(child) {
				return true
			}
		}
	}
	return false
}

// validateBotConnectorTarget checks the kind-specific target reference and
// returns its canonical form. Integration targets must name an existing,
// enabled provider; credential_proxy targets must carry a credential reference.
func (s *BotConnectorService) validateBotConnectorTarget(ctx context.Context, owner OwnerRef, kind, target, credentialRef string) (string, string, error) {
	target = strings.TrimSpace(target)
	credentialRef = strings.TrimSpace(credentialRef)
	if target == "" || len(target) > 256 || containsSensitiveMemoryValue(target) {
		return "", "", ErrBotConnectorInvalidTarget
	}
	if strings.ContainsAny(target, "@?&= \t\r\n") {
		return "", "", ErrBotConnectorInvalidTarget
	}
	if credentialRef != "" {
		if len(credentialRef) > 256 || containsSensitiveMemoryValue(credentialRef) || !botConnectorCredentialRefPat.MatchString(credentialRef) {
			return "", "", ErrBotConnectorInvalidCredRef
		}
		if m := botConnectorNumericalRefPat.FindStringSubmatch(credentialRef); m != nil {
			id, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil || id <= 0 {
				return "", "", ErrBotConnectorInvalidCredRef
			}
			row, err := s.q.GetBotConnectorCredentialOwner(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", ErrBotConnectorCredentialNotFound
			}
			if err != nil {
				return "", "", err
			}
			if row.OwnerType != owner.Type || row.OwnerID != owner.ID {
				return "", "", ErrBotConnectorCredentialDenied
			}
			if kind == BotConnectorKindIntegration && row.Provider != "" && row.Provider != target {
				return "", "", ErrBotConnectorCredentialMismatch
			}
		}
	}
	switch kind {
	case BotConnectorKindIntegration:
		if !botConnectorTargetRefPattern.MatchString(target) {
			return "", "", ErrBotConnectorInvalidTarget
		}
		provider, err := s.q.GetProviderByName(ctx, target)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", ErrBotConnectorTargetNotFound
		}
		if err != nil {
			return "", "", err
		}
		if provider.Enabled == 0 {
			return "", "", ErrBotConnectorTargetDisabled
		}
		return provider.Name, credentialRef, nil
	case BotConnectorKindMCP:
		if !botConnectorTargetRefPattern.MatchString(target) {
			return "", "", ErrBotConnectorInvalidTarget
		}
		return target, credentialRef, nil
	case BotConnectorKindCredentialProxy:
		if !botConnectorTargetRefPattern.MatchString(target) {
			return "", "", ErrBotConnectorInvalidTarget
		}
		if credentialRef == "" {
			return "", "", ErrBotConnectorInvalidCredRef
		}
		return target, credentialRef, nil
	default:
		return "", "", ErrBotConnectorInvalidKind
	}
}

type CreateBotConnectorInput struct {
	Kind              string
	Key               string
	Name              string
	Description       string
	TargetRef         string
	CredentialRef     string
	AllowedOperations []string
	ApprovalMode      string
	Enabled           *bool
	Metadata          map[string]any
	Meta              BotManagementMeta
}

type UpdateBotConnectorInput struct {
	Kind              *string
	Name              *string
	Description       *string
	TargetRef         *string
	CredentialRef     *string
	AllowedOperations *[]string
	ApprovalMode      *string
	Metadata          *map[string]any
	Meta              BotManagementMeta
}

// BotConnectorService owns owner-scoped Connector bindings for Bots: integration
// providers, MCP servers and credential proxy targets. Bindings store only
// credential REFERENCES and an explicit least-privilege operation allowlist.
type BotConnectorService struct {
	q   *store.Queries
	db  *store.DB
	now func() time.Time
}

func NewBotConnectorService(q *store.Queries, rawDB *sql.DB) *BotConnectorService {
	return &BotConnectorService{q: q, db: store.Wrap(rawDB), now: time.Now}
}

func (s *BotConnectorService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *BotConnectorService) getBotForOwner(ctx context.Context, owner OwnerRef, botID int64) (store.Bot, error) {
	if owner.Type == "" || botID <= 0 {
		return store.Bot{}, ErrBotAssetInvalidContext
	}
	bot, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return bot, err
}

func (s *BotConnectorService) getConnectorForOwner(ctx context.Context, owner OwnerRef, botID, connectorID int64) (store.BotConnector, error) {
	c, err := s.q.GetBotConnectorForOwner(ctx, store.GetBotConnectorForOwnerParams{
		ID: connectorID, BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotConnector{}, ErrBotConnectorNotFound
	}
	return c, err
}

func (s *BotConnectorService) ListConnectors(ctx context.Context, owner OwnerRef, botID int64) ([]store.BotConnector, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotConnectorsByBotForOwner(ctx, store.ListBotConnectorsByBotForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

func (s *BotConnectorService) GetConnector(ctx context.Context, owner OwnerRef, botID, connectorID int64) (store.BotConnector, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotConnector{}, err
	}
	return s.getConnectorForOwner(ctx, owner, botID, connectorID)
}

func (s *BotConnectorService) appendConnectorAudit(ctx context.Context, bot store.Bot, eventType, sourceRef string, outcome, reason string, details map[string]any) (store.BotAuditEvent, error) {
	return s.appendConnectorAuditWithMeta(ctx, bot, eventType, sourceRef, BotManagementMeta{}, outcome, reason, details)
}

func (s *BotConnectorService) appendConnectorAuditWithMeta(ctx context.Context, bot store.Bot, eventType, sourceRef string, meta BotManagementMeta, outcome, reason string, details map[string]any) (store.BotAuditEvent, error) {
	return appendBotAuditEvent(ctx, s.q, bot, eventType,
		meta.actor(BotAssetActorOwner), meta.sourceType(BotAssetSourceOwnerEdit),
		meta.sourceRef(sourceRef), nil, "connector", "", 0, outcome, reason, details)
}

func (s *BotConnectorService) CreateConnector(ctx context.Context, owner OwnerRef, botID int64, in CreateBotConnectorInput) (store.BotConnector, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotConnector{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if !IsValidBotConnectorKind(kind) {
		return store.BotConnector{}, ErrBotConnectorInvalidKind
	}
	key := normalizeBotAssetKey(in.Key)
	if !validBotAssetKey(key) {
		return store.BotConnector{}, ErrBotConnectorInvalidKey
	}
	ops, err := NormalizeBotConnectorOperations(in.AllowedOperations)
	if err != nil {
		return store.BotConnector{}, err
	}
	approvalMode := strings.ToLower(strings.TrimSpace(in.ApprovalMode))
	if approvalMode == "" {
		approvalMode = BotConnectorApprovalSensitive
	}
	if !IsValidBotConnectorApprovalMode(approvalMode) {
		return store.BotConnector{}, ErrBotConnectorInvalidApproval
	}
	target, credRef, err := s.validateBotConnectorTarget(ctx, owner, kind, in.TargetRef, in.CredentialRef)
	if err != nil {
		return store.BotConnector{}, err
	}
	meta, err := validateBotConnectorMetadata(in.Metadata)
	if err != nil {
		return store.BotConnector{}, err
	}
	if _, err := s.q.GetBotConnectorByKey(ctx, store.GetBotConnectorByKeyParams{BotID: bot.ID, Key: key}); err == nil {
		return store.BotConnector{}, ErrBotConnectorDuplicate
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.BotConnector{}, err
	}
	enabled := int64(1)
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	opsJSON, _ := json.Marshal(ops)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = key
	}
	if len(name) > maxBotAssetNameLen {
		name = name[:maxBotAssetNameLen]
	}
	created, err := s.q.CreateBotConnector(ctx, store.CreateBotConnectorParams{
		BotID:             bot.ID,
		Kind:              kind,
		Key:               key,
		Name:              name,
		Description:       strings.TrimSpace(in.Description),
		TargetRef:         target,
		CredentialRef:     credRef,
		AllowedOperations: string(opsJSON),
		ApprovalMode:      approvalMode,
		Enabled:           enabled,
		Metadata:          meta,
	})
	if err != nil {
		return store.BotConnector{}, err
	}
	_, _ = s.appendConnectorAuditWithMeta(ctx, bot, BotAuditEventConnectorCreate, fmt.Sprintf("connector:%d", created.ID), in.Meta,
		BotAuditOutcomeAllowed, "", map[string]any{
			"connector_id": created.ID, "kind": kind, "key": key, "target_ref": target,
			"allowed_operations": ops, "approval_mode": approvalMode, "enabled": enabled == 1,
			"has_credential_ref": credRef != "",
		})
	return created, nil
}

func (s *BotConnectorService) UpdateConnector(ctx context.Context, owner OwnerRef, botID, connectorID int64, in UpdateBotConnectorInput) (store.BotConnector, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotConnector{}, err
	}
	existing, err := s.getConnectorForOwner(ctx, owner, botID, connectorID)
	if err != nil {
		return store.BotConnector{}, err
	}
	kind := existing.Kind
	if in.Kind != nil {
		kind = strings.ToLower(strings.TrimSpace(*in.Kind))
		if !IsValidBotConnectorKind(kind) {
			return store.BotConnector{}, ErrBotConnectorInvalidKind
		}
	}
	name := existing.Name
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if name == "" {
			name = existing.Key
		}
		if len(name) > maxBotAssetNameLen {
			name = name[:maxBotAssetNameLen]
		}
	}
	description := existing.Description
	if in.Description != nil {
		description = strings.TrimSpace(*in.Description)
	}
	target := existing.TargetRef
	if in.TargetRef != nil {
		target = strings.TrimSpace(*in.TargetRef)
	}
	credRef := existing.CredentialRef
	if in.CredentialRef != nil {
		credRef = strings.TrimSpace(*in.CredentialRef)
	}
	if in.Kind != nil || in.TargetRef != nil || in.CredentialRef != nil {
		target, credRef, err = s.validateBotConnectorTarget(ctx, owner, kind, target, credRef)
		if err != nil {
			return store.BotConnector{}, err
		}
	}
	ops := DecodeBotConnectorOperations(existing.AllowedOperations)
	if in.AllowedOperations != nil {
		ops, err = NormalizeBotConnectorOperations(*in.AllowedOperations)
		if err != nil {
			return store.BotConnector{}, err
		}
	}
	if len(ops) == 0 {
		return store.BotConnector{}, ErrBotConnectorInvalidOperations
	}
	opsJSON, _ := json.Marshal(ops)
	approvalMode := existing.ApprovalMode
	if in.ApprovalMode != nil {
		approvalMode = strings.ToLower(strings.TrimSpace(*in.ApprovalMode))
		if !IsValidBotConnectorApprovalMode(approvalMode) {
			return store.BotConnector{}, ErrBotConnectorInvalidApproval
		}
	}
	meta := existing.Metadata
	if in.Metadata != nil {
		meta, err = validateBotConnectorMetadata(*in.Metadata)
		if err != nil {
			return store.BotConnector{}, err
		}
	}
	updated, err := s.q.UpdateBotConnector(ctx, store.UpdateBotConnectorParams{
		Kind:              kind,
		Name:              name,
		Description:       description,
		TargetRef:         target,
		CredentialRef:     credRef,
		AllowedOperations: string(opsJSON),
		ApprovalMode:      approvalMode,
		Metadata:          meta,
		ID:                existing.ID,
		BotID:             bot.ID,
	})
	if err != nil {
		return store.BotConnector{}, err
	}
	_, _ = s.appendConnectorAuditWithMeta(ctx, bot, BotAuditEventConnectorUpdate, fmt.Sprintf("connector:%d", existing.ID), in.Meta,
		BotAuditOutcomeAllowed, "", map[string]any{
			"connector_id": existing.ID, "kind": kind, "key": existing.Key, "target_ref": target,
			"allowed_operations": ops, "approval_mode": approvalMode,
			"has_credential_ref": credRef != "",
		})
	return updated, nil
}

func (s *BotConnectorService) SetConnectorEnabled(ctx context.Context, owner OwnerRef, botID, connectorID int64, enabled bool) (store.BotConnector, error) {
	return s.SetConnectorEnabledWithMeta(ctx, owner, botID, connectorID, enabled, BotManagementMeta{})
}

// SetConnectorEnabledWithMeta toggles a connector and records the supplied actor/source.
func (s *BotConnectorService) SetConnectorEnabledWithMeta(ctx context.Context, owner OwnerRef, botID, connectorID int64, enabled bool, meta BotManagementMeta) (store.BotConnector, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotConnector{}, err
	}
	existing, err := s.getConnectorForOwner(ctx, owner, botID, connectorID)
	if err != nil {
		return store.BotConnector{}, err
	}
	flag := int64(0)
	if enabled {
		flag = 1
	}
	updated, err := s.q.SetBotConnectorEnabled(ctx, store.SetBotConnectorEnabledParams{
		Enabled: flag, ID: existing.ID, BotID: bot.ID,
	})
	if err != nil {
		return store.BotConnector{}, err
	}
	eventType := BotAuditEventConnectorDisable
	if enabled {
		eventType = BotAuditEventConnectorEnable
	}
	_, _ = s.appendConnectorAuditWithMeta(ctx, bot, eventType, fmt.Sprintf("connector:%d", existing.ID), meta,
		BotAuditOutcomeAllowed, "", map[string]any{
			"connector_id": existing.ID, "kind": existing.Kind, "key": existing.Key, "enabled": enabled,
		})
	return updated, nil
}

func (s *BotConnectorService) DeleteConnector(ctx context.Context, owner OwnerRef, botID, connectorID int64) error {
	return s.DeleteConnectorWithMeta(ctx, owner, botID, connectorID, BotManagementMeta{})
}

// DeleteConnectorWithMeta deletes a connector and records the supplied actor/source.
func (s *BotConnectorService) DeleteConnectorWithMeta(ctx context.Context, owner OwnerRef, botID, connectorID int64, meta BotManagementMeta) error {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	existing, err := s.getConnectorForOwner(ctx, owner, botID, connectorID)
	if err != nil {
		return err
	}
	if err := s.q.DeleteBotConnector(ctx, store.DeleteBotConnectorParams{ID: existing.ID, BotID: bot.ID}); err != nil {
		return err
	}
	_, _ = s.appendConnectorAuditWithMeta(ctx, bot, BotAuditEventConnectorDelete, fmt.Sprintf("connector:%d", existing.ID), meta,
		BotAuditOutcomeAllowed, "", map[string]any{
			"connector_id": existing.ID, "kind": existing.Kind, "key": existing.Key,
		})
	return nil
}
