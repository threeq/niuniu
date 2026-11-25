// Package service — the connection pipeline: the user-facing "one sentence,
// two clicks" path for wiring an external HTTP service into a project.
//
// A CONNECTION is a view over three existing tables, not a new entity:
// external_providers (the contract), external_provider_credentials (the token)
// and project_external_sources (where it may be used). The low-level pieces stay
// as they are; this service only fixes their ordering and hides the concepts.
//
// The old failure mode (workspace 1078) was a missing choreography: publishing a
// provider ran a probe that needed a project binding, but the binding could only
// be added after the publish succeeded, and the org-credential usage grant had
// no UI at all. Start/Approve here run the steps in the only order that works:
//
//	credential -> org grant -> project binding -> publish/probe -> connected
//
// Authorization is unchanged: an agent may propose (Start); only a human may
// approve, and an org connection requires an org admin.
package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/integration"
	"github.com/niuniu-dev/niuniu/internal/store"
)

var (
	// ErrConnectionNeedsAdmin means the caller is not an org admin of the
	// project's owner, so an org-scoped connection cannot be completed.
	ErrConnectionNeedsAdmin = errors.New("this connection needs an organization admin")
	// ErrConnectionCredentialMissing means the one-time link has not been
	// redeemed yet (or its credential was deleted).
	ErrConnectionCredentialMissing = errors.New("the credential has not been submitted yet")
	// ErrConnectionInvalid covers malformed or unsupported start/approve input.
	ErrConnectionInvalid = errors.New("invalid connection request")
	// ErrConnectionNotFound covers unknown credentials/bindings within the
	// caller's owner scope.
	ErrConnectionNotFound = errors.New("connection not found")
	// ErrConnectionAgentCannotApprove mirrors ErrAgentCannotAuthorize for the
	// connection surface.
	ErrConnectionAgentCannotApprove = errors.New("an agent may propose a connection, but only the user may approve it")
)

// connectionPreset is one service card in the catalog. Presets are deliberately
// few: the long tail goes through "custom", where the agent derives the contract.
type connectionPreset struct {
	Key          string
	Label        string
	Provider     string
	AuthMode     string
	Fields       []string
	BaseURL      string
	AuthStrategy string
	AuthHeader   string
	AuthPrefix   string
	Contract     *ProviderContract
	// VerifyMethod/VerifyPath are used for presets whose provider is already
	// live (no draft publish), so the same connection flow still ends in a real
	// read-only probe.
	VerifyMethod string
	VerifyPath   string
	// UseDraft=true publishes the preset contract through the draft pipeline on
	// approve; false reuses the already-published provider (github).
	UseDraft bool
}

// ConnectionPresetView is the catalog shape the SPA renders.
type ConnectionPresetView struct {
	Key        string                    `json:"key"`
	Label      string                    `json:"label"`
	Provider   string                    `json:"provider"`
	AuthMode   string                    `json:"auth_mode"`
	Fields     []string                  `json:"fields"`
	Operations []ConnectionOperationView `json:"operations"`
	Custom     bool                      `json:"custom,omitempty"`
}

