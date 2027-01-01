import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

const spies = vi.hoisted(() => ({
  createAsync: vi.fn(),
  updateAsync: vi.fn(),
  addProjectAsync: vi.fn(),
  removeProjectAsync: vi.fn(),
  setDefaultAsync: vi.fn(),
  deleteAsync: vi.fn(),
  listEnvProviders: vi.fn(),
}));

vi.mock('@/lib/api', () => ({
  api: {
    listEnvProviders: () => spies.listEnvProviders(),
  },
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
  SelectGroup: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectLabel: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectItem: ({ value, children }: { value: string; children?: React.ReactNode }) => (
    <option value={value}>{children}</option>
  ),
}));

vi.mock('@/lib/hooks/use-projects', () => ({
  useProjectsWithStats: () => ({
    projects: [
      { id: 1, name: '项目 A', owner: { type: 'user', id: 1 } },
      { id: 2, name: '项目 B', owner: { type: 'org', id: 10 } },
    ],
    isLoading: false,
  }),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotProjects: () => ({ data: [] }),
  useCreateBot: () => ({ mutateAsync: spies.createAsync, isPending: false }),
  useUpdateBot: () => ({ mutateAsync: spies.updateAsync, isPending: false }),
  useDeleteBot: () => ({ mutateAsync: spies.deleteAsync, isPending: false }),
  useAddBotProject: () => ({ mutateAsync: spies.addProjectAsync, isPending: false }),
  useRemoveBotProject: () => ({ mutateAsync: spies.removeProjectAsync, isPending: false }),
  useSetBotDefaultProject: () => ({ mutateAsync: spies.setDefaultAsync, isPending: false }),
}));

async function importDialog() {
  const mod = await import('./bot-form-dialog');
  return mod.BotFormDialog;
}

