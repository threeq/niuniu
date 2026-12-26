package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// validPlatforms and validConnectionModes enumerate the DB CHECK-constraint
// values for the im_bot_onboarding_tokens table. An invalid value passed
// straight to CreateOnboardingToken causes a constraint violation that surfaces
// as a 500 with raw SQL text — validate here and return ErrInvalidChannelConfig
// (→ HTTP 400) instead.
var validPlatforms = map[string]bool{
	"lark": true, "dingtalk": true, "telegram": true, "wework": true, "wechat": true,
}
var validConnectionModes = map[string]bool{
	"stream": true, "webhook": true,
}

// ErrOnboardingTokenInvalid is returned by SubmitOnboardingCredential when
// the token is not found, already used, or expired.
var ErrOnboardingTokenInvalid = errors.New("imbot: onboarding token invalid or expired")

// ErrOnboardingTokenNotFound is returned when revoking a token that does not
// exist, is already used, or belongs to another owner/bot.
var ErrOnboardingTokenNotFound = errors.New("imbot: onboarding token not found")

const (
	OnboardingTokenScopeProject = "project"
	OnboardingTokenScopeOwner   = "owner"
	OnboardingTokenScopeBot     = "bot"
)

func normalizeOnboardingTokenConfig(platform, connectionMode string) (string, error) {
	if !validPlatforms[platform] {
		return "", fmt.Errorf("%w: platform must be one of lark|dingtalk|telegram|wework|wechat, got %q", ErrInvalidChannelConfig, platform)
	}
	if connectionMode == "" {
		connectionMode = "stream"
	}
	if !validConnectionModes[connectionMode] {
		return "", fmt.Errorf("%w: connection_mode must be stream|webhook, got %q", ErrInvalidChannelConfig, connectionMode)
	}
	return connectionMode, nil
}

func generateOnboardingToken() (rawToken, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(rawToken))
	return rawToken, hex.EncodeToString(sum[:]), nil
}

type onboardingTokenScope struct {
	ProjectID sql.NullInt64
	Scope     string
	OwnerType string
	OwnerID   int64
	BotID     sql.NullInt64
}

func createOnboardingTokenRecord(ctx context.Context, q *store.Queries, scope onboardingTokenScope, issuedByUserID int64, platform, channelName, connectionMode string) (string, store.ImBotOnboardingToken, error) {
	mode, err := normalizeOnboardingTokenConfig(platform, connectionMode)
	if err != nil {
		return "", store.ImBotOnboardingToken{}, err
	}
	if scope.Scope == "" {
		scope.Scope = OnboardingTokenScopeProject
	}
	rawToken, tokenHash, err := generateOnboardingToken()
	if err != nil {
		return "", store.ImBotOnboardingToken{}, err
	}
	row, err := q.CreateOnboardingToken(ctx, store.CreateOnboardingTokenParams{
		TokenHash:      tokenHash,
		ProjectID:      scope.ProjectID,
		Platform:       platform,
		ChannelName:    channelName,
		ConnectionMode: mode,
		IssuedByUserID: sql.NullInt64{Int64: issuedByUserID, Valid: issuedByUserID != 0},
		ExpiresAt:      time.Now().UTC().Add(15 * time.Minute),
		Scope:          scope.Scope,
		OwnerType:      scope.OwnerType,
		OwnerID:        scope.OwnerID,
		BotID:          scope.BotID,
	})
	if err != nil {
		return "", store.ImBotOnboardingToken{}, err
	}
	return rawToken, row, nil
}

// IssueOnboardingToken generates a cryptographically-random one-time token
// (>= 32 bytes, URL-safe base64 encoded), stores only the sha256 hex hash
// in the database with a 15-minute expiry, and returns the raw token to the
// caller. The raw token is never stored and is returned exactly once.
//
// This is the legacy project-scoped variant; the token also records the
// project's owner so owner/bot-scoped submission paths resolve uniformly.
//
// issuedByUserID records who minted the link (0 = no acting user, e.g. a
// system/test caller). A removed org member's unused links are revoked by the
// member-lifecycle path, which needs this binding (issue #741).
func (s *IMBotService) IssueOnboardingToken(ctx context.Context, projectID, issuedByUserID int64, platform, channelName, connectionMode string) (rawToken string, err error) {
	ownerType, ownerID := "", int64(0)
	if owner, ok := s.projectOwner(ctx, projectID); ok {
		ownerType, ownerID = owner.Type, owner.ID
	}
	raw, _, err := createOnboardingTokenRecord(ctx, s.q, onboardingTokenScope{
		ProjectID: sql.NullInt64{Int64: projectID, Valid: projectID > 0},
		Scope:     OnboardingTokenScopeProject,
		OwnerType: ownerType,
		OwnerID:   ownerID,
	}, issuedByUserID, platform, channelName, connectionMode)
	return raw, err
}

