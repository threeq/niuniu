import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    className,
  }: {
    children: React.ReactNode;
    to?: string;
    params?: Record<string, string | number>;
    className?: string;
  }) => {
    const href =
      to && params
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a href={href} className={className}>
        {children}
      </a>
    );
  },
  useNavigate: () => vi.fn(),
}));

vi.mock('react-resizable-panels', () => ({
  Group: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  Panel: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  Separator: () => <div data-testid="panel-separator" />,
}));

vi.mock('@/hooks/use-media-query', () => ({
  useIsMobile: () => false,
}));

vi.mock('@/pages/sessions/session-sidebar', () => ({
  SessionSidebar: () => <div data-testid="workspace-sidebar" />,
}));
vi.mock('@/pages/sessions/collapsed-sidebar-rail', () => ({
  CollapsedSidebarRail: () => <div data-testid="collapsed-sidebar-rail" />,
}));
vi.mock('@/pages/sessions/panels/terminal-panel', () => ({
  TerminalPanel: ({ workspaceId }: { workspaceId: string }) => (
    <div data-testid="terminal-panel">{workspaceId}</div>
  ),
}));
vi.mock('@/components/bots/bot-context-bar', () => ({
  BotContextBar: ({ task }: { task?: Session }) => (
    <div data-testid="bot-context-bar">{task?.title}</div>
  ),
}));
vi.mock('@/components/bots/bot-right-rail', () => ({
  BotRightRail: () => <div data-testid="bot-right-rail" />,
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({
    projects: [{ id: 3, name: '项目 A' }],
    isLoading: false,
  }),
}));

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>();
  return {
    ...actual,
    listSessionRuns: vi.fn().mockResolvedValue({ runs: [] }),
  };
});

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

function makeTask(overrides: Partial<Session> = {}): Session {
  return makeSession({
    id: '7',
    session_id: 7,
    bot_id: 1,
    project_id: 3,
    kind: 'terminal',
    title: '检查服务器磁盘占用',
    name: '检查服务器磁盘占用',
    status: 'running',
    source: 'automation',
    source_ref: 'daily-check',
    metadata: { description: '检查 /var 与 /tmp 的磁盘使用情况', suggested_commands: ['df -h'] },
    last_activity_at: '2026-12-20T00:00:00Z',
    ...overrides,
  });
}

async function importPage() {
  const mod = await import('./terminal-task-page');
  return mod.TerminalTaskPage;
}

function renderPage(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>{ui}</I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('TerminalTaskPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders the terminal surface first with description, source and linked project', async () => {
    const TerminalTaskPage = await importPage();
    renderPage(<TerminalTaskPage bot={bot} session={makeTask()} />);

    expect(screen.getAllByText('检查服务器磁盘占用').length).toBeGreaterThan(0);
    expect(screen.getByTestId('terminal-panel')).toHaveTextContent('7');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('检查 /var 与 /tmp 的磁盘使用情况');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('建议命令');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('df -h');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('自动化');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('daily-check');
    const projectLink = screen.getByRole('link', { name: /项目 A/ });
    expect(projectLink).toHaveAttribute('href', '/projects/3');
    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByTestId('bot-context-bar')).toBeInTheDocument();
  });

  it('renders without a Bot context (plain terminal session)', async () => {
    const TerminalTaskPage = await importPage();
    renderPage(
      <TerminalTaskPage
        session={makeTask({ bot_id: null, project_id: null, metadata: {}, source: 'user', source_ref: '' })}
      />,
    );

    expect(screen.getByTestId('terminal-panel')).toHaveTextContent('7');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('暂无说明');
    expect(screen.getByTestId('terminal-task-info')).toHaveTextContent('未关联项目');
    expect(screen.queryByTestId('bot-context-bar')).not.toBeInTheDocument();
  });
});
