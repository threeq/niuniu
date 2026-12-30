import { api } from '../client';
import {
  isSessionArchived,
  isTerminalSessionStatus,
  normalizeSession,
  normalizeSessions,
  sessionApi,
} from '../sessions';

jest.mock('../client', () => ({
  api: {
    get: jest.fn(),
    post: jest.fn(),
    put: jest.fn(),
    patch: jest.fn(),
    delete: jest.fn(),
  },
  apiFetch: jest.fn(),
  apiUpload: jest.fn(),
}));

const mockApi = api as jest.Mocked<typeof api>;

beforeEach(() => {
  jest.clearAllMocks();
});

describe('normalizeSession', () => {
  it('normalizes canonical SessionResponse (numeric id)', () => {
    const s = normalizeSession({
      id: 42,
      kind: 'agent',
      title: 'Fix login',
      project_id: 7,
      bot_id: null,
      parent_session_id: null,
      status: 'needs_review',
      source: 'user',
      goal_condition: 'Ship it',
      workspace_owned: 1,
      auto_start: 1,
      path: '/tmp/s42',
      cli_type: 'claude',
      runtime: { agent_status: 'idle', agent_session_id: 'cli-1', runtime_status: 'idle' },
      metadata: null,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
    });
    expect(s.id).toBe('42');
    expect(s.session_id).toBe(42);
    expect(s.kind).toBe('agent');
    expect(s.title).toBe('Fix login');
    expect(s.project_id).toBe(7);
    expect(s.bot_id).toBeNull();
    expect(s.status).toBe('needs_review');
    expect(s.runtime?.agent_session_id).toBe('cli-1');
    expect(isTerminalSessionStatus(s.status)).toBe(false);
    expect(isSessionArchived(s)).toBe(false);
  });

  it('normalizes enriched WorkspaceResponse (string id + session_id)', () => {
    const s = normalizeSession({
      id: '12',
      session_id: 12,
      kind: 'terminal',
      title: 'Shell',
      name: 'Shell',
      status: 'running',
      project_name: 'Demo',
      bot_id: 3,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    });
    expect(s.id).toBe('12');
    expect(s.session_id).toBe(12);
    expect(s.kind).toBe('terminal');
    expect(s.project_name).toBe('Demo');
    expect(s.bot_id).toBe(3);
    expect(s.status).toBe('running');
  });

  it('defaults missing kind/status and maps task_type', () => {
    const s = normalizeSession({ session_id: 9, task_type: 'agent', title: 'Task' });
    expect(s.kind).toBe('agent');
    expect(s.status).toBe('queued');
    expect(s.source).toBe('user');
  });

  it('normalizes arrays defensively', () => {
    expect(normalizeSessions(null)).toEqual([]);
    expect(normalizeSessions([{ id: 1 }])).toHaveLength(1);
  });
});

