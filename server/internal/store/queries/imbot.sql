-- IM Bot remote channels (Epic #555). All comments here are pure ASCII.
-- Channels are owner-level (owner_type, owner_id); a project sees its bots by
-- reverse lookup through the chats routed to it (project -> chat -> channel).

-- name: CreateIMBotChannel :one
INSERT INTO im_bot_channels (owner_type, owner_id, owner_actor_id, credential_fingerprint, channel_type, name, connection_mode, credential_enc, webhook_secret, status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetIMBotChannel :one
SELECT * FROM im_bot_channels WHERE id = ?;

-- name: ListIMBotChannelsByOwner :many
SELECT * FROM im_bot_channels WHERE owner_type = ? AND owner_id = ? ORDER BY created_at, id;

-- name: ListAllIMBotChannels :many
-- Global-admin scope: every bot regardless of owner (settings page aggregation).
SELECT * FROM im_bot_channels ORDER BY created_at, id;

-- name: GetIMBotChannelByFingerprint :one
SELECT * FROM im_bot_channels
WHERE owner_type = ? AND owner_id = ? AND channel_type = ? AND credential_fingerprint = ?;

-- name: ListIMBotChannelsMissingFingerprint :many
-- Channels created before the credential fingerprint existed. Startup backfills
-- their fingerprint so the one-bot-per-app UNIQUE constraint becomes enforceable.
SELECT * FROM im_bot_channels WHERE credential_fingerprint = '' AND credential_enc != '';

-- name: ListActiveStreamChannels :many
SELECT * FROM im_bot_channels WHERE status = 'active' AND connection_mode = 'stream' ORDER BY id;

-- name: UpdateIMBotChannel :one
UPDATE im_bot_channels
SET name = ?, connection_mode = ?, webhook_secret = ?, status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetIMBotChannelStatus :one
UPDATE im_bot_channels
SET status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: SetIMBotChannelOwnerActor :exec
UPDATE im_bot_channels
SET owner_actor_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND owner_actor_id = '';

-- name: UpdateIMBotChannelCredential :exec
UPDATE im_bot_channels
SET credential_enc = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: SetIMBotChannelFingerprint :exec
UPDATE im_bot_channels
SET credential_fingerprint = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeleteIMBotChannel :exec
DELETE FROM im_bot_channels WHERE id = ?;

-- name: CreateIMBotInboxEvent :exec
INSERT OR IGNORE INTO im_bot_inbox (channel_id, event_ext_id) VALUES (?, ?);

-- name: GetIMBotInboxEvent :one
SELECT * FROM im_bot_inbox WHERE channel_id = ? AND event_ext_id = ?;

-- name: GetProjectContextByWorkspace :one
SELECT w.id AS workspace_id, w.issue_id AS issue_id, i.title AS issue_title, c.project_id AS project_id
FROM workspaces w
JOIN issues i ON i.id = w.issue_id
JOIN columns c ON c.id = i.column_id
WHERE w.id = ?;

-- name: CreateOnboardingToken :one
INSERT INTO im_bot_onboarding_tokens (
    token_hash, project_id, platform, channel_name, connection_mode,
    issued_by_user_id, expires_at, scope, owner_type, owner_id, bot_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetOnboardingTokenByHash :one
SELECT * FROM im_bot_onboarding_tokens WHERE token_hash = ?;

-- name: GetOnboardingTokenByID :one
SELECT * FROM im_bot_onboarding_tokens WHERE id = ?;

-- name: ListOnboardingTokensByOwner :many
SELECT * FROM im_bot_onboarding_tokens
WHERE owner_type = ? AND owner_id = ?
ORDER BY created_at DESC, id DESC;

-- name: ListOnboardingTokensByOwnerAndBot :many
SELECT * FROM im_bot_onboarding_tokens
WHERE owner_type = ? AND owner_id = ? AND bot_id = ?
ORDER BY created_at DESC, id DESC;

-- name: MarkOnboardingTokenUsed :exec
UPDATE im_bot_onboarding_tokens SET used_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: DeleteExpiredOnboardingTokens :exec
DELETE FROM im_bot_onboarding_tokens WHERE expires_at < CURRENT_TIMESTAMP;

-- name: RevokeOnboardingTokenForOwner :execrows
DELETE FROM im_bot_onboarding_tokens
WHERE id = ? AND owner_type = ? AND owner_id = ? AND used_at IS NULL;

-- name: RevokeOnboardingTokenForBot :execrows
DELETE FROM im_bot_onboarding_tokens
WHERE id = ? AND owner_type = ? AND owner_id = ? AND bot_id = ? AND used_at IS NULL;

-- name: DeleteUnusedOnboardingTokensByIssuerInOrg :execrows
DELETE FROM im_bot_onboarding_tokens
WHERE issued_by_user_id = ? AND used_at IS NULL
  AND project_id IN (SELECT id FROM projects WHERE projects.owner_type = 'org' AND projects.owner_id = ?);

-- name: DeleteUnusedOnboardingTokensByIssuerInOrgScoped :execrows
DELETE FROM im_bot_onboarding_tokens
WHERE issued_by_user_id = ? AND used_at IS NULL
  AND im_bot_onboarding_tokens.owner_type = 'org' AND im_bot_onboarding_tokens.owner_id = ?;

-- name: GetIMBotChannelOwnerActor :one
-- Owner actor identity configured for this channel (comma or whitespace separated
-- external actor ids). Used by the fail-closed IM allowlist: the Owner is always
-- allowed even when a binding allowlist is empty.
SELECT owner_actor_id FROM im_bot_channels WHERE id = ?;
