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
	CLIType       string
	Model         string
	BoundBots     int
	BoundProjects int
	BoundSessions int
}

// ApplySubscriptionOnboarding is the subscription-account counterpart of
// ApplyOnboarding: instead of creating an API account/provider it binds the
// caller's bots, projects and sessions to the chosen local CLI subscription
// (claude / codex): sets cli_type, clears any API provider binding so the host
// CLI login is used, and writes NIUNIU_MODEL to each session's explicit env so
// the chosen model reaches the CLI spawn (--model).
func (s *EnvProviderService) ApplySubscriptionOnboarding(ctx context.Context, userID int64, platform, model string) (SubscriptionOnboardingResult, error) {
	preset, ok := FindCliSubscriptionPlatform(strings.TrimSpace(platform))
	if !ok {
		return SubscriptionOnboardingResult{}, ErrEnvPlatformPresetUnknown
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = preset.DefaultModel
	}
	ownerID := userID
	if ownerID < 0 {
		ownerID = 0
	}
	res := SubscriptionOnboardingResult{CLIType: preset.CliType, Model: model}
	processedSessions := map[int64]bool{}

	// Bots: update settings (cli_type + model, drop provider binding) and the
	// bot's main session (cli_type + NIUNIU_MODEL, clear provider binding).
	bots, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{OwnerType: "user", OwnerID: ownerID})
	if err != nil {
		slog.Warn("subscription onboarding: list bots failed", "owner_id", ownerID, "error", err)
	}
	for _, b := range bots {
		settings, serr := withSubscriptionSettings(b.Settings, preset.CliType, model)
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
			slog.Warn("subscription onboarding: update bot settings failed", "bot_id", b.ID, "error", uerr)
			continue
		}
		res.BoundBots++
		if b.MainSessionID.Valid {
			processedSessions[b.MainSessionID.Int64] = true
			if aerr := s.applySubscriptionToSession(ctx, b.MainSessionID.Int64, preset.CliType, model); aerr == nil {
				res.BoundSessions++
			}
		}
	}

	if s.db == nil {
		return res, nil
	}

	projectIDs, err := s.ownerRowIDs(ctx, `SELECT id FROM projects WHERE owner_type = 'user' AND owner_id = ?`, ownerID)
	if err != nil {
		slog.Warn("subscription onboarding: list projects failed", "owner_id", ownerID, "error", err)
	}
	for _, id := range projectIDs {
		if _, uerr := s.db.ExecContext(ctx,
			`UPDATE projects SET default_cli_type = ?, env_provider_id = NULL, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			preset.CliType, id); uerr == nil {
			res.BoundProjects++
		} else {
			slog.Warn("subscription onboarding: update project failed", "project_id", id, "error", uerr)
		}
	}

	sessionIDs, err := s.ownerRowIDs(ctx, `SELECT id FROM sessions WHERE owner_type = 'user' AND owner_id = ?`, ownerID)
	if err != nil {
		slog.Warn("subscription onboarding: list sessions failed", "owner_id", ownerID, "error", err)
	}
	for _, id := range sessionIDs {
		if processedSessions[id] {
			continue
		}
		if aerr := s.applySubscriptionToSession(ctx, id, preset.CliType, model); aerr == nil {
			res.BoundSessions++
		} else {
			slog.Warn("subscription onboarding: update session failed", "session_id", id, "error", aerr)
		}
	}
	return res, nil
}

func (s *EnvProviderService) applySubscriptionToSession(ctx context.Context, sessionID int64, cliType, model string) error {
	if s.db == nil {
		return errors.New("db unavailable")
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET cli_type = ?, env_provider_id = NULL, env_provider_group = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		cliType, sessionID); err != nil {
		return err
	}
	return s.q.SetSessionEnv(ctx, store.SetSessionEnvParams{
		SessionID: sessionID,
		Key:       "NIUNIU_MODEL",
		Value:     model,
	})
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

// withSubscriptionSettings writes cli_type/model into a Bot settings JSON
// object and strips any API provider binding (mutually exclusive with the CLI
// subscription login path).
func withSubscriptionSettings(settings, cliType, model string) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(settings) != "" {
		if err := json.Unmarshal([]byte(settings), &obj); err != nil {
			return "", err
		}
		if obj == nil {
			obj = map[string]any{}
		}
	}
	obj["cli_type"] = cliType
	if model != "" {
		obj["model"] = model
	}
	delete(obj, "env_provider_id")
	delete(obj, "env_provider_group")
	out, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
