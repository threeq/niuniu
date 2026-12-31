package service

import (
	"context"
	"errors"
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
	CLIType       string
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
func (s *EnvProviderService) ApplyOnboarding(ctx context.Context, userID int64, platform, apiKey, model, name, accountName, cliType string) (EnvOnboardingResult, error) {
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

	runtime := strings.TrimSpace(cliType)
	if runtime == "" {
		runtime = "niuniu"
	}
	if _, ok := ValidCliTypes[runtime]; !ok || runtime == "" {
		return EnvOnboardingResult{}, ErrInvalidCliType
	}
	result := EnvOnboardingResult{Provider: provider, Account: account, CLIType: runtime}
	result.BoundBots, result.BoundProjects, result.BoundSessions = s.bindOnboardingOwner(ctx, ownerID, onboardingOwnerBinding{
		providerID:    provider.ID,
		cliType:       runtime,
		clearProvider: false,
	})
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
