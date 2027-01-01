package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// SetNodeExecutionService wires the cross-node execution service used for Bot
// run-node validation and task node selection.
func (s *BotService) SetNodeExecutionService(n *NodeExecutionService) {
	s.nodeExec = n
}

// taskSceneSelectionFromMetadataRaw decodes metadata.scene_selection, or nil
// when absent/invalid.
func taskSceneSelectionFromMetadataRaw(metadata string) *TaskSceneSelection {
	if strings.TrimSpace(metadata) == "" {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(metadata), &obj) != nil {
		return nil
	}
	raw, ok := obj["scene_selection"]
	if !ok || len(raw) == 0 {
		return nil
	}
	var sel TaskSceneSelection
	if json.Unmarshal(raw, &sel) != nil {
		return nil
	}
	return &sel
}

// mergeExecutionNodeMetadata writes metadata.execution_node into a metadata
// JSON object string.
func mergeExecutionNodeMetadata(metadata string, meta NodeSelectionMetadata) (string, error) {
	obj := map[string]any{}
	if strings.TrimSpace(metadata) != "" {
		if err := json.Unmarshal([]byte(metadata), &obj); err != nil {
			return "", ErrBotInvalidMetadata
		}
		if obj == nil {
			obj = map[string]any{}
		}
	}
	obj["execution_node"] = meta
	encoded, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// validateBotNodeAssignment validates that nodeID belongs to owner, is online
// and not removed, and is capability-compatible with the Bot's CLI type.
func (s *BotService) validateBotNodeAssignment(ctx context.Context, owner OwnerRef, nodeID int64, settings string) (*store.Node, error) {
	if nodeID <= 0 {
		return nil, nil
	}
	if s.nodeExec == nil || s.nodeExec.nodes == nil {
		return nil, ErrRemoteExecutionUnavailable
	}
	n, err := s.nodeExec.nodes.GetNode(ctx, owner, nodeID)
	if err != nil {
		return nil, err
	}
	if n.Status == "removed" || n.RevokedAt.Valid {
		return nil, ErrNodeRemoved
	}
	if n.Status != "online" {
		return nil, ErrNodeOfflineDispatch
	}
	cliType := botSettingsValue(settings, "cli_type")
	if reason, detail := nodeRejectionReason(*n, NodeSelectionInput{
		Owner:          owner,
		BotNodeID:      nodeID,
		CliType:        cliType,
		HasProviderEnv: true,
	}); reason != "" {
		return nil, fmt.Errorf("%w: node %d incompatible (%s %s)", ErrNoEligibleExecutionNode, nodeID, reason, detail)
	}
	return n, nil
}

// applyBotNodeAssignment persists the Bot's run node and points its main
// session at the same node, recording metadata.execution_node.
func (s *BotService) applyBotNodeAssignment(ctx context.Context, owner OwnerRef, bot store.Bot, nodeID int64, nodeName string) error {
	if err := s.q.SetBotNodeID(ctx, bot.ID, nodeID); err != nil {
		return err
	}
	if !bot.MainSessionID.Valid {
		return nil
	}
	wsID := bot.MainSessionID.Int64
	if err := s.q.SetSessionNodeID(ctx, wsID, nodeID); err != nil {
		return err
	}
	meta := NodeSelectionMetadata{NodeID: nodeID, NodeName: nodeName, Reason: NodeSelectReasonBotNode}
	if nodeID <= 0 {
		meta = NodeSelectionMetadata{NodeID: 0, NodeName: "local", Reason: NodeSelectReasonBotLocal, Local: true}
	}
	if s.nodeExec != nil {
		if err := s.nodeExec.SetSessionExecutionMetadata(ctx, wsID, meta); err != nil {
			slog.Warn("bot node: set main session execution metadata failed", "bot_id", bot.ID, "error", err)
		}
	}
	// Reset local agent session identity when the run node changes so the next
	// dispatch starts a fresh session on the new node.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET agent_session_id = NULL, agent_runtime_status = 'idle', status_reason = '', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		wsID); err != nil {
		slog.Warn("bot node: reset main session runtime failed", "bot_id", bot.ID, "error", err)
	}
	if nodeID > 0 && s.nodeExec != nil {
		if sess, err := s.q.GetSession(ctx, wsID); err == nil {
			if perr := s.nodeExec.ProvisionMainWorkspaceOnNode(ctx, sess); perr != nil {
				// Provisioning is retried lazily on the first message; don't fail
				// the assignment when the node is briefly unreachable.
				slog.Warn("bot node: pre-provision main workspace on node failed", "bot_id", bot.ID, "node_id", nodeID, "error", perr)
			}
		}
	}
	_ = owner
	return nil
}