describe('sessionApi endpoints', () => {
  it('lists sessions from /sessions', async () => {
    mockApi.get.mockResolvedValue([{ id: '1', session_id: 1, kind: 'agent', title: 'A', status: 'queued' }]);
    const res = await sessionApi.list();
    expect(mockApi.get).toHaveBeenCalledWith('/sessions');
    expect(res[0].id).toBe('1');
  });

  it('fetches a single session from /sessions/:id', async () => {
    mockApi.get.mockResolvedValue({ id: 5, title: 'S', status: 'running' });
    const res = await sessionApi.get(5);
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/5');
    expect(res.session_id).toBe(5);
  });

  it('creates a session via POST /sessions with canonical payload', async () => {
    mockApi.post.mockResolvedValue({ session: { id: 8, kind: 'agent', title: 'New', status: 'queued' } });
    const res = await sessionApi.create({
      title: 'New',
      project_id: 2,
      bot_id: 3,
      kind: 'agent',
      repo_ids: [{ repo_id: 4, branch: 'main' }],
      no_repo: false,
    });
    expect(mockApi.post).toHaveBeenCalledWith('/sessions', {
      title: 'New',
      project_id: 2,
      bot_id: 3,
      kind: 'agent',
      goal_condition: undefined,
      repos: [{ repo_id: 4, branch: 'main' }],
      no_repo: false,
      auto_start: undefined,
    });
    expect(res.id).toBe('8');
  });

  it('creates a no-project Bot session via POST /sessions', async () => {
    mockApi.post.mockResolvedValue({ session: { id: 9, kind: 'agent', bot_id: 3, title: 'Bot task' } });
    await sessionApi.create({ title: 'Bot task', bot_id: 3, no_repo: true });
    expect(mockApi.post).toHaveBeenCalledWith('/sessions', expect.objectContaining({
      bot_id: 3,
      no_repo: true,
      repos: [],
    }));
  });

  it('updates, archives, restores and deletes via /sessions/:id', async () => {
    mockApi.patch.mockResolvedValue({ id: 1, title: 'Renamed' });
    const updated = await sessionApi.update(1, { title: 'Renamed' });
    expect(mockApi.patch).toHaveBeenCalledWith('/sessions/1', { title: 'Renamed' });
    expect(updated.title).toBe('Renamed');

    mockApi.post.mockResolvedValue(undefined);
    await sessionApi.archive(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/archive');

    mockApi.post.mockResolvedValue({ id: 1, status: 'queued' });
    const restored = await sessionApi.restore(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/restore');
    expect(restored.status).toBe('queued');

    mockApi.delete.mockResolvedValue(undefined);
    await sessionApi.delete(1);
    expect(mockApi.delete).toHaveBeenCalledWith('/sessions/1');
    await sessionApi.delete(1, { force: true });
    expect(mockApi.delete).toHaveBeenCalledWith('/sessions/1?force=true');
  });

  it('runs lifecycle actions via /sessions/:id/{start,stop,retry}', async () => {
    mockApi.post.mockResolvedValue({ session: { id: 1, status: 'running' } });
    const started = await sessionApi.start(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/start');
    expect(started.status).toBe('running');

    mockApi.post.mockResolvedValue({ session: { id: 1, status: 'cancelled' } });
    const stopped = await sessionApi.stop(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/stop');
    expect(stopped.status).toBe('cancelled');

    mockApi.post.mockResolvedValue({ session: { id: 1, status: 'queued' } });
    const retried = await sessionApi.retry(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/retry');
    expect(retried.status).toBe('queued');
  });

  it('lists project sessions grouped by Bot', async () => {
    mockApi.get.mockResolvedValue({
      groups: [
        { bot_id: 3, bot_name: 'Bot A', sessions: [{ id: 1, kind: 'agent', status: 'running' }] },
        { bot_id: null, bot_name: null, sessions: [{ id: 2, kind: 'agent', status: 'queued' }] },
      ],
    });
    const res = await sessionApi.listProjectSessions(7);
    expect(mockApi.get).toHaveBeenCalledWith('/projects/7/sessions');
    expect(res.groups).toHaveLength(2);
    expect(res.groups[0].bot_name).toBe('Bot A');
    expect(res.groups[0].sessions[0].id).toBe('1');
    expect(res.groups[1].bot_id).toBeNull();
  });

  it('lists project sessions including archived when asked', async () => {
    mockApi.get.mockResolvedValue({ groups: [] });
    await sessionApi.listProjectSessions(7, { includeArchived: true });
    expect(mockApi.get).toHaveBeenCalledWith('/projects/7/sessions?include_archived=1');
  });

  it('lists Bot sessions excluding main via /bots/:id/sessions', async () => {
    mockApi.get.mockResolvedValue([{ id: 11, kind: 'agent', status: 'done' }]);
    const res = await sessionApi.listBotSessions(3, { kind: 'agent' });
    expect(mockApi.get).toHaveBeenCalledWith('/bots/3/sessions?kind=agent');
    expect(res[0].id).toBe('11');
  });

  it('fetches Bot main conversation via /bots/:id/main', async () => {
    mockApi.get.mockResolvedValue({
      bot: { id: 3, name: 'Bot A' },
      session: { id: 21, kind: 'main', bot_id: 3, title: 'Main', status: 'queued' },
      main_session_id: 21,
    });
    const res = await sessionApi.getBotMain(3);
    expect(mockApi.get).toHaveBeenCalledWith('/bots/3/main');
    expect(res.session.kind).toBe('main');
    expect(res.main_session_id).toBe(21);
  });

  it('lists bots, bot projects, bot groups and group messages', async () => {
    mockApi.get.mockResolvedValue([]);
    await sessionApi.listBots();
    expect(mockApi.get).toHaveBeenCalledWith('/bots');
    await sessionApi.listBotProjects(3);
    expect(mockApi.get).toHaveBeenCalledWith('/bots/3/projects');
    await sessionApi.listBotGroups(3);
    expect(mockApi.get).toHaveBeenCalledWith('/bots/3/groups');
    await sessionApi.listBotGroupMembers(4);
    expect(mockApi.get).toHaveBeenCalledWith('/bot-groups/4/members');
    await sessionApi.listBotGroupMessages(4);
    expect(mockApi.get).toHaveBeenCalledWith('/bot-groups/4/messages');
  });

  it('sends a Bot group message', async () => {
    mockApi.post.mockResolvedValue({ id: 1, content: 'hi' });
    await sessionApi.sendBotGroupMessage(4, { content: 'hi', to_bot_id: 3 });
    expect(mockApi.post).toHaveBeenCalledWith('/bot-groups/4/messages', {
      content: 'hi',
      to_bot_id: 3,
    });
  });

  it('fetches messages via /sessions/:id/messages and normalizes sessionId', async () => {
    mockApi.get.mockResolvedValue({
      messages: [
        {
          id: 'm1',
          workspaceId: 1,
          role: 'user',
          content: 'Hello',
          messageId: 'msg-1',
          eventType: 'text',
          isError: false,
          createdAt: 1735689600000,
        },
      ],
      hasMore: false,
    });
    const res = await sessionApi.listMessages(1, { limit: 20 });
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/messages?limit=20');
    expect(res.messages[0].sessionId).toBe(1);
    expect(res.hasMore).toBe(false);
  });

  it('passes after/before cursors for message polling', async () => {
    mockApi.get.mockResolvedValue({ messages: [], hasMore: false });
    await sessionApi.listMessages(1, { after: 'm1' });
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/messages?after=m1');
    await sessionApi.listMessages(1, { before: 'm2', limit: 20 });
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/messages?limit=20&before=m2');
  });

  it('sends messages via POST /sessions/:id/messages', async () => {
    mockApi.post.mockResolvedValue({ status: 'queued' });
    await sessionApi.sendMessage(1, { content: 'Fix the login bug' });
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/messages', {
      content: 'Fix the login bug',
    });
  });

  it('fetches agent status, events, runs, queue and tasks from canonical session paths', async () => {
    mockApi.get.mockResolvedValue({ status: 'running' });
    expect(await sessionApi.getAgentStatus(1)).toBe('running');
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/agent/status');

    mockApi.get.mockResolvedValue({ events: [{ id: 1, kind: 'progress' }] });
    expect(await sessionApi.listEvents(1)).toHaveLength(1);
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/events');

    mockApi.get.mockResolvedValue({ runs: [{ id: 2, trigger_type: 'manual', status: 'done' }] });
    const runs = await sessionApi.listRuns(1);
    expect(runs[0].id).toBe(2);
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/runs');

    mockApi.get.mockResolvedValue([{ id: 3, session_id: 1, content: 'queued' }]);
    expect(await sessionApi.listQueue(1)).toHaveLength(1);
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/queue');

    mockApi.get.mockResolvedValue({ tasks: [{ id: 4, session_id: 1, subject: 'write tests' }] });
    expect(await sessionApi.listTasks(1)).toHaveLength(1);
    expect(mockApi.get).toHaveBeenCalledWith('/sessions/1/workspace-tasks');
  });

  it('clears conversation via POST /sessions/:id/session/clear', async () => {
    mockApi.post.mockResolvedValue(undefined);
    await sessionApi.clearConversation(1);
    expect(mockApi.post).toHaveBeenCalledWith('/sessions/1/session/clear');
  });
});
