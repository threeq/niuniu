package service_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	niutest "github.com/niuniu-dev/niuniu/internal/testing"
)

func buildIMBotSvc(t *testing.T, env *niutest.IsolationEnv) *service.IMBotService {
	t.Helper()
	kr, err := crypto.LoadOrCreate(env.TempPath(t, "integration_secret"))
	if err != nil {
		t.Fatalf("LoadOrCreate keyring: %v", err)
	}
	authz := service.NewAuthz(env.Queries(), env.DB)
	adapters := map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: newStubAdapter()}
	return service.NewIMBotService(env.Queries(), env.DB, kr, authz, adapters)
}

// stubAdapter records Push calls and never touches the network.
type stubAdapter struct{ pushed []imbot.OutboundMessage }

func newStubAdapter() *stubAdapter { return &stubAdapter{} }

func (a *stubAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *stubAdapter) Connect(ctx context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	<-ctx.Done()
	return nil
}
func (a *stubAdapter) Push(_ context.Context, _ imbot.Credential, m imbot.OutboundMessage) error {
	a.pushed = append(a.pushed, m)
	return nil
}
func (a *stubAdapter) VerifyWebhook(_ *http.Request, _ imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *stubAdapter) Challenge(_ *http.Request) ([]byte, bool) { return nil, false }

func TestIMBot_BackfillFingerprint_EnablesDedup(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: env.UserA}

	ch, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot", Credential: map[string]any{"app_id": "dup_app", "app_secret": "s"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Simulate a legacy channel: clear the fingerprint the create path just set.
	if _, err := env.DB.Exec(`UPDATE im_bot_channels SET credential_fingerprint = '' WHERE id = ?`, ch.ID); err != nil {
		t.Fatalf("clear fp: %v", err)
	}

	svc.BackfillCredentialFingerprints(ctx)

	// After backfill, a second channel for the same app (same owner) is blocked —
	// the one-bot-per-app constraint is now enforceable on the legacy channel.
	_, err = svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot2", Credential: map[string]any{"app_id": "dup_app", "app_secret": "s2"},
	})
	if !errors.Is(err, service.ErrDuplicateIMBotCredential) {
		t.Fatalf("after backfill, duplicate app must be blocked, got %v", err)
	}
}

func TestIMBot_ChannelCRUD_And_CredentialNeverInDTO(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: env.UserA}

	dto, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark",
		Name:        "team-bot",
		Credential:  map[string]any{"app_id": "cli_x", "app_secret": "sec"},
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if dto.ConnectionMode != "stream" {
		t.Errorf("default connection_mode = %q, want stream", dto.ConnectionMode)
	}
	if !dto.HasCredential {
		t.Error("HasCredential should be true after create")
	}

	// The bot is owner-level; it shows in the owner's bot list immediately.
	bots, err := svc.ListBotsByOwner(ctx, owner)
	if err != nil || len(bots) != 1 {
		t.Fatalf("ListBotsByOwner: %v len=%d", err, len(bots))
	}
	// The channel is an active stream channel -> ConnectorManager sees it with
	// a DECRYPTED credential (round-trips the AES-GCM crypto).
	managed, err := svc.ActiveStreamChannels(ctx)
	if err != nil || len(managed) != 1 {
		t.Fatalf("ActiveStreamChannels: %v len=%d", err, len(managed))
	}
	if managed[0].Cred.Config["app_secret"] != "sec" {
		t.Errorf("decrypted secret mismatch: %v", managed[0].Cred.Config["app_secret"])
	}
}

// A bot is owner-level: another owner cannot update/delete it (hidden as
// not-found).
func TestIMBot_ChannelOwnerIsolation(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	ownerA := service.OwnerRef{Type: "user", ID: env.UserA}
	ownerB := service.OwnerRef{Type: "user", ID: env.UserB}

	ch, err := svc.CreateChannel(ctx, ownerA, service.CreateChannelInput{ChannelType: "lark", Name: "a-bot"})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	// Cross-owner access is rejected as not-found.
	if _, err := svc.UpdateChannel(ctx, ownerB, ch.ID, service.UpdateChannelInput{Name: "x"}); !errors.Is(err, service.ErrIMBotNotFound) {
		t.Errorf("cross-owner UpdateChannel err = %v, want ErrIMBotNotFound", err)
	}
	if err := svc.DeleteChannel(ctx, ownerB, ch.ID); !errors.Is(err, service.ErrIMBotNotFound) {
		t.Errorf("cross-owner DeleteChannel err = %v, want ErrIMBotNotFound", err)
	}
}