// selectTaskExecutionNode resolves the execution node for a new agent task and
// records the selection reason. Local Bots keep local execution.
func (s *BotService) selectTaskExecutionNode(
	ctx context.Context,
	owner OwnerRef,
	bot store.Bot,
	projectID sql.NullInt64,
	taskType string,
	cliType string,
	sceneSelection TaskSceneSelection,
	dependsOn []int64,
	metadata string,
) (NodeSelectionResult, error) {
	localResult := NodeSelectionResult{NodeID: 0, NodeName: "local", Reason: NodeSelectReasonBotLocal, Local: true}
	if s.nodeExec == nil || s.nodeExec.nodes == nil {
		return localResult, nil
	}
	botNodeID, err := s.q.GetBotNodeID(ctx, bot.ID)
	if err != nil {
		return localResult, nil
	}
	if botNodeID <= 0 {
		return localResult, nil
	}
	// Terminal tasks are manual-only (no auto-start) but follow the same
	// execution-node selection so their terminal proxy runs on the node.
	sceneIDs := make([]int64, 0, len(sceneSelection.Items))
	for _, item := range sceneSelection.Items {
		if item.SceneID > 0 {
			sceneIDs = append(sceneIDs, item.SceneID)
		}
	}
	pid := int64(0)
	if projectID.Valid {
		pid = projectID.Int64
	}
	hasProvider := s.nodeExec.HasProviderEnvForTask(ctx, owner, bot, pid)
	res, err := s.nodeExec.SelectNodeForTask(ctx, NodeSelectionRequest{
		Owner:          owner,
		Bot:            bot,
		BotNodeID:      botNodeID,
		DependsOn:      dependsOn,
		CliType:        cliType,
		ProjectID:      pid,
		SceneIDs:       sceneIDs,
		Metadata:       metadata,
		HasProviderEnv: &hasProvider,
	})
	if err != nil {
		return NodeSelectionResult{}, err
	}
	return res, nil
}

