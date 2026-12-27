package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// mcpWriterShim adapts *MCPConfigGenerator to agentproxy.MCPConfigWriter.
// The two interfaces share Generate's parameter list but disagree on the
// return type — service uses its own GenerateResult while agentproxy
// declares its own mirror (MCPGenerateResult) to avoid a circular
// import. This shim translates between them.
type mcpWriterShim struct{ inner *MCPConfigGenerator }

// NewAgentProxyMCPWriter wraps *MCPConfigGenerator so it satisfies the
// agentproxy.MCPConfigWriter interface. Pass the result into
// AgentProxy.SetMCPWriter.
func NewAgentProxyMCPWriter(g *MCPConfigGenerator) agentproxy.MCPConfigWriter {
	return &mcpWriterShim{inner: g}
}

func (s *mcpWriterShim) Generate(wsPath string, opts config.MCPGenerateOptions, extras []string, configDir string) (*agentproxy.MCPGenerateResult, error) {
	res, err := s.inner.Generate(wsPath, opts, extras, configDir)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	return &agentproxy.MCPGenerateResult{
		WrittenServers: res.WrittenServers,
		Unavailable:    res.Unavailable,
	}, nil
}

func (s *mcpWriterShim) GenerateClaudeSettings(wsPath string) error {
	return s.inner.GenerateClaudeSettings(wsPath)
}

func (s *mcpWriterShim) GenerateCodexConfigToml(wsPath string, opts config.MCPGenerateOptions) error {
	return s.inner.GenerateCodexConfigToml(wsPath, opts)
}

func (s *mcpWriterShim) GenerateCodexConfigArgs(opts config.MCPGenerateOptions) ([]string, error) {
	return s.inner.GenerateCodexConfigArgs(opts)
}

func (s *mcpWriterShim) SetWorkspaceKBReadonly(wsPath string, roots []string) error {
	return s.inner.SetWorkspaceKBReadonly(wsPath, roots)
}

func (s *mcpWriterShim) NiuniuMcpServer(opts config.MCPGenerateOptions) (config.McpServerEntry, error) {
	return s.inner.NiuniuMcpServer(opts)
}

func (s *mcpWriterShim) WriteJSONMCPServer(path string, opts config.MCPGenerateOptions) error {
	return s.inner.WriteJSONMCPServer(path, opts)
}

// kbResolverShim adapts *KBService to agentproxy.KBDatasetResolver, translating
// the service.KBDatasetDir result into agentproxy's import-light mirror type so
// the agent-spawn path can expose bound KB dataset dirs without importing
// service (which would cycle).
type kbResolverShim struct{ inner *KBService }

// NewAgentProxyKBResolver wraps a *KBService as an agentproxy.KBDatasetResolver.
// Pass the result into AgentProxy.SetKBResolver.
func NewAgentProxyKBResolver(s *KBService) agentproxy.KBDatasetResolver {
	return &kbResolverShim{inner: s}
}

func (s *kbResolverShim) WorkspaceDatasetDirs(ctx context.Context, workspaceID int64) ([]agentproxy.KBDatasetDir, error) {
	dirs, err := s.inner.WorkspaceDatasetDirs(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]agentproxy.KBDatasetDir, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, agentproxy.KBDatasetDir{
			Name:        d.Name,
			Description: d.Description,
			Root:        d.Root,
		})
	}
	return out, nil
}

// AgentProxyShim is the narrow surface services need from agentproxy. Defined
// as an interface so tests can substitute. Implemented by proxyShim wrapping
// *agentproxy.AgentProxy. Consumed by EpicExecutionService and the §18
// last-writer workspace interrupt.
type AgentProxyShim interface {
	GetOrStartSession(ctx context.Context, workspaceID, userID int64) (AgentSession, error)
	GetSession(workspaceID int64) AgentSession // nil if absent
	// PrepareUserSend opens the Enqueue gate for a genuine manual user send when
	// the workspace only LOOKS idle but a scheduled autohost resume / pending
	// wakeup is still holding the queue closed. No-op while a live loop runs.
	PrepareUserSend(ctx context.Context, workspaceID int64)
	// Deliver sends content to the workspace: queues if the session is running,
	// starts a SendLoop otherwise. Returns (queued, queueID, err).
	Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error)
}

// AgentSession is the narrow surface services use on a session.
type AgentSession interface {
	SetActiveRunID(runID int64)
	Cancel(ctx context.Context) error // graceful stop
	SendKickoff(ctx context.Context, workspacePath, message, attachment string)
}

// proxyShim adapts *agentproxy.AgentProxy to the AgentProxyShim interface.
// Lives in service/ to avoid a circular import (agentproxy already imports
// neither service nor event directly).
type proxyShim struct{ inner *agentproxy.AgentProxy }

// NewProxyShim wraps an *agentproxy.AgentProxy as an AgentProxyShim.
func NewProxyShim(p *agentproxy.AgentProxy) AgentProxyShim {
	return &proxyShim{inner: p}
}

func (p *proxyShim) GetOrStartSession(ctx context.Context, wsID, uid int64) (AgentSession, error) {
	sess, err := p.inner.GetOrStartSession(ctx, wsID, uid)
	if err != nil {
		return nil, err
	}
	return &sessionShim{inner: sess}, nil
}

