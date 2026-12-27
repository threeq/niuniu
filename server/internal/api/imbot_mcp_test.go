package api_test

import (
	"context"
	"net/http"

	"github.com/niuniu-dev/niuniu/internal/imbot"
)

// imbotMCPStubAdapter is a no-op lark adapter used by legacy IM handler tests.
type imbotMCPStubAdapter struct{}

func (a *imbotMCPStubAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *imbotMCPStubAdapter) Connect(_ context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	return nil
}
func (a *imbotMCPStubAdapter) Push(_ context.Context, _ imbot.Credential, _ imbot.OutboundMessage) error {
	return nil
}
func (a *imbotMCPStubAdapter) VerifyWebhook(_ *http.Request, _ imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *imbotMCPStubAdapter) Challenge(_ *http.Request) ([]byte, bool) { return nil, false }