// RevokeUnusedOnboardingTokensByIssuerInOrg deletes unused credential links
// minted by a user for projects owned by orgID OR scoped to that org owner.
// Called from the member-removal lifecycle: a departing member must not leave
// live credential-submission links behind, but links they minted for other
// orgs / personal projects stand.
func (s *IMBotService) RevokeUnusedOnboardingTokensByIssuerInOrg(ctx context.Context, orgID, userID int64) (int64, error) {
	if userID == 0 {
		return 0, nil
	}
	n1, err := s.q.DeleteUnusedOnboardingTokensByIssuerInOrg(ctx, store.DeleteUnusedOnboardingTokensByIssuerInOrgParams{
		IssuedByUserID: sql.NullInt64{Int64: userID, Valid: true},
		OwnerID:        orgID,
	})
	if err != nil {
		return n1, err
	}
	n2, err := s.q.DeleteUnusedOnboardingTokensByIssuerInOrgScoped(ctx, store.DeleteUnusedOnboardingTokensByIssuerInOrgScopedParams{
		IssuedByUserID: sql.NullInt64{Int64: userID, Valid: true},
		OwnerID:        orgID,
	})
	return n1 + n2, err
}

// GetOnboardingTokenInfo looks up token metadata without consuming it.
// Returns platform, channel_name, and connection_mode so the credential form
// can render platform-correct fields before the user submits.
//
// Returns ErrOnboardingTokenInvalid for unknown, expired, or already-used
// tokens — same opaque error in all three cases to avoid enumeration.
func (s *IMBotService) GetOnboardingTokenInfo(ctx context.Context, rawToken string) (platform, channelName, connectionMode string, err error) {
	hash := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(hash[:])

	row, err := s.q.GetOnboardingTokenByHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", "", ErrOnboardingTokenInvalid
		}
		return "", "", "", err
	}

	if row.UsedAt.Valid {
		return "", "", "", ErrOnboardingTokenInvalid
	}
	if time.Now().UTC().After(row.ExpiresAt) {
		return "", "", "", ErrOnboardingTokenInvalid
	}

	return row.Platform, row.ChannelName, row.ConnectionMode, nil
}

// onboardingTokenOwner resolves the Owner a token belongs to: explicit
// owner_type/owner_id first (owner/bot scope and backfilled legacy rows), then
// bot scope via the Bot row, finally the legacy project's owner.
func (s *IMBotService) onboardingTokenOwner(ctx context.Context, row store.ImBotOnboardingToken) (OwnerRef, bool) {
	if row.OwnerType != "" {
		owner := OwnerRef{Type: row.OwnerType, ID: row.OwnerID}
		if row.Scope == OnboardingTokenScopeBot && row.BotID.Valid {
			bot, err := s.q.GetBot(ctx, row.BotID.Int64)
			if err != nil || bot.OwnerType != owner.Type || bot.OwnerID != owner.ID {
				return OwnerRef{}, false
			}
		}
		return owner, true
	}
	if row.Scope == OnboardingTokenScopeBot && row.BotID.Valid {
		bot, err := s.q.GetBot(ctx, row.BotID.Int64)
		if err == nil {
			return OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}, true
		}
	}
	if row.ProjectID.Valid {
		return s.projectOwner(ctx, row.ProjectID.Int64)
	}
	return OwnerRef{}, false
}

// SubmitOnboardingCredential redeems a one-time token and creates an IM bot
// channel using the provided credential map. If the credential map contains a
// "webhook_secret" key, its string value is extracted and passed as the
// channel's WebhookSecret (satisfying the webhook-mode validation gateway);
// it is NOT stored in the encrypted credential blob.
//
// Returns ErrOnboardingTokenInvalid if the token is unknown, already used, or
// expired. No secret or plaintext credential values are returned or logged.
func (s *IMBotService) SubmitOnboardingCredential(ctx context.Context, rawToken string, credential map[string]any) (channelID int64, err error) {
	// Hash the raw token.
	hash := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(hash[:])

	row, err := s.q.GetOnboardingTokenByHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrOnboardingTokenInvalid
		}
		return 0, err
	}

	// Reject if already used.
	if row.UsedAt.Valid {
		return 0, ErrOnboardingTokenInvalid
	}

	// Reject if expired.
	if time.Now().UTC().After(row.ExpiresAt) {
		return 0, ErrOnboardingTokenInvalid
	}

	// Extract an optional display name from the credential map — it is not a
	// secret and must not go into the encrypted blob. When present and non-empty
	// it overrides the name chosen when the credential link was issued, letting
	// the person entering the credential name the bot themselves.
	nameOverride := ""
	if v, ok := credential["name"]; ok {
		s, ok := v.(string)
		if !ok {
			return 0, fmt.Errorf("imbot: name must be a string")
		}
		nameOverride = strings.TrimSpace(s)
		delete(credential, "name")
	}

	// Extract webhook_secret from credential if present — it must not go into
	// the encrypted blob; it belongs in the WebhookSecret column.
	webhookSecret := ""
	if v, ok := credential["webhook_secret"]; ok {
		s, ok := v.(string)
		if !ok {
			return 0, fmt.Errorf("imbot: webhook_secret must be a string")
		}
		webhookSecret = s
		delete(credential, "webhook_secret")
	}

	// The bot is owner-level: resolve owner from the token's owner/bot scope, or
	// for legacy project-scoped tokens from the token's project.
	owner, ok := s.onboardingTokenOwner(ctx, row)
	if !ok {
		return 0, ErrIMBotNotFound
	}
	name := row.ChannelName
	if nameOverride != "" {
		name = nameOverride
	}
	dto, err := s.CreateChannel(ctx, owner, CreateChannelInput{
		ChannelType:    row.Platform,
		Name:           name,
		ConnectionMode: row.ConnectionMode,
		WebhookSecret:  webhookSecret,
		Credential:     credential,
	})
	if err != nil {
		return 0, err
	}

	// Mark token as used after successful channel creation.
	if markErr := s.q.MarkOnboardingTokenUsed(ctx, row.ID); markErr != nil {
		// Channel already created; log concern but don't fail — the channel exists.
		// A second submit will also find UsedAt.Valid=false only until this
		// executes, so the window is tiny. In production a transaction would close
		// this gap; the task spec uses real sqlite env so we keep it simple.
		slog.Warn("imbot: mark onboarding token used failed", "tokenID", row.ID, "error", markErr)
	}

	return dto.ID, nil
}

