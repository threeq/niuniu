-- Legacy team-edition data seeded into the v0.8.11 PostgreSQL schema before
-- upgrading to current main. Covers users/orgs/projects/workspaces plus the
-- legacy project-level IM tables (im_bot_channels/chats/threads/messages) and
-- the retired Ops Bot table that startup migrations must drop.
BEGIN;
INSERT INTO users (id, username, password_hash, display_name, role) VALUES
  (1, 'legacy-admin', 'x', 'Legacy Admin', 'admin'),
  (2, 'legacy-member', 'x', 'Legacy Member', 'member');
SELECT setval('users_id_seq', 2);
INSERT INTO organizations (id, slug, name, created_by) VALUES (1, 'legacy-org', 'Legacy Org', 1);
SELECT setval('organizations_id_seq', 1);
INSERT INTO org_members (org_id, user_id, role) VALUES (1, 1, 'owner'), (1, 2, 'member');
INSERT INTO projects (id, name, description, owner_type, owner_id) VALUES
  (1, 'legacy-project', 'legacy desc', 'user', 1),
  (2, 'legacy-org-project', 'org desc', 'org', 1);
SELECT setval('projects_id_seq', 2);
INSERT INTO project_members (project_id, user_id, role) VALUES (1, 2, 'project_admin');
INSERT INTO columns (id, project_id, name, position, lifecycle_mapping) VALUES (1, 1, 'Todo', 0, 'created');
SELECT setval('columns_id_seq', 1);
INSERT INTO issues (id, column_id, title, description) VALUES (1, 1, 'legacy-issue', 'legacy issue desc');
SELECT setval('issues_id_seq', 1);
INSERT INTO workspaces (id, issue_id, name, path, status, owner_type, owner_id, created_by)
  VALUES (10, 1, 'legacy-ws', '/tmp/legacy-ws-10', 'created', 'user', 1, 1);
SELECT setval('workspaces_id_seq', 10);
INSERT INTO im_bot_channels (id, owner_type, owner_id, channel_type, name)
  VALUES (1, 'user', 1, 'lark', 'legacy-channel');
SELECT setval('im_bot_channels_id_seq', 1);
INSERT INTO im_bot_chats (id, channel_id, project_id, chat_ext_id, chat_name, agent_mode, intake_mode, status, paired_by) VALUES
  (1, 1, 1, 'oc_legacy_observe', 'Legacy Observe Group', 'observe', 'auto', 'active', 1),
  (2, 1, 1, 'oc_legacy_cmd', 'Legacy Command Group', 'command', 'respond', 'active', 1),
  (3, 1, 1, 'oc_legacy_off', 'Legacy Off Group', 'command', 'respond', 'disabled', 1);
SELECT setval('im_bot_chats_id_seq', 3);
INSERT INTO im_bot_threads (id, chat_id, thread_ext_id, issue_id, workspace_id) VALUES (1, 1, 'th_legacy_1', 1, 10);
SELECT setval('im_bot_threads_id_seq', 1);
INSERT INTO im_bot_chat_messages (id, chat_id, actor_ext_id, actor_name, text, addressed) VALUES
  (1, 1, 'u_alice', 'Alice', '帮我看下构建失败了', 0),
  (2, 1, 'u_bob', 'Bob', '已经修好了', 1);
SELECT setval('im_bot_chat_messages_id_seq', 2);
INSERT INTO im_bot_onboarding_tokens (id, token_hash, project_id, platform, channel_name, expires_at)
  VALUES (1, 'legacy-hash-001', 1, 'lark', 'legacy-token', '2030-01-01 00:00:00');
SELECT setval('im_bot_onboarding_tokens_id_seq', 1);
INSERT INTO ops_bots (id, owner_type, owner_id, role, pack_id, display_name)
  VALUES (1, 'user', 1, 'account', 'legacy-pack', 'Legacy Ops Bot');
SELECT setval('ops_bots_id_seq', 1);
COMMIT;
