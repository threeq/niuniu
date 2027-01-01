package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// SubscriptionOnboardingResult summarizes what the subscription-account
// onboarding updated (CLI type + default model propagated to bots, projects
// and sessions) and how many rows were rebound.
type SubscriptionOnboardingResult struct {
	Platform      string
	CLIType       string
	Model         string
	BoundBots     int
	BoundProjects int
	BoundSessions int
}

// ApplySubscriptionOnboarding is the subscription-account counterpart of
// ApplyOnboarding: instead of creating an API account/provider it binds the
// caller's bots, projects and sessions to the chosen Agent runtime (defaulting
// to the subscription's own CLI type), clears any API provider binding so the
// host CLI login is used, and writes NIUNIU_MODEL to each session's explicit
// env so the chosen model reaches the CLI spawn (--model).
func (s *EnvProviderService) ApplySubscriptionOnboarding(ctx context.Context, userID int64, platform, model, cliType string) (SubscriptionOnboardingResult, error) {
	preset, ok := FindCliSubscriptionPlatform(strings.TrimSpace(platform))
	if !ok {
		return SubscriptionOnboardingResult{}, ErrEnvPlatformPresetUnknown
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = preset.DefaultModel
	}
	runtime := strings.TrimSpace(cliType)
	if runtime == "" {
		runtime = preset.CliType
	}
	if _, ok := ValidCliTypes[runtime]; !ok || runtime == "" {
		return SubscriptionOnboardingResult{}, ErrInvalidCliType
	}
	ownerID := userID
	if ownerID < 0 {
		ownerID = 0
	}
	res := SubscriptionOnboardingResult{Platform: preset.ID, CLIType: runtime, Model: model}
	res.BoundBots, res.BoundProjects, res.BoundSessions = s.bindOnboardingOwner(ctx, ownerID, onboardingOwnerBinding{
		cliType:       runtime,
		model:         model,
		clearProvider: true,
	})
	return res, nil
}

// onboardingOwnerBinding controls how onboarding updates the owner's bots,
// projects and sessions: always writing the chosen runtime cli_type, and
// either binding the new API provider on unbound rows (API onboarding) or
// clearing provider bindings and writing the subscription model (CLI
// subscription onboarding).
type onboardingOwnerBinding struct {
	providerID    int64
	cliType       string
	model         string
	clearProvider bool
}

func (s *EnvProviderService) bindOnboardingOwner(ctx context.Context, ownerID int64, opts onboardingOwnerBinding) (bots, projects, sessions int) {
	processedSessions := map[int64]bool{}

	botRows, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{OwnerType: "user", OwnerID: ownerID})
	if err != nil {
		slog.Warn("onboarding: list bots failed", "owner_id", ownerID, "error", err)
	}
	for _, b := range botRows {
		settings, serr := mergeOnboardingBotSettings(b.Settings, opts)
		if serr != nil {
			continue
		}
		if _, uerr := s.q.UpdateBot(ctx, store.UpdateBotParams{
			ID:               b.ID,
			Name:             b.Name,
			Description:      b.Description,
			Avatar:           b.Avatar,
			DefaultProjectID: b.DefaultProjectID,
			Status:           b.Status,
			Settings:         settings,
		}); uerr != nil {
			slog.Warn("onboarding: update bot settings failed", "bot_id", b.ID, "error", uerr)
			continue
		}
		bots++
		if b.MainSessionID.Valid {
			processedSessions[b.MainSessionID.Int64] = true
			if aerr := s.applyOnboardingSession(ctx, b.MainSessionID.Int64, opts); aerr == nil {
				sessions++
			} else {
				slog.Warn("onboarding: update main session failed", "session_id", b.MainSessionID.Int64, "error", aerr)
			}
		}
	}

	if s.db == nil {
		return bots, projects, sessions
	}

	projectIDs, err := s.ownerRowIDs(ctx, `SELECT id FROM projects WHERE owner_type = 'user' AND owner_id = ?`, ownerID)
	if err != nil {
		slog.Warn("onboarding: list projects failed", "owner_id", ownerID, "error", err)
	}
	for _, id := range projectIDs {
		if uerr := s.applyOnboardingProject(ctx, id, opts); uerr == nil {
			projects++
		} else {
			slog.Warn("onboarding: update project failed", "project_id", id, "error", uerr)
		}
	}

	sessionIDs, err := s.ownerRowIDs(ctx, `SELECT id FROM sessions WHERE owner_type = 'user' AND owner_id = ?`, ownerID)
	if err != nil {
		slog.Warn("onboarding: list sessions failed", "owner_id", ownerID, "error", err)
	}
	for _, id := range sessionIDs {
		if processedSessions[id] {
			continue
		}
		if aerr := s.applyOnboardingSession(ctx, id, opts); aerr == nil {
			sessions++
		} else {
			slog.Warn("onboarding: update session failed", "session_id", id, "error", aerr)
		}
	}
	return bots, projects, sessions
}

