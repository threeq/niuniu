import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';

const spies = vi.hoisted(() => ({
  updateTaskAsync: vi.fn(),
  stopTaskAsync: vi.fn(),
}));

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

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: [{ id: 3, name: '项目 A' }], isLoading: false }),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({
    data: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  }),
  useUpdateBotTask: () => ({ mutateAsync: spies.updateTaskAsync, isPending: false }),
  useStartBotTask: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useStopBotTask: () => ({ mutateAsync: spies.stopTaskAsync, isPending: false }),
  useDeleteBotTask: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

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
      value={value}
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

const task: Session = makeSession({
  id: '9',
  bot_id: 1,
  project_id: 3,
  kind: 'agent',
  title: '修复登录页构建失败',
  name: '修复登录页构建失败',
  status: 'running',
  source: 'bot',
  created_by: 1,
  last_activity_at: '2026-12-20T00:00:00Z',
});

async function importBar() {
  const mod = await import('./bot-context-bar');
  return mod.BotContextBar;
}

function renderBar(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotContextBar', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders inline bot identity and main conversation without project selector or edit action', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} isMain inline />);

    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByText('主对话')).toBeInTheDocument();
    expect(screen.queryByText('当前项目上下文')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /编辑 Bot/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
  });

  it('renders inline task context with type badge and title only', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} inline />);

    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
    expect(screen.queryByText('关联项目')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '删除任务' })).not.toBeInTheDocument();
  });

  it('shows bot identity, task context and project selector for a task row', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
    expect(screen.getByText(`#${task.id}`)).toBeInTheDocument();
    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('关联项目')).toBeInTheDocument();
    expect(screen.getByText('项目 A')).toBeInTheDocument();
    expect(screen.queryByText('当前项目上下文')).not.toBeInTheDocument();
  });

  it('shows main conversation label without an edit bot button', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} isMain />);

    expect(screen.getByText('主对话')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /编辑 Bot/ })).not.toBeInTheDocument();
  });

  it('routes the cancelled status choice through the stop endpoint', async () => {
    spies.stopTaskAsync.mockResolvedValue({ task, stopped: true, cancelled_runs: 1 });
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    const statusSelect = (screen.getAllByRole('combobox') as HTMLSelectElement[]).find((el) =>
      Array.from(el.options).some((o) => o.value === 'cancelled'),
    );
    expect(statusSelect).toBeTruthy();
    expect(Array.from(statusSelect!.options).map((o) => o.textContent)).toContain('已取消');

    fireEvent.change(statusSelect!, { target: { value: 'cancelled' } });
    expect(spies.stopTaskAsync).toHaveBeenCalledTimes(1);
    expect(spies.updateTaskAsync).not.toHaveBeenCalled();
  });

  it('asks for confirmation before deleting a task', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    fireEvent.click(screen.getByRole('button', { name: '删除任务' }));
    expect(await screen.findByText('删除这个任务？')).toBeInTheDocument();
  });
});

describe('BotContextBar node info', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows runtime node and task execution node tags for remote nodes', async () => {
    const BotContextBar = await importBar();
    const remoteBot: Bot = {
      ...bot,
      node_id: 'mac-mini',
      node_name: 'Mac mini 工作室',
      node_status: 'online',
    };
    const remoteTask: Session = makeSession({
      ...task,
      node_id: 'linux-gpu',
      node_name: 'Linux GPU 服务器',
    });
    renderBar(<BotContextBar bot={remoteBot} task={remoteTask} inline />);
    expect(screen.getByTestId('bot-context-node')).toHaveTextContent('Mac mini 工作室');
    expect(screen.getByTestId('bot-context-node')).toHaveAttribute(
      'title',
      '运行节点：Mac mini 工作室',
    );
    expect(screen.getByTestId('bot-context-task-node')).toHaveTextContent('Linux GPU 服务器');
    expect(screen.getByTestId('bot-context-task-node')).toHaveAttribute(
      'title',
      '执行节点：Linux GPU 服务器',
    );
  });

  it('shows offline and removed node states without hiding context', async () => {
    const BotContextBar = await importBar();
    const offlineBot: Bot = {
      ...bot,
      node_id: 'mac-mini',
      node_name: 'Mac mini 工作室',
      node_status: 'offline',
    };
    const removedTask: Session = makeSession({
      ...task,
      node_id: 'gone',
      node_name: '旧节点',
      node_status: 'removed',
      node_removed: true,
    });
    renderBar(<BotContextBar bot={offlineBot} task={removedTask} />);
    expect(screen.getByTestId('bot-context-node')).toHaveTextContent('节点离线');
    expect(screen.getByTestId('bot-context-task-node')).toHaveTextContent('节点已移除');
    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
  });

  it('hides node tags for legacy single-machine bots and tasks', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} inline />);
    expect(screen.queryByTestId('bot-context-node')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-context-task-node')).not.toBeInTheDocument();
  });
});
