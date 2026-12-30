import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot, BotTask } from '@/types/bot';

const spies = vi.hoisted(() => ({
  updateBotAsync: vi.fn(),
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
  useUpdateBot: () => ({ mutateAsync: spies.updateBotAsync, isPending: false }),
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

vi.mock('./bot-form-dialog', () => ({
  BotFormDialog: () => null,
}));

const bot: Bot = {
  id: 1,
  owner_type: 'user',
  owner_id: 1,
  name: '运营助手',
  description: '',
  avatar: '',
  default_project_id: 3,
  main_workspace_id: 100,
  status: 'active',
  settings: {},
  created_at: '',
  updated_at: '',
};

const task: BotTask = {
  id: 9,
  bot_id: 1,
  owner_type: 'user',
  owner_id: 1,
  project_id: 3,
  issue_id: null,
  workspace_id: 33,
  task_type: 'agent',
  title: '修复登录页构建失败',
  status: 'running',
  source: 'bot',
  source_ref: '',
  created_by: 1,
  bot_run_id: null,
  last_activity_at: '2026-12-20T00:00:00Z',
  archived_at: null,
  metadata: {},
  created_at: '2026-12-20T00:00:00Z',
  updated_at: '2026-12-20T00:00:00Z',
};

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

  it('shows bot identity, task context and project selector for a task', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} task={task} />);

    expect(screen.getByRole('link', { name: /运营助手/ })).toHaveAttribute('href', '/bots/1');
    expect(screen.getByText('修复登录页构建失败')).toBeInTheDocument();
    expect(screen.getByText(`#${task.id}`)).toBeInTheDocument();
    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('关联项目')).toBeInTheDocument();
    expect(screen.getByText('项目 A')).toBeInTheDocument();
  });

  it('shows main conversation label and edit bot action for the main page', async () => {
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={bot} isMain />);

    expect(screen.getByText('主对话')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /编辑 Bot/ })).toBeInTheDocument();
  });

  it('lets the main conversation pick a current project context and persists it in settings', async () => {
    spies.updateBotAsync.mockResolvedValue(bot);
    const BotContextBar = await importBar();
    renderBar(<BotContextBar bot={{ ...bot, settings: { model: 'm' } }} isMain />);

    const select = screen.getByLabelText('当前项目上下文') as HTMLSelectElement;
    expect(select.value).toBe('none');
    expect(screen.getByRole('option', { name: '项目 A' })).toBeInTheDocument();

    fireEvent.change(select, { target: { value: '3' } });
    expect(spies.updateBotAsync).toHaveBeenCalledWith({
      settings: { model: 'm', context_project_id: 3 },
    });

    fireEvent.change(select, { target: { value: 'none' } });
    expect(spies.updateBotAsync).toHaveBeenCalledWith({
      settings: { model: 'm', context_project_id: null },
    });
  });

  it('shows the persisted current project context on the main page', async () => {
    const BotContextBar = await importBar();
    renderBar(
      <BotContextBar bot={{ ...bot, settings: { context_project_id: 3 } }} isMain />,
    );

    const select = screen.getByLabelText('当前项目上下文') as HTMLSelectElement;
    expect(select.value).toBe('3');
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
