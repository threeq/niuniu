import React from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';
import type { Session } from '@/types/api';
import type { Bot } from '@/types/bot';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { useAppStore } from '@/stores/app';

const mocks = vi.hoisted(() => ({
  getSession: vi.fn(),
  useBot: vi.fn(),
}));

vi.mock('@/lib/api', () => ({
  getSession: mocks.getSession,
  startSession: vi.fn(),
  stopSession: vi.fn(),
  retrySession: vi.fn(),
  archiveSession: vi.fn(),
  restoreSession: vi.fn(),
  deleteSession: vi.fn(),
  listSessionEvents: vi.fn(),
  listSessionRuns: vi.fn(),
  getSessionGoalCondition: vi.fn(),
  setSessionGoalCondition: vi.fn(),
  suggestSessionGoalCondition: vi.fn(),
  getProjectSessions: vi.fn(),
}));

vi.mock('@/hooks/use-media-query', () => ({ useIsMobile: () => false }));
vi.mock('@/hooks/use-run-sse', () => ({ useRunSSE: vi.fn() }));
vi.mock('@/lib/desktop-runner-context', () => ({ useDesktopRunnerAvailable: () => false }));
vi.mock('@/lib/hooks/use-bots', () => ({ useBot: mocks.useBot }));
vi.mock('@/lib/hooks/use-workspace-search-shortcut', () => ({
  useWorkspaceSearchShortcut: () => ({ open: false, setOpen: vi.fn() }),
}));
vi.mock('@/components/schedules/schedule-overview-panel', () => ({
  ScheduleOverviewPanel: () => null,
}));
vi.mock('./workspace-toolbar', () => ({
  WorkspaceToolbar: ({
    session,
    botContext,
  }: {
    session: Session;
    botContext?: { bot: Bot; isMain?: boolean; task?: Session };
  }) => (
    <div data-testid="session-toolbar">
      {session.title}
      {botContext
        ? `|${botContext.bot.id}:${botContext.isMain ? 'main' : 'task'}:${botContext.task?.id ?? ''}`
        : ''}
    </div>
  ),
}));
vi.mock('./session-sidebar', () => ({ SessionSidebar: () => <div data-testid="session-sidebar" /> }));
vi.mock('./collapsed-sidebar-rail', () => ({
  CollapsedSidebarRail: () => <div data-testid="collapsed-sidebar-rail" />,
}));
vi.mock('./panels/chat-panel', () => ({
  ChatPanel: ({ workspace }: { workspace: Session }) => (
    <div data-testid="chat-panel">{workspace.title}</div>
  ),
}));
vi.mock('./panels/terminal-panel', () => ({ TerminalPanel: () => <div data-testid="terminal-panel" /> }));
vi.mock('./panels/file-tree-panel', () => ({ FileTreePanel: () => null }));
vi.mock('./panels/changes-panel', () => ({ ChangesPanel: () => null }));
vi.mock('./panels/session-goal-panel', () => ({ SessionGoalPanel: () => null }));
vi.mock('./panels/pinned-messages-panel', () => ({ PinnedMessagesPanel: () => null }));
vi.mock('./panels/workspace-kbs-panel', () => ({ WorkspaceKBsPanel: () => null }));
vi.mock('./panels/content-viewer-panel', () => ({ ContentViewerPanel: () => null }));
vi.mock('./panels/archived-placeholder', () => ({ ArchivedPlaceholder: () => null }));
vi.mock('./panels/workspace-projection-banner', () => ({ WorkspaceProjectionBanner: () => null }));
vi.mock('./panels/studio-draft-banner', () => ({ StudioDraftBanner: () => null }));
vi.mock('./local-runner/local-runner-bar', () => ({ LocalRunnerBar: () => null }));
vi.mock('./panels/workspace-search-dialog', () => ({ WorkspaceSearchDialog: () => null }));
vi.mock('@/components/bots/bot-right-rail', () => ({
  BotRightRail: ({ bot, currentTask, mode }: { bot: Bot; currentTask?: Session; mode?: string }) => (
    <div data-testid="bot-right-rail">{`${mode ?? 'rail'}:${bot.id}:${currentTask?.id ?? ''}`}</div>
  ),
}));
vi.mock('@/components/bots/bot-tasks-panel', () => ({
  BotTasksPanel: ({ botId }: { botId: number | string }) => (
    <div data-testid="bot-tasks-panel">{String(botId)}</div>
  ),
}));
vi.mock('@/pages/bots/terminal-task-page', () => ({
  TerminalTaskPage: ({ session, bot }: { session: Session; bot?: Bot }) => (
    <div data-testid="terminal-task-page">{`${session.id}:${bot?.id ?? ''}`}</div>
  ),
}));

import { SessionPage } from './session-page';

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
  created_at: '',
  updated_at: '',
};