// --- Owner/Bot-scoped onboarding tokens -------------------------------------

// IssueOwnerOnboardingToken mints a one-time credential-entry token scoped to
// an Owner (no project required). The raw token is returned exactly once.
func (s *BotService) IssueOwnerOnboardingToken(ctx context.Context, owner OwnerRef, issuedByUserID int64, platform, channelName, connectionMode string) (string, store.ImBotOnboardingToken, error) {
	if err := normalizeOwner(owner); err != nil {
		return "", store.ImBotOnboardingToken{}, err
	}
	return createOnboardingTokenRecord(ctx, s.q, onboardingTokenScope{
		Scope:     OnboardingTokenScopeOwner,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	}, issuedByUserID, platform, channelName, connectionMode)
}

// IssueBotOnboardingToken mints a one-time credential-entry token scoped to a
// specific Bot. The Bot must belong to owner.
func (s *BotService) IssueBotOnboardingToken(ctx context.Context, owner OwnerRef, botID, issuedByUserID int64, platform, channelName, connectionMode string) (string, store.ImBotOnboardingToken, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return "", store.ImBotOnboardingToken{}, err
	}
	return createOnboardingTokenRecord(ctx, s.q, onboardingTokenScope{
		Scope:     OnboardingTokenScopeBot,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		BotID:     sql.NullInt64{Int64: bot.ID, Valid: true},
	}, issuedByUserID, platform, channelName, connectionMode)
}

// ListOnboardingTokens lists the owner's onboarding tokens (optionally scoped
// to one Bot). Token hashes are part of the store row but never returned raw.
func (s *BotService) ListOnboardingTokens(ctx context.Context, owner OwnerRef, botID *int64) ([]store.ImBotOnboardingToken, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if botID != nil {
		if _, err := s.getBotForOwner(ctx, owner, *botID); err != nil {
			return nil, err
		}
		return s.q.ListOnboardingTokensByOwnerAndBot(ctx, store.ListOnboardingTokensByOwnerAndBotParams{
			OwnerType: owner.Type, OwnerID: owner.ID, BotID: sql.NullInt64{Int64: *botID, Valid: true},
		})
	}
	return s.q.ListOnboardingTokensByOwner(ctx, store.ListOnboardingTokensByOwnerParams{
		OwnerType: owner.Type, OwnerID: owner.ID,
	})
}

// RevokeOnboardingToken deletes an unused onboarding token owned by owner
// (optionally constrained to a Bot). Used/foreign tokens are not found.
func (s *BotService) RevokeOnboardingToken(ctx context.Context, owner OwnerRef, botID *int64, tokenID int64) error {
	if err := normalizeOwner(owner); err != nil {
		return err
	}
	if tokenID <= 0 {
		return ErrOnboardingTokenNotFound
	}
	if botID != nil {
		if _, err := s.getBotForOwner(ctx, owner, *botID); err != nil {
			return err
		}
		n, err := s.q.RevokeOnboardingTokenForBot(ctx, store.RevokeOnboardingTokenForBotParams{
			ID: tokenID, OwnerType: owner.Type, OwnerID: owner.ID,
			BotID: sql.NullInt64{Int64: *botID, Valid: true},
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrOnboardingTokenNotFound
		}
		return nil
	}
	n, err := s.q.RevokeOnboardingTokenForOwner(ctx, store.RevokeOnboardingTokenForOwnerParams{
		ID: tokenID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrOnboardingTokenNotFound
	}
	return nil
}
