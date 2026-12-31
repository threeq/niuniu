package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrEnvPlatformPresetUnknown is returned when onboarding references a
// platform that is not part of the built-in preset registry.
var ErrEnvPlatformPresetUnknown = errors.New("unknown env platform preset")

// ErrEnvOnboardingAPIKeyRequired is returned when onboarding is submitted
// without an API key.
var ErrEnvOnboardingAPIKeyRequired = errors.New("api key is required")

// EnvOnboardingResult summarizes what the first-use onboarding flow created or
// updated and how many existing bindings it filled in.
type EnvOnboardingResult struct {
	Provider      store.EnvProvider
	Account       store.EnvAccount
	BoundBots     int
	BoundProjects int
	BoundSessions int
}

// ApplyOnboarding is the backend half of the first-use provider onboarding:
// given a built-in platform template, a pasted API key and an optional model
// override, it creates or updates the platform's account + provider (reusing
// existing same-platform rows so the seeded defaults get their key filled in
// instead of duplicating), then binds the provider to the caller's unbound
// bots, projects and sessions via the existing provider-binding columns.
func (s *EnvProviderService) ApplyOnboarding(ctx context.Context, userID int64, platform, apiKey, model, name, accountName string) (EnvOnboardingResult, error) {
	preset, ok := FindEnvPlatformPreset(strings.TrimSpace(platform))
	if !ok {
		return EnvOnboardingResult{}, ErrEnvPlatformPresetUnknown
	}
	apiKey = strings.TrimSpace(apiKey)
	model = strings.TrimSpace(model)
	if model == "" {
		model = preset.Model
	}
	if strings.TrimSpace(name) == "" {
		name = preset.AccountName
	}
	accountName = strings.TrimSpace(accountName)
	if accountName == "" {
		accountName = preset.AccountName
	}
	ownerID := userID
	if ownerID < 0 {
		ownerID = 0
	}
	if apiKey == "" {
		// Onboarding may reuse an existing account selected by the user
		// without re-pasting its key.
		accounts, err := s.listOnboardingAccounts(ctx, ownerID)
		if err != nil {
			return EnvOnboardingResult{}, err
		}
		if existing := findOnboardingAccount(accounts, ownerID, accountName); existing != nil {
			apiKey = strings.TrimSpace(existing.ApiKey)
		}
	}
	if apiKey == "" {
		return EnvOnboardingResult{}, ErrEnvOnboardingAPIKeyRequired
	}

	account, err := s.upsertPresetAccount(ctx, ownerID, preset, accountName, apiKey)
	if err != nil {
		return EnvOnboardingResult{}, err
	}
	provider, err := s.upsertPresetProvider(ctx, ownerID, preset, name, model, account.Name)
	if err != nil {
		return EnvOnboardingResult{}, err
	}

	result := EnvOnboardingResult{Provider: provider, Account: account}
	result.BoundBots, result.BoundSessions = s.bindOnboardingBots(ctx, ownerID, provider.ID)
	result.BoundProjects = s.bindOnboardingProjects(ctx, ownerID, provider.ID)
	result.BoundSessions += s.bindOnboardingSessions(ctx, ownerID, provider.ID)
	return result, nil
}

func (s *EnvProviderService) listOnboardingAccounts(ctx context.Context, userID int64) ([]store.EnvAccount, error) {
	if userID > 0 && s.authz != nil {
		owners, err := s.authz.Accessible(ctx, userID)
		if err != nil {
			return nil, err
		}
		orgIDs := owners.OrgIDs
		if len(orgIDs) == 0 {
			orgIDs = []int64{-1}
		}
		return s.q.ListEnvAccountsForOwners(ctx, store.ListEnvAccountsForOwnersParams{
			OwnerID: owners.UserID,
			OrgIds:  orgIDs,
		})
	}
	return s.q.ListEnvAccounts(ctx)
}

func (s *EnvProviderService) listOnboardingProviders(ctx context.Context, userID int64) ([]store.EnvProvider, error) {
	if userID > 0 && s.authz != nil {
		owners, err := s.authz.Accessible(ctx, userID)
		if err != nil {
			return nil, err
		}
		orgIDs := owners.OrgIDs
		if len(orgIDs) == 0 {
			orgIDs = []int64{-1}
		}
		return s.q.ListEnvProvidersForOwners(ctx, store.ListEnvProvidersForOwnersParams{
			OwnerID: owners.UserID,
			OrgIds:  orgIDs,
		})
	}
	return s.q.ListEnvProviders(ctx)
}

