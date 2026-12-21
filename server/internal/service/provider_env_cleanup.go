package service

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// pruneProviderDerivedWorkspaceEnv deletes explicit workspace_env rows whose
// key AND value exactly match the env a provider binding contributed. Historic
// settings dialogs loaded the RESOLVED env (provider + scene + explicit) and
// saved it back with the full-replace PUT, baking provider base_url/api_key/
// model (NIUNIU_MODEL/OPENAI_*) into workspace_env; after the provider was
// unbound or deleted those rows kept feeding the agent and broke Codex (e.g. a
// provider-only model sent to a ChatGPT-account session). Pruning on unbind /
// provider deletion removes that leftover without touching genuinely unrelated
// explicit vars.
func pruneProviderDerivedWorkspaceEnv(ctx context.Context, q *store.Queries, workspaceID int64, providerEnv map[string]string) {
	if q == nil || workspaceID <= 0 || len(providerEnv) == 0 {
		return
	}
	rows, err := q.ListWorkspaceEnv(ctx, workspaceID)
	if err != nil {
		slog.Warn("provider env cleanup: list workspace env failed",
			"workspace_id", workspaceID, "error", err)
		return
	}
	for _, row := range rows {
		val, ok := providerEnv[row.Key]
		if !ok || val == "" || val != row.Value {
			continue
		}
		if err := q.DeleteWorkspaceEnv(ctx, store.DeleteWorkspaceEnvParams{
			WorkspaceID: workspaceID,
			Key:         row.Key,
		}); err != nil {
			slog.Warn("provider env cleanup: delete stale env failed",
				"workspace_id", workspaceID, "key", row.Key, "error", err)
		}
	}
}

// cleanupWorkspaceProviderResidue removes everything a workspace's old
// provider binding could leave behind once the binding changes or is removed:
// materialized workspace_env rows and the generated provider CODEX_HOME.
func cleanupWorkspaceProviderResidue(ctx context.Context, q *store.Queries, workspaceID int64, oldProviderEnv map[string]string) {
	pruneProviderDerivedWorkspaceEnv(ctx, q, workspaceID, oldProviderEnv)
	agentproxy.RemoveCodexProviderHomeBestEffort(workspaceID)
}

// unbindWorkspaceProvider clears the workspace's direct provider binding.
func unbindWorkspaceProvider(ctx context.Context, q *store.Queries, workspaceID int64) error {
	return q.SetWorkspaceEnvProvider(ctx, store.SetWorkspaceEnvProviderParams{
		ID:            workspaceID,
		EnvProviderID: sql.NullInt64{},
	})
}

// unbindProjectProvider clears a project's default provider binding.
func unbindProjectProvider(ctx context.Context, q *store.Queries, projectID int64) error {
	return q.SetProjectEnvProvider(ctx, store.SetProjectEnvProviderParams{
		ID:            projectID,
		EnvProviderID: sql.NullInt64{},
	})
}
