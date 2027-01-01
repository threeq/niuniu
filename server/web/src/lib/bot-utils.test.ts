import { describe, it, expect } from 'vitest';
import {
  botTaskStatusBadgeClass,
  botTaskTypeBadgeClass,
  botTemplateById,
  deriveBotMainActivity,
  filterBotTasks,
  sortTasksByRecentActivity,
  taskInstructions,
} from './bot-utils';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';
import enBots from '@/i18n/locales/en/bots.json';
import zhCNBots from '@/i18n/locales/zh-CN/bots.json';
import zhTWBots from '@/i18n/locales/zh-TW/bots.json';

function makeTask(overrides: Partial<Session> = {}): Session {
  return makeSession({
    id: '1',
    session_id: 1,
    bot_id: 7,
    project_id: null,
    kind: 'agent',
    title: 'task',
    name: 'task',
    status: 'queued',
    source: 'user',
    created_by: 1,
    last_activity_at: '2026-12-20T00:00:00Z',
    metadata: {},
    ...overrides,
  });
}

describe('bot-utils', () => {
  it('sorts tasks by last activity descending', () => {
    const old = makeTask({ id: '1', session_id: 1, title: 'old', last_activity_at: '2026-12-01T00:00:00Z' });
    const recent = makeTask({ id: '2', session_id: 2, title: 'recent', last_activity_at: '2026-12-10T00:00:00Z' });
    const middle = makeTask({ id: '3', session_id: 3, title: 'middle', last_activity_at: '2026-12-05T00:00:00Z' });
    expect(sortTasksByRecentActivity([old, recent, middle]).map((t) => t.title)).toEqual([
      'recent',
      'middle',
      'old',
    ]);
  });

  it('filters by type and status and keeps recent-activity order', () => {
    const tasks = [
      makeTask({ id: '1', session_id: 1, title: 'agent-done', kind: 'agent', status: 'done', last_activity_at: '2026-12-01T00:00:00Z' }),
      makeTask({ id: '2', session_id: 2, title: 'terminal-run', kind: 'terminal', status: 'running', last_activity_at: '2026-12-03T00:00:00Z' }),
      makeTask({ id: '3', session_id: 3, title: 'agent-run', kind: 'agent', status: 'running', last_activity_at: '2026-12-02T00:00:00Z' }),
    ];
    expect(filterBotTasks(tasks, 'all', 'all').map((t) => t.title)).toEqual([
      'terminal-run',
      'agent-run',
      'agent-done',
    ]);
    expect(filterBotTasks(tasks, 'agent', 'all').map((t) => t.title)).toEqual([
      'agent-run',
      'agent-done',
    ]);
    expect(filterBotTasks(tasks, 'all', 'running').map((t) => t.title)).toEqual([
      'terminal-run',
      'agent-run',
    ]);
    expect(filterBotTasks(tasks, 'terminal', 'done')).toEqual([]);
    // Multi-select status combination: running OR done.
    expect(filterBotTasks(tasks, 'all', ['running', 'done']).map((t) => t.title)).toEqual([
      'terminal-run',
      'agent-run',
      'agent-done',
    ]);
    expect(filterBotTasks(tasks, 'all', []).map((t) => t.title)).toEqual([
      'terminal-run',
      'agent-run',
      'agent-done',
    ]);
  });

  it('extracts task instructions from metadata', () => {
    expect(taskInstructions(makeTask({ metadata: { description: 'do x' } }))).toBe('do x');
    expect(taskInstructions(makeTask({ metadata: { instructions: 'fallback' } }))).toBe('fallback');
    expect(taskInstructions(makeTask({ metadata: {} }))).toBe('');
  });

  it('falls back to the general template for unknown ids', () => {
    expect(botTemplateById('ops').id).toBe('ops');
    expect(botTemplateById('unknown').id).toBe('general');
    expect(botTemplateById(undefined).id).toBe('general');
  });

  it('filters cancelled tasks and gives them a neutral badge', () => {
    const tasks = [
      makeTask({ id: '1', session_id: 1, title: 'stopped', status: 'cancelled' }),
      makeTask({ id: '2', session_id: 2, title: 'running', status: 'running' }),
    ];
    const stopped = filterBotTasks(tasks, 'all', 'cancelled');
    expect(stopped.map((t) => t.title)).toEqual(['stopped']);
    expect(stopped[0].status).toBe('cancelled');
    expect(botTaskStatusBadgeClass('cancelled')).toContain('bg-muted');
    expect(botTaskStatusBadgeClass('cancelled')).not.toContain('text-brand');
    expect(zhCNBots.status.task.cancelled).toBe('已取消');
    expect(enBots.status.task.cancelled).toBe('Cancelled');
    expect(zhTWBots.status.task.cancelled).toBe('已取消');
  });

  it('keeps task type badges neutral and distinct from the running status color', () => {
    const agentType = botTaskTypeBadgeClass('agent');
    const terminalType = botTaskTypeBadgeClass('terminal');
    const runningStatus = botTaskStatusBadgeClass('running');
    expect(agentType).not.toBe(runningStatus);
    expect(agentType).not.toContain('text-brand');
    expect(agentType).not.toContain('text-info');
    expect(terminalType).not.toContain('text-info');
    // Queued is neutral as well so blue is reserved for the running state.
    expect(botTaskStatusBadgeClass('queued')).not.toContain('text-brand');
  });
});

