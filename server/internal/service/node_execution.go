package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

var (
	// ErrNoEligibleExecutionNode is returned when no online compatible node is
	// available for a task and the Bot is pinned to a remote node (no silent
	// local fallback).
	ErrNoEligibleExecutionNode = errors.New("no eligible execution node")
	// ErrNodeOfflineDispatch means the selected/assigned node is offline.
	ErrNodeOfflineDispatch = errors.New("execution node offline")
	// ErrRemoteExecutionUnavailable is returned when node execution is not wired.
	ErrRemoteExecutionUnavailable = errors.New("remote execution unavailable")
)

// NodeStatusHook mirrors agentproxy.StatusTransitioner for the control-plane
// status hook passed to NodeExecutionService.
type NodeStatusHook interface {
	OnAgentEvent(ctx context.Context, workspaceID int64, eventType string)
}

// NodeTransport is the control-plane side of the node connection used by
// NodeExecutionService. *NodeService implements it; tests use a fake.
type NodeTransport interface {
	ListNodes(ctx context.Context, owner OwnerRef, includeRemoved bool) ([]store.Node, error)
	GetNode(ctx context.Context, owner OwnerRef, id int64) (*store.Node, error)
	SendCommand(ctx context.Context, nodeID int64, typ string, payload any) error
	IsNodeConnected(nodeID int64) bool
}

type remoteJob struct {
	jobID     string
	nodeID    int64
	sessionID int64
	runID     int64
	kind      string
	status    string
	startedAt time.Time
}

// NodeExecutionService dispatches Bot task / main-session jobs to execution
// nodes, forwards node events into the control-plane message store + SSE hub,
// and implements offline/reconnect/removal semantics. It works identically for
// personal owner nodes and team org worker pools: ownership is always the
// node's owner_type/owner_id scope.
type NodeExecutionService struct {
	q  *store.Queries
	db *store.DB

	dataDir         string
	controlPlaneURL string

	nodes       NodeTransport
	hub         *agentproxy.SessionHub
	eventBus    *event.Bus
	statusHook  NodeStatusHook
	mcpSessions *MCPSessionService
	projector   *SceneProjector
	botSvc      *BotService
	sessionSvc  *SessionService

	mu           sync.Mutex
	active       map[int64]*remoteJob // session_id -> remote job
	termMu       sync.Mutex
	terms        map[string]*remoteTerminal
	pendingMu    sync.Mutex
	pending      map[int64][]node.JobMessagePayload // session_id -> undelivered messages
	locksMu      sync.Mutex
	sessionLocks map[int64]*sync.Mutex
	reconcileAt  map[int64]time.Time // node_id -> last reconcile request
	now          func() time.Time
	broadcastFn  func(wsID int64, ev event.OutputEvent)
}

// NewNodeExecutionService constructs the service.
func NewNodeExecutionService(q *store.Queries, db *store.DB) *NodeExecutionService {
	return &NodeExecutionService{
		q:            q,
		db:           db,
		active:       map[int64]*remoteJob{},
		terms:        map[string]*remoteTerminal{},
		pending:      map[int64][]node.JobMessagePayload{},
		sessionLocks: map[int64]*sync.Mutex{},
		reconcileAt:  map[int64]time.Time{},
		now:          func() time.Time { return time.Now().UTC() },
	}
}

func (e *NodeExecutionService) SetNodeTransport(t NodeTransport)          { e.nodes = t }
func (e *NodeExecutionService) SetHub(h *agentproxy.SessionHub)           { e.hub = h }
func (e *NodeExecutionService) SetEventBus(b *event.Bus)                  { e.eventBus = b }
func (e *NodeExecutionService) SetStatusHook(h NodeStatusHook)            { e.statusHook = h }
func (e *NodeExecutionService) SetMCPSessionService(s *MCPSessionService) { e.mcpSessions = s }
func (e *NodeExecutionService) SetSceneProjector(p *SceneProjector)       { e.projector = p }
func (e *NodeExecutionService) SetBotService(b *BotService)               { e.botSvc = b }
func (e *NodeExecutionService) SetSessionService(s *SessionService)       { e.sessionSvc = s }
func (e *NodeExecutionService) SetDataDir(dir string)                     { e.dataDir = dir }
func (e *NodeExecutionService) SetControlPlaneURL(u string) {
	e.controlPlaneURL = strings.TrimRight(strings.TrimSpace(u), "/")
}
func (e *NodeExecutionService) SetClock(fn func() time.Time) {
	if fn != nil {
		e.now = fn
	}
}

// SetRealtimeBroadcaster overrides the SSE hub broadcaster (tests).
func (e *NodeExecutionService) SetRealtimeBroadcaster(fn func(wsID int64, ev event.OutputEvent)) {
	e.broadcastFn = fn
}

func (e *NodeExecutionService) jobIDForSession(sessionID int64) string {
	return fmt.Sprintf("job-%d", sessionID)
}

func (e *NodeExecutionService) activeJob(sessionID int64) *remoteJob {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active[sessionID]
}

// sessionLock returns the per-session mutex that serializes job dispatch,
// message ordering and stop/clear actions. All clients of the same session
// funnel through this lock so there is exactly one agent job and control-plane
// message order is well-defined.
func (e *NodeExecutionService) sessionLock(sessionID int64) *sync.Mutex {
	e.locksMu.Lock()
	defer e.locksMu.Unlock()
	l := e.sessionLocks[sessionID]
	if l == nil {
		l = &sync.Mutex{}
		e.sessionLocks[sessionID] = l
	}
	return l
}

