import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';

const spies = vi.hoisted(() => ({
  createTaskAsync: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useCreateBotTask: () => ({ mutateAsync: spies.createTaskAsync, isPending: false }),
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

  it('creates the task with the default project', async () => {
    const onCreated = vi.fn();
    spies.createTaskAsync.mockResolvedValue({ id: 55 });
    renderDialog(bot, onCreated);

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '新任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({ title: '新任务', project_id: 3 }),
      ),
    );
    expect(onCreated).toHaveBeenCalledWith({ id: 55 });
  });
});
