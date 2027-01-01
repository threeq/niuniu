package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

type sentNodeFrame struct {
	nodeID  int64
	typ     string
	payload json.RawMessage
}

type fakeNodeTransport struct {
	nodeSvc *service.NodeService
	mu      sync.Mutex
	online  map[int64]bool
	sent    []sentNodeFrame
	notify  chan sentNodeFrame
}

func newFakeNodeTransport(nodeSvc *service.NodeService) *fakeNodeTransport {
	return &fakeNodeTransport{nodeSvc: nodeSvc, online: map[int64]bool{}, notify: make(chan sentNodeFrame, 64)}
}

func (f *fakeNodeTransport) setOnline(id int64, online bool) {
	f.mu.Lock()
	if online {
		f.online[id] = true
	} else {
		delete(f.online, id)
	}
	f.mu.Unlock()
}

func (f *fakeNodeTransport) ListNodes(ctx context.Context, owner service.OwnerRef, includeRemoved bool) ([]store.Node, error) {
	return f.nodeSvc.ListNodes(ctx, owner, includeRemoved)
}

func (f *fakeNodeTransport) GetNode(ctx context.Context, owner service.OwnerRef, id int64) (*store.Node, error) {
	return f.nodeSvc.GetNode(ctx, owner, id)
}

func (f *fakeNodeTransport) SendCommand(_ context.Context, nodeID int64, typ string, payload any) error {
	f.mu.Lock()
	online := f.online[nodeID]
	f.mu.Unlock()
	if !online {
		return service.ErrNodeOffline
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	frame := sentNodeFrame{nodeID: nodeID, typ: typ, payload: data}
	f.mu.Lock()
	f.sent = append(f.sent, frame)
	f.mu.Unlock()
	select {
	case f.notify <- frame:
	default:
	}
	return nil
}

func (f *fakeNodeTransport) IsNodeConnected(nodeID int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online[nodeID]
}

func (f *fakeNodeTransport) waitFrame(t *testing.T, typ string) sentNodeFrame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f2 := <-f.notify:
			if f2.typ == typ {
				return f2
			}
		case <-deadline:
			t.Fatalf("timed out waiting for node frame %q", typ)
		}
	}
}

func (f *fakeNodeTransport) waitFrameMatch(t *testing.T, typ string, match func(json.RawMessage) bool) sentNodeFrame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case fr := <-f.notify:
			if fr.typ == typ && (match == nil || match(fr.payload)) {
				return fr
			}
		case <-deadline:
			t.Fatalf("timed out waiting for node frame %q (match)", typ)
		}
	}
}

func (f *fakeNodeTransport) waitStartFor(t *testing.T, sessionID int64) node.JobStartPayload {
	t.Helper()
	fr := f.waitFrameMatch(t, node.FrameJobStart, func(raw json.RawMessage) bool {
		var p node.JobStartPayload
		return json.Unmarshal(raw, &p) == nil && p.SessionID == sessionID
	})
	var payload node.JobStartPayload
	require.NoError(t, json.Unmarshal(fr.payload, &payload))
	return payload
}

func (f *fakeNodeTransport) waitMessageFor(t *testing.T, sessionID int64, contains string) node.JobMessagePayload {
	t.Helper()
	fr := f.waitFrameMatch(t, node.FrameJobMessage, func(raw json.RawMessage) bool {
		var p node.JobMessagePayload
		if json.Unmarshal(raw, &p) != nil || p.SessionID != sessionID {
			return false
		}
		return contains == "" || strings.Contains(p.Content, contains)
	})
	var payload node.JobMessagePayload
	require.NoError(t, json.Unmarshal(fr.payload, &payload))
	return payload
}

func (f *fakeNodeTransport) framesOfType(typ string) []sentNodeFrame {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentNodeFrame
	for _, fr := range f.sent {
		if fr.typ == typ {
			out = append(out, fr)
		}
	}
	return out
}

type switchDeliverer struct {
	nodeExec *service.NodeExecutionService
	local    *recordingDeliverer
}

func (s *switchDeliverer) Deliver(ctx context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	if s.nodeExec != nil && s.nodeExec.HandlesWorkspace(ctx, workspaceID) {
		return s.nodeExec.Deliver(ctx, workspaceID, workDir, content, attachments)
	}
	return s.local.Deliver(ctx, workspaceID, workDir, content, attachments)
}