func (s *EnvProviderService) applyOnboardingProject(ctx context.Context, projectID int64, opts onboardingOwnerBinding) error {
	if s.db == nil {
		return errors.New("db unavailable")
	}
	if opts.clearProvider {
		_, err := s.db.ExecContext(ctx,
			`UPDATE projects SET default_cli_type = ?, env_provider_id = NULL, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			opts.cliType, projectID)
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE projects SET default_cli_type = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		opts.cliType, projectID); err != nil {
		return err
	}
	if opts.providerID > 0 {
		_, err := s.db.ExecContext(ctx,
			`UPDATE projects SET env_provider_id = ?, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ? AND env_provider_id IS NULL AND COALESCE(env_provider_group, '') = ''`,
			opts.providerID, projectID)
		return err
	}
	return nil
}

func (s *EnvProviderService) applyOnboardingSession(ctx context.Context, sessionID int64, opts onboardingOwnerBinding) error {
	if s.db == nil {
		return errors.New("db unavailable")
	}
	if opts.clearProvider {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE sessions SET cli_type = ?, env_provider_id = NULL, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			opts.cliType, sessionID); err != nil {
			return err
		}
	} else {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE sessions SET cli_type = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			opts.cliType, sessionID); err != nil {
			return err
		}
		if opts.providerID > 0 {
			if _, err := s.db.ExecContext(ctx,
				`UPDATE sessions SET env_provider_id = ?, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ? AND env_provider_id IS NULL AND COALESCE(env_provider_group, '') = ''`,
				opts.providerID, sessionID); err != nil {
				return err
			}
		}
	}
	if opts.model != "" {
		return s.q.SetSessionEnv(ctx, store.SetSessionEnvParams{
			SessionID: sessionID,
			Key:       "NIUNIU_MODEL",
			Value:     opts.model,
		})
	}
	return nil
}

func (s *EnvProviderService) ownerRowIDs(ctx context.Context, query string, ownerID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, query, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// mergeOnboardingBotSettings writes the runtime cli_type (and optional model)
// into Bot settings and applies the provider binding policy: API onboarding
// binds the provider only when the bot had no binding yet; subscription
// onboarding removes the provider binding entirely.
func mergeOnboardingBotSettings(settings string, opts onboardingOwnerBinding) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(settings) != "" {
		if err := json.Unmarshal([]byte(settings), &obj); err != nil {
			return "", err
		}
		if obj == nil {
			obj = map[string]any{}
		}
	}
	if opts.clearProvider {
		delete(obj, "env_provider_id")
		delete(obj, "env_provider_group")
		delete(obj, "env_provider_mode")
	} else if opts.providerID > 0 {
		binding := resolveBotEnvProviderBinding(settings)
		if binding.Mode != BotEnvProviderModeNone && binding.ProviderID <= 0 && binding.Group == "" {
			obj["env_provider_mode"] = BotEnvProviderModeProvider
			obj["env_provider_id"] = opts.providerID
			delete(obj, "env_provider_group")
		}
	}
	if opts.cliType != "" {
		obj["cli_type"] = opts.cliType
	}
	if opts.model != "" {
		obj["model"] = opts.model
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
