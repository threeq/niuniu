package service

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// EnvProviderService manages unified subscription-platform configs. A provider
// holds natural model-endpoint fields (a base_url per protocol, model, per-tier
// models) plus an API key that is a "${ACCOUNT:<name>}" reference to an
// env_accounts row (the credential always lives in an account, never inline).
// Expand (delegated to sceneenv.ExpandProvider) turns those fields into the
// correct environment key/value pair for a target agent, so the user configures
// endpoints once per protocol instead of hand-writing raw env var names per agent.
type EnvProviderService struct {
	q     *store.Queries
	db    *store.DB
	authz *Authz
}

func NewEnvProviderService(q *store.Queries, db *sql.DB, authz *Authz) *EnvProviderService {
	return &EnvProviderService{q: q, db: store.Wrap(db), authz: authz}
}

// Agent CLI-type keys (mirror adapter.Type values). The empty/default string
// means "Claude Code".
const (
	CLILauncherClaude = sceneenv.CLIClaude
	CLILauncherCodex  = sceneenv.CLICodex
	CLILauncherQwen   = sceneenv.CLIQwen
	CLILauncherOmp    = sceneenv.CLIOmp
	CLILauncherGoose  = sceneenv.CLIGoose
)

func (s *EnvProviderService) List(ctx context.Context) ([]store.EnvProvider, error) {
	return s.q.ListEnvProviders(ctx)
}