// IsRemoteWorkspace reports whether a session is assigned to a remote node.
func (e *NodeExecutionService) IsRemoteWorkspace(ctx context.Context, workspaceID int64) bool {
	if workspaceID <= 0 {
		return false
	}
	if e.activeJob(workspaceID) != nil {
		return true
	}
	if e.q == nil {
		return false
	}
	ok, err := e.q.SessionHasNodeID(ctx, workspaceID)
	return err == nil && ok
}

// HandlesWorkspace satisfies agentproxy.RemoteExecution.
func (e *NodeExecutionService) HandlesWorkspace(ctx context.Context, workspaceID int64) bool {
	return e.IsRemoteWorkspace(ctx, workspaceID)
}

// Deliver satisfies agentproxy.RemoteExecution and MessageDeliverer. When a
// job is already live on the node it sends a job_message; otherwise it builds
// the execution snapshot and dispatches a job_start.
func (e *NodeExecutionService) Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	if e == nil || e.q == nil {
		return false, 0, ErrRemoteExecutionUnavailable
	}
	lock := e.sessionLock(workspaceID)
	lock.Lock()
	defer lock.Unlock()
	if job := e.activeJob(workspaceID); job != nil {
		if err := e.sendMessageToJob(ctx, job, content, attachments, false); err != nil {
			return false, 0, err
		}
		return false, 0, nil
	}
	ws, err := e.q.GetSession(ctx, workspaceID)
	if err != nil {
		return false, 0, err
	}
	nodeID, err := e.q.GetSessionNodeID(ctx, workspaceID)
	if err != nil {
		return false, 0, err
	}
	if nodeID <= 0 {
		return false, 0, ErrRemoteExecutionUnavailable
	}
	if err := e.requireNodeOnline(ctx, OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}, nodeID); err != nil {
		return false, 0, err
	}
	jobID := e.jobIDForSession(workspaceID)
	payload, err := e.BuildJobSnapshot(ctx, jobID, ws, 0, content, attachments)
	if err != nil {
		return false, 0, err
	}
	if err := e.dispatchStart(ctx, nodeID, payload); err != nil {
		return false, 0, err
	}
	return false, 0, nil
}

// SendMessageToActiveJob sends a follow-up message if a remote job is live for
// the session; returns false when the session is local or has no live job.
func (e *NodeExecutionService) SendMessageToActiveJob(ctx context.Context, sessionID int64, content, attachments string, system bool) (bool, error) {
	lock := e.sessionLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	job := e.activeJob(sessionID)
	if job == nil {
		return false, nil
	}
	return true, e.sendMessageToJob(ctx, job, content, attachments, system)
}

func (e *NodeExecutionService) sendMessageToJob(ctx context.Context, job *remoteJob, content, attachments string, system bool) error {
	payload := node.JobMessagePayload{
		JobID:          job.jobID,
		SessionID:      job.sessionID,
		Content:        content,
		Attachments:    attachments,
		System:         system,
		IdempotencyKey: uuid.NewString(),
		Env:            e.resolveSessionEnvMap(ctx, job.sessionID),
	}
	if err := e.nodes.SendCommand(ctx, job.nodeID, node.FrameJobMessage, payload); err != nil {
		if errors.Is(err, ErrNodeOffline) {
			// Node temporarily offline: keep the message queued in the control
			// plane and re-deliver after reconnect reconciliation (the node
			// dedupes by IdempotencyKey, so redelivery is safe).
			e.enqueuePendingMessage(payload)
			return nil
		}
		return fmt.Errorf("send job message: %w", err)
	}
	return nil
}

// resolveSessionEnvMap resolves the session's current effective env (including
// ephemeral Provider credentials) for a redelivered/refreshed job message.
func (e *NodeExecutionService) resolveSessionEnvMap(ctx context.Context, sessionID int64) map[string]string {
	if e.q == nil || sessionID <= 0 {
		return nil
	}
	rows, err := sceneenv.Resolve(ctx, e.q, sessionID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Key] = row.Value
	}
	return out
}

func (e *NodeExecutionService) enqueuePendingMessage(payload node.JobMessagePayload) {
	e.pendingMu.Lock()
	defer e.pendingMu.Unlock()
	if e.pending == nil {
		e.pending = map[int64][]node.JobMessagePayload{}
	}
	for _, existing := range e.pending[payload.SessionID] {
		if existing.IdempotencyKey != "" && existing.IdempotencyKey == payload.IdempotencyKey {
			return
		}
	}
	e.pending[payload.SessionID] = append(e.pending[payload.SessionID], payload)
}

func (e *NodeExecutionService) flushPendingMessages(ctx context.Context, sessionID int64) {
	lock := e.sessionLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	e.pendingMu.Lock()
	queue := e.pending[sessionID]
	delete(e.pending, sessionID)
	e.pendingMu.Unlock()
	if len(queue) == 0 {
		return
	}
	job := e.activeJob(sessionID)
	if job == nil {
		return
	}
	for _, payload := range queue {
		if err := e.nodes.SendCommand(ctx, job.nodeID, node.FrameJobMessage, payload); err != nil {
			e.enqueuePendingMessage(payload)
		}
	}
}

