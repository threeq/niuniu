import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { BotTaskMessage } from '@/types/bot';

const panelState = vi.hoisted(() => ({
  messages: [] as BotTaskMessage[],
  isLoading: false,
  mutateAsync: vi.fn().mockResolvedValue({}),
  isPending: false,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotTaskMessages: () => ({ data: panelState.messages, isLoading: panelState.isLoading }),
  useSendBotTaskMessage: () => ({
    mutateAsync: panelState.mutateAsync,
    isPending: panelState.isPending,
  }),
}));

import { BotTaskMessagesPanel } from './bot-task-messages-panel';

function message(overrides: Partial<BotTaskMessage>): BotTaskMessage {
  return {
    id: 1,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    task_id: 9,
    task_run_id: null,
    kind: 'progress',
    sender_role: 'task',
    content: 'progress',
    payload: {},
    created_at: '2026-12-29T00:00:00Z',
    ...overrides,
  };
}

function renderPanel(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>{ui}</I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('BotTaskMessagesPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    panelState.messages = [];
    panelState.isLoading = false;
    panelState.isPending = false;
    panelState.mutateAsync = vi.fn().mockResolvedValue({});
  });

  it('renders the task message timeline with distinct kinds', () => {
    panelState.messages = [
      message({ id: 1, kind: 'instruction', sender_role: 'main', content: '只改消息模块' }),
      message({ id: 2, kind: 'progress', content: '进度 50%' }),
      message({ id: 3, kind: 'question', content: '是否继续？' }),
      message({ id: 4, kind: 'result', content: '全部完成' }),
    ];
    renderPanel(<BotTaskMessagesPanel botId={1} taskId={9} taskStatus="running" />);
    const timeline = screen.getByTestId('task-messages-timeline');
    expect(timeline).toBeInTheDocument();
    for (const text of ['主对话指令', '任务进度', '任务提问', '任务结果']) {
      expect(within(timeline).getByText(text)).toBeInTheDocument();
    }
    expect(within(timeline).getByText('只改消息模块')).toBeInTheDocument();
    expect(within(timeline).getByText('进度 50%')).toBeInTheDocument();
    expect(within(timeline).getByText('是否继续？')).toBeInTheDocument();
    expect(within(timeline).getByText('全部完成')).toBeInTheDocument();
  });

  it('sends an instruction by default', async () => {
    panelState.messages = [message({ id: 1, kind: 'progress', content: 'working' })];
    renderPanel(<BotTaskMessagesPanel botId={1} taskId={9} taskStatus="running" />);
    const textarea = screen.getByPlaceholderText('输入追加指令…');
    fireEvent.change(textarea, { target: { value: '追加要求' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await waitFor(() => {
      expect(panelState.mutateAsync).toHaveBeenCalledWith({ kind: 'instruction', text: '追加要求' });
    });
    await waitFor(() => {
      expect((textarea as HTMLTextAreaElement).value).toBe('');
    });
  });

  it('defaults to answer when a question is pending and sends as answer', async () => {
    panelState.messages = [
      message({ id: 1, kind: 'question', sender_role: 'task', content: '要删除旧数据吗？' }),
    ];
    renderPanel(<BotTaskMessagesPanel botId={1} taskId={9} taskStatus="waiting_human" />);
    expect(
      screen.getByText('任务正在等待回答，回复将作为回答投递回任务。'),
    ).toBeInTheDocument();
    const textarea = screen.getByPlaceholderText('输入对任务提问的回答…');
    fireEvent.change(textarea, { target: { value: '不要删除' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await waitFor(() => {
      expect(panelState.mutateAsync).toHaveBeenCalledWith({ kind: 'answer', text: '不要删除' });
    });
  });

  it('shows a closed hint instead of the input for finished tasks', () => {
    panelState.messages = [message({ id: 1, kind: 'result', content: 'done' })];
    renderPanel(<BotTaskMessagesPanel botId={1} taskId={9} taskStatus="done" />);
    expect(screen.getByText('任务已结束，不能再发送消息。')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '发送' })).not.toBeInTheDocument();
  });

  it('shows an empty state', () => {
    renderPanel(<BotTaskMessagesPanel botId={1} taskId={9} taskStatus="queued" />);
    expect(screen.getByText('暂无消息')).toBeInTheDocument();
  });
});