// selectTaskExecutionNodeForRetry re-selects a task's execution node after the
// previously assigned node was removed (manual retry to another node).
func (s *BotService) reassignTaskNodeForRetry(ctx context.Context, owner OwnerRef, bot store.Bot, task store.Session) (store.Session, error) {
	if s.nodeExec == nil || s.nodeExec.nodes == nil {
		return task, nil
	}
	nodeID, err := s.q.GetSessionNodeID(ctx, task.ID)
	if err != nil || nodeID <= 0 {
		return task, nil
	}
	n, nerr := s.nodeExec.nodes.GetNode(ctx, owner, nodeID)
	if nerr == nil && n.Status != "removed" && !n.RevokedAt.Valid {
		// Assigned node still exists (possibly offline): never auto-migrate on
		// offline; StartBotTask waits for reconnect.
		return task, nil
	}
	// Removed node: clear assignment and select a new online node.
	cliType := strings.ToLower(strings.TrimSpace(task.CliType))
	if cliType == "" {
		cliType = botSettingsValue(bot.Settings, "cli_type")
	}
	var projectID sql.NullInt64
	if task.ProjectID.Valid {
		projectID = task.ProjectID
	}
	var sceneIDs []int64
	if sel := taskSceneSelectionFromMetadataRaw(task.Metadata); sel != nil {
		for _, item := range sel.Items {
			if item.SceneID > 0 {
				sceneIDs = append(sceneIDs, item.SceneID)
			}
		}
	}
	pid := int64(0)
	if projectID.Valid {
		pid = projectID.Int64
	}
	hasProvider := s.nodeExec.HasProviderEnvForTask(ctx, owner, bot, pid)
	botNodeID, _ := s.q.GetBotNodeID(ctx, bot.ID)
	res, serr := s.nodeExec.SelectNodeForTask(ctx, NodeSelectionRequest{
		Owner:          owner,
		Bot:            bot,
		BotNodeID:      botNodeID,
		CliType:        cliType,
		ProjectID:      pid,
		SceneIDs:       sceneIDs,
		Metadata:       task.Metadata,
		HasProviderEnv: &hasProvider,
	})
	if serr != nil {
		return task, serr
	}
	if res.Local {
		// Only local if the Bot is local; otherwise selection would have failed.
		if botNodeID > 0 {
			return task, &NodeSelectionError{Owner: owner}
		}
	}
	if err := s.q.SetSessionNodeID(ctx, task.ID, res.NodeID); err != nil {
		return task, err
	}
	meta := NodeSelectionMetadata{NodeID: res.NodeID, NodeName: res.NodeName, Reason: res.Reason, Detail: res.Detail, Local: res.Local}
	if merged, merr := mergeExecutionNodeMetadata(task.Metadata, meta); merr == nil {
		_ = s.q.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{Metadata: merged, ID: task.ID})
	}
	updated, gerr := s.q.GetSession(ctx, task.ID)
	if gerr != nil {
		return task, nil
	}
	return updated, nil
}