func (e *NodeExecutionService) requireNodeOnline(ctx context.Context, owner OwnerRef, nodeID int64) error {
	if e.nodes == nil {
		return ErrRemoteExecutionUnavailable
	}
	n, err := e.nodes.GetNode(ctx, owner, nodeID)
	if err != nil {
		return fmt.Errorf("lookup execution node %d: %w", nodeID, err)
	}
	if n.Status == "removed" || n.RevokedAt.Valid {
		return fmt.Errorf("%w: node %d removed", ErrNodeOfflineDispatch, nodeID)
	}
	if n.Status != "online" {
		return fmt.Errorf("%w: node %d status=%s", ErrNodeOfflineDispatch, nodeID, n.Status)
	}
	return nil
}

func (e *NodeExecutionService) dispatchStart(ctx context.Context, nodeID int64, payload *node.JobStartPayload) error {
	if e.nodes == nil {
		return ErrRemoteExecutionUnavailable
	}
	if err := e.nodes.SendCommand(ctx, nodeID, node.FrameJobStart, payload); err != nil {
		return fmt.Errorf("dispatch job_start to node %d: %w", nodeID, err)
	}
	_ = e.updateSessionExecutionState(ctx, payload.SessionID, "", "")
	job := &remoteJob{
		jobID:     payload.JobID,
		nodeID:    nodeID,
		sessionID: payload.SessionID,
		runID:     payload.RunID,
		kind:      payload.Kind,
		status:    "starting",
		startedAt: e.now(),
	}
	e.mu.Lock()
	e.active[payload.SessionID] = job
	e.mu.Unlock()
	_, err := e.q.CreateNodeJob(ctx, store.NodeJob{
		JobID:     payload.JobID,
		NodeID:    nodeID,
		SessionID: payload.SessionID,
		RunID:     sql.NullInt64{Int64: payload.RunID, Valid: payload.RunID > 0},
		OwnerType: payload.OwnerType,
		OwnerID:   payload.OwnerID,
		Status:    store.NodeJobStatusRunning,
	})
	if err != nil {
		// A duplicate row can happen after a reconnect re-dispatch; keep the
		// command sent but log the bookkeeping failure.
		slog.Warn("node execution: create node_jobs row failed", "job_id", payload.JobID, "error", err)
	}
	return nil
}

// Stop sends a cancel frame to the node hosting sessionID.
func (e *NodeExecutionService) Stop(ctx context.Context, sessionID int64) error {
	if !e.IsRemoteWorkspace(ctx, sessionID) {
		return nil
	}
	lock := e.sessionLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	job := e.activeJob(sessionID)
	if job == nil {
		// Idempotent: nothing active to stop.
		if _, err := e.q.GetActiveNodeJobBySession(ctx, sessionID); err != nil {
			return nil
		}
	}
	nodeID := int64(0)
	jobID := e.jobIDForSession(sessionID)
	if job != nil {
		nodeID = job.nodeID
		jobID = job.jobID
	} else if id, err := e.q.GetSessionNodeID(ctx, sessionID); err == nil {
		nodeID = id
	}
	if nodeID > 0 && e.nodes != nil {
		_ = e.nodes.SendCommand(ctx, nodeID, node.FrameJobCancel, node.JobCancelPayload{
			JobID: jobID, SessionID: sessionID, Reason: "stopped",
		})
	}
	e.mu.Lock()
	delete(e.active, sessionID)
	e.mu.Unlock()
	_ = e.q.UpdateNodeJobStatus(ctx, jobID, store.NodeJobStatusCancelled, "stopped")
	return nil
}

// Clear detaches the remote agent conversation for sessionID.
func (e *NodeExecutionService) Clear(ctx context.Context, sessionID int64) error {
	lock := e.sessionLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	job := e.activeJob(sessionID)
	nodeID := int64(0)
	jobID := e.jobIDForSession(sessionID)
	if job != nil {
		nodeID = job.nodeID
		jobID = job.jobID
	} else if id, err := e.q.GetSessionNodeID(ctx, sessionID); err == nil {
		nodeID = id
	}
	if nodeID <= 0 || e.nodes == nil {
		return nil
	}
	return e.nodes.SendCommand(ctx, nodeID, node.FrameJobClear, node.JobClearPayload{JobID: jobID, SessionID: sessionID})
}

// RemoteSessionInfo reports the live state of a remote workspace session.
func (e *NodeExecutionService) RemoteSessionInfo(ctx context.Context, workspaceID int64) (exists bool, status string, workDir string, err error) {
	return e.SessionInfo(ctx, workspaceID)
}

// SessionInfo satisfies agentproxy.RemoteExecution.
func (e *NodeExecutionService) SessionInfo(ctx context.Context, workspaceID int64) (exists bool, status string, workDir string, err error) {
	job := e.activeJob(workspaceID)
	if job == nil {
		return false, "idle", "", nil
	}
	e.mu.Lock()
	status = job.status
	e.mu.Unlock()
	return true, status, "", nil
}

// ---- selection -----------------------------------------------------------

