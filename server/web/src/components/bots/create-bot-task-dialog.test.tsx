import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';
import type { Bot } from '@/types/bot';
import type { Session } from '@/types/api';

const spies = vi.hoisted(() => ({
  createTaskAsync: vi.fn(),
  tasks: [] as Session[],
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useCreateBotTask: () => ({ mutateAsync: spies.createTaskAsync, isPending: false }),
  useBotTasks: () => ({ data: spies.tasks, isLoading: false }),
  useBotProjects: () => ({
    data: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: '项目 A' }],
  }),
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({ projects: [{ id: 3, name: '项目 A' }], isLoading: false }),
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
    <select value={value} disabled={disabled} onChange={(e) => onValueChange?.(e.target.value)}>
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

import { CreateBotTaskDialog } from './create-bot-task-dialog';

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

function renderDialog(overrideBot: Bot = bot, onCreated = vi.fn()) {
  return render(
    <I18nextProvider i18n={i18n}>
      <CreateBotTaskDialog open onOpenChange={() => {}} bot={overrideBot} onCreated={onCreated} />
    </I18nextProvider>,
  );
}

function projectSelect(): HTMLSelectElement {
  return screen.getByRole('combobox') as HTMLSelectElement;
}

describe('CreateBotTaskDialog project default', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    spies.tasks = [];
  });

  it('defaults to bot.default_project_id', () => {
    renderDialog();
    expect(projectSelect().value).toBe('3');
  });

  it('defaults to auto when the bot has no default project', () => {
    renderDialog({ ...bot, default_project_id: null });
    expect(projectSelect().value).toBe('auto');
  });

  it('ignores legacy context_project_id settings and still uses default_project_id', () => {
    renderDialog({
      ...bot,
      settings: { context_project_id: 99 } as Bot['settings'],
    });
    expect(projectSelect().value).toBe('3');
  });

  it('creates the task with the default project and omits depends_on for independent tasks', async () => {
    const onCreated = vi.fn();
    spies.createTaskAsync.mockResolvedValue({ id: 55 });
    renderDialog(bot, onCreated);

    expect(screen.getByTestId('create-task-dependencies-empty')).toHaveTextContent('暂无可选的上游任务');

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '新任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({ title: '新任务', project_id: 3 }),
      ),
    );
    expect(spies.createTaskAsync.mock.calls[0][0].depends_on).toBeUndefined();
    expect(onCreated).toHaveBeenCalledWith({ id: 55 });
  });

  it('lists existing bot tasks and submits selected upstream tasks as depends_on', async () => {
    spies.tasks = [
      makeSession({ id: '11', session_id: 11, kind: 'agent', title: '需求分析', status: 'done' }),
      makeSession({ id: '12', session_id: 12, kind: 'agent', title: '数据准备', status: 'running' }),
      makeSession({ id: '100', session_id: 100, kind: 'main', title: '主对话', status: 'running' }),
    ];
    spies.createTaskAsync.mockResolvedValue({ id: 56 });
    renderDialog();

    expect(screen.getByText('#11')).toBeInTheDocument();
    expect(screen.getByText('需求分析')).toBeInTheDocument();
    expect(screen.getByText('#12')).toBeInTheDocument();
    expect(screen.queryByText('主对话')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('create-task-dependency-11'));
    fireEvent.click(screen.getByTestId('create-task-dependency-12'));

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '汇总任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({ title: '汇总任务', depends_on: [11, 12] }),
      ),
    );
  });

  it('allows deselecting a dependency before submitting', async () => {
    spies.tasks = [
      makeSession({ id: '21', session_id: 21, kind: 'agent', title: '前序任务', status: 'done' }),
    ];
    spies.createTaskAsync.mockResolvedValue({ id: 57 });
    renderDialog();

    const checkbox = screen.getByTestId('create-task-dependency-21');
    fireEvent.click(checkbox);
    fireEvent.click(checkbox);

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '独立新任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() => expect(spies.createTaskAsync).toHaveBeenCalled());
    expect(spies.createTaskAsync.mock.calls[0][0].depends_on).toBeUndefined();
  });
});