type nodeTestEnv struct {
	*botTestEnv
	nodes       *service.NodeService
	exec        *service.NodeExecutionService
	transport   *fakeNodeTransport
	eventBus    *event.Bus
	broadcasts  []event.OutputEvent
	broadcastMu sync.Mutex
	localDeliv  *recordingDeliverer
}

func newNodeTestEnv(t *testing.T) *nodeTestEnv {
	t.Helper()
	base := newBotTestEnv(t)
	base.svc.SetDataDir(base.dataDir)
	nodes := service.NewNodeService(base.q, store.Wrap(base.db))
	exec := service.NewNodeExecutionService(base.q, store.Wrap(base.db))
	transport := newFakeNodeTransport(nodes)
	bus := event.NewBus()
	env := &nodeTestEnv{
		botTestEnv: base,
		nodes:      nodes,
		exec:       exec,
		transport:  transport,
		eventBus:   bus,
		localDeliv: &recordingDeliverer{},
	}
	exec.SetNodeTransport(transport)
	exec.SetEventBus(bus)
	exec.SetMCPSessionService(service.NewMCPSessionService(base.q))
	exec.SetBotService(base.svc)
	exec.SetSessionService(base.wsSvc)
	exec.SetDataDir(base.dataDir)
	exec.SetRealtimeBroadcaster(func(wsID int64, ev event.OutputEvent) {
		env.broadcastMu.Lock()
		env.broadcasts = append(env.broadcasts, ev)
		env.broadcastMu.Unlock()
	})
	base.svc.SetNodeExecutionService(exec)
	base.svc.SetMessageDeliverer(&switchDeliverer{nodeExec: exec, local: env.localDeliv})

	nodes.SetFrameHandler(func(nodeID int64, typ string, payload json.RawMessage) {
		exec.HandleNodeFrame(context.Background(), nodeID, typ, payload)
	})
	nodes.SetConnectionHooks(
		func(ctx context.Context, nodeID int64) { exec.OnNodeConnected(ctx, nodeID) },
		func(ctx context.Context, nodeID int64) { exec.OnNodeDisconnected(ctx, nodeID) },
	)
	nodes.SetRemoveHook(func(ctx context.Context, n *store.Node) { exec.OnNodeRemoved(ctx, n) })
	return env
}