func (p *proxyShim) GetSession(wsID int64) AgentSession {
	sess := p.inner.GetSession(wsID)
	if sess == nil {
		return nil
	}
	return &sessionShim{inner: sess}
}

// sessionShim adapts *agentproxy.WorkspaceSession to the AgentSession interface.
type sessionShim struct{ inner *agentproxy.WorkspaceSession }

func (s *sessionShim) SetActiveRunID(id int64) { s.inner.SetActiveRunID(id) }
func (s *sessionShim) Cancel(ctx context.Context) error {
	return s.inner.Stop(ctx)
}
func (s *sessionShim) SendKickoff(ctx context.Context, p, msg, att string) {
	go s.inner.SendLoop(context.Background(), p, msg, att)
}

func (p *proxyShim) PrepareUserSend(ctx context.Context, workspaceID int64) {
	p.inner.PrepareUserSend(ctx, workspaceID)
}

func (p *proxyShim) Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	return p.inner.Deliver(ctx, workspaceID, workDir, content, attachments)
}

func (p *proxyShim) RecordWorkspaceProvenance(ctx context.Context, workspaceID int64, sourceType, sourceRef string) error {
	return p.inner.RecordWorkspaceProvenance(ctx, workspaceID, sourceType, sourceRef)
}

// ProjectProviderEnv expands a project's own provider binding
// (projects.env_provider_group / env_provider_id) into subprocess env for
// one-shot claude calls made OUTSIDE any workspace (issue AI-suggest,
// column-op suggest). Exported for the API handlers.
func (s *KanbanService) ProjectProviderEnv(ctx context.Context, projectID int64, cliType string) []string {
	return projectProviderEnvQ(ctx, s.q, projectID, cliType)
}

// projectProviderEnvQ is the shared expansion; see projectProviderEnv above.
func projectProviderEnvQ(ctx context.Context, q *store.Queries, projectID int64, cliType string) []string {
	proj, err := q.GetProject(ctx, projectID)
	if err != nil {
		return nil
	}
	group := strings.TrimSpace(proj.EnvProviderGroup)
	providerID := int64(0)
	if proj.EnvProviderID.Valid {
		providerID = proj.EnvProviderID.Int64
	}
	if group == "" && providerID == 0 {
		return nil // project binds no provider — nothing to inherit
	}

	var params store.ListEnvProvidersForOwnersParams
	if proj.OwnerType == "org" {
		params.OrgIds = []int64{proj.OwnerID}
	} else {
		params.OwnerID = proj.OwnerID
	}
	providers, err := q.ListEnvProvidersForOwners(ctx, params)
	if err != nil {
		return nil
	}

	protocol := sceneenv.ProtocolForCLI(cliType)
	chosen, ok := pickProjectProvider(providers, group, providerID, protocol, time.Now())
	if !ok {
		return nil
	}

	// Accounts resolve ${ACCOUNT:*} references in the provider's api_key, the same
	// substitution a workspace spawn performs.
	var accParams store.ListEnvAccountsForOwnersParams
	if proj.OwnerType == "org" {
		accParams.OrgIds = []int64{proj.OwnerID}
	} else {
		accParams.OwnerID = proj.OwnerID
	}
	accounts, _ := q.ListEnvAccountsForOwners(ctx, accParams)

	out := make([]string, 0, 8)
	for k, v := range sceneenv.ExpandProvider(chosen, cliType, accounts, false /*preserveRef*/) {
		if strings.HasPrefix(k, "NIUNIU_") {
			continue
		}
		out = append(out, k+"="+v)
	}
	sort.Strings(out) // stable order so logs/tests are deterministic
	return out
}

// pickProjectProvider selects which of the owner's providers serves a project's
// binding: the best usable member of the bound GROUP (lowest group_position, then
// lowest id) when one is set, else the specifically bound provider. A candidate
// must be usable (enabled, not in cooldown) AND carry a base_url for protocol,
// mirroring sceneenv.GroupProvider's rules.
func pickProjectProvider(providers []store.EnvProvider, group string, providerID int64, protocol string, now time.Time) (store.EnvProvider, bool) {
	serves := func(p store.EnvProvider) bool {
		return sceneenv.ProviderEnabled(p) && !sceneenv.ProviderInCooldown(p, now) &&
			sceneenv.ProviderServesProtocol(p, protocol)
	}
	if group != "" {
		var best *store.EnvProvider
		for i := range providers {
			p := providers[i]
			if p.GroupName != group || !serves(p) {
				continue
			}
			if best == nil || p.GroupPosition < best.GroupPosition ||
				(p.GroupPosition == best.GroupPosition && p.ID < best.ID) {
				cp := p
				best = &cp
			}
		}
		if best != nil {
			return *best, true
		}
		// Group bound but unusable for this CLI: fall through to an explicit
		// provider binding if the project also has one.
	}
	if providerID != 0 {
		for i := range providers {
			if providers[i].ID == providerID && serves(providers[i]) {
				return providers[i], true
			}
		}
	}
	return store.EnvProvider{}, false
}
