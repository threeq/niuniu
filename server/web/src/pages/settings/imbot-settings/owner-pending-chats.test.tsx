import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import { ApiError } from '@/lib/api';
import type { Project } from '@/types/api';
import type { Bot } from '@/types/bot';
import type { ImBotPendingChat } from '@/types/imbot';

const approveChatRequestMock = vi.fn();
const rejectChatRequestMock = vi.fn();
const createBindingMock = vi.fn();

vi.mock('@/lib/imbot-api', () => ({
  imbotOwnerApi: {
    approveChatRequest: (chatId: number, input: Record<string, unknown>) =>
      approveChatRequestMock(chatId, input),
    rejectChatRequest: (chatId: number) => rejectChatRequestMock(chatId),
  },
}));

vi.mock('@/lib/bot-api', () => ({
  botBindingApi: {
    create: (botId: number, input: Record<string, unknown>) => createBindingMock(botId, input),
  },
}));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock('@/components/ui/select', () => ({
  Select: ({
    value,
    onValueChange,
    disabled,
    children,
  }: {
    value?: string;
    onValueChange?: (value: string) => void;
    disabled?: boolean;
    children?: React.ReactNode;
  }) => (
    <select
      value={value ?? ''}
      disabled={disabled}
      onChange={(e) => onValueChange?.(e.target.value)}
    >
      {children}
    </select>
  ),
  SelectTrigger: () => null,
  SelectValue: () => null,
  SelectContent: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectItem: ({ value, children }: { value: string; children?: React.ReactNode }) => (
    <option value={value}>{children}</option>
  ),
}));

import { OwnerPendingChats } from './owner-pending-chats';

const projects: Project[] = [
  { id: 11, name: 'Alpha', description: null, status: 'active', created_at: '', updated_at: '' },
  { id: 22, name: 'Beta', description: null, status: 'active', created_at: '', updated_at: '' },
];

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 7,
    owner_type: 'user',
    owner_id: 1,
    name: '运营助手',
    description: '',
    avatar: '',
    default_project_id: 11,
    main_workspace_id: null,
    status: 'active',
    settings: {},
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

const pending: ImBotPendingChat[] = [
  {
    id: 5,
    channel_id: 1,
    chat_ext_id: 'oc_abc',
    chat_name: 'Design chat',
    status: 'pending',
    project_id: null,
  },
];

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>{ui}</I18nextProvider>
    </QueryClientProvider>
  );
}

function selectContaining(label: string): HTMLSelectElement {
  const found = screen
    .getAllByRole('combobox')
    .find((el) =>
      Array.from((el as HTMLSelectElement).options).some((o) => o.textContent?.includes(label)),
    );
  if (!found) throw new Error(`select containing option ${label} not found`);
  return found as HTMLSelectElement;
}

describe('OwnerPendingChats', () => {
  beforeEach(() => {
    approveChatRequestMock.mockReset();
    rejectChatRequestMock.mockReset();
    createBindingMock.mockReset();
    approveChatRequestMock.mockResolvedValue({ legacyFallback: false });
    rejectChatRequestMock.mockResolvedValue(undefined);
    createBindingMock.mockResolvedValue({});
  });

  it('renders each pending chat with Bot picker, policy controls, approve and reject', () => {
    render(wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[makeBot()]} />));
    expect(screen.getByText('Design chat')).toBeInTheDocument();
    expect(screen.getByText(/oc_abc/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^批准$/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^拒绝$/ })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: '运营助手' })).toBeInTheDocument();
  });

  it('approves a chat request with the selected Bot and binding policy', async () => {
    render(wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[makeBot()]} />));

    fireEvent.change(selectContaining('创建任务'), { target: { value: 'task' } });
    fireEvent.change(selectContaining('始终响应'), { target: { value: 'always' } });
    expect(screen.getByRole('note')).toHaveTextContent('多个 Bot 同群时');

    fireEvent.change(selectContaining('进度 + 最终回复'), {
      target: { value: 'progress_and_final' },
    });
    fireEvent.change(screen.getByLabelText('允许名单'), { target: { value: 'alice, bob' } });
    fireEvent.click(screen.getByRole('button', { name: '添加用户' }));

    fireEvent.click(screen.getByRole('button', { name: /^批准$/ }));
    await waitFor(() => expect(approveChatRequestMock).toHaveBeenCalledTimes(1));
    expect(approveChatRequestMock).toHaveBeenCalledWith(
      5,
      expect.objectContaining({
        bot_id: 7,
        channel_id: 1,
        external_chat_id: 'oc_abc',
        external_chat_name: 'Design chat',
        purpose: 'task',
        trigger_mode: 'always',
        reply_policy: 'progress_and_final',
        default_project_id: 11,
        allowlist: ['alice', 'bob'],
      }),
    );
  });

  it('rejects a pending request', async () => {
    render(wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[makeBot()]} />));
    fireEvent.click(screen.getByRole('button', { name: /^拒绝$/ }));
    await waitFor(() => expect(rejectChatRequestMock).toHaveBeenCalledWith(5));
  });

  it('creates a Bot binding when the server falls back to the legacy approve path', async () => {
    approveChatRequestMock.mockResolvedValue({ legacyFallback: true });
    render(wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[makeBot()]} />));
    fireEvent.click(screen.getByRole('button', { name: /^批准$/ }));
    await waitFor(() => expect(createBindingMock).toHaveBeenCalledTimes(1));
    expect(createBindingMock).toHaveBeenCalledWith(
      7,
      expect.objectContaining({
        channel_id: 1,
        external_chat_id: 'oc_abc',
        purpose: 'main',
        trigger_mode: 'mention',
        reply_policy: 'final_only',
        default_project_id: 11,
        status: 'active',
        enabled: true,
      }),
    );
  });

  it('shows a clear multi-Bot group error message', async () => {
    approveChatRequestMock.mockRejectedValue(
      new ApiError(409, 'multiple bots cannot use trigger_mode always', {
        error: { code: 'BOT_CHAT_BINDING_MULTI_BOT_TRIGGER_MODE', message: 'conflict' },
      }),
    );
    render(wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[makeBot()]} />));
    fireEvent.click(screen.getByRole('button', { name: /^批准$/ }));
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(
        '多个 Bot 同群时仅支持「@ 提及」或「仅观察」，不允许「始终响应」。',
      ),
    );
  });

  it('disables approval and warns when there are no Bots or writable projects', () => {
    const { rerender } = render(
      wrap(<OwnerPendingChats pending={pending} projects={projects} bots={[]} />),
    );
    expect((screen.getByRole('button', { name: /^批准$/ }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    expect(screen.getByText(/暂无可用 Bot/)).toBeInTheDocument();

    rerender(wrap(<OwnerPendingChats pending={pending} projects={[]} bots={[makeBot()]} />));
    expect((screen.getByRole('button', { name: /^批准$/ }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    expect(screen.getByText(/没有可写入的项目/)).toBeInTheDocument();
  });
});