// NodeSelectionRequest is the control-plane selection input for a task.
type NodeSelectionRequest struct {
	Owner          OwnerRef
	Bot            store.Bot
	BotNodeID      int64
	DependsOn      []int64
	CliType        string
	ProjectID      int64
	SceneIDs       []int64
	Metadata       string
	HasProviderEnv *bool
}

// SelectNodeForTask resolves the execution node for a task using the shared
// personal/team selector. Returns local (NodeID=0) when the Bot runs locally.
func (e *NodeExecutionService) SelectNodeForTask(ctx context.Context, req NodeSelectionRequest) (NodeSelectionResult, error) {
	botNodeID := req.BotNodeID
	if botNodeID <= 0 && req.Bot.ID > 0 && e.q != nil {
		if id, err := e.q.GetBotNodeID(ctx, req.Bot.ID); err == nil {
			botNodeID = id
		}
	}
	if botNodeID <= 0 {
		return NodeSelectionResult{NodeID: 0, NodeName: "local", Reason: NodeSelectReasonBotLocal, Local: true}, nil
	}
	if e.nodes == nil {
		return NodeSelectionResult{}, &NodeSelectionError{Owner: req.Owner}
	}
	nodes, err := e.nodes.ListNodes(ctx, req.Owner, false)
	if err != nil {
		return NodeSelectionResult{}, err
	}
	var depNodeIDs []int64
	for _, depID := range req.DependsOn {
		if depID <= 0 || e.q == nil {
			continue
		}
		if id, derr := e.q.GetSessionNodeID(ctx, depID); derr == nil && id > 0 {
			depNodeIDs = append(depNodeIDs, id)
		}
	}
	repos, _ := e.loadProjectRepos(ctx, req.ProjectID)
	labels, requireGPU, reqToolchains := taskMetadataNodeRequirements(req.Metadata)
	toolchains := append([]string{}, reqToolchains...)
	toolchains = append(toolchains, e.sceneToolchains(ctx, req.ProjectID, req.SceneIDs)...)
	hasProvider := e.HasProviderEnvForTask(ctx, req.Owner, req.Bot, req.ProjectID)
	if req.HasProviderEnv != nil {
		hasProvider = *req.HasProviderEnv
	}
	activeJobs, _ := e.q.CountActiveNodeJobsByNode(ctx)
	return ResolveExecutionNode(NodeSelectionInput{
		Owner:              req.Owner,
		BotNodeID:          botNodeID,
		DependsOnNodeIDs:   depNodeIDs,
		Nodes:              nodes,
		CliType:            req.CliType,
		HasProviderEnv:     hasProvider,
		RequiredToolchains: dedupeStrings(toolchains),
		RequiredLabels:     labels,
		RequireGPU:         requireGPU,
		Repos:              repoRequirements(repos),
		ActiveJobs:         activeJobs,
	})
}

