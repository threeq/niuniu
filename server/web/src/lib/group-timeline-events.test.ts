import { describe, expect, it } from 'vitest';
import {
  buildTimelineTurns,
  formatDuration,
  groupTimelineEvents,
  isCollapsibleUserMessage,
  reuseUnchangedGroups,
} from './group-timeline-events';
import type { TimelineEvent } from '@/pages/sessions/panels/chat-message';

const ev = (id: string, type: string): TimelineEvent => ({
  id,
  messageId: id,
  type,
  role: 'assistant',
  content: '',
});

describe('groupTimelineEvents', () => {
  it('groups consecutive tool uses and lets text break the group', () => {
    const a = ev('a', 'tool_use');
    const b = ev('b', 'tool_use');
    const t = ev('t', 'text');
    const c = ev('c', 'tool_use');

    const grouped = groupTimelineEvents([a, b, t, c]);
    expect(grouped).toHaveLength(3);
    expect(grouped[0]).toEqual([a, b]);
    expect(grouped[1]).toBe(t);
    // A lone tool use stays unwrapped.
    expect(grouped[2]).toBe(c);
  });

  it('skips tool_result events (rendered inside their tool card)', () => {
    const a = ev('a', 'tool_use');
    const r = ev('r', 'tool_result');
    expect(groupTimelineEvents([a, r])).toEqual([a]);
  });
});

describe('buildTimelineTurns', () => {
  const base = (id: string, overrides: Partial<TimelineEvent>): TimelineEvent => ({
    id,
    messageId: id,
    type: 'text',
    role: 'assistant',
    content: '',
    ...overrides,
  });

  it('splits turns on user text and keeps leading orphan events', () => {
    const orphan = base('o', { type: 'system_info', role: 'system', content: 'notice' });
    const u1 = base('u1', { role: 'user', content: 'first' });
    const a1 = base('a1', { content: 'answer 1' });
    const u2 = base('u2', { role: 'user', content: 'second' });
    const a2 = base('a2', { content: 'answer 2' });

    const turns = buildTimelineTurns([orphan, u1, a1, u2, a2]);
    expect(turns).toHaveLength(3);
    expect(turns[0].userEvent).toBeNull();
    expect(turns[0].systemEvents).toEqual([orphan]);
    expect(turns[1].userEvent).toBe(u1);
    expect(turns[1].finalAnswer).toBe(a1);
    expect(turns[2].userEvent).toBe(u2);
    expect(turns[2].finalAnswer).toBe(a2);
  });

  it('separates final answer from process events and counts stats', () => {
    const u = base('u', { role: 'user', content: 'do it' });
    const thinking = base('th', { type: 'thinking', content: 'hmm' });
    const t1 = base('t1', { type: 'tool_use', toolName: 'Bash', toolUseId: 'tu1' });
    const t2 = base('t2', { type: 'tool_use', toolName: 'Read', toolUseId: 'tu2' });
    const r1 = base('r1', { type: 'tool_result', toolUseId: 'tu1', content: 'ok' });
    const r2 = base('r2', { type: 'tool_result', toolUseId: 'tu2', content: 'ok' });
    const mid = base('mid', { content: 'intermediate' });
    const final = base('final', { content: 'final answer' });
    const done = base('done', { type: 'done', durationMs: 40600 });

    const toolResults = new Map([
      ['tu1', { content: 'ok' }],
      ['tu2', { content: 'ok' }],
    ]);
    const [turn] = buildTimelineTurns(
      [u, thinking, t1, r1, t2, r2, mid, final, done],
      toolResults,
    );
    expect(turn.finalAnswer).toBe(final);
    expect(turn.processEvents).toContain(thinking);
    expect(turn.processEvents).toContain(mid);
    expect(turn.processEvents).toContain(done);
    expect(turn.processEvents).not.toContain(final);
    expect(turn.stats).toMatchObject({
      toolCount: 2,
      thinkingCount: 1,
      hasError: false,
      hasProcessContent: true,
      isRunning: false,
      durationMs: 40600,
    });
  });

  it('does not create process content for a single assistant answer (done only)', () => {
    const u = base('u', { role: 'user', content: 'hi' });
    const a = base('a', { content: 'hello' });
    const done = base('done', { type: 'done', durationMs: 1200 });
    const [turn] = buildTimelineTurns([u, a, done]);
    expect(turn.finalAnswer).toBe(a);
    expect(turn.stats.hasProcessContent).toBe(false);
  });

  it('elevates failed tools, errors and interactive cards out of process', () => {
    const u = base('u', { role: 'user', content: 'setup' });
    const failed = base('failed', { type: 'tool_use', toolName: 'Bash', toolUseId: 'tu1' });
    const err = base('err', { type: 'error', role: 'assistant', content: 'boom' });
    const draft = base('draft', {
      type: 'tool_use',
      toolName: 'mcp__x__draft_integration',
      toolUseId: 'tu2',
    });
    const final = base('final', { content: 'done' });
    const toolResults = new Map([
      ['tu1', { content: 'failed', isError: true }],
      [
        'tu2',
        {
          content: JSON.stringify({
            id: 1,
            status: 'draft',
          }),
        },
      ],
    ]);
    const [turn] = buildTimelineTurns([u, failed, err, draft, final], toolResults);
    expect(turn.elevatedToolEvents).toEqual([failed]);
    expect(turn.errorEvents).toEqual([err]);
    expect(turn.interactiveToolEvents).toEqual([draft]);
    expect(turn.processEvents).toContain(draft);
    expect(turn.processEvents).not.toContain(failed);
    expect(turn.processEvents).not.toContain(err);
    expect(turn.stats.hasError).toBe(true);
  });

  it('marks streaming / pending tool turns as running', () => {
    const u = base('u', { role: 'user', content: 'go' });
    const tool = base('t', { type: 'tool_use', toolName: 'Bash', toolUseId: 'tu1' });
    const [turn] = buildTimelineTurns([u, tool], new Map());
    expect(turn.stats.isRunning).toBe(true);
  });
});

