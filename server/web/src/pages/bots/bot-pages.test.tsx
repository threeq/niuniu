import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';

interface MainResult {
  data?: { bot: Bot; workspace: Session };
  isLoading: boolean;
  error?: unknown;
}

const dataMock = vi.hoisted(() => ({
  main: { isLoading: false } as MainResult,
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotMainWorkspace: () => dataMock.main,
}));

vi.mock('@/pages/sessions/session-page', () => ({
  SessionPage: ({
    sessionId,
    botContext,
  }: {
    sessionId: string;
    botContext?: { bot: Bot; isMain?: boolean; task?: Session };
  }) => (
    <div data-testid="session-page">
      <span data-testid="session-id">{sessionId}</span>
      <span data-testid="bot-id">{botContext?.bot.id}</span>
      <span data-testid="is-main">{String(Boolean(botContext?.isMain))}</span>
      <span data-testid="task-id">{botContext?.task?.id ?? ''}</span>
    </div>
  ),
}));

const bot: Bot = {
  id: 1,
  owner_type: 'user',
  owner_id: 1,
  name: '运营助手',
  description: '',
  avatar: '',
  default_project_id: 3,
  main_session_id: 100,
  status: 'active',
  settings: {},
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
};

const mainSession = {
  id: '100',
  session_id: 100,
  kind: 'main',
  title: '主对话',
  name: '主对话',
  status: 'queued',
} as Session;

function renderWithI18n(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

async function importMainPage() {
  return (await import('./bot-main-page')).BotMainPage;
}

describe('Bot pages', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    dataMock.main = { isLoading: false };
  });

  it('opens the fixed main conversation session when a Bot is clicked', async () => {
    dataMock.main = {
      data: { bot, workspace: mainSession },
      isLoading: false,
    };
    const BotMainPage = await importMainPage();
    renderWithI18n(<BotMainPage botId="1" />);

    expect(screen.getByTestId('session-page')).toBeInTheDocument();
    expect(screen.getByTestId('session-id')).toHaveTextContent('100');
    expect(screen.getByTestId('bot-id')).toHaveTextContent('1');
    expect(screen.getByTestId('is-main')).toHaveTextContent('true');
    expect(screen.getByTestId('task-id')).toHaveTextContent('');
  });

  it('shows a clear state when the main session cannot be resolved', async () => {
    dataMock.main = { isLoading: false };
    const BotMainPage = await importMainPage();
    renderWithI18n(<BotMainPage botId="1" />);

    expect(screen.queryByTestId('session-page')).not.toBeInTheDocument();
    expect(
      screen.getByText(i18n.t('task.notFound', { ns: 'bots' })),
    ).toBeInTheDocument();
  });
});