function renderPage(sessionId = '11', botContext?: React.ComponentProps<typeof SessionPage>['botContext']) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, retryDelay: 0 } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <SessionPage sessionId={sessionId} botContext={botContext} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('SessionPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.useBot.mockReturnValue({ data: undefined });
    useWorkspacePanelStore.setState({ openPanels: ['chat'] });
    useAppStore.setState({
      lastOpenedWorkspace: null,
      lastOpenedSessionKind: null,
      lastOpenedBotId: null,
    });
  });

  it('renders the unified agent session view with toolbar and chat', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '11', session_id: 11, kind: 'agent', title: 'Build feature', project_id: 3 }),
    );
    renderPage('11');

    expect(await screen.findByTestId('session-toolbar')).toHaveTextContent('Build feature');
    expect(screen.getByTestId('chat-panel')).toHaveTextContent('Build feature');
    expect(screen.queryByTestId('terminal-task-page')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-context-bar')).not.toBeInTheDocument();
  });

  it('keeps only the terminal entry in the right rail for non-bot sessions', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '11', session_id: 11, kind: 'agent', title: 'Build feature', project_id: 3 }),
    );
    const user = userEvent.setup();
    renderPage('11');

    await screen.findByTestId('session-toolbar');
    const terminalButton = screen.getByRole('button', { name: '终端' });
    expect(terminalButton).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '任务' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Bot 管理' })).not.toBeInTheDocument();

    await user.click(terminalButton);
    expect(useWorkspacePanelStore.getState().openPanels).toContain('terminal');
  });

  it('renders the terminal view for kind=terminal sessions', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '12', session_id: 12, kind: 'terminal', bot_id: 1, title: 'Disk check' }),
    );
    mocks.useBot.mockReturnValue({ data: bot });
    renderPage('12');

    await waitFor(() => expect(screen.getByTestId('terminal-task-page')).toHaveTextContent('12:1'));
    expect(screen.queryByTestId('chat-panel')).not.toBeInTheDocument();
  });

  it('merges Bot context into the single-line toolbar and opens tasks / management panels', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '9', session_id: 9, kind: 'agent', bot_id: 1, project_id: 3, title: 'Bot task' }),
    );
    mocks.useBot.mockReturnValue({ data: bot });
    const user = userEvent.setup();
    renderPage('9');

    await waitFor(() =>
      expect(screen.getByTestId('session-toolbar')).toHaveTextContent('Bot task|1:task:9'),
    );
    expect(screen.queryByTestId('bot-context-bar')).not.toBeInTheDocument();
    expect(screen.getByTestId('chat-panel')).toHaveTextContent('Bot task');

    expect(screen.getByRole('button', { name: '终端' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '任务' }));
    expect(screen.getByTestId('bot-side-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-tasks-panel')).toHaveTextContent('1');

    await user.click(screen.getByRole('button', { name: 'Bot 管理' }));
    expect(screen.getByTestId('bot-right-rail')).toHaveTextContent('management:1:9');
  });

  it('marks the main session as the Bot main conversation in the toolbar', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '100', session_id: 100, kind: 'main', bot_id: 1, title: 'Main chat' }),
    );
    renderPage('100', { bot, isMain: true });

    await waitFor(() =>
      expect(screen.getByTestId('session-toolbar')).toHaveTextContent('Main chat|1:main:'),
    );
  });

  it('records an ordinary session as the last opened target', async () => {
    useAppStore.setState({
      lastOpenedSessionKind: 'main',
      lastOpenedBotId: '9',
      lastOpenedWorkspace: '100',
    });
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '11', session_id: 11, kind: 'agent', title: 'Build feature', project_id: 3 }),
    );
    renderPage('11');

    await screen.findByTestId('session-toolbar');
    await waitFor(() => expect(useAppStore.getState().lastOpenedWorkspace).toBe('11'));
    expect(useAppStore.getState().lastOpenedSessionKind).toBe('session');
    expect(useAppStore.getState().lastOpenedBotId).toBeNull();
  });

  it('records a Bot main conversation with the bot id', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '100', session_id: 100, kind: 'main', bot_id: 1, title: 'Main chat' }),
    );
    renderPage('100', { bot, isMain: true });

    await waitFor(() => expect(useAppStore.getState().lastOpenedSessionKind).toBe('main'));
    expect(useAppStore.getState().lastOpenedBotId).toBe('1');
    expect(useAppStore.getState().lastOpenedWorkspace).toBe('100');
  });

  it('records a Bot main conversation from the session bot_id without bot context', async () => {
    mocks.getSession.mockResolvedValue(
      makeSession({ id: '100', session_id: 100, kind: 'main', bot_id: 1, title: 'Main chat' }),
    );
    renderPage('100');

    await waitFor(() => expect(useAppStore.getState().lastOpenedSessionKind).toBe('main'));
    expect(useAppStore.getState().lastOpenedBotId).toBe('1');
    expect(useAppStore.getState().lastOpenedWorkspace).toBe('100');
  });

  it('shows not-found when the session cannot be loaded', async () => {
    mocks.getSession.mockRejectedValue(new Error('not found'));
    renderPage('404');

    expect(
      await screen.findByText(i18n.t('detail.notFound', { ns: 'sessions' })),
    ).toBeInTheDocument();
  });
});