describe('formatDuration', () => {
  it('formats sub-minute and multi-minute durations', () => {
    expect(formatDuration(40600)).toBe('40.6s');
    expect(formatDuration(125000)).toBe('2m5s');
    expect(formatDuration(undefined)).toBeNull();
  });
});

describe('isCollapsibleUserMessage', () => {
  it('collapses long messages and task-result payloads only', () => {
    expect(isCollapsibleUserMessage('short prompt')).toBe(false);
    expect(isCollapsibleUserMessage('x'.repeat(501))).toBe(true);
    expect(isCollapsibleUserMessage('x'.repeat(500))).toBe(false);
    expect(isCollapsibleUserMessage('【任务结果】all good')).toBe(true);
    expect(isCollapsibleUserMessage('  [任务结果] done')).toBe(true);
  });
});

describe('reuseUnchangedGroups', () => {
  it('reuses the previous array when member events are unchanged', () => {
    const a = ev('a', 'tool_use');
    const b = ev('b', 'tool_use');
    const prev = groupTimelineEvents([a, b]);
    const next = groupTimelineEvents([a, b]);

    // groupTimelineEvents allocated a fresh array; the identity must survive.
    expect(next[0]).not.toBe(prev[0]);
    expect(reuseUnchangedGroups(prev, next)[0]).toBe(prev[0]);
  });

  it('replaces only the group whose members changed', () => {
    const a = ev('a', 'tool_use');
    const b = ev('b', 'tool_use');
    const x = ev('x', 'tool_use');
    const prev = groupTimelineEvents([a, b, ev('t', 'text'), x]);

    // One member of the first group is updated (new object identity).
    const b2 = { ...b, toolInput: '{"path":"a.ts"}' };
    const next = groupTimelineEvents([a, b2, ev('t2', 'text'), x]);
    const merged = reuseUnchangedGroups(prev, next);

    expect(merged[0]).not.toBe(prev[0]);
    expect((merged[0] as TimelineEvent[])[1]).toBe(b2);
    // [group, text, lone tool use] — the trailing single tool use is still
    // the same object.
    expect(merged).toHaveLength(3);
    expect(merged[2]).toBe(x);
  });
});