// ConnectionOperationView is one read-only operation shown on the card.
type ConnectionOperationView struct {
	Name   string `json:"name"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

func tapdPreset() connectionPreset {
	contract := &ProviderContract{
		SchemaVersion: ContractSchemaVersion,
		Provider:      "TAPD",
		BaseURL:       "https://api.tapd.cn",
		Auth: &ContractAuth{
			Strategy: "bearer",
			Header:   "Authorization",
			Prefix:   "Bearer ",
		},
		VerifyOperation: "testAuth",
		Operations: []ContractOperation{
			{Name: "testAuth", Method: "GET", Path: "/quickstart/testauth", ReadOnly: true, Summary: "Verify the token"},
			{Name: "listWorkspaces", Method: "GET", Path: "/workspaces", ReadOnly: true, Summary: "List TAPD workspaces"},
			{Name: "listStories", Method: "GET", Path: "/stories", ReadOnly: true, Summary: "List stories"},
			{Name: "listBugs", Method: "GET", Path: "/bugs", ReadOnly: true, Summary: "List bugs"},
			{Name: "listTasks", Method: "GET", Path: "/tasks", ReadOnly: true, Summary: "List tasks"},
			{Name: "listIterations", Method: "GET", Path: "/iterations", ReadOnly: true, Summary: "List iterations"},
		},
	}
	return connectionPreset{
		Key:          "tapd",
		Label:        "TAPD",
		Provider:     "tapd_personal",
		AuthMode:     "bearer",
		Fields:       []string{"token"},
		BaseURL:      "https://api.tapd.cn",
		AuthStrategy: "bearer",
		AuthHeader:   "Authorization",
		AuthPrefix:   "Bearer ",
		Contract:     contract,
		UseDraft:     true,
	}
}

func githubPreset() connectionPreset {
	return connectionPreset{
		Key:          "github",
		Label:        "GitHub",
		Provider:     "github",
		AuthMode:     "bearer",
		Fields:       []string{"token"},
		BaseURL:      "https://api.github.com",
		AuthStrategy: "bearer",
		AuthHeader:   "Authorization",
		AuthPrefix:   "Bearer",
		VerifyMethod: "GET",
		VerifyPath:   "/user",
	}
}

func connectionPresets() []connectionPreset {
	return []connectionPreset{tapdPreset(), githubPreset()}
}

func presetByKey(key string) (connectionPreset, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	for _, p := range connectionPresets() {
		if p.Key == key {
			return p, true
		}
	}
	return connectionPreset{}, false
}

// providerServiceKey maps a provider row name to the service card it belongs
// to. The legacy TAPD rows (tapd Basic / tapd_personal Bearer) collapse into
// one visible "TAPD" service; everything else is its own service.
func providerServiceKey(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "tapd", "tapd_personal", "tapd-bearer", "tapd-basic":
		return "tapd"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

// ConnectionStartInput asks for a new connection. Exactly one of WorkspaceID /
// ProjectID identifies the place it will be usable from; the workspace form is
// what the chat path uses (the id comes from the MCP session, never the model).
type ConnectionStartInput struct {
	UserID        int64
	WorkspaceID   int64
	ProjectID     int64
	Service       string
	AuthMode      string
	Custom        *ProviderDraftPayload
	CustomName    string
	AgentAuthored bool
	// RotateCredentialID > 0 turns Start into "send a new token link for this
	// existing credential" (the 换令牌 action).
	RotateCredentialID int64
}

// ConnectionStartResult is the card payload: everything the chat card and the
// settings wizard need to render, plus the one-time link.
type ConnectionStartResult struct {
	Service       string                    `json:"service"`
	ServiceLabel  string                    `json:"service_label"`
	Provider      string                    `json:"provider"`
	AuthMode      string                    `json:"auth_mode"`
	Alias         string                    `json:"credential_alias"`
	Fields        []string                  `json:"credential_fields"`
	CredentialURL string                    `json:"credential_url"`
	ExpiresIn     int                       `json:"expires_in_seconds"`
	DraftID       int64                     `json:"draft_id,omitempty"`
	OwnerType     string                    `json:"owner_type"`
	OwnerID       int64                     `json:"owner_id"`
	ProjectID     int64                     `json:"project_id"`
	WorkspaceID   int64                     `json:"workspace_id,omitempty"`
	Operations    []ConnectionOperationView `json:"operations"`
	NeedsAdmin    bool                      `json:"needs_admin,omitempty"`
	Detail        string                    `json:"detail,omitempty"`
}

// ConnectionStateResult is the card's poll target.
type ConnectionStateResult struct {
	CredentialPresent bool   `json:"credential_present"`
	ProviderEnabled   bool   `json:"provider_enabled"`
	Bound             bool   `json:"bound"`
	Connected         bool   `json:"connected"`
	Detail            string `json:"detail,omitempty"`
}

// ConnectionApproveInput is the single human authorization act.
type ConnectionApproveInput struct {
	UserID      int64
	WorkspaceID int64
	ProjectID   int64
	Provider    string
	Alias       string
	DraftID     int64
	SourceKey   string
	FromAgent   bool
}

// ConnectionApproveResult reports the end state. Connected=false with Detail
// and NextAction is the actionable failure the card renders.
type ConnectionApproveResult struct {
	Connected  bool               `json:"connected"`
	Provider   string             `json:"provider"`
	SourceKey  string             `json:"source_key"`
	ProjectID  int64              `json:"project_id"`
	Verify     *DraftVerifyResult `json:"verify,omitempty"`
	Detail     string             `json:"detail,omitempty"`
	NextAction string             `json:"next_action,omitempty"`
}

// ConnectionProjectView is one project a connection is usable from.
type ConnectionProjectView struct {
	ProjectID   int64  `json:"project_id"`
	ProjectName string `json:"project_name"`
	SourceID    int64  `json:"source_id"`
	SourceKey   string `json:"source_key"`
}

// ConnectionView is one aggregated row in Settings → 连接.
type ConnectionView struct {
	ID              int64                   `json:"id"`
	Service         string                  `json:"service"`
	Label           string                  `json:"label"`
	Provider        string                  `json:"provider"`
	AuthMode        string                  `json:"auth_mode"`
	CredentialAlias string                  `json:"credential_alias"`
	OwnerType       string                  `json:"owner_type"`
	OwnerID         int64                   `json:"owner_id"`
	Status          string                  `json:"status"`
	HealthStatus    string                  `json:"health_status,omitempty"`
	LastVerifiedAt  *time.Time              `json:"last_verified_at,omitempty"`
	Projects        []ConnectionProjectView `json:"projects"`
}

// ConnectionService orchestrates the connection pipeline.
type ConnectionService struct {
	q          *store.Queries
	db         *store.DB
	providers  *ExternalProviderService
	creds      *ExternalCredentialService
	sources    *ExternalSourceService
	drafts     *IntegrationDraftService
	onboarding *CredentialOnboardingService
	proxy      *ExternalProxyService
	authz      *Authz
	policy     *CredentialUsagePolicyService
}

func NewConnectionService(
	q *store.Queries,
	rawDB *sql.DB,
	providers *ExternalProviderService,
	creds *ExternalCredentialService,
	sources *ExternalSourceService,
	drafts *IntegrationDraftService,
	onboarding *CredentialOnboardingService,
	proxy *ExternalProxyService,
	authz *Authz,
	policy *CredentialUsagePolicyService,
) *ConnectionService {
	return &ConnectionService{
		q: q, db: store.Wrap(rawDB),
		providers: providers, creds: creds, sources: sources,
		drafts: drafts, onboarding: onboarding, proxy: proxy,
		authz: authz, policy: policy,
	}
}

// Catalog returns the service cards the SPA renders. Custom is always offered:
// any HTTP API remains connectable, it just asks the agent to derive a contract.
func (s *ConnectionService) Catalog() []ConnectionPresetView {
	out := make([]ConnectionPresetView, 0, len(connectionPresets())+1)
	for _, p := range connectionPresets() {
		view := ConnectionPresetView{
			Key: p.Key, Label: p.Label, Provider: p.Provider,
			AuthMode: p.AuthMode, Fields: append([]string{}, p.Fields...),
		}
		if p.Contract != nil {
			for _, op := range p.Contract.Operations {
				view.Operations = append(view.Operations, ConnectionOperationView{
					Name: op.Name, Method: strings.ToUpper(op.Method), Path: op.Path,
				})
			}
		}
		out = append(out, view)
	}
	out = append(out, ConnectionPresetView{
		Key: "custom", Label: "Custom HTTP API", AuthMode: "bearer",
		Fields: []string{"token"}, Operations: []ConnectionOperationView{},
		Custom: true,
	})
	return out
}

// Start creates the candidate (a provider draft for custom / TAPD) and mints the
// one-time credential link. Nothing is live: approving is still the user's act.
func (s *ConnectionService) Start(ctx context.Context, in ConnectionStartInput) (*ConnectionStartResult, error) {
	if in.UserID <= 0 {
		return nil, fmt.Errorf("%w: unauthenticated", ErrConnectionInvalid)
	}
	scope, err := s.resolveScope(ctx, in.UserID, in.WorkspaceID, in.ProjectID)
	if err != nil {
		return nil, err
	}
	// Org connections are admin-only: an org credential is usable across the
	// team, so a regular member cannot mint one. The card renders this as
	// "需要管理员授权" rather than a raw error.
	if scope.owner.Type == "org" {
		if err := s.authz.CanManageOrg(ctx, in.UserID, scope.owner.ID); err != nil {
			return &ConnectionStartResult{
				Service: in.Service, ServiceLabel: in.Service,
				OwnerType: scope.owner.Type, OwnerID: scope.owner.ID,
				ProjectID: scope.projectID, WorkspaceID: in.WorkspaceID,
				NeedsAdmin: true, Detail: ErrConnectionNeedsAdmin.Error(),
			}, nil
		}
	}

	key := strings.ToLower(strings.TrimSpace(in.Service))
	var result ConnectionStartResult
	result.OwnerType = scope.owner.Type
	result.OwnerID = scope.owner.ID
	result.ProjectID = scope.projectID
	result.WorkspaceID = in.WorkspaceID
	result.ExpiresIn = int(CredentialOnboardingTTL().Seconds())

	if in.RotateCredentialID > 0 {
		return s.startRotate(ctx, in, scope, &result)
	}

	if key == "custom" || (in.Custom != nil && key != "github" && key != "tapd") {
		return s.startCustom(ctx, in, scope, &result)
	}

	preset, ok := presetByKey(key)
	if !ok {
		return nil, fmt.Errorf("%w: unknown service %q", ErrConnectionInvalid, in.Service)
	}
	result.Service = preset.Key
	result.ServiceLabel = preset.Label
	result.Provider = preset.Provider
	result.AuthMode = preset.AuthMode
	result.Fields = append([]string{}, preset.Fields...)
	if preset.Contract != nil {
		for _, op := range preset.Contract.Operations {
			result.Operations = append(result.Operations, ConnectionOperationView{
				Name: op.Name, Method: strings.ToUpper(op.Method), Path: op.Path,
			})
		}
	}

	alias := newCredentialAlias(preset.Key)
	if preset.UseDraft {
		draft, err := s.drafts.CreateDraft(ctx, CreateDraftInput{
			OwnerType: scope.owner.Type, OwnerID: scope.owner.ID,
			CreatedBy: in.UserID, Kind: DraftKindProvider,
			TargetName: preset.Provider, AgentAuthored: in.AgentAuthored,
			Provider: &ProviderDraftPayload{
				Label:            preset.Label,
				BaseURL:          preset.BaseURL,
				Contract:         preset.Contract,
				WriteEnabled:     false,
				CredentialFields: []DraftCredential{{Name: "token", Location: "header", Required: true}},
			},
			Origin: NewUntrustedOrigin(UntrustedKindNote, ""),
		})
		if err != nil {
			return nil, err
		}
		result.DraftID = draft.ID
		if draft.Status == DraftStatusLintFailed {
			result.Detail = "the built-in contract failed lint: " + draftIssueSummary(draft.Issues)
			return &result, nil
		}
	}

	link, err := s.onboarding.Issue(ctx, scope.projectID, in.UserID, CredentialKindProviderCredential,
		preset.Label+" 凭据 / credential",
		preset.Fields,
		map[string]any{
			"provider":  preset.Provider,
			"alias":     alias,
			"auth_mode": preset.AuthMode,
		})
	if err != nil {
		return nil, err
	}
	result.Alias = alias
	result.CredentialURL = "/credential/" + link
	return &result, nil
}

// startCustom builds the provider name from the caller's payload and drafts it.
func (s *ConnectionService) startCustom(ctx context.Context, in ConnectionStartInput, scope connectionScope, result *ConnectionStartResult) (*ConnectionStartResult, error) {
	if in.Custom == nil {
		return nil, fmt.Errorf("%w: a custom connection needs a provider payload", ErrConnectionInvalid)
	}
	name := strings.TrimSpace(in.CustomName)
	if name == "" {
		name = strings.TrimSpace(in.Custom.Label)
	}
	if name == "" {
		return nil, fmt.Errorf("%w: a custom connection needs a name", ErrConnectionInvalid)
	}
	payload := *in.Custom
	payload.WriteEnabled = false
	if len(payload.CredentialFields) == 0 {
		payload.CredentialFields = []DraftCredential{{Name: "token", Location: "header", Required: true}}
	}
	draft, err := s.drafts.CreateDraft(ctx, CreateDraftInput{
		OwnerType: scope.owner.Type, OwnerID: scope.owner.ID,
		CreatedBy: in.UserID, Kind: DraftKindProvider,
		TargetName: name, AgentAuthored: in.AgentAuthored,
		Provider: &payload,
		Origin:   NewUntrustedOrigin(UntrustedKindNote, ""),
	})
	if err != nil {
		return nil, err
	}
	fields := make([]string, 0, len(payload.CredentialFields))
	for _, f := range payload.CredentialFields {
		fields = append(fields, f.Name)
	}
	if len(fields) == 0 {
		fields = []string{"token"}
	}
	authMode := "bearer"
	if payload.Contract != nil && payload.Contract.Auth != nil {
		if mode := strings.TrimSpace(payload.Contract.Auth.Strategy); mode != "" {
			authMode = mode
		}
	}
	result.Service = "custom"
	result.ServiceLabel = name
	result.Provider = name
	result.AuthMode = authMode
	result.Fields = fields
	result.DraftID = draft.ID
	if payload.Contract != nil {
		for _, op := range payload.Contract.Operations {
			result.Operations = append(result.Operations, ConnectionOperationView{
				Name: op.Name, Method: strings.ToUpper(op.Method), Path: op.Path,
			})
		}
	}
	if draft.Status == DraftStatusLintFailed {
		result.Detail = "the contract failed lint: " + draftIssueSummary(draft.Issues)
		return result, nil
	}
	alias := newCredentialAlias(name)
	link, err := s.onboarding.Issue(ctx, scope.projectID, in.UserID, CredentialKindProviderCredential,
		name+" 凭据 / credential", fields,
		map[string]any{
			"provider":  name,
			"alias":     alias,
			"auth_mode": authMode,
		})
	if err != nil {
		return nil, err
	}
	result.Alias = alias
	result.CredentialURL = "/credential/" + link
	return result, nil
}

// startRotate issues a new token link for an existing credential (换令牌).
func (s *ConnectionService) startRotate(ctx context.Context, in ConnectionStartInput, scope connectionScope, result *ConnectionStartResult) (*ConnectionStartResult, error) {
	meta, err := s.creds.GetMetaByID(ctx, in.RotateCredentialID)
	if err != nil {
		return nil, ErrConnectionNotFound
	}
	if meta.OwnerType != scope.owner.Type || meta.OwnerID != scope.owner.ID {
		return nil, ErrConnectionNotFound
	}
	if meta.OwnerType == "org" {
		if err := s.authz.CanManageOrg(ctx, in.UserID, meta.OwnerID); err != nil {
			return nil, ErrConnectionNeedsAdmin
		}
	} else if meta.UserID != in.UserID {
		return nil, ErrConnectionNotFound
	}
	fields := in.CustomFieldNames()
	if len(fields) == 0 {
		fields = []string{"token"}
	}
	link, err := s.onboarding.Issue(ctx, scope.projectID, in.UserID, CredentialKindProviderCredential,
		string(meta.Provider)+" 凭据 / credential", fields,
		map[string]any{
			"provider":      string(meta.Provider),
			"alias":         meta.Alias,
			"auth_mode":     strings.TrimSpace(in.AuthMode),
			"credential_id": meta.ID,
		})
	if err != nil {
		return nil, err
	}
	result.Service = providerServiceKey(string(meta.Provider))
	result.ServiceLabel = result.Service
	result.Provider = string(meta.Provider)
	result.Alias = meta.Alias
	result.AuthMode = in.AuthMode
	result.Fields = fields
	result.CredentialURL = "/credential/" + link
	return result, nil
}

// CustomFieldNames returns the declared credential fields to render on a rotate
// link (empty means the generic token field).
func (in ConnectionStartInput) CustomFieldNames() []string {
	if in.Custom == nil {
		return nil
	}
	out := make([]string, 0, len(in.Custom.CredentialFields))
	for _, f := range in.Custom.CredentialFields {
		out = append(out, f.Name)
	}
	return out
}

// State is the card's poll target: has the token arrived, is the provider live,
// is the project bound?
func (s *ConnectionService) State(ctx context.Context, userID, workspaceID, projectID int64, provider, alias string) (*ConnectionStateResult, error) {
	scope, err := s.resolveScope(ctx, userID, workspaceID, projectID)
	if err != nil {
		return nil, err
	}
	out := &ConnectionStateResult{}
	cred, err := s.findCredential(ctx, scope.owner, provider, alias)
	if err == nil && cred != nil {
		out.CredentialPresent = true
	}
	if prov, err := s.providers.GetByName(ctx, provider); err == nil {
		out.ProviderEnabled = prov.Enabled
	}
	sources, err := s.sources.List(ctx, scope.projectID)
	if err != nil {
		return nil, err
	}
	for _, src := range sources {
		if string(src.Provider) == provider && src.SourceKey == alias {
			out.Bound = true
			break
		}
	}
	out.Connected = out.CredentialPresent && out.ProviderEnabled && out.Bound
	return out, nil
}

// Approve performs the ordered choreography. It is user-only.
func (s *ConnectionService) Approve(ctx context.Context, in ConnectionApproveInput) (*ConnectionApproveResult, error) {
	if in.FromAgent {
		return nil, ErrConnectionAgentCannotApprove
	}
	if in.UserID <= 0 {
		return nil, fmt.Errorf("%w: unauthenticated", ErrConnectionInvalid)
	}
	scope, err := s.resolveScope(ctx, in.UserID, in.WorkspaceID, in.ProjectID)
	if err != nil {
		return nil, err
	}
	provider := strings.TrimSpace(in.Provider)
	if provider == "" {
		return nil, fmt.Errorf("%w: provider is required", ErrConnectionInvalid)
	}
	slot := strings.TrimSpace(in.Alias)
	if slot == "" {
		slot = provider
	}
	out := &ConnectionApproveResult{Provider: provider, SourceKey: slot, ProjectID: scope.projectID}
	in.SourceKey = slot

	// 1. credential
	cred, err := s.findCredential(ctx, scope.owner, provider, slot)
	if err != nil {
		return nil, err
	}
	if cred == nil {
		out.Detail = ErrConnectionCredentialMissing.Error()
		out.NextAction = "open the credential link and submit the token first"
		return out, nil
	}

	// Org connections need an admin: the grant below is an admin act, and the
	// credential is team-visible.
	if scope.owner.Type == "org" {
		if err := s.authz.CanManageOrg(ctx, in.UserID, scope.owner.ID); err != nil {
			return nil, ErrConnectionNeedsAdmin
		}
	}

	// 2. org usage grant (audited by the policy service). Idempotent.
	if cred.OwnerType == "org" && s.policy != nil {
		if err := s.policy.Grant(ctx, in.UserID, cred.ID, GrantScopeProject, scope.projectID); err != nil {
			return nil, err
		}
	}

	// 3. binding BEFORE publish: the publish probe resolves its credential
	// through this binding.
	existing, err := s.findBinding(ctx, scope.projectID, provider, slot)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		if _, err := s.sources.Add(ctx, scope.projectID, integration.ProviderName(provider), slot, cred.ID, nil, in.UserID); err != nil {
			return nil, err
		}
	}
	createdBinding := existing == nil

	rollback := func() {
		if createdBinding {
			if b, err := s.findBinding(ctx, scope.projectID, provider, slot); err == nil && b != nil {
				_ = s.sources.Delete(ctx, b.ID)
			}
		}
	}

	// 4. publish (custom/TAPD) or probe (already-live preset).
	if in.DraftID > 0 {
		res, err := s.publishDraft(ctx, in, scope)
		if err != nil {
			rollback()
			return nil, err
		}
		if !res.Connected {
			rollback()
			out.Detail = res.Detail
			out.NextAction = res.NextAction
			out.Verify = res.Verify
			return out, nil
		}
		out.Connected = true
		out.Verify = res.Verify
		out.Detail = res.Detail
		return out, nil
	}

	pre, ok := presetByKey(providerServiceKey(provider))
	if !ok || pre.VerifyPath == "" {
		// Already-published provider: the binding is the authorization and the
		// provider's own contract names its probe, which `verify_provider` can
		// rerun. Report the live state rather than claiming a new probe ran.
		if prov, err := s.providers.GetByName(ctx, provider); err == nil && prov.Enabled {
			out.Connected = true
			out.Detail = "bound and ready"
			return out, nil
		}
		rollback()
		out.Detail = "the provider is not published yet"
		out.NextAction = "publish the provider from its draft card first"
		return out, nil
	}
	verify, err := s.probePreset(ctx, in.UserID, scope.workspaceID, provider, slot, pre)
	if err != nil {
		rollback()
		out.Detail = err.Error()
		out.NextAction = "check the token, the base URL and the network, then retry"
		return out, nil
	}
	out.Connected = true
	out.Verify = verify
	out.Detail = "connected and verified"
	return out, nil
}

func (s *ConnectionService) publishDraft(ctx context.Context, in ConnectionApproveInput, scope connectionScope) (*ConnectionApproveResult, error) {
	out := &ConnectionApproveResult{Provider: in.Provider, SourceKey: in.SourceKey, ProjectID: scope.projectID}
	draft, err := s.drafts.GetDraft(ctx, in.DraftID, scope.owner.Type, scope.owner.ID)
	if err != nil {
		return nil, err
	}
	if draft.Status == DraftStatusPublished {
		out.Connected = true
		out.Detail = "already published"
		return out, nil
	}
	if draft.Status == DraftStatusLintFailed {
		out.Detail = "the contract has blocking lint errors: " + draftIssueSummary(draft.Issues)
		out.NextAction = "fix the contract and start the connection again"
		return out, nil
	}
	if draft.Status != DraftStatusConfirmed {
		if draft.RequiresSecondConfirmation {
			out.Detail = "this draft widens authority and needs the explicit second confirmation in the advanced draft view"
			out.NextAction = "open Settings → Integrations → advanced drafts and confirm it there"
			return out, nil
		}
		var acks []string
		if draft.Card != nil {
			acks = draft.Card.AckKeys()
		}
		if _, err := s.drafts.ConfirmDraft(ctx, ConfirmImpactInput{
			DraftID:   in.DraftID,
			OwnerType: scope.owner.Type,
			OwnerID:   scope.owner.ID,
			AckKeys:   acks,
		}); err != nil {
			return nil, err
		}
	}
	res, err := s.drafts.PublishDraft(ctx, PublishDraftInput{
		DraftID:     in.DraftID,
		OwnerType:   scope.owner.Type,
		OwnerID:     scope.owner.ID,
		ByUser:      in.UserID,
		WorkspaceID: scope.workspaceID,
		SourceKey:   in.SourceKey,
	})
	if err != nil {
		return nil, err
	}
	out.Verify = res.Verify
	if !res.Published {
		out.Detail = res.Detail
		if out.Detail == "" {
			out.Detail = "the verification probe failed"
		}
		out.NextAction = res.NextAction
		return out, nil
	}
	out.Connected = true
	out.Detail = res.Detail
	return out, nil
}

func (s *ConnectionService) probePreset(ctx context.Context, userID, workspaceID int64, provider, sourceKey string, preset connectionPreset) (*DraftVerifyResult, error) {
	if s.proxy == nil {
		return nil, fmt.Errorf("provider verification is unavailable in this build")
	}
	out, err := s.proxy.Call(ctx, ProxyInput{
		UserID:      userID,
		Provider:    provider,
		Method:      preset.VerifyMethod,
		Path:        preset.VerifyPath,
		WorkspaceID: workspaceID,
		SourceKey:   sourceKey,
		Probe:       true,
	})
	if err != nil {
		return nil, err
	}
	verify := &DraftVerifyResult{OK: out.Status >= 200 && out.Status < 400, Status: out.Status}
	if !verify.OK {
		verify.Detail = fmt.Sprintf("the probe returned HTTP %d", out.Status)
		return verify, fmt.Errorf("verification failed: HTTP %d", out.Status)
	}
	return verify, nil
}

// --- listing / management -------------------------------------------------

// List aggregates credentials and their project bindings for the owner.
func (s *ConnectionService) List(ctx context.Context, userID int64, ownerType string, ownerID int64) ([]ConnectionView, error) {
	owner := OwnerRef{Type: ownerType, ID: ownerID}
	if owner.Type == "" {
		owner = OwnerRef{Type: "user", ID: userID}
	}
	if err := s.authz.CanAccessOwner(ctx, userID, owner); err != nil {
		return nil, err
	}
	creds, err := s.creds.ListForOwner(ctx, owner.Type, owner.ID, "")
	if err != nil {
		return nil, err
	}
	provs, err := s.providers.List(ctx)
	if err != nil {
		return nil, err
	}
	provByName := make(map[string]*ProviderDef, len(provs))
	for i := range provs {
		provByName[provs[i].Name] = &provs[i]
	}
	// Bindings are looked up by the OWNER'S credentials, not by project owner:
	// a personal token can be bound into an org project, and it must still show
	// up (with that project) under the personal connection it belongs to.
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.project_id, COALESCE(p.name, ''), s.provider, s.source_key, s.credential_id
		FROM project_external_sources s
		JOIN projects p ON p.id = s.project_id
		WHERE s.credential_id IN (
			SELECT id FROM external_provider_credentials WHERE owner_type = ? AND owner_id = ?
		)
		ORDER BY p.name, s.source_key`, owner.Type, owner.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type bindingRow struct {
		id        int64
		projectID int64
		project   string
		provider  string
		sourceKey string
		credID    int64
	}
	bindings := make([]bindingRow, 0)
	for rows.Next() {
		var b bindingRow
		var credID sql.NullInt64
		if err := rows.Scan(&b.id, &b.projectID, &b.project, &b.provider, &b.sourceKey, &credID); err != nil {
			return nil, err
		}
		if !credID.Valid {
			continue
		}
		b.credID = credID.Int64
		bindings = append(bindings, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]ConnectionView, 0, len(creds))
	for _, c := range creds {
		view := ConnectionView{
			ID:              c.ID,
			Service:         providerServiceKey(string(c.Provider)),
			Provider:        string(c.Provider),
			CredentialAlias: c.Alias,
			OwnerType:       c.OwnerType,
			OwnerID:         c.OwnerID,
			Label:           string(c.Provider),
			Projects:        []ConnectionProjectView{},
		}
		if c.LastVerifiedAt.Valid {
			t := c.LastVerifiedAt.Time
			view.LastVerifiedAt = &t
		}
		if p, ok := provByName[string(c.Provider)]; ok {
			view.Label = p.Label
			view.AuthMode = p.AuthType
			if p.HealthStatus != "" {
				view.HealthStatus = p.HealthStatus
			}
			if !p.Enabled {
				view.Status = "disabled"
			}
		}
		// The legacy TAPD rows carry internal labels (TAPD-Basic / Tapd-Bearer);
		// the user-facing list shows one service.
		if view.Service == "tapd" {
			view.Label = "TAPD"
		}
		for _, b := range bindings {
			if b.credID != c.ID {
				continue
			}
			view.Projects = append(view.Projects, ConnectionProjectView{
				ProjectID: b.projectID, ProjectName: b.project,
				SourceID: b.id, SourceKey: b.sourceKey,
			})
		}
		if view.Status == "" {
			if len(view.Projects) == 0 {
				view.Status = "unbound"
			} else {
				view.Status = "connected"
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// Rotate issues a fresh token link for an existing credential. The project is
// the connection's first bound project (links are always project-anchored).
func (s *ConnectionService) Rotate(ctx context.Context, userID, credentialID, projectID int64) (*ConnectionStartResult, error) {
	meta, err := s.creds.GetMetaByID(ctx, credentialID)
	if err != nil {
		return nil, ErrConnectionNotFound
	}
	owner := OwnerRef{Type: meta.OwnerType, ID: meta.OwnerID}
	if err := s.authz.CanAccessOwner(ctx, userID, owner); err != nil {
		return nil, err
	}
	if owner.Type == "org" {
		if err := s.authz.CanManageOrg(ctx, userID, owner.ID); err != nil {
			return nil, ErrConnectionNeedsAdmin
		}
	} else if meta.UserID != userID {
		return nil, ErrConnectionNotFound
	}
	if projectID <= 0 {
		rows, err := s.db.QueryContext(ctx, `
			SELECT s.project_id FROM project_external_sources s
			JOIN projects p ON p.id = s.project_id
			WHERE s.credential_id = ? AND p.owner_type = ? AND p.owner_id = ?
			ORDER BY s.id LIMIT 1`, credentialID, owner.Type, owner.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			if err := rows.Scan(&projectID); err != nil {
				return nil, err
			}
		}
	}
	if projectID <= 0 {
		return nil, fmt.Errorf("%w: this credential is not bound to a project yet", ErrConnectionInvalid)
	}
	// The project anchors the one-time link's owner binding, so it must be a
	// project the caller can reach AND one owned by the credential's owner.
	projectOwner, err := s.authz.CanAccessProject(ctx, userID, projectID)
	if err != nil || projectOwner.Type != owner.Type || projectOwner.ID != owner.ID {
		return nil, ErrConnectionNotFound
	}
	link, err := s.onboarding.Issue(ctx, projectID, userID, CredentialKindProviderCredential,
		string(meta.Provider)+" 凭据 / credential", []string{"token"},
		map[string]any{
			"provider":      string(meta.Provider),
			"alias":         meta.Alias,
			"credential_id": meta.ID,
		})
	if err != nil {
		return nil, err
	}
	return &ConnectionStartResult{
		Service:      providerServiceKey(string(meta.Provider)),
		ServiceLabel: string(meta.Provider),
		Provider:     string(meta.Provider),
		Alias:        meta.Alias, Fields: []string{"token"},
		CredentialURL: "/credential/" + link,
		ExpiresIn:     int(CredentialOnboardingTTL().Seconds()),
		OwnerType:     owner.Type, OwnerID: owner.ID, ProjectID: projectID,
	}, nil
}

// Bind adds another project to an existing connection.
func (s *ConnectionService) Bind(ctx context.Context, userID, credentialID, projectID int64) (*ExternalSourceDTO, error) {
	meta, err := s.creds.GetMetaByID(ctx, credentialID)
	if err != nil {
		return nil, ErrConnectionNotFound
	}
	owner, err := s.authz.CanAccessProject(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.authz.EnsureOwnerWritable(ctx, userID, owner); err != nil {
		return nil, err
	}
	if meta.OwnerType == "org" {
		if owner.Type != "org" || owner.ID != meta.OwnerID {
			return nil, ErrConnectionNotFound
		}
		if err := s.authz.CanManageOrg(ctx, userID, meta.OwnerID); err != nil {
			return nil, ErrConnectionNeedsAdmin
		}
		if s.policy != nil {
			if err := s.policy.Grant(ctx, userID, credentialID, GrantScopeProject, projectID); err != nil {
				return nil, err
			}
		}
	} else if meta.OwnerID != userID {
		// A personal credential is bindable only by its owner (the service layer
		// re-checks this; asserting here keeps the failure a clean 404).
		return nil, ErrConnectionNotFound
	}
	return s.sources.Add(ctx, projectID, meta.Provider, meta.Alias, credentialID, nil, userID)
}

// Unbind removes one project binding by source row id.
func (s *ConnectionService) Unbind(ctx context.Context, userID, projectID, sourceID int64) error {
	owner, err := s.authz.CanAccessProject(ctx, userID, projectID)
	if err != nil {
		return err
	}
	if err := s.authz.EnsureOwnerWritable(ctx, userID, owner); err != nil {
		return err
	}
	// Authorizing projectID does not authorize an arbitrary source row: resolve
	// the row through this project so a write grant on one project cannot delete
	// another project's binding.
	items, err := s.sources.List(ctx, projectID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.ID == sourceID {
			return s.sources.Delete(ctx, sourceID)
		}
	}
	return ErrConnectionNotFound
}

// Delete removes a connection: its bindings first (the credential store refuses
// to delete an in-use credential), then the credential itself.
func (s *ConnectionService) Delete(ctx context.Context, userID, credentialID int64) error {
	meta, err := s.creds.GetMetaByID(ctx, credentialID)
	if err != nil {
		return ErrConnectionNotFound
	}
	owner := OwnerRef{Type: meta.OwnerType, ID: meta.OwnerID}
	if owner.Type == "org" {
		if err := s.authz.CanManageOrg(ctx, userID, owner.ID); err != nil {
			return ErrConnectionNeedsAdmin
		}
	} else if meta.UserID != userID {
		return ErrConnectionNotFound
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM project_external_sources WHERE credential_id = ?`, credentialID); err != nil {
		return err
	}
	return s.creds.DeleteByID(ctx, credentialID, owner.Type, owner.ID, meta.UserID)
}

// --- internals ------------------------------------------------------------

type connectionScope struct {
	owner       OwnerRef
	projectID   int64
	workspaceID int64
}

func (s *ConnectionService) resolveScope(ctx context.Context, userID, workspaceID, projectID int64) (connectionScope, error) {
	scope := connectionScope{workspaceID: workspaceID}
	if workspaceID > 0 {
		owner, err := s.authz.CanAccessWorkspace(ctx, userID, workspaceID)
		if err != nil {
			return scope, err
		}
		pid, err := s.q.GetProjectIDForWorkspace(ctx, workspaceID)
		if err != nil || pid <= 0 {
			return scope, fmt.Errorf("%w: the workspace has no linked project", ErrConnectionInvalid)
		}
		proj, err := s.q.GetProject(ctx, pid)
		if err != nil {
			return scope, err
		}
		scope.owner = OwnerRef{Type: proj.OwnerType, ID: proj.OwnerID}
		if scope.owner != owner {
			scope.owner = owner
		}
		scope.projectID = pid
		return scope, nil
	}
	if projectID <= 0 {
		return scope, fmt.Errorf("%w: a workspace or project is required", ErrConnectionInvalid)
	}
	owner, err := s.authz.CanAccessProject(ctx, userID, projectID)
	if err != nil {
		return scope, err
	}
	scope.owner = owner
	scope.projectID = projectID
	return scope, nil
}

func (s *ConnectionService) findCredential(ctx context.Context, owner OwnerRef, provider, alias string) (*ExternalCredentialDecoded, error) {
	creds, err := s.creds.ListForOwner(ctx, owner.Type, owner.ID, integration.ProviderName(provider))
	if err != nil {
		return nil, err
	}
	for i := range creds {
		if creds[i].Alias == alias {
			return &creds[i], nil
		}
	}
	return nil, nil
}

func (s *ConnectionService) findBinding(ctx context.Context, projectID int64, provider, sourceKey string) (*ExternalSourceDTO, error) {
	items, err := s.sources.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if string(items[i].Provider) == provider && items[i].SourceKey == sourceKey {
			return &items[i], nil
		}
	}
	return nil, nil
}

// newCredentialAlias makes a stable-shaped, collision-resistant alias; the id
// keys the connection row and the bound source_key.
func newCredentialAlias(service string) string {
	buf := make([]byte, 3)
	if _, err := rand.Read(buf); err != nil {
		return service
	}
	base := strings.ToLower(strings.TrimSpace(service))
	base = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, base)
	if len(base) > 30 {
		base = base[:30]
	}
	return base + "-" + hex.EncodeToString(buf)
}

func draftIssueSummary(issues []DraftIssue) string {
	for _, i := range issues {
		if i.Severity == "error" {
			return i.Path + ": " + i.Message
		}
	}
	if len(issues) > 0 {
		return issues[0].Message
	}
	return "unknown"
}
