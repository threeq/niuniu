import { describe, it, expect, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { deriveBlockKeys } from '@/lib/chat-block-key';
import { ChatTimeline } from './chat-turn';
import type { TimelineEvent } from './chat-message';

const copyMock = vi.fn().mockResolvedValue(true);
vi.mock('@/lib/copy-to-clipboard', () => ({
  copyTextToClipboard: (text: string) => copyMock(text),
}));

let seq = 0;
function ev(overrides: Partial<TimelineEvent> & Pick<TimelineEvent, 'type' | 'role'>): TimelineEvent {
  seq += 1;
  return {
    id: `e${seq}`,
    messageId: `m${seq}`,
    content: '',
    ...overrides,
  };
}

function buildToolResults(events: TimelineEvent[]) {
  const map = new Map<string, { content: string; isError?: boolean }>();
  for (const e of events) {
    if (e.type === 'tool_result' && e.toolUseId) {
      map.set(e.toolUseId, { content: e.content, isError: e.isError });
    }
  }
  return map;
}

function renderTimeline(
  events: TimelineEvent[],
  options?: {
    onTogglePin?: (event: TimelineEvent) => void;
    sessionState?: 'idle' | 'running' | 'waiting_confirm';
  },
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const toolResults = buildToolResults(events);
  const blockKeyByEventId = deriveBlockKeys(events);
  const renderTree = () => (
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <ChatTimeline
          events={events}
          cliType="claude"
          toolResults={toolResults}
          workspaceId="42"
          blockKeyByEventId={blockKeyByEventId}
          pinnedKeys={new Set()}
          onTogglePin={options?.onTogglePin}
          sessionState={options?.sessionState ?? 'idle'}
        />
      </I18nextProvider>
    </QueryClientProvider>
  );
  const result = render(renderTree());
  return {
    ...result,
    rerender: (nextEvents: TimelineEvent[], nextOptions?: typeof options) => {
      const nextToolResults = buildToolResults(nextEvents);
      const nextBlockKeys = deriveBlockKeys(nextEvents);
      result.rerender(
        <QueryClientProvider client={qc}>
          <I18nextProvider i18n={i18n}>
            <ChatTimeline
              events={nextEvents}
              cliType="claude"
              toolResults={nextToolResults}
              workspaceId="42"
              blockKeyByEventId={nextBlockKeys}
              pinnedKeys={new Set()}
              onTogglePin={nextOptions?.onTogglePin ?? options?.onTogglePin}
              sessionState={nextOptions?.sessionState ?? options?.sessionState ?? 'idle'}
            />
          </I18nextProvider>
        </QueryClientProvider>,
      );
    },
  };
}

/** user → thinking → 2 tools → intermediate assistant text → final answer → done */
function richTurnEvents(): TimelineEvent[] {
  const user = ev({ type: 'text', role: 'user', content: '帮我修复登录问题' });
  const thinking = ev({
    type: 'thinking',
    role: 'assistant',
    content: '先分析代码结构',
  });
  const t1 = ev({
    type: 'tool_use',
    role: 'assistant',
    toolName: 'Bash',
    toolUseId: 'tu1',
    toolInput: JSON.stringify({ command: 'ls' }),
  });
  const t2 = ev({
    type: 'tool_use',
    role: 'assistant',
    toolName: 'Read',
    toolUseId: 'tu2',
    toolInput: JSON.stringify({ file_path: 'src/auth.ts' }),
  });
  const r1 = ev({
    type: 'tool_result',
    role: 'user',
    toolUseId: 'tu1',
    content: 'ok',
  });
  const r2 = ev({
    type: 'tool_result',
    role: 'user',
    toolUseId: 'tu2',
    content: 'ok',
  });
  const mid = ev({
    type: 'text',
    role: 'assistant',
    content: '我先看一下相关文件。',
  });
  const final = ev({
    type: 'text',
    role: 'assistant',
    content: '已经修复完成。',
  });
  const done = ev({
    type: 'done',
    role: 'assistant',
    createdAt: 1718900000000,
    durationMs: 40600,
    inputTokens: 12340,
    outputTokens: 560,
    numTurns: 3,
  });
  return [user, thinking, t1, r1, t2, r2, mid, final, done];
}

describe('ChatTimeline progressive disclosure', () => {
  beforeEach(() => {
    copyMock.mockClear();
  });

  it('shows only the final answer and an expandable process summary by default', () => {
    renderTimeline(richTurnEvents());

    // Final answer is visible; intermediate text / thinking / tools are not.
    expect(screen.getByText('已经修复完成。')).toBeInTheDocument();
    expect(screen.queryByText('我先看一下相关文件。')).not.toBeInTheDocument();
    expect(screen.queryByText('先分析代码结构')).not.toBeInTheDocument();
    expect(screen.queryByText(/Bash/)).not.toBeInTheDocument();

    // Stats are hidden until the process is expanded.
    expect(screen.queryByText(/↑12\.3k/)).not.toBeInTheDocument();
    expect(screen.queryByText(/3 轮/)).not.toBeInTheDocument();
    expect(screen.queryByText(/tool uses/i)).not.toBeInTheDocument();
    expect(screen.queryByText('完成')).not.toBeInTheDocument();

    const toggle = screen.getByTestId('turn-process-toggle');
    expect(toggle.tagName).toBe('BUTTON');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('执行过程');
    expect(toggle).toHaveTextContent('2 个操作');
    expect(toggle).toHaveTextContent('1 段思考');
    expect(toggle).toHaveTextContent('40.6s');

    // One agent label per turn, without a timestamp in the concise view.
    const labels = screen.getAllByTestId('turn-agent-label');
    expect(labels).toHaveLength(1);
    expect(labels[0]).toHaveTextContent('🐂Niuniu(claude)');
    expect(labels[0].textContent).not.toMatch(/\d{2}:\d{2}/);
  });

  it('expands the full process in original order with stats', () => {
    renderTimeline(richTurnEvents());
    const toggle = screen.getByTestId('turn-process-toggle');
    fireEvent.click(toggle);

    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('turn-process-details')).toBeInTheDocument();

    // Thinking block.
    expect(screen.getByText('思考')).toBeInTheDocument();
    expect(screen.getByText('先分析代码结构')).toBeInTheDocument();

    // Intermediate assistant text.
    expect(screen.getByText('我先看一下相关文件。')).toBeInTheDocument();

    // Tool group expands into tool cards (no English "tool uses"/"Done (N)").
    expect(screen.getByText('2 个操作')).toBeInTheDocument();
    expect(screen.getByText('Bash')).toBeInTheDocument();
    expect(screen.getByText('Read')).toBeInTheDocument();
    expect(screen.queryByText(/tool uses/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Done \(/)).not.toBeInTheDocument();
    // The group can still be collapsed/expanded manually.
    const details = screen.getByTestId('turn-process-details');
    const groupToggle = within(details).getByRole('button', { name: /2 个操作/ });
    expect(groupToggle).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(groupToggle);
    expect(groupToggle).toHaveAttribute('aria-expanded', 'false');
    expect(within(details).getByText('(Bash, Read)')).toBeInTheDocument();

    // Done stats: tokens, turns, duration, completion time.
    expect(screen.getByText('完成')).toBeInTheDocument();
    expect(screen.getByText('↑12.3k ↓560 Token')).toBeInTheDocument();
    expect(screen.getByText(/3 轮/)).toBeInTheDocument();
    expect(screen.getByText(/\d{2}-\d{2} \d{2}:\d{2}:\d{2}/)).toBeInTheDocument();
  });

  it('does not render a process row for a plain single-answer turn', () => {
    const events = [
      ev({ type: 'text', role: 'user', content: '你好' }),
      ev({ type: 'text', role: 'assistant', content: 'hello there' }),
      ev({
        type: 'done',
        role: 'assistant',
        durationMs: 1200,
        inputTokens: 100,
        outputTokens: 20,
      }),
    ];
    renderTimeline(events);

    expect(screen.getByText('hello there')).toBeInTheDocument();
    expect(screen.queryByTestId('turn-process-toggle')).not.toBeInTheDocument();
    // The standalone done stats row is not shown in concise mode.
    expect(screen.queryByText(/↑100/)).not.toBeInTheDocument();
    expect(screen.queryByText('完成')).not.toBeInTheDocument();
    expect(screen.getByTestId('turn-agent-label')).toHaveTextContent('🐂Niuniu(claude)');
  });

  it('keeps tool failures visible with a failed summary state', () => {
    const events = [
      ev({ type: 'text', role: 'user', content: '跑一下命令' }),
      ev({
        type: 'tool_use',
        role: 'assistant',
        toolName: 'Bash',
        toolUseId: 'tu1',
        toolInput: JSON.stringify({ command: 'rm -rf /' }),
      }),
      ev({
        type: 'tool_result',
        role: 'user',
        toolUseId: 'tu1',
        content: 'permission denied',
        isError: true,
      }),
      ev({ type: 'text', role: 'assistant', content: '命令被拒绝了' }),
    ];
    renderTimeline(events);

    const toggle = screen.getByTestId('turn-process-toggle');
    expect(toggle).toHaveTextContent('执行失败');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    // Failed tool card is elevated and visible without expanding.
    expect(screen.getByTestId('turn-failed-tools')).toBeInTheDocument();
    expect(screen.getByText(/permission denied/)).toBeInTheDocument();
    expect(screen.getByText('命令被拒绝了')).toBeInTheDocument();
  });

  it('keeps error events visible even when the process is collapsed', () => {
    const events = [
      ev({ type: 'text', role: 'user', content: '开始' }),
      ev({ type: 'thinking', role: 'assistant', content: '计划中' }),
      ev({ type: 'error', role: 'assistant', content: 'network down' }),
    ];
    renderTimeline(events);

    const toggle = screen.getByTestId('turn-process-toggle');
    expect(toggle).toHaveTextContent('执行失败');
    expect(toggle.className).toMatch(/destructive-text/);
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('network down');
  });

  it('lifts integration draft and connection cards outside the collapsed process', () => {
    const draftView = {
      id: 9,
      status: 'draft',
      kind: 'provider',
      target_name: 'stripe',
      issues: [],
      requires_second_confirmation: false,
      card: null,
    };
    const connectionCard = {
      provider: 'github',
      credential_alias: 'gh-main',
      credential_fields: ['token'],
      operations: [],
      needs_admin: true,
      session_id: 42,
      project_id: 1,
      service_label: 'GitHub',
    };
    const events = [
      ev({ type: 'text', role: 'user', content: '帮我配置集成' }),
      ev({
        type: 'tool_use',
        role: 'assistant',
        toolName: 'mcp__niuniu__draft_integration',
        toolUseId: 'tu1',
        toolInput: '{}',
      }),
      ev({
        type: 'tool_result',
        role: 'user',
        toolUseId: 'tu1',
        content: JSON.stringify({ data: draftView }),
      }),
      ev({
        type: 'tool_use',
        role: 'assistant',
        toolName: 'mcp__niuniu__propose_connection',
        toolUseId: 'tu2',
        toolInput: '{}',
      }),
      ev({
        type: 'tool_result',
        role: 'user',
        toolUseId: 'tu2',
        content: JSON.stringify({ data: connectionCard }),
      }),
      ev({ type: 'text', role: 'assistant', content: '请确认配置' }),
    ];
    renderTimeline(events);

    expect(screen.getByTestId('turn-process-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByTestId('integration-draft-chat-card')).toBeInTheDocument();
    expect(screen.getByTestId('connection-chat-card')).toBeInTheDocument();

    // Expanding must not duplicate the lifted cards.
    fireEvent.click(screen.getByTestId('turn-process-toggle'));
    expect(screen.getAllByTestId('integration-draft-chat-card')).toHaveLength(1);
    expect(screen.getAllByTestId('connection-chat-card')).toHaveLength(1);
  });

  it('shows running state with spinner while a turn is in flight', () => {
    const events = [
      ev({ type: 'text', role: 'user', content: '开始' }),
      ev({
        type: 'tool_use',
        role: 'assistant',
        toolName: 'Bash',
        toolUseId: 'tu1',
        toolInput: JSON.stringify({ command: 'sleep 1' }),
      }),
    ];
    renderTimeline(events, { sessionState: 'running' });

    const toggle = screen.getByTestId('turn-process-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('执行中');
    expect(toggle).toHaveTextContent('1 个操作');
    expect(screen.getByTestId('turn-process-spinner')).toBeInTheDocument();
  });

  it('keeps streaming assistant text visible and settles after completion', () => {
    const user = ev({ type: 'text', role: 'user', content: '写一段话' });
    const streaming = ev({
      type: 'text',
      role: 'assistant',
      content: '正在输出',
      streaming: true,
    });
    const { rerender } = renderTimeline([user, streaming], { sessionState: 'running' });

    expect(screen.getByText('正在输出')).toBeInTheDocument();
    expect(screen.getByTestId('streaming-cursor')).toBeInTheDocument();
    expect(screen.queryByTestId('turn-process-toggle')).not.toBeInTheDocument();

    const settled = ev({
      type: 'text',
      role: 'assistant',
      content: '正在输出完成',
      streaming: false,
    });
    rerender([user, settled], { sessionState: 'idle' });
    expect(screen.getByText('正在输出完成')).toBeInTheDocument();
    expect(screen.queryByTestId('streaming-cursor')).not.toBeInTheDocument();
    expect(screen.queryByTestId('turn-process-toggle')).not.toBeInTheDocument();
  });

  it('keeps copy and pin actions working on user and final assistant messages', () => {
    const onTogglePin = vi.fn();
    const events = [
      ev({ type: 'text', role: 'user', content: '请总结' }),
      ev({ type: 'text', role: 'assistant', content: '最终总结内容' }),
    ];
    renderTimeline(events, { onTogglePin });

    const copyButtons = screen.getAllByRole('button', { name: '复制消息' });
    expect(copyButtons).toHaveLength(2);
    fireEvent.click(copyButtons[0]);
    expect(copyMock).toHaveBeenCalledWith('请总结');
    fireEvent.click(copyButtons[1]);
    expect(copyMock).toHaveBeenCalledWith('最终总结内容');

    const pinButtons = screen.getAllByRole('button', { name: '钉住消息' });
    expect(pinButtons).toHaveLength(2);
    fireEvent.click(pinButtons[0]);
    expect(onTogglePin).toHaveBeenCalledTimes(1);
    fireEvent.click(pinButtons[1]);
    expect(onTogglePin).toHaveBeenCalledTimes(2);
  });

  it('renders one agent label per turn across multiple turns and keeps orphan events', () => {
    const events = [
      ev({ type: 'system_info', role: 'system', content: '系统通知' }),
      ev({ type: 'text', role: 'user', content: '第一轮' }),
      ev({ type: 'text', role: 'assistant', content: '第一轮回答' }),
      ev({ type: 'text', role: 'user', content: '第二轮' }),
      ev({ type: 'text', role: 'assistant', content: '第二轮回答' },
      ),
    ];
    renderTimeline(events);
    expect(screen.getByText('系统通知')).toBeInTheDocument();
    expect(screen.getByText('第一轮回答')).toBeInTheDocument();
    expect(screen.getByText('第二轮回答')).toBeInTheDocument();
    expect(screen.getAllByTestId('turn-agent-label')).toHaveLength(2);
  });
});

describe('long user message and task-result collapse', () => {
  const attachment = {
    path: 'docs/spec.md',
    type: 'ref' as const,
    name: 'spec.md',
  };
  const attachSuffix = `\n\n[${String.fromCharCode(0x9644, 0x4ef6)}: docs/spec.md]`;

  it('collapses a long user message to 3 lines and toggles expand/collapse', () => {
    const longText = '这是一段很长的需求说明。'.repeat(60);
    expect(longText.length).toBeGreaterThan(500);
    const userEvent = ev({
      type: 'text',
      role: 'user',
      content: longText + attachSuffix,
      attachments: [attachment],
    });
    renderTimeline([userEvent]);

    const text = screen.getByTestId('chat-user-text');
    expect(text).toHaveAttribute('data-collapsed', 'true');
    expect(text.className).toMatch(/line-clamp-3/);
    // Attachment preview stays visible regardless of collapse state.
    expect(screen.getByText('docs/spec.md')).toBeInTheDocument();

    const toggle = screen.getByTestId('chat-user-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('展开全部');

    // Copy copies the full original text without the attachment suffix.
    fireEvent.click(screen.getByRole('button', { name: '复制消息' }));
    expect(copyMock).toHaveBeenCalledWith(longText);

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(toggle).toHaveTextContent('收起');
    expect(text).toHaveAttribute('data-collapsed', 'false');
    expect(text.className).not.toMatch(/line-clamp-3/);
    expect(screen.getByText('docs/spec.md')).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(text).toHaveAttribute('data-collapsed', 'true');
  });

  it('collapses task-result messages by default while keeping attachments and pin', () => {
    const onTogglePin = vi.fn();
    const userEvent = ev({
      type: 'text',
      role: 'user',
      content: '【任务结果】已完成全部检查，通过。' + attachSuffix,
      attachments: [attachment],
    });
    renderTimeline([userEvent], { onTogglePin });

    expect(screen.getByTestId('chat-user-text')).toHaveAttribute('data-collapsed', 'true');
    expect(screen.getByText('docs/spec.md')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '钉住消息' }));
    expect(onTogglePin).toHaveBeenCalledWith(userEvent);
  });

  it('leaves short user messages unchanged (no toggle)', () => {
    renderTimeline([
      ev({ type: 'text', role: 'user', content: '短消息' }),
    ]);
    expect(screen.queryByTestId('chat-user-toggle')).not.toBeInTheDocument();
    const text = screen.getByTestId('chat-user-text');
    expect(text).toHaveAttribute('data-collapsed', 'false');
    expect(text.className).not.toMatch(/line-clamp-3/);
  });

  it('collapses long system context updates independently per block', () => {
    const longContext = 'niuniu:bot-context-update\n' + '上下文更新'.repeat(100);
    const systemA = ev({ type: 'text', role: 'system', content: longContext });
    const systemB = ev({ type: 'text', role: 'system', content: longContext });
    const shortSystem = ev({ type: 'text', role: 'system', content: '短系统消息' });
    renderTimeline([systemA, systemB, shortSystem]);

    const texts = screen.getAllByTestId('chat-system-text');
    expect(texts).toHaveLength(3);
    expect(texts[0]).toHaveAttribute('data-collapsed', 'true');
    expect(texts[1]).toHaveAttribute('data-collapsed', 'true');
    expect(texts[2]).toHaveAttribute('data-collapsed', 'false');

    const toggles = screen.getAllByTestId('chat-system-toggle');
    expect(toggles).toHaveLength(2);
    fireEvent.click(toggles[0]);
    expect(texts[0]).toHaveAttribute('data-collapsed', 'false');
    expect(texts[1]).toHaveAttribute('data-collapsed', 'true');
    expect(toggles[0]).toHaveAttribute('aria-expanded', 'true');
    expect(toggles[1]).toHaveAttribute('aria-expanded', 'false');
  });
});
