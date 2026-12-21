// Package sceneenv resolves a workspace's scene-projected environment variables
// and overlays them under the workspace's explicit env vars.
//
// A scene can declare env_preset assets (KEY=VALUE groups). On projection those
// presets are imported into the owner's env_presets library, but that import
// does NOT make them active in the workspace agent's process — every agent
// spawn path reads only workspace_env. This package bridges that gap: it reads
// the cached scene projection (workspace_scene_projection.projected_definition)
// and merges the scene-declared variables UNDER the explicit workspace_env rows,
// so a mounted scene's env vars actually reach the agent while any value the
// user set directly on the workspace still wins.
//
// It lives in its own leaf package (importing only store) because both the
// service layer (PTY agent) and the agentproxy layer (chat agent) must call it,
// and service already imports agentproxy — a shared helper in either of those
// packages would create an import cycle.
package sceneenv

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Querier is the subset of *store.Queries this package needs. *store.Queries
// satisfies it, and tests can supply a fake.
type Querier interface {
	ListWorkspaceEnv(ctx context.Context, workspaceID int64) ([]store.WorkspaceEnv, error)
	GetProjection(ctx context.Context, workspaceID int64) (store.WorkspaceSceneProjection, error)
	GetWorkspace(ctx context.Context, id int64) (store.Workspace, error)
	// ListEnvAccountsForOwners / ListEnvProvidersForOwners scope to the owner
	// (personal id + member orgs + system-wide owner_id=0 defaults). Resolve uses
	// these instead of the global ListEnv* so a workspace only ever resolves
	// ${ACCOUNT:<name>} against its own owner's accounts — never another
	// tenant's. See Resolve.
	ListEnvAccountsForOwners(ctx context.Context, arg store.ListEnvAccountsForOwnersParams) ([]store.EnvAccount, error)
	ListEnvProvidersForOwners(ctx context.Context, arg store.ListEnvProvidersForOwnersParams) ([]store.EnvProvider, error)
	GetEnvProvider(ctx context.Context, id int64) (store.EnvProvider, error)
	GetWorkspaceCliType(ctx context.Context, workspaceID int64) (string, error)
	GetWorkspaceEnvProviderID(ctx context.Context, workspaceID int64) (int64, error)
	// SetProviderCooldown / ClearProviderCooldown persist a provider's
	// rate-limit cooldown (see MarkProviderCooldown). *store.Queries satisfies
	// this.
	SetProviderCooldown(ctx context.Context, arg store.SetProviderCooldownParams) error
	ClearProviderCooldown(ctx context.Context, id int64) error
}

// AccountRefPrefix is the placeholder an env value uses to reference a
// subscription-platform account's API key instead of embedding the secret
// inline, e.g. env value "${ACCOUNT:DeepSeek}" resolves to the api_key of the
// env_account named "DeepSeek". Env presets use this to keep credentials out of
// the readable config and let one account feed many presets/agents. The syntax
// is exact: the whole value must be "${ACCOUNT:<name>}".
const AccountRefPrefix = "${ACCOUNT:"

// envPresetAsset mirrors the wire shape of service.EnvPresetAsset — only the
// declared variables are needed. Decoded from the persisted projected_definition
// JSON, whose schema is stable.
type envPresetAsset struct {
	Env map[string]string `json:"env"`
}

// providerAsset references an env_providers row by its (globally unique) name.
// sceneenv expands it per the workspace's cli_type at resolve time.
type providerAsset struct {
	Name string `json:"name"`
}

type projectedDefinition struct {
	Assets struct {
		EnvPresets []envPresetAsset `json:"env_presets"`
		Providers  []providerAsset  `json:"providers"`
	} `json:"assets"`
}