func findOnboardingAccount(accounts []store.EnvAccount, ownerID int64, accountName string) *store.EnvAccount {
	var fallback *store.EnvAccount
	for i := range accounts {
		a := accounts[i]
		if a.Name != accountName {
			continue
		}
		if a.OwnerType == "user" && a.OwnerID == ownerID {
			return &accounts[i]
		}
		if fallback == nil {
			fallback = &accounts[i]
		}
	}
	return fallback
}

func (s *EnvProviderService) upsertPresetAccount(ctx context.Context, ownerID int64, preset EnvPlatformPreset, accountName, apiKey string) (store.EnvAccount, error) {
	accounts, err := s.listOnboardingAccounts(ctx, ownerID)
	if err != nil {
		return store.EnvAccount{}, err
	}
	existing := findOnboardingAccount(accounts, ownerID, accountName)
	if existing != nil {
		platform := existing.Platform
		if platform == "" {
			platform = preset.ID
		}
		description := existing.Description
		if description == "" {
			description = preset.Description
		}
		if err := s.q.UpdateEnvAccount(ctx, store.UpdateEnvAccountParams{
			ID:          existing.ID,
			Name:        existing.Name,
			Platform:    platform,
			Description: description,
			ApiKey:      apiKey,
			Slug:        existing.Slug,
		}); err != nil {
			return store.EnvAccount{}, err
		}
		return s.q.GetEnvAccount(ctx, existing.ID)
	}
	return s.q.CreateEnvAccount(ctx, store.CreateEnvAccountParams{
		Name:        accountName,
		Platform:    preset.ID,
		Description: preset.Description,
		ApiKey:      apiKey,
		OwnerType:   "user",
		OwnerID:     ownerID,
		Slug:        preset.ID,
	})
}

func (s *EnvProviderService) upsertPresetProvider(ctx context.Context, ownerID int64, preset EnvPlatformPreset, name, model, accountName string) (store.EnvProvider, error) {
	providers, err := s.listOnboardingProviders(ctx, ownerID)
	if err != nil {
		return store.EnvProvider{}, err
	}
	var own, system *store.EnvProvider
	for i := range providers {
		p := providers[i]
		if p.OwnerType != "user" {
			continue
		}
		if p.OwnerID == ownerID && (p.Platform == preset.ID || p.Name == name) && own == nil {
			own = &p
			continue
		}
		if p.OwnerID == 0 && p.Platform == preset.ID && system == nil {
			system = &p
		}
	}
	existing := own
	if existing == nil {
		existing = system
	}

	baseURLs := presetJSONObject(preset.BaseURLs)
	extraEnv := presetJSONObject(preset.ExtraEnv)
	apiKeyRef := "${ACCOUNT:" + accountName + "}"
	if existing != nil {
		description := existing.Description
		if strings.TrimSpace(description) == "" {
			description = preset.Description
		}
		updated := store.EnvProvider{
			ID:            existing.ID,
			Name:          existing.Name,
			Platform:      preset.ID,
			Description:   description,
			BaseUrls:      baseURLs,
			ApiKey:        apiKeyRef,
			Model:         model,
			HaikuModel:    preset.HaikuModel,
			SonnetModel:   preset.SonnetModel,
			OpusModel:     preset.OpusModel,
			SubagentModel: preset.SubagentModel,
			CodexModel:    preset.CodexModel,
			ExtraEnv:      extraEnv,
			ContextWindow: preset.ContextWindow,
			GroupName:     existing.GroupName,
			GroupPosition: existing.GroupPosition,
			Enabled:       1,
			Slug:          existing.Slug,
		}
		if err := s.q.UpdateEnvProvider(ctx, store.UpdateEnvProviderParams{
			ID:            updated.ID,
			Name:          updated.Name,
			Platform:      updated.Platform,
			Description:   updated.Description,
			BaseUrls:      updated.BaseUrls,
			ApiKey:        updated.ApiKey,
			Model:         updated.Model,
			CodexModel:    updated.CodexModel,
			HaikuModel:    updated.HaikuModel,
			SonnetModel:   updated.SonnetModel,
			OpusModel:     updated.OpusModel,
			SubagentModel: updated.SubagentModel,
			ExtraEnv:      updated.ExtraEnv,
			ContextWindow: updated.ContextWindow,
			GroupName:     updated.GroupName,
			GroupPosition: updated.GroupPosition,
			Enabled:       updated.Enabled,
			Slug:          updated.Slug,
		}); err != nil {
			return store.EnvProvider{}, err
		}
		return s.q.GetEnvProvider(ctx, updated.ID)
	}

	created, err := s.q.CreateEnvProvider(ctx, store.CreateEnvProviderParams{
		Name:          name,
		Platform:      preset.ID,
		Description:   preset.Description,
		BaseUrls:      baseURLs,
		ApiKey:        apiKeyRef,
		Model:         model,
		HaikuModel:    preset.HaikuModel,
		SonnetModel:   preset.SonnetModel,
		OpusModel:     preset.OpusModel,
		SubagentModel: preset.SubagentModel,
		CodexModel:    preset.CodexModel,
		ExtraEnv:      extraEnv,
		ContextWindow: preset.ContextWindow,
		Enabled:       1,
		OwnerType:     "user",
		OwnerID:       ownerID,
		Slug:          preset.ID,
	})
	if err != nil {
		return store.EnvProvider{}, err
	}
	return created, nil
}