describe('deriveBotMainActivity', () => {
  it('shows running when the main session is running, even with waiting tasks', () => {
    const activity = deriveBotMainActivity({ main_session_status: 'running' }, [
      makeTask({ id: '1', session_id: 1, status: 'waiting_human' }),
      makeTask({ id: '2', session_id: 2, status: 'queued' }),
    ]);
    expect(activity.state).toBe('running');
    expect(activity.activeTaskCount).toBe(2);
  });

  it('shows running when agent_status is running even if session status is not running', () => {
    const activity = deriveBotMainActivity(
      { main_session_status: 'needs_review', agent_status: 'running' },
      [makeTask({ id: '1', session_id: 1, status: 'waiting_human' })],
    );
    expect(activity.state).toBe('running');
    expect(activity.humanTaskCount).toBe(1);
  });

  it('treats the main session own needs_review/attention/waiting_human as idle, not waiting_human', () => {
    for (const status of ['needs_review', 'attention', 'waiting_human', 'queued', 'done'] as const) {
      const activity = deriveBotMainActivity({ main_session_status: status }, []);
      expect(activity.state).toBe('idle');
      expect(activity.activeTaskCount).toBe(0);
    }
  });

  it('shows waiting_tasks instead of waiting_human when main is needy but a subtask is running', () => {
    for (const mainStatus of ['needs_review', 'attention'] as const) {
      const activity = deriveBotMainActivity({ main_session_status: mainStatus }, [
        makeTask({ id: '1', session_id: 1, status: 'running' }),
      ]);
      expect(activity.state).toBe('waiting_tasks');
      expect(activity.waitingTaskCount).toBe(1);
      expect(activity.humanTaskCount).toBe(0);
    }
  });

  it('shows waiting_human only for subtasks needing human attention', () => {
    for (const status of ['waiting_human', 'needs_review', 'attention'] as const) {
      const activity = deriveBotMainActivity({ main_session_status: 'done' }, [
        makeTask({ id: '1', session_id: 1, status }),
        makeTask({ id: '2', session_id: 2, status: 'running' }),
      ]);
      expect(activity.state).toBe('waiting_human');
      expect(activity.humanTaskCount).toBe(1);
      expect(activity.waitingTaskCount).toBe(1);
    }
  });

  it('shows waiting_tasks for active running/queued/blocked subtasks when main is idle', () => {
    const activity = deriveBotMainActivity({ main_session_status: 'done' }, [
      makeTask({ id: '1', session_id: 1, status: 'running' }),
      makeTask({ id: '2', session_id: 2, status: 'queued' }),
      makeTask({ id: '3', session_id: 3, status: 'blocked' }),
    ]);
    expect(activity.state).toBe('waiting_tasks');
    expect(activity.waitingTaskCount).toBe(3);
    expect(activity.humanTaskCount).toBe(0);
  });

  it('stays idle for finished/failed/cancelled/archived tasks and ignores main-kind tasks', () => {
    const activity = deriveBotMainActivity({ main_session_status: 'queued' }, [
      makeTask({ id: '1', session_id: 1, status: 'done' }),
      makeTask({ id: '2', session_id: 2, status: 'failed' }),
      makeTask({ id: '3', session_id: 3, status: 'cancelled' }),
      makeTask({ id: '4', session_id: 4, status: 'archived' }),
      makeTask({ id: '5', session_id: 5, kind: 'main', status: 'running' }),
    ]);
    expect(activity.state).toBe('idle');
    expect(activity.activeTaskCount).toBe(0);
  });

  it('handles missing status and tasks', () => {
    expect(deriveBotMainActivity({}, undefined).state).toBe('idle');
    expect(deriveBotMainActivity({ main_session_status: null }, null).state).toBe('idle');
  });
});