// createRemoteTaskSession creates the logical control-plane task session for a
// task dispatched to a remote node: no local worktree is created (the node
// materializes the workspace from the snapshot), while scene layers, Provider
// binding, permission mode and Bot context files are resolved on the control
// plane so the snapshot builder can package them.
func (s *BotService) createRemoteTaskSession(
	ctx context.Context,
	in CreateBotTaskInput,
	bot store.Bot,
	projectID sql.NullInt64,
	taskType string,
	initialStatus string,
	autoStart int64,
	parentTaskID sql.NullInt64,
	createdBy sql.NullInt64,
	metadata string,
	goalCondition string,
	contractJSON string,
	sceneSelection TaskSceneSelection,
	nodeRes NodeSelectionResult,
) (store.Session, error) {
	cliType := botSettingsValue(bot.Settings, "cli_type")
	if _, ok := ValidCliTypes[cliType]; !ok {
		cliType = "claude"
	}
	var updatedMeta, err = applyTaskSceneSelectionMetadata(metadata, sceneSelection)
	if err != nil {
		return store.Session{}, err
	}
	updatedMeta, err = mergeExecutionNodeMetadata(updatedMeta, NodeSelectionMetadata{
		NodeID:   nodeRes.NodeID,
		NodeName: nodeRes.NodeName,
		Reason:   nodeRes.Reason,
		Detail:   nodeRes.Detail,
		Local:    nodeRes.Local,
	})
	if err != nil {
		return store.Session{}, err
	}
	task, err := s.q.CreateSession(ctx, store.CreateSessionParams{
		OwnerType:       bot.OwnerType,
		OwnerID:         bot.OwnerID,
		Kind:            taskType,
		ProjectID:       projectID,
		BotID:           sql.NullInt64{Int64: bot.ID, Valid: true},
		ParentSessionID: parentTaskID,
		Title:           strings.TrimSpace(in.Title),
		GoalCondition:   goalCondition,
		ContractJson:    contractJSON,
		Status:          initialStatus,
		Source:          defaultSource(in.Source),
		SourceRef:       in.SourceRef,
		AutoStart:       autoStart,
		WorkspaceOwned:  0,
		Path:            "",
		CliType:         cliType,
		Language:        botSettingsValue(bot.Settings, "language"),
		CreatedBy:       createdBy,
	})
	if err != nil {
		return store.Session{}, err
	}
	if err := s.q.UpdateSessionMetadata(ctx, store.UpdateSessionMetadataParams{Metadata: updatedMeta, ID: task.ID}); err != nil {
		_ = s.q.DeleteSession(ctx, task.ID)
		return store.Session{}, err
	}
	if err := s.q.SetSessionNodeID(ctx, task.ID, nodeRes.NodeID); err != nil {
		_ = s.q.DeleteSession(ctx, task.ID)
		return store.Session{}, err
	}

	// Scene layers (DB-only; no local Apply — the node materializes files from
	// the snapshot).
	if err := s.attachRemoteSceneLayers(ctx, task.ID, projectID, sceneSelection); err != nil {
		slog.Warn("bot task: attach remote scene layers failed", "task_id", task.ID, "error", err)
	}

	// Provider binding: project default inherited, then Bot override applied.
	if projectID.Valid {
		if proj, perr := s.q.GetProject(ctx, projectID.Int64); perr == nil {
			if strings.TrimSpace(proj.EnvProviderGroup) != "" {
				_ = s.q.SetSessionEnvProviderGroup(ctx, store.SetSessionEnvProviderGroupParams{
					ID: task.ID, EnvProviderGroup: strings.TrimSpace(proj.EnvProviderGroup),
				})
			} else if proj.EnvProviderID.Valid && proj.EnvProviderID.Int64 > 0 {
				_ = s.q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
					ID: task.ID, EnvProviderID: proj.EnvProviderID,
				})
			}
		}
	}
	spec := resolveBotEnvProviderBinding(bot.Settings)
	switch spec.Mode {
	case BotEnvProviderModeProvider:
		if spec.ProviderID > 0 {
			_ = s.q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{
				ID: task.ID, EnvProviderID: sql.NullInt64{Int64: spec.ProviderID, Valid: true},
			})
		}
	case BotEnvProviderModeGroup:
		if spec.Group != "" {
			_ = s.q.SetSessionEnvProviderGroup(ctx, store.SetSessionEnvProviderGroupParams{ID: task.ID, EnvProviderGroup: spec.Group})
		}
	case BotEnvProviderModeNone:
		_ = s.q.SetSessionEnvProvider(ctx, store.SetSessionEnvProviderParams{ID: task.ID, EnvProviderID: sql.NullInt64{}})
	}

	// Seed the permission mode env (part of the snapshot env, not a secret).
	if err := s.q.SetSessionEnv(ctx, store.SetSessionEnvParams{
		SessionID: task.ID, Key: permissionModeEnvKey, Value: botSettingsPermissionMode(bot.Settings),
	}); err != nil {
		slog.Warn("bot task: seed remote permission mode failed", "task_id", task.ID, "error", err)
	}

	// Materialize the local context directory so the Bot context refresher can
	// write SOUL.md/MEMORY.md/CLAUDE.md for the snapshot to transfer to the
	// node. This directory holds context files only (no worktrees).
	if s.dataDir != "" {
		ctxDir := OwnerRef{Type: bot.OwnerType, ID: bot.OwnerID}.WorkspacePath(s.dataDir, task.ID)
		if err := os.MkdirAll(ctxDir, 0o755); err != nil {
			slog.Warn("bot task: create remote context dir failed", "task_id", task.ID, "error", err)
		} else {
			if _, uerr := s.q.UpdateSessionPath(ctx, store.UpdateSessionPathParams{ID: task.ID, Path: ctxDir}); uerr != nil {
				slog.Warn("bot task: record remote context dir failed", "task_id", task.ID, "error", uerr)
			}
		}
	}
	s.refreshWorkspaceContext(ctx, task.ID)
	updated, gerr := s.q.GetSession(ctx, task.ID)
	if gerr != nil {
		return task, nil
	}
	return updated, nil
}

func defaultSource(s string) string {
	if strings.TrimSpace(s) == "" {
		return BotTaskSourceUser
	}
	return s
}

