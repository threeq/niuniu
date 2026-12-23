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
	return &agentproxy.BotContextData{Prompt: res.Prompt}, nil
}
