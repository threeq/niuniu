package service

import (
	"context"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
)

// botContextResolverShim adapts *BotContextService to
// agentproxy.BotContextResolver / BotContextQueryResolver so the agent paths
// can inject the assembled Bot runtime context without importing service
// (which would cycle).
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
	return botContextDataFromAssembled(res), nil
}

// WorkspaceBotContextForQuery resolves the assembled context for a specific
// query (the current user message or task follow-up) so running sessions refresh
// their matched memory block per turn.
func (s *botContextResolverShim) WorkspaceBotContextForQuery(ctx context.Context, workspaceID int64, query string) (*agentproxy.BotContextData, error) {
	res, err := s.inner.WorkspaceBotContextForQuery(ctx, workspaceID, query)
	if err != nil || res == nil {
		return nil, err
	}
	return botContextDataFromAssembled(res), nil
}

func botContextDataFromAssembled(res *AssembledBotContext) *agentproxy.BotContextData {
	data := &agentproxy.BotContextData{
		Prompt:      res.Prompt,
		TurnContext: res.TurnContext,
		Digest:      res.Digest,
	}
	if len(res.GeneratedFiles) > 0 {
		data.Files = make([]agentproxy.BotContextFile, 0, len(res.GeneratedFiles))
		for _, f := range res.GeneratedFiles {
			data.Files = append(data.Files, agentproxy.BotContextFile{Path: f.Path, Content: f.Content})
		}
	}
	return data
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
