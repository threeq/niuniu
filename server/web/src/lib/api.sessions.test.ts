import { describe, it, expect, afterEach, vi } from 'vitest';
import {
  ApiError,
  getBotSessions,
  getSession,
  getSessionPlan,
  getProjectSessions,
  listSessionEvents,
  listSessionRuns,
  setSessionGoalCondition,
} from './api';
import { useAuthStore } from '@/stores/auth-store';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Session API client', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    useAuthStore.setState({ accessToken: null, isAuthenticated: false });
  });

  it('getProjectSessions calls /projects/:id/sessions and normalizes grouped sessions', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse({
        groups: [
          {
            bot_id: 5,
            bot_name: '运营助手',
            sessions: [
              {
                id: 70,
                kind: 'agent',
                title: 'Bot task',
                status: 'running',
                bot_id: 5,
                project_id: 7,
                source: 'bot',
                source_ref: '',
                goal_condition: '',
                workspace_owned: 1,
                auto_start: 0,
                path: '/tmp/s70',
                runtime: {},
                owner: { type: 'user', id: 1 },
                last_activity_at: '2026-12-20T00:00:00Z',
                created_at: '2026-12-20T00:00:00Z',
                updated_at: '2026-12-20T00:00:00Z',
              },
            ],
          },
          { bot_id: null, bot_name: null, sessions: [{ id: '11', session_id: 11, kind: 'agent', title: 'plain', name: 'plain', status: 'queued' }] },
        ],
      }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const res = await getProjectSessions(7);

    expect(fetchMock).toHaveBeenCalledWith('/api/projects/7/sessions', expect.anything());
    expect(res.groups).toHaveLength(2);
    expect(res.groups[0].bot_name).toBe('运营助手');
    expect(res.groups[0].sessions[0].id).toBe('70');
    expect(res.groups[0].sessions[0].session_id).toBe(70);
    expect(res.groups[0].sessions[0].name).toBe('Bot task');
    expect(res.groups[1].bot_id).toBeNull();
    expect(res.groups[1].sessions[0].id).toBe('11');
  });

  it('getProjectSessions forwards include_archived and survives an empty groups payload', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ groups: [] }));
    vi.stubGlobal('fetch', fetchMock);
    await getProjectSessions(7, { includeArchived: true });
    expect(fetchMock.mock.calls[0][0]).toBe('/api/projects/7/sessions?include_archived=1');
  });

  it('getProjectSessions surfaces a cross-owner 403 as ApiError', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse({ error: { code: 'FORBIDDEN', message: 'forbidden' } }, 403),
    );
    vi.stubGlobal('fetch', fetchMock);

    await expect(getProjectSessions(99)).rejects.toMatchObject({
      name: 'ApiError',
      status: 403,
    });
  });

  it('getBotSessions calls /bots/:id/sessions, normalizes and forwards kind/status filters', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse([
        { id: 9, kind: 'terminal', title: 'term', status: 'queued', bot_id: 3, source: 'user', source_ref: '' },
      ]),
    );
    vi.stubGlobal('fetch', fetchMock);

    const sessions = await getBotSessions(3, { kind: 'terminal', status: 'queued' });

    expect(fetchMock.mock.calls[0][0]).toBe('/api/bots/3/sessions?kind=terminal&status=queued');
    expect(sessions).toHaveLength(1);
    expect(sessions[0].id).toBe('9');
    expect(sessions[0].kind).toBe('terminal');
  });

  it('getSession normalizes the canonical SessionResponse', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse({
        id: 42,
        kind: 'agent',
        title: 'Build feature',
        project_id: 3,
        bot_id: null,
        parent_session_id: null,
        status: 'done',
        status_reason: '',
        source: 'user',
        source_ref: '',
        goal_condition: 'all tests pass',
        workspace_owned: 1,
        auto_start: 0,
        path: '/tmp/s42',
        cli_type: 'claude',
        is_studio: 0,
        metadata: {},
        runtime: { agent_status: 'idle', agent_session_id: 'abc', runtime_status: 'done' },
        owner: { type: 'user', id: 1 },
        last_activity_at: '2026-12-20T00:00:00Z',
        created_at: '2026-12-20T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const session = await getSession(42);
    expect(fetchMock).toHaveBeenCalledWith('/api/sessions/42', expect.anything());
    expect(session.id).toBe('42');
    expect(session.session_id).toBe(42);
    expect(session.title).toBe('Build feature');
    expect(session.name).toBe('Build feature');
    expect(session.goal_condition).toBe('all tests pass');
    expect(session.status).toBe('done');
  });

  it('setSessionGoalCondition PUTs the goal-condition endpoint', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ goal_condition: 'ship it' }));
    vi.stubGlobal('fetch', fetchMock);
    const res = await setSessionGoalCondition(9, 'ship it');
    expect(res.goal_condition).toBe('ship it');
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('/api/sessions/9/goal-condition');
    expect((init as RequestInit).method).toBe('PUT');
    expect(JSON.parse((init as RequestInit).body as string)).toEqual({ goal_condition: 'ship it' });
  });

  it('listSessionEvents returns the events array', async () => {
    const events = [{ id: 1, session_id: 9, kind: 'progress', sender_role: 'session', content: 'p', payload: {}, idempotency_key: '', created_at: '' }];
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(jsonResponse({ events })));
    const res = await listSessionEvents(9, { limit: 50 });
    expect(res).toHaveLength(1);
    expect(res[0].kind).toBe('progress');
  });

  it('listSessionRuns returns runs and getSessionPlan returns the DAG', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ runs: [{ id: 1, bot_id: 3, status: 'done' }] }))
      .mockResolvedValueOnce(jsonResponse({ bot_id: 3, tasks: [], edges: [], ready_session_ids: [], blocked_session_ids: [], running_session_ids: [], status_counts: {} }));
    vi.stubGlobal('fetch', fetchMock);

    expect((await listSessionRuns(9)).runs).toHaveLength(1);
    const plan = await getSessionPlan(9);
    expect(plan.tasks).toEqual([]);
    expect(fetchMock.mock.calls[1][0]).toBe('/api/sessions/9/plan');
  });

  it('ApiError exposes status for callers', () => {
    const err = new ApiError(403, 'forbidden', { error: { code: 'FORBIDDEN' } });
    expect(err.status).toBe(403);
    expect(err.code).toBe('FORBIDDEN');
  });
});