func (s *EnvProviderService) ListForUser(ctx context.Context, userID int64) ([]store.EnvProvider, error) {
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

func (s *EnvProviderService) Get(ctx context.Context, id int64) (store.EnvProvider, error) {
	return s.q.GetEnvProvider(ctx, id)
}

func (s *EnvProviderService) Create(ctx context.Context, p store.EnvProvider) (store.EnvProvider, error) {
	return s.q.CreateEnvProvider(ctx, store.CreateEnvProviderParams{
		Name:          p.Name,
		Platform:      p.Platform,
		Description:   p.Description,
		BaseUrls:      p.BaseUrls,
		ApiKey:        p.ApiKey,
		Model:         p.Model,
		HaikuModel:    p.HaikuModel,
		SonnetModel:   p.SonnetModel,
		OpusModel:     p.OpusModel,
		SubagentModel: p.SubagentModel,
		CodexModel:    p.CodexModel,
		ExtraEnv:      p.ExtraEnv,
		ContextWindow: p.ContextWindow,
		GroupName:     p.GroupName,
		GroupPosition: s.nextGroupPosition(ctx, 0, p.GroupName, p.GroupPosition),
		Enabled:       p.Enabled,
		OwnerType:     p.OwnerType,
		OwnerID:       p.OwnerID,
	})
}

func (s *EnvProviderService) Update(ctx context.Context, id int64, p store.EnvProvider) error {
	// Group order is managed ONLY by the reorder endpoint — the edit dialog
	// never changes it. Same group → keep the current position; joining a group
	// → append to the end (position 0 would jump ahead of ordered members);
	// leaving a group → 0. The caller's GroupPosition (often a stale value from
	// the previous group) is deliberately ignored.
	var pos int64
	if cur, err := s.q.GetEnvProvider(ctx, id); err == nil && p.GroupName != "" && cur.GroupName == p.GroupName {
		pos = cur.GroupPosition
	} else {
		pos = s.nextGroupPosition(ctx, id, p.GroupName, 0)
	}
	return s.q.UpdateEnvProvider(ctx, store.UpdateEnvProviderParams{
		ID:            id,
		Name:          p.Name,
		Platform:      p.Platform,
		Description:   p.Description,
		BaseUrls:      p.BaseUrls,
		ApiKey:        p.ApiKey,
		Model:         p.Model,
		HaikuModel:    p.HaikuModel,
		SonnetModel:   p.SonnetModel,
		OpusModel:     p.OpusModel,
		SubagentModel: p.SubagentModel,
		CodexModel:    p.CodexModel,
		ExtraEnv:      p.ExtraEnv,
		ContextWindow: p.ContextWindow,
		GroupName:     p.GroupName,
		GroupPosition: pos,
		Enabled:       p.Enabled,
	})
}

// nextGroupPosition returns the explicit position when set (>0); otherwise
// max(group_position)+1 within groupName, so a provider joining a group lands
// at the END of the manual order — exactly where the settings UI shows it —
// instead of position 0 (first). excludeID (0 for create, self for update)
// keeps a member's own old position out of the max when moving within a group.
func (s *EnvProviderService) nextGroupPosition(ctx context.Context, excludeID int64, groupName string, explicit int64) int64 {
	if explicit > 0 || groupName == "" {
		return explicit
	}
	max, err := s.q.MaxEnvProviderGroupPosition(ctx, store.MaxEnvProviderGroupPositionParams{
		GroupName: groupName,
		ID:        excludeID,
	})
	if err != nil {
		return explicit // best-effort: fall back to the raw value
	}
	return max + 1
}

// ClearCooldown removes a provider's rate-limit cooldown so it becomes eligible
// again immediately (e.g. the user re-keyed the account or the platform reset
// earlier than the parsed 429 reset time). No-op when there is no cooldown.
//
// This also closes the provider's open rate-limit episode, flagged as manually
// cleared: from the log's point of view the block ended when the user lifted it,
// not when the platform's reset_at would have arrived. Without this the episode
// would stay open until the next spawn and overstate the blocked duration.
func (s *EnvProviderService) ClearCooldown(ctx context.Context, id int64) error {
	if err := s.q.ClearProviderCooldown(ctx, id); err != nil {
		return err
	}
	// Best-effort: the cooldown is already lifted, so a logging failure must not
	// surface as a failed user action.
	if err := s.q.ResumeProviderRateLimitEvents(ctx, store.ResumeProviderRateLimitEventsParams{
		ResumedAt:       sql.NullTime{Time: time.Now().UTC(), Valid: true},
		ClearedManually: 1,
		ProviderID:      id,
	}); err != nil {
		slog.Warn("close provider rate-limit episode on manual clear failed", "provider_id", id, "error", err)
	}
	return nil
}

// SetEnabled flips a provider's manual on/off switch. enabled=false takes the
// provider out of rotation (group fallback and binding both skip it) until the
// user re-enables it.
func (s *EnvProviderService) SetEnabled(ctx context.Context, id int64, enabled bool) error {
	v := int64(0)
	if enabled {
		v = 1
	}
	return s.q.SetProviderEnabled(ctx, store.SetProviderEnabledParams{ID: id, Enabled: v})
}

// ReorderGroup sets the manual order of providers within a group from an
// ordered id list: ordered_ids[i] gets group_position i+1 (smaller = preferred
// fallback first). Providers in the group not listed keep their current
// position (ties break by id). Callers are expected to send the full ordered
// group list.
func (s *EnvProviderService) ReorderGroup(ctx context.Context, groupName string, orderedIDs []int64) error {
	if groupName == "" {
		return nil
	}
	for i, id := range orderedIDs {
		if err := s.q.SetProviderGroupPosition(ctx, store.SetProviderGroupPositionParams{
			ID:            id,
			GroupPosition: int64(i + 1),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *EnvProviderService) Delete(ctx context.Context, id int64) error {
	// Deleting a provider must not leave workspaces/projects pointing at the
	// dead id, nor leave provider-derived env materialized in workspace_env or
	// a generated provider CODEX_HOME behind — otherwise the "cleaned up"
	// provider keeps feeding the agent (Codex then fails e.g. with a provider
	// model against a ChatGPT account). Unbind + prune first, then delete.
	if s.db != nil {
		groupName := ""
		if p, err := s.q.GetEnvProvider(ctx, id); err == nil {
			groupName = p.GroupName
		}
		for _, wsID := range s.boundWorkspaceIDs(ctx, id, groupName) {
			oldEnv := sceneenv.ActiveProviderEnv(ctx, s.q, wsID)
			cleanupWorkspaceProviderResidue(ctx, s.q, wsID, oldEnv)
			if err := unbindWorkspaceProvider(ctx, s.q, wsID); err != nil {
				slog.Warn("env provider delete: unbind workspace failed",
					"provider_id", id, "workspace_id", wsID, "error", err)
			}
		}
		for _, projectID := range s.boundProjectIDs(ctx, id) {
			if err := unbindProjectProvider(ctx, s.q, projectID); err != nil {
				slog.Warn("env provider delete: unbind project failed",
					"provider_id", id, "project_id", projectID, "error", err)
			}
		}
	}
	return s.q.DeleteEnvProvider(ctx, id)
}

// boundWorkspaceIDs lists workspaces whose provider binding references id
// (directly or through its provider group).
func (s *EnvProviderService) boundWorkspaceIDs(ctx context.Context, providerID int64, groupName string) []int64 {
	var ids []int64
	if groupName != "" {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id FROM sessions WHERE env_provider_id = ? OR (env_provider_group <> '' AND env_provider_group = ?)`,
			providerID, groupName)
		if err != nil {
			slog.Warn("env provider delete: list bound workspaces failed", "provider_id", providerID, "error", err)
			return ids
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err == nil {
				ids = append(ids, id)
			}
		}
		return ids
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM sessions WHERE env_provider_id = ?`, providerID)
	if err != nil {
		slog.Warn("env provider delete: list bound workspaces failed", "provider_id", providerID, "error", err)
		return ids
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// boundProjectIDs lists projects whose default provider binding references id.
func (s *EnvProviderService) boundProjectIDs(ctx context.Context, providerID int64) []int64 {
	var ids []int64
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM projects WHERE env_provider_id = ?`, providerID)
	if err != nil {
		slog.Warn("env provider delete: list bound projects failed", "provider_id", providerID, "error", err)
		return ids
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// Expand turns a provider's natural fields into the environment key/value pair
// for the given agent CLI type. The protocol is derived from the agent's
// cliType (claude→anthropic, others→openai) and the base_url is looked up from
// the provider's per-protocol base_urls map; the agent cliKey only adds
// per-agent extras (e.g. Codex reads NIUNIU_MODEL). preserveRef=false resolves a "${ACCOUNT:<name>}"
// api_key to the account's literal key (used for previews); preserveRef=true
// keeps the reference for runtime substitution. See sceneenv.ExpandProvider.
func (s *EnvProviderService) Expand(ctx context.Context, p store.EnvProvider, cliKey string, accounts []store.EnvAccount, preserveRef bool) map[string]string {
	return sceneenv.ExpandProvider(p, cliKey, accounts, preserveRef)
}

// SeedDefaults seeds a small set of system-wide (owner_id=0) providers for the
// platforms the default env presets reference, with the well-known endpoints
// and default models so a fresh install has somewhere to attach an account.
// Providers are created only if their name is absent; existing rows (including
// user-edited ones) are never overwritten.
func (s *EnvProviderService) SeedDefaults(ctx context.Context) error {
	providers, err := s.q.ListEnvProviders(ctx)
	if err != nil {
		return err
	}
	existing := make(map[string]bool, len(providers))
	for _, p := range providers {
		existing[p.Name] = true
	}

	for _, preset := range EnvPlatformPresets() {
		name := preset.AccountName
		if existing[name] {
			continue
		}
		d := store.CreateEnvProviderParams{
			Name:          name,
			Platform:      preset.ID,
			Description:   preset.Description,
			BaseUrls:      presetJSONObject(preset.BaseURLs),
			ApiKey:        "${ACCOUNT:" + name + "}",
			Model:         preset.Model,
			HaikuModel:    preset.HaikuModel,
			SonnetModel:   preset.SonnetModel,
			OpusModel:     preset.OpusModel,
			SubagentModel: preset.SubagentModel,
			CodexModel:    preset.CodexModel,
			ExtraEnv:      presetJSONObject(preset.ExtraEnv),
			ContextWindow: preset.ContextWindow,
			Enabled:       1,
			OwnerType:     "user",
			OwnerID:       0,
		}
		if _, err := s.q.CreateEnvProvider(ctx, d); err != nil {
			slog.Warn("seed env provider failed", "name", d.Name, "error", err)
		}
	}
	return nil
}