func (e *NodeExecutionService) sceneToolchains(ctx context.Context, projectID int64, sceneIDs []int64) []string {
	if e.q == nil {
		return nil
	}
	ids := map[int64]bool{}
	for _, id := range sceneIDs {
		if id > 0 {
			ids[id] = true
		}
	}
	if projectID > 0 {
		if defaults, err := e.q.ListProjectDefaults(ctx, projectID); err == nil {
			for _, d := range defaults {
				ids[d.SceneID] = true
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	scenes, err := e.q.GetScenesByIDs(ctx, list)
	if err != nil {
		return nil
	}
	defs := make([]*SceneDefinition, 0, len(scenes))
	for _, sc := range scenes {
		if def, derr := DecodeDefinition(sc.Definition); derr == nil {
			defs = append(defs, def)
		}
	}
	return sceneToolRequirementsFromDefs(defs)
}

// HasProviderEnvForTask reports whether the task will receive a Provider env
// from the control plane (Bot binding > project default > none).
func (e *NodeExecutionService) HasProviderEnvForTask(ctx context.Context, owner OwnerRef, bot store.Bot, projectID int64) bool {
	spec := resolveBotEnvProviderBinding(bot.Settings)
	switch spec.Mode {
	case BotEnvProviderModeNone:
		return false
	case BotEnvProviderModeProvider, BotEnvProviderModeGroup:
		return true
	}
	if projectID > 0 && e.q != nil {
		if proj, err := e.q.GetProject(ctx, projectID); err == nil {
			if (proj.EnvProviderID.Valid && proj.EnvProviderID.Int64 > 0) || strings.TrimSpace(proj.EnvProviderGroup) != "" {
				return true
			}
		}
	}
	return false
}

// BotNodeInfo is the node summary embedded in Bot API responses.
type BotNodeInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name,omitempty"`
	Status   string `json:"status,omitempty"`
	Online   bool   `json:"online"`
	Removed  bool   `json:"removed,omitempty"`
	LastSeen string `json:"last_seen,omitempty"`
}

// AssignBotNode sets/clears a Bot's run node after validating owner scope,
// online/removed status and CLI compatibility. The Bot's main session follows
// the new node; when moving to a remote node the main workspace is provisioned
// lazily on first dispatch (or immediately via ProvisionMainWorkspaceOnNode).
func (e *NodeExecutionService) AssignBotNode(ctx context.Context, owner OwnerRef, bot store.Bot, nodeID int64) error {
	if e.q == nil {
		return ErrRemoteExecutionUnavailable
	}
	if nodeID <= 0 {
		if err := e.q.SetBotNodeID(ctx, bot.ID, 0); err != nil {
			return err
		}
		if bot.MainSessionID.Valid {
			_ = e.q.SetSessionNodeID(ctx, bot.MainSessionID.Int64, 0)
			_ = e.setSessionExecutionNodeMetadata(ctx, bot.MainSessionID.Int64, NodeSelectionMetadata{
				NodeID: 0, NodeName: "local", Reason: NodeSelectReasonBotLocal, Local: true,
			})
		}
		return nil
	}
	if e.nodes == nil {
		return ErrRemoteExecutionUnavailable
	}
	n, err := e.nodes.GetNode(ctx, owner, nodeID)
	if err != nil {
		return err
	}
	if n.Status == "removed" || n.RevokedAt.Valid {
		return ErrNodeRemoved
	}
	if n.Status != "online" {
		return ErrNodeOfflineDispatch
	}
	if reason, detail := nodeRejectionReason(*n, NodeSelectionInput{
		Owner:          owner,
		BotNodeID:      nodeID,
		CliType:        botSettingsValue(bot.Settings, "cli_type"),
		HasProviderEnv: true,
	}); reason != "" {
		return fmt.Errorf("%w: node %d incompatible (%s %s)", ErrNoEligibleExecutionNode, nodeID, reason, detail)
	}
	if err := e.q.SetBotNodeID(ctx, bot.ID, nodeID); err != nil {
		return err
	}
	if bot.MainSessionID.Valid {
		if err := e.q.SetSessionNodeID(ctx, bot.MainSessionID.Int64, nodeID); err != nil {
			return err
		}
		_ = e.setSessionExecutionNodeMetadata(ctx, bot.MainSessionID.Int64, NodeSelectionMetadata{
			NodeID: nodeID, NodeName: n.Name, Reason: NodeSelectReasonBotNode,
		})
	}
	return nil
}

// BotNodeSummary returns the Bot's current run node summary (nil for local).
func (e *NodeExecutionService) BotNodeSummary(ctx context.Context, owner OwnerRef, botID int64) *BotNodeInfo {
	if e.q == nil || botID <= 0 {
		return nil
	}
	nodeID, err := e.q.GetBotNodeID(ctx, botID)
	if err != nil || nodeID <= 0 {
		return nil
	}
	info := &BotNodeInfo{ID: nodeID}
	if e.nodes == nil {
		return info
	}
	n, err := e.nodes.GetNode(ctx, owner, nodeID)
	if err != nil {
		info.Status = "missing"
		return info
	}
	info.Name = n.Name
	info.Status = n.Status
	info.Online = n.Status == "online"
	info.Removed = n.Status == "removed" || n.RevokedAt.Valid
	if n.LastSeen.Valid {
		info.LastSeen = n.LastSeen.Time.UTC().Format(time.RFC3339)
	}
	return info
}

// ProvisionMainWorkspaceOnNode dispatches a no-prompt job_start so the node
// materializes the Bot's main workspace (rebuild after node reassignment).
func (e *NodeExecutionService) ProvisionMainWorkspaceOnNode(ctx context.Context, ws store.Session) error {
	nodeID, err := e.q.GetSessionNodeID(ctx, ws.ID)
	if err != nil || nodeID <= 0 {
		return nil
	}
	if err := e.requireNodeOnline(ctx, OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}, nodeID); err != nil {
		return err
	}
	payload, err := e.BuildJobSnapshot(ctx, e.jobIDForSession(ws.ID), ws, 0, "", "")
	if err != nil {
		return err
	}
	payload.Kind = "main"
	return e.dispatchStart(ctx, nodeID, payload)
}

// ---- node frame handling -------------------------------------------------

// HandleNodeFrame processes job-related frames forwarded by the node channel.
func (e *NodeExecutionService) HandleNodeFrame(ctx context.Context, nodeID int64, typ string, payload json.RawMessage) {
	switch typ {
	case node.FrameJobAck:
		var p node.JobAckPayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleAck(ctx, nodeID, &p)
		}
	case node.FrameJobEvent:
		var p node.JobEventPayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleMessageEvent(ctx, &p)
		}
	case node.FrameJobBroadcast:
		var p node.JobBroadcastPayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleBroadcast(ctx, &p)
		}
	case node.FrameJobSessionStatus:
		var p node.JobSessionStatusPayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleSessionStatus(ctx, &p)
		}
	case node.FrameJobOutcome:
		var p node.JobOutcomePayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleOutcome(ctx, nodeID, &p)
		}
	case node.FrameJobState:
		var p node.JobStatePayload
		if json.Unmarshal(payload, &p) == nil {
			e.handleReconcileState(ctx, nodeID, &p)
		}
	case node.FrameTermOutput, node.FrameTermExit:
		e.handleTermFrame(typ, payload)
	}
}

