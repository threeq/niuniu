package service

import (
	"context"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
)

// botContextResolverShim adapts *BotContextService to
// agentproxy.BotContextResolver so the agent-spawn path can inject the
// assembled Bot runtime context without importing service (which would cycle).
type botContextResolverShim struct{ inner *BotContextService }

// NewAgentProxyBotContextResolver wraps a *BotContextService as an
// agentproxy.BotContextResolver.
func NewAgentProxyBotContextResolver(s *BotContextService) agentproxy.BotContextResolver {
	return &botContextResolverShim{inner: s}
}

func (s *botContextResolverShim) WorkspaceBotContext(ctx context.Context, workspaceID int64) (*agentproxy.BotContextData, error) {
	res, err := s.inner.WorkspaceBotContext(ctx, workspaceID)
	if err != nil || res == nil {
		return nil, err
	}
	return &agentproxy.BotContextData{Prompt: res.Prompt, Digest: res.Digest}, nil
}

// botContextRefresherShim adapts *agentproxy.AgentProxy to the service-layer
// BotContextRefresher so BotAssetService can push asset changes into live
// workspaces without importing agentproxy concretely.
type botContextRefresherShim struct{ inner *agentproxy.AgentProxy }

// NewBotContextRefresher wraps an *agentproxy.AgentProxy as a
// BotContextRefresher.
func NewBotContextRefresher(p *agentproxy.AgentProxy) BotContextRefresher {
	if p == nil {
		return nil
	}
	return &botContextRefresherShim{inner: p}
}

func (s *botContextRefresherShim) RefreshBotContext(ctx context.Context, workspaceID int64) error {
	_, err := s.inner.RefreshBotContext(ctx, workspaceID)
	return err
}
