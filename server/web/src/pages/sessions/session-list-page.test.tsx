import { render, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';
import { useAppStore } from '@/stores/app';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';

const mocks = vi.hoisted(() => ({
  useSessions: vi.fn(),
  useBots: vi.fn(),
  navigate: vi.fn(),
}));

vi.mock('@/lib/hooks/use-sessions', () => ({ useSessions: mocks.useSessions }));
vi.mock('@/lib/hooks/use-bots', () => ({ useBots: mocks.useBots }));
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => mocks.navigate }));
vi.mock('@/hooks/use-media-query', () => ({ useIsMobile: () => false }));
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (selector: (s: { user: { id: number } }) => unknown) => selector({ user: { id: 1 } }),
}));
vi.mock('@/stores/workspace-panel-store', () => ({
  useWorkspacePanelStore: (selector: (s: { isSidebarOpen: boolean }) => unknown) =>
    selector({ isSidebarOpen: true }),
}));
vi.mock('./session-sidebar', () => ({ SessionSidebar: () => <div data-testid="session-sidebar" /> }));
vi.mock('./collapsed-sidebar-rail', () => ({
  CollapsedSidebarRail: () => <div data-testid="collapsed-sidebar-rail" />,
}));
vi.mock('@/components/dialogs/new-session-dialog', () => ({ NewSessionDialog: () => null }));
vi.mock('@/components/shared/owner-filter', () => ({ OwnerFilter: () => null }));

import { SessionListPage } from './session-list-page';

const bot: Bot = {
  id: 7,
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

const sessions: Session[] = [
  makeSession({ id: '11', session_id: 11, kind: 'agent', title: 'First' }),
  makeSession({ id: '12', session_id: 12, kind: 'agent', title: 'Second' }),
];

function renderPage() {
  return render(
    <I18nextProvider i18n={i18n}>
      <SessionListPage />
    </I18nextProvider>,
  );
}

function setLastOpened(patch: Partial<ReturnType<typeof useAppStore.getState>>) {
  useAppStore.setState({
    lastOpenedWorkspace: null,
    lastOpenedSessionKind: null,
    lastOpenedBotId: null,
    ...patch,
  });
}

describe('SessionListPage restore', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.useSessions.mockReturnValue({ sessions, isLoading: false });
    mocks.useBots.mockReturnValue({ data: [bot], isLoading: false });
    setLastOpened({});
  });

  afterEach(() => {
    setLastOpened({});
  });

  it('restores the last opened Bot main conversation via /bots/$id', async () => {
    setLastOpened({
      lastOpenedSessionKind: 'main',
      lastOpenedBotId: '7',
      lastOpenedWorkspace: '100',
    });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/bots/$id',
        params: { id: '7' },
        replace: true,
      }),
    );
    expect(mocks.navigate).toHaveBeenCalledTimes(1);
  });

  it('restores the main conversation even when the session list is empty', async () => {
    mocks.useSessions.mockReturnValue({ sessions: [], isLoading: false });
    setLastOpened({ lastOpenedSessionKind: 'main', lastOpenedBotId: '7' });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/bots/$id',
        params: { id: '7' },
        replace: true,
      }),
    );
  });

  it('restores the last opened ordinary session', async () => {
    setLastOpened({ lastOpenedSessionKind: 'session', lastOpenedWorkspace: '12' });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/sessions/$sessionId',
        params: { sessionId: '12' },
        replace: true,
      }),
    );
    expect(mocks.navigate).toHaveBeenCalledTimes(1);
  });

  it('treats legacy persisted records without a kind as ordinary sessions', async () => {
    setLastOpened({ lastOpenedWorkspace: '12' });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/sessions/$sessionId',
        params: { sessionId: '12' },
        replace: true,
      }),
    );
  });

  it('waits for bots to load before deciding on a main conversation', async () => {
    mocks.useBots.mockReturnValue({ data: undefined, isLoading: true });
    setLastOpened({ lastOpenedSessionKind: 'main', lastOpenedBotId: '7' });
    const { rerender } = renderPage();

    expect(mocks.navigate).not.toHaveBeenCalled();

    mocks.useBots.mockReturnValue({ data: [bot], isLoading: false });
    rerender(
      <I18nextProvider i18n={i18n}>
        <SessionListPage />
      </I18nextProvider>,
    );

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/bots/$id',
        params: { id: '7' },
        replace: true,
      }),
    );
  });

  it('falls back to the last ordinary session when the Bot no longer exists', async () => {
    mocks.useBots.mockReturnValue({ data: [], isLoading: false });
    setLastOpened({
      lastOpenedSessionKind: 'main',
      lastOpenedBotId: '7',
      lastOpenedWorkspace: '100',
    });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/sessions/$sessionId',
        params: { sessionId: '11' },
        replace: true,
      }),
    );
  });

  it('falls back to the first available session when the last one is gone', async () => {
    setLastOpened({ lastOpenedSessionKind: 'session', lastOpenedWorkspace: '999' });
    renderPage();

    await waitFor(() =>
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: '/sessions/$sessionId',
        params: { sessionId: '11' },
        replace: true,
      }),
    );
  });

  it('stays on the empty state without navigating when nothing is available', async () => {
    mocks.useSessions.mockReturnValue({ sessions: [], isLoading: false });
    mocks.useBots.mockReturnValue({ data: [], isLoading: false });
    setLastOpened({
      lastOpenedSessionKind: 'main',
      lastOpenedBotId: '7',
      lastOpenedWorkspace: '999',
    });
    renderPage();

    await waitFor(() => expect(mocks.useSessions).toHaveBeenCalled());
    expect(mocks.navigate).not.toHaveBeenCalled();
  });
});
