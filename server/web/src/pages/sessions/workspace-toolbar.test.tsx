import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { WorkspaceToolbar, type WorkspaceToolbarBotContext } from './workspace-toolbar';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { useConfigStore } from '@/stores/config-store';
import { makeSession } from '@/test/session-fixture';
import type { Session } from '@/types/api';

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    ...rest
  }: {
    children: React.ReactNode;
    to?: string;
    params?: Record<string, string | number>;
  } & React.AnchorHTMLAttributes<HTMLAnchorElement>) => {
    const href =
      to && params
        ? Object.entries(params).reduce((acc, [k, v]) => acc.replace(`$${k}`, String(v)), to)
        : to ?? '#';
    return (
      <a href={href} {...rest}>
        {children}
      </a>
    );
  },
  useNavigate: () => vi.fn(),
}));

const diffState = vi.hoisted(() => ({ totalFiles: 0 }));

vi.mock('@/lib/hooks/use-workspace-diff', () => ({
  useWorkspaceDiff: () => ({
    repos: [],
    totalFiles: diffState.totalFiles,
    totalAdditions: 0,
    totalDeletions: 0,
    totalAhead: 0,
    baseBranches: [],
    isLoading: false,
  }),
}));

vi.mock('@/lib/hooks/use-memory', () => ({
  useExtractMemory: () => ({ mutate: vi.fn(), isPending: false }),
  useExtractStatus: () => ({ isSuccess: false }),
}));

const botSpies = vi.hoisted(() => ({
  updateTaskAsync: vi.fn(),
  startTaskAsync: vi.fn(),
  stopTaskAsync: vi.fn(),
  deleteTaskAsync: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({
    data: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  }),
  useUpdateBotTask: () => ({ mutateAsync: botSpies.updateTaskAsync, isPending: false }),
  useStartBotTask: () => ({ mutateAsync: botSpies.startTaskAsync, isPending: false }),
  useStopBotTask: () => ({ mutateAsync: botSpies.stopTaskAsync, isPending: false }),
  useDeleteBotTask: () => ({ mutateAsync: botSpies.deleteTaskAsync, isPending: false }),
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: [{ id: 3, name: '项目 A' }], isLoading: false }),
}));

vi.mock('./panels/workspace-data-drawer', () => ({
  WorkspaceDataButton: () => null,
}));

vi.mock('@/components/dialogs/workspace-share-dialog', () => ({
  WorkspaceShareDialog: () => null,
}));

vi.mock('@/components/bots/bot-form-dialog', () => ({
  BotFormDialog: ({ open }: { open: boolean }) =>
    open ? <div data-testid="bot-form-dialog" /> : null,
}));

vi.mock('@/components/bots/bot-automation-center', () => ({
  BotAutomationCenter: ({ botId, initialTab }: { botId: number | string; initialTab?: string }) => (
    <div data-testid="bot-automation-center-stub">{`${String(botId)}:${initialTab ?? 'rules'}`}</div>
  ),
}));

const WORKSPACE = {
  id: '42',
  session_id: 42,
  name: 'demo',
  title: 'demo',
  kind: 'agent',
  status: 'queued',
  is_archived: 0,
  worktrees: [],
} as unknown as Session;

const bot: WorkspaceToolbarBotContext['bot'] = {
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

function renderToolbar(botContext?: WorkspaceToolbarBotContext, session: Session = WORKSPACE) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <WorkspaceToolbar session={session} onOpenSearch={() => {}} botContext={botContext} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  diffState.totalFiles = 0;
  useWorkspacePanelStore.setState({ openPanels: ['chat'] });
  useConfigStore.setState({ personalMode: true });
});

describe('WorkspaceToolbar changes indicator', () => {
  it('puts a red dot on the changes toggle when the worktree has changes', () => {
    diffState.totalFiles = 3;
    renderToolbar();

    const changesButton = screen.getByRole('button', { name: '变更' });
    expect(within(changesButton).getByTestId('changes-indicator')).toBeInTheDocument();
  });

  it('leaves the changes toggle unmarked when there is nothing to review', () => {
    diffState.totalFiles = 0;
    renderToolbar();

    expect(screen.queryByTestId('changes-indicator')).not.toBeInTheDocument();
  });
});

describe('WorkspaceToolbar layout', () => {
  it('keeps files, changes and search visible and tucks other panels into the more menu', async () => {
    const user = userEvent.setup();
    renderToolbar();

    expect(screen.getByRole('button', { name: '文件' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '变更' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '搜索' })).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '目标' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '更多' }));

    for (const label of ['目标', 'Pin 消息', '知识库', '定时任务', '提取记忆']) {
      expect(await screen.findByRole('menuitem', { name: label })).toBeInTheDocument();
    }
    // Artifacts and video are folded into the files panel — no standalone entries.
    expect(screen.queryByRole('menuitem', { name: '产物' })).not.toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: '视频' })).not.toBeInTheDocument();
    expect(screen.getByText('内容与产物')).toBeInTheDocument();
    expect(screen.getByText('自动化')).toBeInTheDocument();
    expect(screen.getByText('其他')).toBeInTheDocument();
  });

  it('toggles the unified schedules panel from the more menu for non-bot sessions', async () => {
    const user = userEvent.setup();
    renderToolbar();

    await user.click(screen.getByRole('button', { name: '更多' }));
    expect(screen.queryByRole('menuitem', { name: '自动化' })).not.toBeInTheDocument();
    await user.click(await screen.findByRole('menuitem', { name: '定时任务' }));

    expect(useWorkspacePanelStore.getState().openPanels).toContain('schedules');
  });

  it('replaces the separate schedule entry with one automation entry for Bot sessions', async () => {
    const user = userEvent.setup();
    renderToolbar({ bot, isMain: true });

    await user.click(screen.getByRole('button', { name: '更多' }));
    const automationEntry = await screen.findByRole('menuitem', { name: '自动化' });
    expect(screen.queryByRole('menuitem', { name: '定时任务' })).not.toBeInTheDocument();
    await user.click(automationEntry);

    expect(await screen.findByTestId('bot-automation-center-stub')).toHaveTextContent('1:schedules');
    expect(useWorkspacePanelStore.getState().openPanels).not.toContain('schedules');
  });

  it('offers share in the more menu outside personal mode', async () => {
    useConfigStore.setState({ personalMode: false });
    const user = userEvent.setup();
    renderToolbar();

    await user.click(screen.getByRole('button', { name: '更多' }));
    expect(await screen.findByRole('menuitem', { name: '分享' })).toBeInTheDocument();
  });

  it('merges Bot identity into the title bar and keeps edit Bot in the more menu', async () => {
    const user = userEvent.setup();
    renderToolbar({ bot, isMain: true });

    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByText('主对话')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /编辑 Bot/ })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '更多' }));
    await user.click(await screen.findByRole('menuitem', { name: '编辑 Bot' }));
    expect(await screen.findByTestId('bot-form-dialog')).toBeInTheDocument();
  });

  it('keeps task lifecycle entries and task actions reachable for a Bot task', async () => {
    const user = userEvent.setup();
    const task = makeSession({
      id: '9',
      session_id: 9,
      bot_id: 1,
      project_id: 3,
      kind: 'agent',
      title: '修复登录页构建失败',
      status: 'running',
    });
    renderToolbar({ bot, task }, task);

    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
    expect(screen.getByText('运行中')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '更多' }));
    expect(await screen.findByRole('menuitem', { name: '任务状态' })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: '关联项目' })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: '删除任务' })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: '停止' })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: '归档' })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: '删除' })).toBeInTheDocument();
  });
});