func (e *NodeExecutionService) handleAck(ctx context.Context, nodeID int64, p *node.JobAckPayload) {
	switch p.Action {
	case "start":
		if p.OK {
			e.mu.Lock()
			if job := e.active[p.SessionID]; job != nil {
				job.status = "running"
			}
			e.mu.Unlock()
			return
		}
		errText := strings.TrimSpace(p.Error)
		if errText == "" {
			errText = "node failed to start job"
		}
		e.markJobFailed(ctx, p.JobID, p.SessionID, "start_failed", errText)
	case "message":
		if !p.OK {
			slog.Warn("node execution: message rejected by node", "node_id", nodeID, "session_id", p.SessionID, "error", p.Error)
			e.broadcastSystem(ctx, p.SessionID, "消息投递失败: "+p.Error)
		}
	case "cancel", "clear":
		if !p.OK {
			slog.Warn("node execution: command rejected by node", "node_id", nodeID, "action", p.Action, "session_id", p.SessionID, "error", p.Error)
		}
	}
}

func (e *NodeExecutionService) handleMessageEvent(ctx context.Context, p *node.JobEventPayload) {
	switch p.Action {
	case "create":
		if p.Row == nil || p.Row.ID == "" || p.SessionID <= 0 {
			return
		}
		row := p.Row
		_, err := e.db.ExecContext(ctx,
			`INSERT OR IGNORE INTO session_messages
			 (id, session_id, role, content, message_id, event_type, tool_name, tool_input, tool_use_id, is_error, cost_usd, num_turns, duration_ms, input_tokens, output_tokens, attachments, agent_id, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			row.ID, p.SessionID, row.Role, row.Content, row.MessageID, row.EventType,
			nullableStringFromEmpty(row.ToolName), nullableStringFromEmpty(row.ToolInput), nullableStringFromEmpty(row.ToolUseID),
			boolToInt64(row.IsError),
			nullableFloatFromPtr(row.CostUsd), nullableIntFromPtr(row.NumTurns), nullableIntFromPtr(row.DurationMs),
			nullableIntFromPtr(row.InputTokens), nullableIntFromPtr(row.OutputTokens),
			nullableStringFromEmpty(row.Attachments), nullableInt64Value(row.AgentID),
		)
		if err != nil {
			slog.Warn("node execution: persist remote message failed", "session_id", p.SessionID, "message_id", row.ID, "error", err)
		}
		_ = e.q.TouchSessionActivity(ctx, p.SessionID)
	case "update_content":
		if p.UpdateID == "" {
			return
		}
		if err := e.q.UpdateSessionMessageContent(ctx, store.UpdateSessionMessageContentParams{ID: p.UpdateID, Content: p.Content}); err != nil {
			slog.Warn("node execution: update remote message content failed", "message_id", p.UpdateID, "error", err)
		}
	}
}

func (e *NodeExecutionService) handleBroadcast(ctx context.Context, p *node.JobBroadcastPayload) {
	if p.SessionID <= 0 {
		return
	}
	ev := p.Event
	ev.WorkspaceId = p.SessionID
	if ev.Ts == 0 {
		ev.Ts = e.now().UnixMilli()
	}
	if e.broadcastFn != nil {
		e.broadcastFn(p.SessionID, ev)
	} else if e.hub != nil {
		e.hub.Broadcast(p.SessionID, ev)
	}
}

func (e *NodeExecutionService) handleSessionStatus(ctx context.Context, p *node.JobSessionStatusPayload) {
	if p.SessionID <= 0 {
		return
	}
	if e.statusHook != nil {
		e.statusHook.OnAgentEvent(ctx, p.SessionID, p.Status)
	}
}

func (e *NodeExecutionService) handleOutcome(ctx context.Context, nodeID int64, p *node.JobOutcomePayload) {
	if p.SessionID <= 0 {
		return
	}
	e.mu.Lock()
	if job := e.active[p.SessionID]; job != nil {
		if p.Type == event.EventAgentFailed {
			job.status = "failed"
		} else {
			job.status = "idle"
		}
	}
	e.mu.Unlock()

	if e.statusHook != nil {
		if p.Type == event.EventAgentFailed {
			e.statusHook.OnAgentEvent(ctx, p.SessionID, "error")
		} else {
			e.statusHook.OnAgentEvent(ctx, p.SessionID, "done")
		}
	}
	if e.eventBus == nil {
		return
	}
	if p.Type == event.EventAgentFailed {
		e.eventBus.Publish(event.OutputEvent{
			Type: event.EventAgentFailed, Content: p.Content,
			WorkspaceId: p.SessionID, Ts: e.now().UnixMilli(),
			TurnUserMsgId: p.TurnUserMsgID, SystemTurn: p.SystemTurn,
			CostUsd: p.CostUsd, InputTokens: p.InputTokens, OutputTokens: p.OutputTokens,
			CacheCreationTokens: p.CacheCreationTokens, CacheReadTokens: p.CacheReadTokens,
		})
		return
	}
	doneContent := strings.TrimSpace(p.Content)
	if doneContent == "" {
		doneContent = "completed"
	}
	e.eventBus.Publish(event.OutputEvent{
		Type: event.EventAgentDone, Content: doneContent,
		WorkspaceId: p.SessionID, Ts: e.now().UnixMilli(),
		TurnUserMsgId: p.TurnUserMsgID, SystemTurn: p.SystemTurn,
		CostUsd: p.CostUsd, InputTokens: p.InputTokens, OutputTokens: p.OutputTokens,
		CacheCreationTokens: p.CacheCreationTokens, CacheReadTokens: p.CacheReadTokens,
	})
}

// OnNodeConnected reconciles jobs when a node (re)connects.
func (e *NodeExecutionService) OnNodeConnected(ctx context.Context, nodeID int64) {
	if e.nodes == nil || nodeID <= 0 {
		return
	}
	e.mu.Lock()
	last := e.reconcileAt[nodeID]
	e.reconcileAt[nodeID] = e.now()
	e.mu.Unlock()
	_ = last
	if err := e.nodes.SendCommand(ctx, nodeID, node.FrameJobReconcile, node.JobStatePayload{}); err != nil {
		slog.Warn("node execution: reconcile request failed", "node_id", nodeID, "error", err)
	}
}

// OnNodeDisconnected marks in-flight jobs as waiting for node reconnect
// (never fails or migrates them).
func (e *NodeExecutionService) OnNodeDisconnected(ctx context.Context, nodeID int64) {
	if e == nil || e.q == nil || nodeID <= 0 {
		return
	}
	jobs, err := e.q.ListNodeJobsByNode(ctx, nodeID, []string{store.NodeJobStatusRunning})
	if err != nil {
		slog.Warn("node execution: list running jobs on disconnect failed", "node_id", nodeID, "error", err)
		return
	}
	affected := map[int64]bool{}
	for _, j := range jobs {
		if err := e.q.UpdateNodeJobStatus(ctx, j.JobID, store.NodeJobStatusWaitingNode, ""); err != nil {
			slog.Warn("node execution: mark job waiting_node failed", "job_id", j.JobID, "error", err)
		}
		affected[j.SessionID] = true
		if meta := e.activeJob(j.SessionID); meta != nil {
			e.mu.Lock()
			meta.status = "waiting_node_reconnect"
			e.mu.Unlock()
		}
	}
	for sid := range affected {
		_ = e.updateSessionExecutionState(ctx, sid, "waiting_reconnect", "waiting_node_reconnect")
	}
	e.closeTerminalsForNode(nodeID)
}

func (e *NodeExecutionService) handleReconcileState(ctx context.Context, nodeID int64, p *node.JobStatePayload) {
	if nodeID <= 0 || p == nil {
		return
	}
	states := make(map[string]node.JobState, len(p.Jobs))
	for _, st := range p.Jobs {
		states[st.JobID] = st
	}
	jobs, err := e.q.ListNodeJobsByNode(ctx, nodeID, []string{store.NodeJobStatusRunning, store.NodeJobStatusWaitingNode})
	if err != nil {
		slog.Warn("node execution: load jobs for reconcile failed", "node_id", nodeID, "error", err)
		return
	}
	for _, j := range jobs {
		if st, ok := states[j.JobID]; ok && st.Active {
			_ = e.q.UpdateNodeJobStatus(ctx, j.JobID, store.NodeJobStatusRunning, "")
			_ = e.updateSessionExecutionState(ctx, j.SessionID, "", "")
			e.mu.Lock()
			job := &remoteJob{jobID: j.JobID, nodeID: nodeID, sessionID: j.SessionID, runID: j.RunID.Int64, status: st.Status, startedAt: j.CreatedAt}
			if st.Status == "" {
				job.status = "running"
			}
			e.active[j.SessionID] = job
			e.mu.Unlock()
			e.flushPendingMessages(ctx, j.SessionID)
			continue
		}
		// The node no longer has a live process for this job: mark it
		// interrupted (retryable), never silently migrate.
		_ = e.q.UpdateNodeJobStatus(ctx, j.JobID, store.NodeJobStatusFailed, "execution interrupted: job lost after node reconnect")
		e.markJobFailed(ctx, j.JobID, j.SessionID, "execution_interrupted", "execution interrupted: job lost after node reconnect")
	}
}

// OnNodeRemoved handles node revocation: all running/queued tasks on the node
// are interrupted (retryable on another node); Bots referencing the removed
// node keep history and expose the removed node state for reassignment.
func (e *NodeExecutionService) OnNodeRemoved(ctx context.Context, removed *store.Node) {
	if e == nil || e.q == nil || removed == nil {
		return
	}
	jobs, _ := e.q.ListNodeJobsByNode(ctx, removed.ID, []string{store.NodeJobStatusRunning, store.NodeJobStatusWaitingNode})
	for _, j := range jobs {
		_ = e.q.UpdateNodeJobStatus(ctx, j.JobID, store.NodeJobStatusFailed, "node removed")
		e.mu.Lock()
		delete(e.active, j.SessionID)
		e.mu.Unlock()
	}
	// Mark all tasks bound to this node as interrupted.
	rows, err := e.db.QueryContext(ctx,
		`SELECT id FROM sessions WHERE node_id = ? AND kind IN ('agent','terminal') AND status IN ('queued','running','waiting_human','blocked')`,
		removed.ID)
	if err != nil {
		slog.Warn("node execution: list node tasks on remove failed", "node_id", removed.ID, "error", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	e.closeTerminalsForNode(removed.ID)
	e.pendingMu.Lock()
	e.pending = map[int64][]node.JobMessagePayload{}
	e.pendingMu.Unlock()
	for _, sid := range ids {
		e.interruptTaskSession(ctx, sid, "node_removed", "execution node removed; task interrupted (retry to reassign to an online node)")
	}
	for _, botID := range e.botIDsOnNode(ctx, removed.ID) {
		if bot, err := e.q.GetBot(ctx, botID); err == nil && bot.MainSessionID.Valid {
			_ = e.setSessionExecutionNodeMetadata(ctx, bot.MainSessionID.Int64, NodeSelectionMetadata{
				NodeID: removed.ID, NodeName: removed.Name, State: "node_removed", Pending: true, WaitReason: "node_removed",
			})
		}
	}
}

func (e *NodeExecutionService) botIDsOnNode(ctx context.Context, nodeID int64) []int64 {
	ids, err := e.q.ListBotIDsByNodeID(ctx, nodeID)
	if err != nil {
		return nil
	}
	return ids
}

// interruptTaskSession marks a task failed/interrupted (retryable) and
// finishes its active run; publishes an agent_failed outcome so downstream DAG
// logic observes the interruption.
func (e *NodeExecutionService) interruptTaskSession(ctx context.Context, sessionID int64, reason, errText string) {
	task, err := e.q.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	if task.Kind != BotTaskTypeAgent {
		// Main/terminal sessions are never flipped to failed by node loss; the
		// next message starts a fresh job.
		_ = e.updateSessionExecutionState(ctx, sessionID, reason, reason)
		return
	}
	switch task.Status {
	case BotTaskStatusQueued, BotTaskStatusRunning, BotTaskStatusWaitingHuman, BotTaskStatusBlocked:
	default:
		// Already finished (done/failed/cancelled/archived): never rewrite a
		// completed task because a later reconnect/removal lost its idle job.
		return
	}
	_ = e.updateSessionExecutionState(ctx, sessionID, reason, reason)
	if e.botSvc != nil {
		e.botSvc.HandleTaskAgentOutcome(ctx, event.OutputEvent{
			Type:        event.EventAgentFailed,
			Content:     errText,
			WorkspaceId: sessionID,
			Ts:          e.now().UnixMilli(),
		})
		return
	}
	_, _ = e.q.UpdateSessionStatusIfActive(ctx, sessionID, BotTaskStatusFailed)
	if e.statusHook != nil {
		e.statusHook.OnAgentEvent(ctx, sessionID, "error")
	}
}

func (e *NodeExecutionService) markJobFailed(ctx context.Context, jobID string, sessionID int64, reason, errText string) {
	if jobID != "" {
		_ = e.q.UpdateNodeJobStatus(ctx, jobID, store.NodeJobStatusFailed, errText)
	}
	e.mu.Lock()
	delete(e.active, sessionID)
	e.mu.Unlock()
	if sessionID > 0 {
		e.interruptTaskSession(ctx, sessionID, reason, errText)
	}
}

func (e *NodeExecutionService) broadcastSystem(ctx context.Context, sessionID int64, text string) {
	ev := event.OutputEvent{Type: event.EventSystemInfo, Content: text, Role: "system", WorkspaceId: sessionID, Ts: e.now().UnixMilli()}
	if e.broadcastFn != nil {
		e.broadcastFn(sessionID, ev)
	} else if e.hub != nil {
		e.hub.Broadcast(sessionID, ev)
	}
}

func (e *NodeExecutionService) updateSessionExecutionState(ctx context.Context, sessionID int64, state, statusReason string) error {
	meta := e.readExecutionNodeMetadata(ctx, sessionID)
	if state != "" {
		meta.State = state
	} else if meta.State != "" {
		meta.State = ""
	}
	if err := e.setSessionExecutionNodeMetadata(ctx, sessionID, meta); err != nil {
		return err
	}
	if statusReason != "" {
		_, err := e.db.ExecContext(ctx, `UPDATE sessions SET status_reason = ?, updated_at = ? WHERE id = ?`, statusReason, e.now(), sessionID)
		return err
	}
	_, err := e.db.ExecContext(ctx, `UPDATE sessions SET status_reason = '', updated_at = ? WHERE id = ?`, e.now(), sessionID)
	return err
}

func (e *NodeExecutionService) readExecutionNodeMetadata(ctx context.Context, sessionID int64) NodeSelectionMetadata {
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT metadata FROM sessions WHERE id = ?`, sessionID).Scan(&raw); err != nil {
		return NodeSelectionMetadata{}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &obj) != nil {
		return NodeSelectionMetadata{}
	}
	var meta NodeSelectionMetadata
	if v, ok := obj["execution_node"]; ok {
		_ = json.Unmarshal(v, &meta)
	}
	return meta
}

func (e *NodeExecutionService) setSessionExecutionNodeMetadata(ctx context.Context, sessionID int64, meta NodeSelectionMetadata) error {
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT metadata FROM sessions WHERE id = ?`, sessionID).Scan(&raw); err != nil {
		return err
	}
	obj := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &obj)
	}
	obj["execution_node"] = meta
	encoded, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = e.db.ExecContext(ctx, `UPDATE sessions SET metadata = ?, updated_at = ? WHERE id = ?`, string(encoded), e.now(), sessionID)
	return err
}

// SetSessionExecutionMetadata persists metadata.execution_node for a session.
func (e *NodeExecutionService) SetSessionExecutionMetadata(ctx context.Context, sessionID int64, meta NodeSelectionMetadata) error {
	return e.setSessionExecutionNodeMetadata(ctx, sessionID, meta)
}

func nullableStringFromEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableFloatFromPtr(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableIntFromPtr(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableInt64Value(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}