// SceneProviders decodes the workspace's cached scene projection and returns the
// names of the provider assets it declares (empty on any failure/no projection).
func SceneProviders(ctx context.Context, q Querier, wsID int64) []string {
	row, err := q.GetProjection(ctx, wsID)
	if err != nil || row.ProjectedDefinition == "" {
		return nil
	}
	var def projectedDefinition
	if err := json.Unmarshal([]byte(row.ProjectedDefinition), &def); err != nil {
		return nil
	}
	out := make([]string, 0, len(def.Assets.Providers))
	for _, p := range def.Assets.Providers {
		if p.Name != "" {
			out = append(out, p.Name)
		}
	}
	return out
}

// SceneVars decodes the workspace's cached scene projection and returns the
// merged scene-declared env vars. Later env_preset entries override earlier ones
// (matching the projection's later-layer-wins merge order). Returns an empty map
// when no projection is cached, the cache is unreadable, or it declares no env
// presets — every failure mode degrades to "no scene env".
func SceneVars(ctx context.Context, q Querier, wsID int64) map[string]string {
	row, err := q.GetProjection(ctx, wsID)
	if err != nil || row.ProjectedDefinition == "" {
		return map[string]string{}
	}
	var def projectedDefinition
	if err := json.Unmarshal([]byte(row.ProjectedDefinition), &def); err != nil {
		return map[string]string{}
	}
	out := map[string]string{}
	for _, ep := range def.Assets.EnvPresets {
		for k, v := range ep.Env {
			out[k] = v
		}
	}
	return out
}

// Resolve returns the workspace's effective env, merged in this precedence
// (lowest → highest): the workspace's directly-bound provider
// (workspaces.env_provider_id / env_provider_group, expanded per cli_type),
// then scene-declared providers, then scene env_presets, then explicit
// workspace_env, then the bound provider's own keys re-applied last — the
// freshest provider resolution wins over workspace_env for the keys the
// provider emits (see below). This is the env source every agent spawn path
// should use instead of a bare ListWorkspaceEnv so mounted providers/scenes
// actually reach the agent.
//
// Any env value that is a "${ACCOUNT:<name>}" reference is then replaced with
// the referenced account's api_key (see SubstituteAccounts). Lookup failures
// keep the literal placeholder so the agent fails loudly if an account is
// missing. The merge is key-deduplicated (higher precedence wins) so no KEY
// appears twice.
func Resolve(ctx context.Context, q Querier, wsID int64) ([]store.WorkspaceEnv, error) {
	base, err := q.ListWorkspaceEnv(ctx, wsID)
	if err != nil {
		return nil, err
	}
	// Scope accounts/providers to the workspace's owner so ${ACCOUNT:<name>}
	// resolves only against this owner's accounts (+ system-wide owner_id=0
	// defaults), never another tenant's. For an org-owned workspace we pass
	// OwnerID=0 + OrgIds=[orgID] (matches defaults + that org only); for a
	// personal workspace OwnerID=ws.OwnerID + no orgs (personal + defaults).
	accountParams, providerParams := ownerScopeParams(ctx, q, wsID)
	accounts, _ := q.ListEnvAccountsForOwners(ctx, accountParams)
	cliType, _ := q.GetWorkspaceCliType(ctx, wsID)
	scene := SceneVars(ctx, q, wsID)
	merged := map[string]string{}

	// Bound provider (group-resolved when applicable). Its expanded keys are
	// re-applied AFTER workspace_env below, so the freshest resolution wins
	// over workspace-configured env for the keys the provider emits — a stale
	// ANTHROPIC_BASE_URL in workspace_env must not shadow the group's current
	// best member. Keys the provider does not emit keep their workspace_env
	// values. With no provider bound (boundEnv nil) the merge below is
	// byte-for-byte the historical behavior.
	var boundEnv map[string]string
	if p, ok := ActiveProvider(ctx, q, wsID); ok {
		boundEnv = ExpandProvider(p, cliType, accounts, true)
		for k, v := range boundEnv {
			merged[k] = v
		}
	}

	// Scene providers (by name).
	if names := SceneProviders(ctx, q, wsID); len(names) > 0 {
		var providers []store.EnvProvider
		if p, perr := q.ListEnvProvidersForOwners(ctx, providerParams); perr == nil {
			providers = p
		}
		for _, name := range names {
			var target *store.EnvProvider
			for i := range providers {
				if providers[i].Name == name {
					p := providers[i]
					target = &p
					break
				}
			}
			if target == nil {
				continue
			}
			for k, v := range ExpandProvider(*target, cliType, accounts, true) {
				merged[k] = v
			}
		}
	}

	// Scene env_presets.
	for k, v := range scene {
		merged[k] = v
	}

	// Explicit workspace_env (above scene layers; a bound provider's keys are re-applied after this, see boundEnv).
	for _, e := range base {
		merged[e.Key] = e.Value
	}

	// Highest: the bound provider's own keys, re-applied over workspace_env
	// (see boundEnv above). ${ACCOUNT:<name>} references are still preserved
	// here and substituted by SubstituteAccounts at return.
	for k, v := range boundEnv {
		merged[k] = v
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]store.WorkspaceEnv, 0, len(keys))
	for _, k := range keys {
		out = append(out, store.WorkspaceEnv{WorkspaceID: wsID, Key: k, Value: merged[k]})
	}
	return SubstituteAccounts(accounts, out), nil
}