function renderDialog(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('BotFormDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ myOrgs: [] });
    spies.createAsync.mockResolvedValue({
      id: 9,
      owner_type: 'user',
      owner_id: 1,
      name: '运营助手',
      description: '',
      avatar: '',
      default_project_id: 1,
      main_session_id: 99,
      status: 'active',
      settings: {},
      created_at: '',
      updated_at: '',
    } satisfies Bot);
    spies.listEnvProviders.mockResolvedValue([
      { id: 3, name: 'DeepSeek', model: 'deepseek-chat', group_name: 'team-a', enabled: true, cooldown_until: '' },
      { id: 4, name: 'OpenRouter', model: 'x', group_name: '', enabled: true, cooldown_until: '' },
    ]);
  });

  it('creates a bot with template, project, engine, provider and initial SOUL', async () => {
    const BotFormDialog = await importDialog();
    const onOpenChange = vi.fn();
    renderDialog(<BotFormDialog open onOpenChange={onOpenChange} />);

    expect(screen.getByRole('heading', { name: '创建 Bot' })).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '运营助手' } });
    await waitFor(() =>
      expect(
        screen.getAllByRole('combobox').some((el) => el.querySelector('option[value="p:3"]')),
      ).toBe(true),
    );
    const providerSelect = screen
      .getAllByRole('combobox')
      .find((el) => el.querySelector('option[value="p:3"]'))!;
    fireEvent.change(providerSelect, { target: { value: 'p:3' } });
    fireEvent.click(screen.getByRole('checkbox', { name: '项目 A' }));
    fireEvent.change(screen.getByLabelText('初始 SOUL'), { target: { value: '自定义 SOUL' } });
    fireEvent.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(spies.createAsync).toHaveBeenCalledTimes(1));
    expect(spies.createAsync).toHaveBeenCalledWith({
      name: '运营助手',
      description: '',
      status: 'active',
      settings: {
        template: 'general',
        cli_type: 'claude',
        env_provider_mode: 'provider',
        env_provider_id: 3,
        env_provider_group: '',
        permission_mode: 'bypassPermissions',
        soul: '自定义 SOUL',
      },
      project_ids: [1],
      default_project_id: 1,
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('prefills an existing bot for editing and saves updates', async () => {
    const BotFormDialog = await importDialog();
    const bot: Bot = {
      id: 5,
      owner_type: 'user',
      owner_id: 1,
      name: '旧 Bot',
      description: '旧简介',
      avatar: '',
      default_project_id: null,
      main_session_id: 50,
      status: 'active',
      settings: {
        template: 'ops',
        cli_type: 'codex',
        model: 'gpt-5',
        env_provider_group: 'team-a',
        soul: '旧 SOUL',
      },
      created_at: '',
      updated_at: '',
    };
    spies.updateAsync.mockResolvedValue(bot);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={bot} />);

    expect(screen.getByRole('heading', { name: '编辑 Bot：旧 Bot' })).toBeInTheDocument();
    expect(screen.getByLabelText('名称')).toHaveValue('旧 Bot');
    expect(screen.getByLabelText('初始 SOUL')).toHaveValue('旧 SOUL');
    await waitFor(() =>
      expect(
        screen.getAllByRole('combobox').find((el) => el.querySelector('option[value="g:team-a"]')),
      ).toHaveValue('g:team-a'),
    );
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新 Bot' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));

    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync).toHaveBeenCalledWith({
      name: '新 Bot',
      description: '旧简介',
      status: 'active',
      settings: {
        template: 'ops',
        cli_type: 'codex',
        model: 'gpt-5',
        env_provider_mode: 'group',
        env_provider_id: null,
        env_provider_group: 'team-a',
        permission_mode: 'bypassPermissions',
        soul: '旧 SOUL',
      },
      default_project_id: null,
    });
  });

  it('creates an org bot with the picked owner and only org-owned projects', async () => {
    useAuthStore.setState({
      user: { id: 1, username: 'u1', display_name: 'User 1', role: 'member' },
    });
    useOrgStore.setState({
      myOrgs: [
        {
          id: 10,
          slug: 'acme',
          name: 'Acme',
          description: '',
          created_at: '',
          updated_at: '',
          role: 'owner',
        },
      ],
    });
    const BotFormDialog = await importDialog();
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} />);

    const ownerSelect = screen.getByLabelText('所有者');
    fireEvent.change(ownerSelect, { target: { value: 'org:10' } });

    await waitFor(() => {
      expect(screen.queryByRole('checkbox', { name: '项目 A' })).not.toBeInTheDocument();
      expect(screen.getByRole('checkbox', { name: '项目 B' })).toBeInTheDocument();
    });

    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '团队助手' } });
    fireEvent.click(screen.getByRole('checkbox', { name: '项目 B' }));
    fireEvent.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(spies.createAsync).toHaveBeenCalledTimes(1));
    expect(spies.createAsync).toHaveBeenCalledWith(
      expect.objectContaining({
        name: '团队助手',
        owner: { type: 'org', id: 10 },
        project_ids: [2],
        default_project_id: 2,
      }),
    );
  });

  it('shows the owner read-only when editing and does not send owner on update', async () => {
    const BotFormDialog = await importDialog();
    const bot: Bot = {
      id: 8,
      owner_type: 'org',
      owner_id: 10,
      name: '团队 Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 50,
      status: 'active',
      settings: {},
      created_at: '',
      updated_at: '',
    };
    useOrgStore.setState({
      myOrgs: [
        {
          id: 10,
          slug: 'acme',
          name: 'Acme',
          description: '',
          created_at: '',
          updated_at: '',
          role: 'member',
        },
      ],
    });
    spies.updateAsync.mockResolvedValue(bot);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={bot} />);

    expect(screen.queryByLabelText('所有者')).not.toBeInTheDocument();
    expect(screen.getByText('Acme')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '新团队 Bot' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));

    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync.mock.calls[0][0]).not.toHaveProperty('owner');
  });

  it('requires typing the Bot name to confirm deletion', async () => {
    const BotFormDialog = await importDialog();
    const bot: Bot = {
      id: 5,
      owner_type: 'user',
      owner_id: 1,
      name: '旧 Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 50,
      status: 'active',
      settings: {},
      created_at: '',
      updated_at: '',
    };
    spies.deleteAsync.mockResolvedValue(undefined);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={bot} />);

    fireEvent.click(screen.getByRole('button', { name: '删除 Bot' }));
    const confirmInput = await screen.findByLabelText('请输入 Bot 名称「旧 Bot」以确认删除：');
    const deleteButton = screen.getByRole('button', { name: '删除' });
    expect(deleteButton).toBeDisabled();

    fireEvent.change(confirmInput, { target: { value: '别的名字' } });
    expect(deleteButton).toBeDisabled();

    fireEvent.change(confirmInput, { target: { value: '旧 Bot' } });
    expect(deleteButton).not.toBeDisabled();
    fireEvent.click(deleteButton);
    await waitFor(() => expect(spies.deleteAsync).toHaveBeenCalledWith(5));
  });
  it('defaults to inheriting the project default provider', async () => {
    const BotFormDialog = await importDialog();
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} />);

    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '继承 Bot' } });
    const providerSelect = await waitFor(() => {
      const el = screen
        .getAllByRole('combobox')
        .find((node) => node.querySelector('option[value="inherit"]'));
      expect(el).toBeTruthy();
      return el!;
    });
    expect(providerSelect).toHaveValue('inherit');
    expect(providerSelect.querySelector('option[value="none"]')?.textContent).toBe(
      '不继承（不绑定）',
    );
    expect(providerSelect.querySelector('option[value="inherit"]')?.textContent).toBe(
      '继承项目默认',
    );

    fireEvent.click(screen.getByRole('button', { name: '创建' }));
    await waitFor(() => expect(spies.createAsync).toHaveBeenCalledTimes(1));
    expect(spies.createAsync.mock.calls[0][0].settings).toEqual(
      expect.objectContaining({
        env_provider_mode: 'inherit',
        env_provider_id: null,
        env_provider_group: '',
      }),
    );
  });

  it('saves explicit none mode and clears provider fields when switching modes', async () => {
    const BotFormDialog = await importDialog();
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} />);

    fireEvent.change(screen.getByLabelText('名称'), { target: { value: '不绑定 Bot' } });
    const providerSelect = await waitFor(() => {
      const el = screen
        .getAllByRole('combobox')
        .find((node) => node.querySelector('option[value="p:3"]'));
      expect(el).toBeTruthy();
      return el!;
    });

    // Select a group, then a single provider, then none.
    fireEvent.change(providerSelect, { target: { value: 'g:team-a' } });
    fireEvent.change(providerSelect, { target: { value: 'p:3' } });
    fireEvent.change(providerSelect, { target: { value: 'none' } });
    fireEvent.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(spies.createAsync).toHaveBeenCalledTimes(1));
    expect(spies.createAsync.mock.calls[0][0].settings).toEqual(
      expect.objectContaining({
        env_provider_mode: 'none',
        env_provider_id: null,
        env_provider_group: '',
      }),
    );
  });

  it('round-trips explicit none and inherit modes when editing', async () => {
    const BotFormDialog = await importDialog();
    const baseBot: Bot = {
      id: 12,
      owner_type: 'user',
      owner_id: 1,
      name: '三态 Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 60,
      status: 'active',
      settings: { env_provider_mode: 'none', env_provider_id: 3, env_provider_group: 'team-a' },
      created_at: '',
      updated_at: '',
    };
    spies.updateAsync.mockResolvedValue(baseBot);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={baseBot} />);

    const providerSelect = await waitFor(() => {
      const el = screen
        .getAllByRole('combobox')
        .find((node) => node.querySelector('option[value="inherit"]'));
      expect(el).toBeTruthy();
      return el!;
    });
    expect(providerSelect).toHaveValue('none');

    // Switching back to inherit clears the stale provider id/group fields.
    fireEvent.change(providerSelect, { target: { value: 'inherit' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync.mock.calls[0][0].settings).toEqual(
      expect.objectContaining({
        env_provider_mode: 'inherit',
        env_provider_id: null,
        env_provider_group: '',
      }),
    );
  });

  it('prefills legacy settings by inferring the provider binding', async () => {
    const BotFormDialog = await importDialog();
    const legacyProviderBot: Bot = {
      id: 13,
      owner_type: 'user',
      owner_id: 1,
      name: '旧 Provider Bot',
      description: '',
      avatar: '',
      default_project_id: null,
      main_session_id: 61,
      status: 'active',
      settings: { env_provider_id: 4 },
      created_at: '',
      updated_at: '',
    };
    spies.updateAsync.mockResolvedValue(legacyProviderBot);
    const { unmount } = renderDialog(
      <BotFormDialog open onOpenChange={vi.fn()} bot={legacyProviderBot} />,
    );

    const providerSelect = await waitFor(() => {
      const el = screen
        .getAllByRole('combobox')
        .find((node) => node.querySelector('option[value="p:4"]'));
      expect(el).toBeTruthy();
      return el!;
    });
    expect(providerSelect).toHaveValue('p:4');
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync.mock.calls[0][0].settings).toEqual(
      expect.objectContaining({
        env_provider_mode: 'provider',
        env_provider_id: 4,
        env_provider_group: '',
      }),
    );
    unmount();

    const legacyEmptyBot: Bot = {
      ...legacyProviderBot,
      id: 14,
      name: '旧继承 Bot',
      settings: { cli_type: 'claude' },
    };
    spies.updateAsync.mockClear();
    spies.updateAsync.mockResolvedValue(legacyEmptyBot);
    renderDialog(<BotFormDialog open onOpenChange={vi.fn()} bot={legacyEmptyBot} />);
    const inheritSelect = await waitFor(() => {
      const el = screen
        .getAllByRole('combobox')
        .find((node) => node.querySelector('option[value="inherit"]'));
      expect(el).toBeTruthy();
      return el!;
    });
    expect(inheritSelect).toHaveValue('inherit');
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() => expect(spies.updateAsync).toHaveBeenCalledTimes(1));
    expect(spies.updateAsync.mock.calls[0][0].settings).toEqual(
      expect.objectContaining({
        env_provider_mode: 'inherit',
        env_provider_id: null,
        env_provider_group: '',
      }),
    );
  });
});