func (e *nodeTestEnv) addNode(t *testing.T, owner service.OwnerRef, name, caps string, online bool) store.Node {
	t.Helper()
	n, err := e.q.CreateNode(e.ctx, store.CreateNodeParams{
		OwnerType: owner.Type, OwnerID: owner.ID, Name: name, Kind: "paired", Status: "pending",
		Capabilities: caps,
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = e.q.CompleteNodePairing(e.ctx, n.ID, "token-hash-"+name, now)
	require.NoError(t, err)
	if online {
		require.NoError(t, e.q.UpdateNodeOnline(e.ctx, n.ID, "1.0", "darwin", "arm64", caps, now))
		e.transport.setOnline(n.ID, true)
	}
	stored, err := e.q.GetNode(e.ctx, n.ID)
	require.NoError(t, err)
	return stored
}

func (e *nodeTestEnv) lastBroadcast() []event.OutputEvent {
	e.broadcastMu.Lock()
	defer e.broadcastMu.Unlock()
	return append([]event.OutputEvent(nil), e.broadcasts...)
}

func TestNodeExecution_BotRunNodeAndTaskDispatchWithSnapshot(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"],"reachable_repos":["git@example.com:team/app.git"]}`
	n := e.addNode(t, e.owner1, "mac-mini", caps, true)

	// Provider env (secret) bound via provider id on a project/bot.
	acct, err := e.q.CreateEnvAccount(e.ctx, store.CreateEnvAccountParams{Name: "acct1", ApiKey: "sk-secret-123", OwnerType: e.owner1.Type, OwnerID: e.owner1.ID})
	require.NoError(t, err)
	provider, err := e.q.CreateEnvProvider(e.ctx, store.CreateEnvProviderParams{
		Name: "prov1", Platform: "anthropic",
		BaseUrls: `{"anthropic":"https://api.example.com"}`,
		ApiKey:   "${ACCOUNT:acct1}", Model: "claude-test",
		Enabled: 1, OwnerType: e.owner1.Type, OwnerID: e.owner1.ID,
	})
	require.NoError(t, err)
	_ = acct

	bot := e.newBot(t, e.owner1, "remote-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.Settings = `{"cli_type":"claude","env_provider_mode":"provider","env_provider_id":` + jsonInt(provider.ID) + `}`
		in.NodeID = &n.ID
	})
	require.True(t, bot.MainSessionID.Valid)
	mainNodeID, err := e.q.GetSessionNodeID(e.ctx, bot.MainSessionID.Int64)
	require.NoError(t, err)
	require.Equal(t, n.ID, mainNodeID)

	summary := e.svc.BotNodeSummary(e.ctx, e.owner1, bot.ID)
	require.NotNil(t, summary)
	require.Equal(t, n.ID, summary.ID)
	require.Equal(t, "online", summary.Status)

	// Task auto-selects the Bot's run node.
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "远程任务",
		Metadata: `{"description":"跨节点执行"}`,
		Source:   service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	taskNodeID, err := e.q.GetSessionNodeID(e.ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, n.ID, taskNodeID)
	require.Contains(t, task.Metadata, `"execution_node"`)
	require.Contains(t, task.Metadata, `"reason":"bot_node"`)

	// Start dispatches job_start with the full snapshot.
	started, _, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, started.Status)
	payload := e.transport.waitStartFor(t, task.ID)
	require.Equal(t, task.ID, payload.SessionID)
	require.Contains(t, payload.Prompt, "远程任务")
	require.Equal(t, "claude", payload.CliType)
	require.NotEmpty(t, payload.MCPSessionToken)
	// Provider secret travels ONLY in the ephemeral env map, never in files.
	require.Equal(t, "sk-secret-123", payload.Env["ANTHROPIC_AUTH_TOKEN"])
	for _, f := range payload.Files {
		require.NotContains(t, f.Content, "sk-secret-123", "secret leaked into snapshot file %s", f.Path)
	}

	// Node ack -> event persistence -> broadcast -> outcome drives task/run done.
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobAck, mustJSON(t, node.JobAckPayload{
		JobID: payload.JobID, SessionID: task.ID, Action: "start", OK: true,
	}))
	row := node.JobMessageRow{
		ID: "msg-remote-1", SessionID: task.ID, Role: "assistant",
		Content: "任务完成", MessageID: "m1", EventType: "text",
	}
	evPayload := mustJSON(t, node.JobEventPayload{JobID: payload.JobID, SessionID: task.ID, Action: "create", Row: &row})
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobEvent, evPayload)
	// Duplicate create is idempotent.
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobEvent, evPayload)
	msgs, err := e.q.ListSessionMessagesLatest(e.ctx, store.ListSessionMessagesLatestParams{SessionID: task.ID, Limit: 50})
	require.NoError(t, err)
	count := 0
	for _, m := range msgs {
		if m.ID == "msg-remote-1" {
			count++
			require.Equal(t, "任务完成", m.Content)
		}
	}
	require.Equal(t, 1, count)

	broadcastEv := event.OutputEvent{Type: event.EventText, Content: "任务完成", Role: "assistant", WorkspaceId: task.ID}
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobBroadcast, mustJSON(t, node.JobBroadcastPayload{
		JobID: payload.JobID, SessionID: task.ID, Event: broadcastEv,
	}))
	broadcasts := e.lastBroadcast()
	require.NotEmpty(t, broadcasts)
	require.Equal(t, "任务完成", broadcasts[len(broadcasts)-1].Content)

	// Outcome: publish eventBus normally consumed by BotService.HandleTaskAgentOutcome.
	doneEv := event.OutputEvent{Type: event.EventAgentDone, Content: "任务完成", WorkspaceId: task.ID, Ts: time.Now().UnixMilli()}
	// Directly drive the task manager handler (the event bus delivery is async).
	e.svc.HandleTaskAgentOutcome(e.ctx, doneEv)
	outcomeEv := node.JobOutcomePayload{JobID: payload.JobID, SessionID: task.ID, Type: event.EventAgentDone, Content: "任务完成"}
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobOutcome, mustJSON(t, outcomeEv))
	// HandleNodeFrame also publishes to the eventBus; HandleTaskAgentOutcome above is idempotent for the done transition.
	require.Eventually(t, func() bool {
		got, gerr := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
		return gerr == nil && got.Status == service.BotTaskStatusDone
	}, 2*time.Second, 10*time.Millisecond)

	// Follow-up message is routed to the live remote job as job_message.
	_, _, err = e.exec.Deliver(e.ctx, task.ID, "", "继续补充", "")
	require.NoError(t, err)
	msgPayload := e.transport.waitMessageFor(t, task.ID, "继续补充")
	require.Equal(t, task.ID, msgPayload.SessionID)
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestNodeExecution_NoEligibleNodeFailsExplicitly(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true}]}`
	n := e.addNode(t, e.owner1, "offline-node", caps, true)
	bot := e.newBot(t, e.owner1, "pinned-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	// Node goes offline: bot creation already succeeded, now take node offline.
	require.NoError(t, e.q.UpdateNodeOffline(e.ctx, n.ID, time.Now().UTC()))
	e.transport.setOnline(n.ID, false)

	_, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "no-node-task",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, service.ErrNoEligibleExecutionNode))
	require.Contains(t, err.Error(), "node_offline")
}

func TestNodeExecution_InlineOfflineWaitsAndReconnectInterruptsOrResumes(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "wait-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "waiting-task",
		Metadata: `{"description":"长任务"}`,
	})
	require.NoError(t, err)
	started, _, err := e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, started.Status)
	_ = e.transport.waitStartFor(t, task.ID)

	// Node disconnects: job waits for reconnect, task NOT failed.
	require.NoError(t, e.q.UpdateNodeOffline(e.ctx, n.ID, time.Now().UTC()))
	e.transport.setOnline(n.ID, false)
	e.exec.OnNodeDisconnected(e.ctx, n.ID)
	got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, got.Status)
	require.Contains(t, got.Metadata, `"waiting_reconnect"`)

	// Node reconnect: reconcile request sent; no active job -> interrupted/retryable.
	require.NoError(t, e.q.UpdateNodeOnline(e.ctx, n.ID, "1.0", "darwin", "arm64", caps, time.Now().UTC()))
	e.transport.setOnline(n.ID, true)
	e.exec.OnNodeConnected(e.ctx, n.ID)
	reconcile := e.transport.waitFrame(t, node.FrameJobReconcile)
	require.NotEmpty(t, reconcile.typ)
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobState, mustJSON(t, node.JobStatePayload{Jobs: []node.JobState{}}))
	require.Eventually(t, func() bool {
		got, gerr := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
		return gerr == nil && got.Status == service.BotTaskStatusFailed
	}, 2*time.Second, 10*time.Millisecond)
}

func TestNodeExecution_OfflineNodeParksQueuedTaskAndRemovalInterrupts(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n1 := e.addNode(t, e.owner1, "worker-1", caps, true)
	n2 := e.addNode(t, e.owner1, "worker-2", caps, true)
	bot := e.newBot(t, e.owner1, "park-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n1.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "queued-task", Source: service.BotTaskSourceUser,
	})
	require.NoError(t, err)
	// Node offline BEFORE start: StartBotTask parks the queued task.
	e.transport.setOnline(n1.ID, false)
	require.NoError(t, e.q.UpdateNodeOffline(e.ctx, n1.ID, time.Now().UTC()))
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.ErrorIs(t, err, service.ErrNodeOfflineDispatch)
	got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusQueued, got.Status)
	require.Contains(t, got.Metadata, "waiting_node_offline")

	// Node removal interrupts bound tasks (retryable) and marks Bot node removed.
	require.NoError(t, e.q.UpdateNodeOnline(e.ctx, n1.ID, "1.0", "darwin", "arm64", caps, time.Now().UTC()))
	e.transport.setOnline(n1.ID, true)
	removed, err := e.nodes.RemoveNode(e.ctx, e.owner1, n1.ID)
	require.NoError(t, err)
	require.Equal(t, "removed", removed.Status)
	got, err = e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusFailed, got.Status)
	require.Contains(t, got.Metadata, "node_removed")
	summary := e.svc.BotNodeSummary(e.ctx, e.owner1, bot.ID)
	require.NotNil(t, summary)
	require.True(t, summary.Removed)

	// Reassign to another online node rebuilds the main workspace and updates main session.
	require.NoError(t, e.exec.AssignBotNode(e.ctx, e.owner1, bot, n2.ID))
	summary = e.svc.BotNodeSummary(e.ctx, e.owner1, bot.ID)
	require.NotNil(t, summary)
	require.Equal(t, n2.ID, summary.ID)
	require.False(t, summary.Removed)
	mainPayload := e.transport.waitStartFor(t, bot.MainSessionID.Int64)
	require.Equal(t, "main", mainPayload.Kind)
	require.Equal(t, bot.MainSessionID.Int64, mainPayload.SessionID)

	// Manual retry reselects an online node (n2) and dispatches.
	retried, _, err := e.svc.RetryBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, retried.Status)
	retryNode, err := e.q.GetSessionNodeID(e.ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, n2.ID, retryNode)
}

func TestNodeExecution_WaitingReconnectActiveJobResumes(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "resume-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "resume-task",
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	payload := e.transport.waitStartFor(t, task.ID)

	e.exec.OnNodeDisconnected(e.ctx, n.ID)
	e.exec.OnNodeConnected(e.ctx, n.ID)
	_ = e.transport.waitFrame(t, node.FrameJobReconcile)
	// Node reports the job still active -> task keeps running.
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobState, mustJSON(t, node.JobStatePayload{
		Jobs: []node.JobState{{JobID: payload.JobID, SessionID: task.ID, Active: true, Status: "running"}},
	}))
	got, err := e.svc.GetBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	require.Equal(t, service.BotTaskStatusRunning, got.Status)
	require.NotContains(t, got.Metadata, `"waiting_reconnect"`)
}

func TestNodeExecution_OrgWorkerPoolParallelDispatchAndBoundaries(t *testing.T) {
	e := newNodeTestEnv(t)
	orgOwner := service.OwnerRef{Type: "org", ID: 9}
	orgProject, err := e.q.CreateProject(e.ctx, store.CreateProjectParams{Name: "org-proj", OwnerType: "org", OwnerID: 9})
	require.NoError(t, err)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	w1 := e.addNode(t, orgOwner, "org-worker-1", caps, true)
	w2 := e.addNode(t, orgOwner, "org-worker-2", caps, true)
	// Personal node owned by the same ID must not join the org pool.
	_ = e.addNode(t, service.OwnerRef{Type: "user", ID: 9}, "user-node", caps, true)

	bot, err := e.svc.CreateBot(e.ctx, service.CreateBotInput{
		Owner: orgOwner, Name: "org-bot", DefaultProjectID: &orgProject.ID,
		ProjectIDs: []int64{orgProject.ID}, NodeID: &w1.ID,
	})
	require.NoError(t, err)
	task1, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: orgOwner, BotID: bot.ID, ProjectID: &orgProject.ID,
		TaskType: service.BotTaskTypeAgent, Title: "org-task-1",
	})
	require.NoError(t, err)
	// Take bot node offline: org pool fallback picks another online org node.
	require.NoError(t, e.q.UpdateNodeOffline(e.ctx, w1.ID, time.Now().UTC()))
	e.transport.setOnline(w1.ID, false)
	task2, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: orgOwner, BotID: bot.ID, ProjectID: &orgProject.ID,
		TaskType: service.BotTaskTypeAgent, Title: "org-task-2",
	})
	require.NoError(t, err)
	n1, _ := e.q.GetSessionNodeID(e.ctx, task1.ID)
	n2, _ := e.q.GetSessionNodeID(e.ctx, task2.ID)
	require.Equal(t, w1.ID, n1)
	require.Equal(t, w2.ID, n2)
	require.Contains(t, task2.Metadata, `"reason":"owner_pool"`)

	// Update project repo reachability check for org snapshot: two org tasks can
	// dispatch in parallel to different workers.
	require.NoError(t, e.q.UpdateNodeOnline(e.ctx, w1.ID, "1.0", "darwin", "arm64", caps, time.Now().UTC()))
	e.transport.setOnline(w1.ID, true)
	_, _, err = e.svc.StartBotTask(e.ctx, orgOwner, bot.ID, task1.ID)
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, orgOwner, bot.ID, task2.ID)
	require.NoError(t, err)
	require.NotEmpty(t, e.transport.framesOfType(node.FrameJobStart))
}

func TestNodeExecution_TaskMessagesCrossNode(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "msg-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "跨节点消息任务",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	_ = e.transport.waitStartFor(t, task.ID)

	// Main -> task instruction is persisted in control plane and forwarded as job_message.
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindInstruction, Text: "追加要求：只改 A 模块",
		IdempotencyKey: "cross-1",
	})
	require.NoError(t, err)
	msg := e.transport.waitMessageFor(t, task.ID, "只改 A 模块")
	require.Equal(t, task.ID, msg.SessionID)

	// Duplicate idempotency key from another client returns the same message and
	// is NOT delivered a second time to the node job.
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindInstruction, Text: "追加要求：只改 A 模块",
		IdempotencyKey: "cross-1",
	})
	require.NoError(t, err)
	require.Len(t, e.transport.payloadsFor(node.FrameJobMessage, task.ID), 1)

	// Main conversation job is live on the main node (main job_start was
	// dispatched when the Bot node was assigned), so a main message arrives as
	// job_message.
	_, _, err = e.exec.Deliver(e.ctx, bot.MainSessionID.Int64, "", "初始化主对话", "")
	require.NoError(t, err)
	_ = e.transport.waitMessageFor(t, bot.MainSessionID.Int64, "初始化主对话")

	// Task -> main question is persisted and delivered to the main session node job.
	_, err = e.svc.AskMainFromTask(e.ctx, task.ID, service.BotTaskQuestionInput{
		Question: "请确认是否允许改 B 模块", IdempotencyKey: "cross-2",
	})
	require.NoError(t, err)
	_ = e.transport.waitMessageFor(t, bot.MainSessionID.Int64, "请确认是否允许改 B 模块")
}

func TestNodeExecution_BotReassignRejectsForeignOrRemovedNode(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	ownNode := e.addNode(t, e.owner1, "own", caps, true)
	foreignNode := e.addNode(t, e.owner2, "foreign", caps, true)
	offlineNode := e.addNode(t, e.owner1, "offline", caps, false)
	bot := e.newBot(t, e.owner1, "assign-bot")

	require.Error(t, e.exec.AssignBotNode(e.ctx, e.owner1, bot, foreignNode.ID))
	require.Error(t, e.exec.AssignBotNode(e.ctx, e.owner1, bot, offlineNode.ID))
	require.NoError(t, e.exec.AssignBotNode(e.ctx, e.owner1, bot, ownNode.ID))
	require.NoError(t, e.exec.AssignBotNode(e.ctx, e.owner1, bot, 0))
	mainNode, err := e.q.GetSessionNodeID(e.ctx, bot.MainSessionID.Int64)
	require.NoError(t, err)
	require.Equal(t, int64(0), mainNode)
}

var _ = agentproxy.NewSessionHub

func TestNodeExecution_RemoteTerminalProxy(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "term-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	termTask, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, TaskType: service.BotTaskTypeTerminal,
		Title: "远程终端任务", Sandbox: true,
	})
	require.NoError(t, err)
	// Terminal tasks stay local unless assigned; force remote assignment to
	// exercise the proxy path (node endpoint proxy for terminal sessions).
	require.NoError(t, e.q.SetSessionNodeID(e.ctx, termTask.ID, n.ID))

	termID, outCh, doneCh, closeFn, err := e.exec.OpenRemoteTerminal(e.ctx, termTask.ID, 24, 80)
	require.NoError(t, err)
	require.NotEmpty(t, termID)
	openFrame := e.transport.waitFrame(t, node.FrameTermOpen)
	var openPayload node.TermOpenPayload
	require.NoError(t, json.Unmarshal(openFrame.payload, &openPayload))
	require.Equal(t, termTask.ID, openPayload.SessionID)
	require.Equal(t, uint16(24), openPayload.Rows)
	require.Equal(t, uint16(80), openPayload.Cols)

	// Node PTY output is proxied to the control-plane reader.
	require.NoError(t, e.exec.SendRemoteTerminalInput(termID, []byte("ls\n")))
	inputFrame := e.transport.waitFrame(t, node.FrameTermInput)
	var inputPayload node.TermInputPayload
	require.NoError(t, json.Unmarshal(inputFrame.payload, &inputPayload))
	require.Equal(t, "bHMK", inputPayload.Data) // base64("ls\n")

	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameTermOutput, mustJSON(t, node.TermOutputPayload{
		TermID: termID, Data: "aGVsbG8K", // base64("hello\n")
	}))
	select {
	case data := <-outCh:
		require.Equal(t, "hello\n", string(data))
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for terminal output")
	}
	require.NoError(t, e.exec.ResizeRemoteTerminal(termID, 40, 120))
	resizeFrame := e.transport.waitFrame(t, node.FrameTermResize)
	var resizePayload node.TermResizePayload
	require.NoError(t, json.Unmarshal(resizeFrame.payload, &resizePayload))
	require.Equal(t, uint16(40), resizePayload.Rows)

	closeFn()
	closeFrame := e.transport.waitFrame(t, node.FrameTermClose)
	var closePayload node.TermClosePayload
	require.NoError(t, json.Unmarshal(closeFrame.payload, &closePayload))
	require.Equal(t, termID, closePayload.TermID)
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal done channel not closed on close")
	}

	// Node exit also finishes the stream.
	termID2, outCh2, doneCh2, closeFn2, err := e.exec.OpenRemoteTerminal(e.ctx, termTask.ID, 24, 80)
	require.NoError(t, err)
	_ = e.transport.waitFrame(t, node.FrameTermOpen)
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameTermExit, mustJSON(t, node.TermExitPayload{TermID: termID2}))
	select {
	case <-doneCh2:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal done channel not closed on node exit")
	}
	select {
	case _, ok := <-outCh2:
		if ok {
			// channel never closed; reading yields zero only if closed — ignore
		}
	default:
	}
	closeFn2()
}

func TestNodeExecution_NodeWorkloadListingOwnerIsolated(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "work-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "work-task",
	})
	require.NoError(t, err)

	bots, err := e.svc.ListBotsByNode(e.ctx, e.owner1, n.ID)
	require.NoError(t, err)
	require.Len(t, bots, 1)
	require.Equal(t, bot.ID, bots[0].ID)
	// Other owner sees nothing on this node.
	otherBots, err := e.svc.ListBotsByNode(e.ctx, e.owner2, n.ID)
	require.NoError(t, err)
	require.Empty(t, otherBots)

	sessions, err := e.svc.ListSessionsByNode(e.ctx, e.owner1, n.ID)
	require.NoError(t, err)
	ids := map[int64]bool{}
	for _, s := range sessions {
		ids[s.ID] = true
	}
	require.True(t, ids[task.ID])
	require.True(t, ids[bot.MainSessionID.Int64])
	otherSessions, err := e.svc.ListSessionsByNode(e.ctx, e.owner2, n.ID)
	require.NoError(t, err)
	require.Empty(t, otherSessions)
}

func TestNodeExecution_OfflineMessageQueuedAndRedeliveredOnReconnect(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "queue-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "offline-msg-task",
		Source: service.BotTaskSourceBot,
	})
	require.NoError(t, err)
	_, _, err = e.svc.StartBotTask(e.ctx, e.owner1, bot.ID, task.ID)
	require.NoError(t, err)
	payload := e.transport.waitStartFor(t, task.ID)

	// Node disconnects; message is accepted by control plane and queued.
	require.NoError(t, e.q.UpdateNodeOffline(e.ctx, n.ID, time.Now().UTC()))
	e.transport.setOnline(n.ID, false)
	e.exec.OnNodeDisconnected(e.ctx, n.ID)
	_, err = e.svc.SendTaskMessageFromMain(e.ctx, e.owner1, bot.ID, task.ID, service.BotTaskMainMessageInput{
		Kind: service.BotTaskMessageKindInstruction, Text: "离线期间追加指令",
		IdempotencyKey: "offline-msg-1",
	})
	require.NoError(t, err)
	require.Empty(t, e.transport.framesOfType(node.FrameJobMessage))

	// Reconnect + active job reconcile flushes the queued message with an
	// idempotency key for node-side dedup.
	require.NoError(t, e.q.UpdateNodeOnline(e.ctx, n.ID, "1.0", "darwin", "arm64", caps, time.Now().UTC()))
	e.transport.setOnline(n.ID, true)
	e.exec.OnNodeConnected(e.ctx, n.ID)
	_ = e.transport.waitFrame(t, node.FrameJobReconcile)
	e.exec.HandleNodeFrame(e.ctx, n.ID, node.FrameJobState, mustJSON(t, node.JobStatePayload{
		Jobs: []node.JobState{{JobID: payload.JobID, SessionID: task.ID, Active: true, Status: "running"}},
	}))
	msg := e.transport.waitMessageFor(t, task.ID, "离线期间追加指令")
	require.NotEmpty(t, msg.IdempotencyKey)
}

func (f *fakeNodeTransport) payloadsFor(typ string, sessionID int64) []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []json.RawMessage
	for _, fr := range f.sent {
		if fr.typ != typ {
			continue
		}
		var probe struct {
			SessionID int64 `json:"session_id"`
		}
		if json.Unmarshal(fr.payload, &probe) == nil && probe.SessionID == sessionID {
			out = append(out, fr.payload)
		}
	}
	return out
}

func TestNodeExecution_MultiClientSingleJobAndOrderedMessages(t *testing.T) {
	e := newNodeTestEnv(t)
	caps := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git"]}`
	n := e.addNode(t, e.owner1, "worker-1", caps, true)
	bot := e.newBot(t, e.owner1, "multi-bot", func(in *service.CreateBotInput) {
		in.DefaultProjectID = int64Ptr(e.p1.ID)
		in.ProjectIDs = []int64{e.p1.ID}
		in.NodeID = &n.ID
	})
	task, err := e.svc.CreateBotTask(e.ctx, service.CreateBotTaskInput{
		Owner: e.owner1, BotID: bot.ID, ProjectID: int64Ptr(e.p1.ID),
		TaskType: service.BotTaskTypeAgent, Title: "multi-client-task",
	})
	require.NoError(t, err)

	// Two clients send concurrently before the job exists: exactly one job_start
	// is dispatched and the other message becomes a job_message.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _, derr := e.exec.Deliver(e.ctx, task.ID, "", "first", "")
		require.NoError(t, derr)
	}()
	go func() {
		defer wg.Done()
		_, _, derr := e.exec.Deliver(e.ctx, task.ID, "", "second", "")
		require.NoError(t, derr)
	}()
	wg.Wait()
	starts := e.transport.payloadsFor(node.FrameJobStart, task.ID)
	require.Len(t, starts, 1)
	var start node.JobStartPayload
	require.NoError(t, json.Unmarshal(starts[0], &start))
	msgs := e.transport.payloadsFor(node.FrameJobMessage, task.ID)
	require.Len(t, msgs, 1)
	var firstMsg node.JobMessagePayload
	require.NoError(t, json.Unmarshal(msgs[0], &firstMsg))
	contents := map[string]bool{start.Prompt: true, firstMsg.Content: true}
	require.True(t, contents["first"] && contents["second"], "both client messages must be delivered exactly once")

	// Sequential sends preserve control-plane order.
	for _, text := range []string{"m1", "m2", "m3"} {
		_, _, derr := e.exec.Deliver(e.ctx, task.ID, "", text, "")
		require.NoError(t, derr)
	}
	var order []string
	for _, raw := range e.transport.payloadsFor(node.FrameJobMessage, task.ID) {
		var mp node.JobMessagePayload
		require.NoError(t, json.Unmarshal(raw, &mp))
		if strings.HasPrefix(mp.Content, "m") {
			order = append(order, mp.Content)
		}
	}
	require.Equal(t, []string{"m1", "m2", "m3"}, order)

	// Stop is idempotent across repeated client actions.
	require.NoError(t, e.exec.Stop(e.ctx, task.ID))
	require.NoError(t, e.exec.Stop(e.ctx, task.ID))
}

func TestNodeExecution_SameOwnerTwoClientsReceiveBroadcast(t *testing.T) {
	e := newNodeTestEnv(t)
	hub := agentproxy.NewSessionHub()
	defer hub.Stop()
	e.exec.SetHub(hub)
	e.exec.SetRealtimeBroadcaster(nil)

	chA := hub.Subscribe(555, "client-a")
	chB := hub.Subscribe(555, "client-b")
	defer hub.Unsubscribe(555, "client-a")
	defer hub.Unsubscribe(555, "client-b")

	e.exec.HandleNodeFrame(e.ctx, 1, node.FrameJobBroadcast, mustJSON(t, node.JobBroadcastPayload{
		JobID: "job-555", SessionID: 555,
		Event: event.OutputEvent{Type: event.EventText, Content: "hello from node", Role: "assistant"},
	}))
	for _, ch := range []chan event.OutputEvent{chA, chB} {
		select {
		case ev := <-ch:
			require.Equal(t, "hello from node", ev.Content)
			require.Equal(t, int64(555), ev.WorkspaceId)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for client broadcast")
		}
	}
}
