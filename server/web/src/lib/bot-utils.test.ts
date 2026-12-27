import { describe, it, expect } from 'vitest';
import {
  botTaskStatusBadgeClass,
  botTaskTypeBadgeClass,
  botTemplateById,
  filterBotTasks,
  sortTasksByRecentActivity,
  taskInstructions,
} from './bot-utils';
import type { BotTask } from '@/types/bot';
import enBots from '@/i18n/locales/en/bots.json';
import zhCNBots from '@/i18n/locales/zh-CN/bots.json';
import zhTWBots from '@/i18n/locales/zh-TW/bots.json';

function makeTask(overrides: Partial<BotTask> = {}): BotTask {
  return {
    id: 1,
    bot_id: 7,
    owner_type: 'user',
    owner_id: 1,
    project_id: null,
    issue_id: null,
    workspace_id: 10,
    task_type: 'agent',
    title: 'task',
    status: 'queued',
    source: 'user',
    source_ref: '',
    created_by: 1,
    bot_run_id: null,
    last_activity_at: '2026-12-20T00:00:00Z',
    archived_at: null,
    metadata: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

describe('bot-utils', () => {
  it('sorts tasks by last activity descending', () => {
    const old = makeTask({ id: 1, title: 'old', last_activity_at: '2026-12-01T00:00:00Z' });
    const recent = makeTask({ id: 2, title: 'recent', last_activity_at: '2026-12-10T00:00:00Z' });
    const middle = makeTask({ id: 3, title: 'middle', last_activity_at: '2026-12-05T00:00:00Z' });
    expect(sortTasksByRecentActivity([old, recent, middle]).map((t) => t.title)).toEqual([
      'recent',
      'middle',
      'old',
    ]);
  });

  it('filters by type and status and keeps recent-activity order', () => {
    const tasks = [
      makeTask({ id: 1, title: 'agent-done', task_type: 'agent', status: 'done', last_activity_at: '2026-12-01T00:00:00Z' }),
      makeTask({ id: 2, title: 'terminal-run', task_type: 'terminal', status: 'running', last_activity_at: '2026-12-03T00:00:00Z' }),
      makeTask({ id: 3, title: 'agent-run', task_type: 'agent', status: 'running', last_activity_at: '2026-12-02T00:00:00Z' }),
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
      makeTask({ id: 1, title: 'stopped', status: 'cancelled' }),
      makeTask({ id: 2, title: 'running', status: 'running' }),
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