// ActiveProviderEnv returns ONLY the env map contributed by the workspace's
// currently-active provider binding (direct provider or group fallback), with
// "${ACCOUNT:<name>}" references resolved the same way Resolve does. It returns
// nil when no provider is active. Used to detect and prune provider-derived
// rows that old settings dialogs materialized into workspace_env, so provider
// config/credentials do not outlive an unbind or provider deletion.
func ActiveProviderEnv(ctx context.Context, q Querier, wsID int64) map[string]string {
	p, ok := ActiveProvider(ctx, q, wsID)
	if !ok {
		return nil
	}
	accountParams, _ := ownerScopeParams(ctx, q, wsID)
	accounts, _ := q.ListEnvAccountsForOwners(ctx, accountParams)
	cliType, _ := q.GetWorkspaceCliType(ctx, wsID)
	raw := ExpandProvider(p, cliType, accounts, true)
	if len(raw) == 0 {
		return nil
	}
	rows := make([]store.WorkspaceEnv, 0, len(raw))
	for k, v := range raw {
		rows = append(rows, store.WorkspaceEnv{WorkspaceID: wsID, Key: k, Value: v})
	}
	resolved := SubstituteAccounts(accounts, rows)
	out := make(map[string]string, len(resolved))
	for _, e := range resolved {
		out[e.Key] = e.Value
	}
	return out
}

// SubstituteAccounts replaces any env value that is exactly "${ACCOUNT:<name>}"
// with the api_key of the account of that name. Values not shaped like an
// account reference pass through untouched. When an account is referenced but
// does not exist (or has an empty key) the placeholder is left in place so the
// agent fails loudly rather than silently using an empty credential. The input
// slice is not mutated; a new slice is returned.
func SubstituteAccounts(accounts []store.EnvAccount, rows []store.WorkspaceEnv) []store.WorkspaceEnv {
	if len(rows) == 0 {
		return rows
	}
	byName := make(map[string]string, len(accounts))
	for _, a := range accounts {
		byName[a.Name] = a.ApiKey
	}
	out := make([]store.WorkspaceEnv, len(rows))
	for i, e := range rows {
		out[i] = e
		if !isAccountRef(e.Value) {
			continue
		}
		name := e.Value[len(AccountRefPrefix) : len(e.Value)-1]
		if key, ok := byName[name]; ok && key != "" {
			out[i].Value = key
		}
	}
	return out
}

// isAccountRef reports whether v is exactly "${ACCOUNT:<name>}".
func isAccountRef(v string) bool {
	return len(v) > len(AccountRefPrefix)+1 &&
		strings.HasPrefix(v, AccountRefPrefix) &&
		strings.HasSuffix(v, "}") &&
		!strings.Contains(v[len(AccountRefPrefix):len(v)-1], "}")
}