// SessionExecutionNodeID returns the execution node id of a session (0=local).
func (s *BotService) SessionExecutionNodeID(ctx context.Context, sessionID int64) int64 {
	if s.q == nil || sessionID <= 0 {
		return 0
	}
	id, err := s.q.GetSessionNodeID(ctx, sessionID)
	if err != nil {
		return 0
	}
	return id
}

// BotNodeSummary returns the Bot's configured run node summary (nil = local).
func (s *BotService) BotNodeSummary(ctx context.Context, owner OwnerRef, botID int64) *BotNodeInfo {
	if s.nodeExec == nil {
		return nil
	}
	return s.nodeExec.BotNodeSummary(ctx, owner, botID)
}

// ListBotsByNode returns the Bots whose run node is nodeID (owner scoped).
func (s *BotService) ListBotsByNode(ctx context.Context, owner OwnerRef, nodeID int64) ([]store.Bot, error) {
	if s.q == nil || nodeID <= 0 {
		return []store.Bot{}, nil
	}
	ids, err := s.q.ListBotIDsByNodeID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]store.Bot, 0, len(ids))
	for _, id := range ids {
		bot, gerr := s.q.GetBot(ctx, id)
		if gerr != nil {
			continue
		}
		if bot.OwnerType != owner.Type || bot.OwnerID != owner.ID {
			continue
		}
		out = append(out, bot)
	}
	return out, nil
}

// ListSessionsByNode returns the sessions assigned to nodeID (owner scoped).
func (s *BotService) ListSessionsByNode(ctx context.Context, owner OwnerRef, nodeID int64) ([]store.Session, error) {
	if s.q == nil || nodeID <= 0 {
		return []store.Session{}, nil
	}
	ids, err := s.q.ListSessionIDsByNodeID(ctx, nodeID, nil)
	if err != nil {
		return nil, err
	}
	out := make([]store.Session, 0, len(ids))
	for _, id := range ids {
		sess, gerr := s.q.GetSession(ctx, id)
		if gerr != nil {
			continue
		}
		if sess.OwnerType != owner.Type || sess.OwnerID != owner.ID {
			continue
		}
		out = append(out, sess)
	}
	return out, nil
}

// attachRemoteSceneLayers inserts the base layer + project default scene layers
// + selected task scene layers (DB only; no filesystem projection).
func (s *BotService) attachRemoteSceneLayers(ctx context.Context, wsID int64, projectID sql.NullInt64, sel TaskSceneSelection) error {
	if _, err := s.q.SessionGetBaseLayer(ctx, wsID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if ierr := s.q.SessionInsertBaseLayer(ctx, store.SessionInsertBaseLayerParams{
			SessionID:      wsID,
			BaseDefinition: `{"mcp":[],"plugins":[],"assets":{},"prompts":[],"required_credentials":[],"match":{}}`,
		}); ierr != nil {
			return ierr
		}
	}
	attach := func(sceneID int64) error {
		pos, err := s.q.SessionNextLayerPosition(ctx, wsID)
		if err != nil {
			return err
		}
		_, err = s.q.SessionAttachLayer(ctx, store.SessionAttachLayerParams{
			SessionID: wsID,
			SceneID:   sql.NullInt64{Int64: sceneID, Valid: true},
			Position:  pos,
		})
		return err
	}
	seen := map[int64]bool{}
	if projectID.Valid {
		if defaults, err := s.q.ListProjectDefaults(ctx, projectID.Int64); err == nil {
			for _, d := range defaults {
				if d.SceneID <= 0 || seen[d.SceneID] {
					continue
				}
				seen[d.SceneID] = true
				if err := attach(d.SceneID); err != nil {
					return err
				}
			}
		}
	}
	for _, item := range sel.Items {
		if item.SceneID <= 0 || seen[item.SceneID] {
			continue
		}
		seen[item.SceneID] = true
		if err := attach(item.SceneID); err != nil {
			return err
		}
	}
	return nil
}