// bindOnboardingBots binds the provider to the caller's bots that have no
// provider binding yet, mirroring BotService's settings→main-workspace sync
// (settings.env_provider_id drives task workspaces; the main session row gets
// env_provider_id directly).
func (s *EnvProviderService) bindOnboardingBots(ctx context.Context, ownerID, providerID int64) (bots int, sessions int) {
	rows, err := s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{OwnerType: "user", OwnerID: ownerID})
	if err != nil {
		slog.Warn("onboarding: list bots failed", "owner_id", ownerID, "error", err)
		return 0, 0
	}
	for _, b := range rows {
		if pid, grp := botEnvProviderBinding(b.Settings); pid > 0 || grp != "" {
			continue
		}
		settings, err := withEnvProviderSetting(b.Settings, providerID)
		if err != nil {
			continue
		}
		if _, err := s.q.UpdateBot(ctx, store.UpdateBotParams{
			ID:               b.ID,
			Name:             b.Name,
			Description:      b.Description,
			Avatar:           b.Avatar,
			DefaultProjectID: b.DefaultProjectID,
			Status:           b.Status,
			Settings:         settings,
		}); err != nil {
			slog.Warn("onboarding: update bot settings failed", "bot_id", b.ID, "error", err)
			continue
		}
		bots++
		if b.MainSessionID.Valid {
			if err := s.q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
				ID:            b.MainSessionID.Int64,
				EnvProviderID: sql.NullInt64{Int64: providerID, Valid: true},
			}); err == nil {
				sessions++
			}
		}
	}
	return bots, sessions
}

func (s *EnvProviderService) bindOnboardingProjects(ctx context.Context, ownerID, providerID int64) int {
	if s.db == nil {
		return 0
	}
	ids, err := s.unboundOwnerIDs(ctx, `SELECT id FROM projects WHERE owner_type = 'user' AND owner_id = ? AND env_provider_id IS NULL AND COALESCE(env_provider_group, '') = ''`, ownerID)
	if err != nil {
		slog.Warn("onboarding: list unbound projects failed", "owner_id", ownerID, "error", err)
		return 0
	}
	bound := 0
	for _, id := range ids {
		if err := s.q.SetProjectEnvProvider(ctx, store.SetProjectEnvProviderParams{
			ID:            id,
			EnvProviderID: sql.NullInt64{Int64: providerID, Valid: true},
		}); err == nil {
			bound++
		}
	}
	return bound
}

func (s *EnvProviderService) bindOnboardingSessions(ctx context.Context, ownerID, providerID int64) int {
	if s.db == nil {
		return 0
	}
	ids, err := s.unboundOwnerIDs(ctx, `SELECT id FROM sessions WHERE owner_type = 'user' AND owner_id = ? AND env_provider_id IS NULL AND COALESCE(env_provider_group, '') = ''`, ownerID)
	if err != nil {
		slog.Warn("onboarding: list unbound sessions failed", "owner_id", ownerID, "error", err)
		return 0
	}
	bound := 0
	for _, id := range ids {
		if err := s.q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
			ID:            id,
			EnvProviderID: sql.NullInt64{Int64: providerID, Valid: true},
		}); err == nil {
			bound++
		}
	}
	return bound
}

func (s *EnvProviderService) unboundOwnerIDs(ctx context.Context, query string, ownerID int64) ([]int64, error) {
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

// withEnvProviderSetting writes env_provider_id into a Bot settings JSON object
// while preserving every other key and clearing any group binding (the two are
// mutually exclusive).
func withEnvProviderSetting(settings string, providerID int64) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(settings) != "" {
		if err := json.Unmarshal([]byte(settings), &obj); err != nil {
			return "", err
		}
		if obj == nil {
			obj = map[string]any{}
		}
	}
	obj["env_provider_id"] = providerID
	delete(obj, "env_provider_group")
	out, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
