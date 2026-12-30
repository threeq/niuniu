import {
  NO_BOT_KEY,
  NO_BOT_TITLE,
  UNASSIGNED_KEY,
  UNASSIGNED_TITLE,
  groupProjectSessions,
  groupSessions,
} from '../groupSessions';
import type { Session } from '../../api/types';

function s(overrides: Partial<Session>): Session {
  return {
    id: '1',
    session_id: 1,
    kind: 'agent',
    title: 's',
    name: 's',
    project_id: 1,
    bot_id: null,
    parent_session_id: null,
    status: 'queued',
    source: 'user',
    created_at: '2026-05-01T00:00:00Z',
    updated_at: '2026-05-01T00:00:00Z',
    ...overrides,
  };
}

describe('groupSessions', () => {
  it('returns [] for empty input', () => {
    expect(groupSessions([])).toEqual([]);
  });

  it('groups by project_name and sorts items inside each group by updated_at desc', () => {
    const out = groupSessions([
      s({ id: '1', project_name: 'P1', updated_at: '2026-05-01T00:00:00Z' }),
      s({ id: '2', project_name: 'P1', updated_at: '2026-05-03T00:00:00Z' }),
      s({ id: '3', project_name: 'P1', updated_at: '2026-05-02T00:00:00Z' }),
    ]);
    expect(out).toHaveLength(1);
    expect(out[0].key).toBe('P1');
    expect(out[0].sessions.map((x) => x.id)).toEqual(['2', '3', '1']);
    expect(out[0].latestUpdatedAt).toBe('2026-05-03T00:00:00Z');
  });

  it('sorts groups by latestUpdatedAt desc; pins unassigned to last', () => {
    const out = groupSessions([
      s({ id: 'a', project_name: 'Old', updated_at: '2026-04-01T00:00:00Z' }),
      s({ id: 'b', project_name: 'New', updated_at: '2026-05-04T00:00:00Z' }),
      s({ id: 'c', project_name: undefined, updated_at: '2026-05-10T00:00:00Z' }),
      s({ id: 'd', project_name: 'Mid', updated_at: '2026-04-20T00:00:00Z' }),
    ]);
    expect(out.map((x) => x.key)).toEqual(['New', 'Mid', 'Old', UNASSIGNED_KEY]);
    expect(out[3].title).toBe(UNASSIGNED_TITLE);
  });

  it('aggregates stats by mapped status', () => {
    const out = groupSessions([
      s({ id: '1', project_name: 'P', status: 'running' }),
      s({ id: '2', project_name: 'P', status: 'running' }),
      s({ id: '3', project_name: 'P', status: 'needs_review' }),
      s({ id: '4', project_name: 'P', status: 'attention' }),
      s({ id: '5', project_name: 'P', status: 'done' }),
    ]);
    expect(out[0].stats).toEqual({
      running: 2,
      needs_review: 1,
      attention: 1,
    });
  });

  it('aggregates stats from statsSource when provided', () => {
    const filtered = [s({ id: '1', project_name: 'P', status: 'running' })];
    const all = [
      s({ id: '1', project_name: 'P', status: 'running' }),
      s({ id: '2', project_name: 'P', status: 'needs_review' }),
      s({ id: '3', project_name: 'P', status: 'needs_review' }),
    ];
    const out = groupSessions(filtered, { statsSource: all });
    expect(out[0].sessions).toHaveLength(1);
    expect(out[0].stats).toEqual({ running: 1, needs_review: 2, attention: 0 });
  });
});

describe('groupProjectSessions', () => {
  it('turns API groups into Bot-name sections plus no-Bot section', () => {
    const out = groupProjectSessions([
      {
        bot_id: 3,
        bot_name: 'Bot A',
        sessions: [s({ id: '10', bot_id: 3, title: 'Bot task', status: 'running' })],
      },
      {
        bot_id: null,
        bot_name: null,
        sessions: [s({ id: '11', title: 'Plain', status: 'queued' })],
      },
      { bot_id: 5, bot_name: 'Empty', sessions: [] },
    ]);
    expect(out).toHaveLength(2);
    expect(out[0].key).toBe('bot:3');
    expect(out[0].title).toBe('Bot A');
    expect(out[0].sessions[0].id).toBe('10');
    expect(out[0].stats.running).toBe(1);
    expect(out[1].key).toBe(NO_BOT_KEY);
    expect(out[1].title).toBe(NO_BOT_TITLE);
  });

  it('falls back to Bot #id when bot_name is missing', () => {
    const out = groupProjectSessions([
      { bot_id: 7, bot_name: null, sessions: [s({ id: '20', bot_id: 7 })] },
    ]);
    expect(out[0].title).toBe('Bot #7');
  });
});