// A Lark/Telegram webhook-mode channel with no webhook secret must be rejected
// at write time: VerifyWebhook fails closed on every request without it, so the
// channel would be a dead, forgery-inviting misconfiguration. WeCom is exempt
// (its token/aes_key live in the credential blob, not the WebhookSecret column).
func TestIMBot_WebhookModeRequiresSecret(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: env.UserA}

	for _, ct := range []string{"lark", "telegram"} {
		if _, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
			ChannelType: ct, Name: ct + "-hook", ConnectionMode: "webhook", WebhookSecret: "",
		}); !errors.Is(err, service.ErrInvalidChannelConfig) {
			t.Errorf("%s webhook without secret: err = %v, want ErrInvalidChannelConfig", ct, err)
		}
	}

	// With a secret, creation succeeds.
	ch, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "ok", ConnectionMode: "webhook", WebhookSecret: "vtok",
	})
	if err != nil {
		t.Fatalf("webhook with secret should succeed: %v", err)
	}

	// Updating name/mode without resending the (write-only) secret preserves the
	// stored secret rather than blanking it. The secret is never returned to the
	// client, so a rename/status edit can't echo it back; preserve-on-empty keeps
	// a webhook bot valid instead of silently stripping its secret on every edit.
	if _, err := svc.UpdateChannel(ctx, owner, ch.ID, service.UpdateChannelInput{
		Name: "renamed", ConnectionMode: "webhook", WebhookSecret: "",
	}); err != nil {
		t.Errorf("update preserving stored secret should succeed, got %v", err)
	}
}





// A second bot for the same app identity under one owner is rejected: one app =
// one connection. The fingerprint is derived from the identity fields only.
func TestIMBot_DuplicateCredentialRejected(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: env.UserA}

	cred := map[string]any{"app_id": "cli_dup", "app_secret": "s1"}
	if _, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-1", Credential: cred,
	}); err != nil {
		t.Fatalf("first CreateChannel: %v", err)
	}
	// Same owner + same app_id (even with a different secret / name) is a duplicate.
	_, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-2", Credential: map[string]any{"app_id": "cli_dup", "app_secret": "s2"},
	})
	if !errors.Is(err, service.ErrDuplicateIMBotCredential) {
		t.Fatalf("duplicate app under same owner: err = %v, want ErrDuplicateIMBotCredential", err)
	}

	// A different app_id is allowed.
	if _, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-3", Credential: map[string]any{"app_id": "cli_other", "app_secret": "s3"},
	}); err != nil {
		t.Fatalf("different app should be allowed: %v", err)
	}
}

// Updating a bot's credential must re-flush its app-identity fingerprint, so a
// second bot for the NEW app can no longer slip past the create-time dedupe and
// open a rival connection (the double-connection the fingerprint UNIQUE forbids).
func TestIMBot_UpdateChannel_ReflushesFingerprint(t *testing.T) {
	env := niutest.NewIsolationEnv(t)
	svc := buildIMBotSvc(t, env)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: env.UserA}

	// Bot 1 starts as app "old".
	bot1, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-1", Credential: map[string]any{"app_id": "old", "app_secret": "s"},
	})
	if err != nil {
		t.Fatalf("create bot-1: %v", err)
	}
	// Re-point bot 1 at app "new".
	if _, err := svc.UpdateChannel(ctx, owner, bot1.ID, service.UpdateChannelInput{
		Credential: map[string]any{"app_id": "new", "app_secret": "s2"},
	}); err != nil {
		t.Fatalf("update bot-1 credential: %v", err)
	}
	// A NEW bot for app "new" under the same owner must now be rejected — the
	// reflushed fingerprint makes bot-1 the incumbent for "new".
	if _, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-2", Credential: map[string]any{"app_id": "new", "app_secret": "s3"},
	}); !errors.Is(err, service.ErrDuplicateIMBotCredential) {
		t.Fatalf("after reflush, second bot for new app: err = %v, want ErrDuplicateIMBotCredential", err)
	}
	// And a NEW bot for the now-abandoned "old" app is allowed again.
	if _, err := svc.CreateChannel(ctx, owner, service.CreateChannelInput{
		ChannelType: "lark", Name: "bot-3", Credential: map[string]any{"app_id": "old", "app_secret": "s4"},
	}); err != nil {
		t.Fatalf("reusing abandoned old app should be allowed: %v", err)
	}
}
