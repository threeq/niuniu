import { lightColors } from '../../theme/tokens';
import {
  getIdBadgeColors,
  hasAnyBgTask,
  mapSessionStatus,
} from '../../utils/sessionCardHelpers';
import type { BgTaskAggregateDTO, Session } from '../types';

function session(overrides: Partial<Session>): Session {
  return {
    id: '1',
    session_id: 1,
    kind: 'agent',
    title: 't',
    name: 't',
    project_id: 1,
    bot_id: null,
    parent_session_id: null,
    status: 'queued',
    source: 'user',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

describe('mapSessionStatus', () => {
  test('returns canonical status directly', () => {
    expect(mapSessionStatus(session({ status: 'running' }))).toBe('running');
    expect(mapSessionStatus(session({ status: 'needs_review' }))).toBe('needs_review');
    expect(mapSessionStatus(session({ status: 'waiting_human' }))).toBe('waiting_human');
    expect(mapSessionStatus(session({ status: 'attention' }))).toBe('attention');
    expect(mapSessionStatus(session({ status: 'blocked' }))).toBe('blocked');
    expect(mapSessionStatus(session({ status: 'done' }))).toBe('done');
    expect(mapSessionStatus(session({ status: 'failed' }))).toBe('failed');
    expect(mapSessionStatus(session({ status: 'cancelled' }))).toBe('cancelled');
    expect(mapSessionStatus(session({ status: 'archived' }))).toBe('archived');
    expect(mapSessionStatus(session({ status: 'queued' }))).toBe('queued');
  });
});

describe('getIdBadgeColors', () => {
  test('running / done → success bg + white text', () => {
    expect(getIdBadgeColors('running', lightColors)).toEqual({
      bg: lightColors.status.success,
      text: '#FFFFFF',
    });
    expect(getIdBadgeColors('done', lightColors).bg).toBe(lightColors.status.success);
  });

  test('attention / failed → error bg + white text', () => {
    expect(getIdBadgeColors('attention', lightColors).bg).toBe(lightColors.status.error);
    expect(getIdBadgeColors('failed', lightColors).bg).toBe(lightColors.status.error);
  });

  test('needs_review / waiting_human / queued → warning bg', () => {
    expect(getIdBadgeColors('needs_review', lightColors).bg).toBe(lightColors.status.warning);
    expect(getIdBadgeColors('waiting_human', lightColors).bg).toBe(lightColors.status.warning);
    expect(getIdBadgeColors('queued', lightColors).bg).toBe(lightColors.status.warning);
  });

  test('unknown / undefined → muted bg + secondary text', () => {
    expect(getIdBadgeColors(undefined, lightColors)).toEqual({
      bg: lightColors.bg.muted,
      text: lightColors.text.secondary,
    });
    expect(getIdBadgeColors('archived', lightColors).bg).toBe(lightColors.bg.muted);
  });
});

describe('hasAnyBgTask', () => {
  const empty: BgTaskAggregateDTO = {
    agent_busy: false,
    bash_count: 0,
    wakeup_count: 0,
    subagent_count: 0,
    cron_count: 0,
  };

  test('undefined → false', () => {
    expect(hasAnyBgTask(undefined)).toBe(false);
  });

  test('all-zero → false', () => {
    expect(hasAnyBgTask(empty)).toBe(false);
  });

  test('agent_busy true → true', () => {
    expect(hasAnyBgTask({ ...empty, agent_busy: true })).toBe(true);
  });

  test('any count > 0 → true', () => {
    expect(hasAnyBgTask({ ...empty, bash_count: 1 })).toBe(true);
    expect(hasAnyBgTask({ ...empty, wakeup_count: 3 })).toBe(true);
    expect(hasAnyBgTask({ ...empty, subagent_count: 1 })).toBe(true);
    expect(hasAnyBgTask({ ...empty, cron_count: 2 })).toBe(true);
  });
});
