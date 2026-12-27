import React from 'react';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import { ApiError } from '@/lib/api';
import type { Bot, BotAsset, BotAssetVersion, BotChatBinding, BotConnector, BotKnownActor } from '@/types/bot';
import type { ImBotChannel, ImBotPendingChat } from '@/types/imbot';

const mock = vi.hoisted(() => ({
  bindings: [] as BotChatBinding[],
  channels: [] as ImBotChannel[],
  requests: [] as ImBotPendingChat[],
  bot: null as Bot | null,
  projects: [{ bot_id: 1, project_id: 3, is_default: true, role: 'member', created_at: '', project_name: 'Alpha' }],
  connectors: [] as BotConnector[],
  skills: [] as BotAsset[],
  versions: {} as Record<number, BotAssetVersion[]>,
  knownActors: [] as BotKnownActor[],
  knownChannelActors: [] as BotKnownActor[],
  listBindings: vi.fn(),
  createBinding: vi.fn(),
  updateBinding: vi.fn(),
  removeBinding: vi.fn(),
  listKnownActors: vi.fn(),
  listKnownChannelActors: vi.fn(),
  listChannels: vi.fn(),
  listChatRequests: vi.fn(),
  approveChatRequest: vi.fn(),
  rejectChatRequest: vi.fn(),
  getBot: vi.fn(),
  listProjects: vi.fn(),
  listConnectors: vi.fn(),
  createConnector: vi.fn(),
  updateConnector: vi.fn(),
  removeConnector: vi.fn(),
  enableConnector: vi.fn(),
  disableConnector: vi.fn(),
  listSkills: vi.fn(),
  createSkill: vi.fn(),
  updateSkill: vi.fn(),
  validateSkill: vi.fn(),
  testSkill: vi.fn(),
  enableSkill: vi.fn(),
  disableSkill: vi.fn(),
  listVersions: vi.fn(),
  rollbackSkill: vi.fn(),
}));

vi.mock('@/lib/imbot-api', () => ({
  imbotOwnerApi: {
    listChannels: mock.listChannels,
    listChatRequests: mock.listChatRequests,
    approveChatRequest: mock.approveChatRequest,
    rejectChatRequest: mock.rejectChatRequest,
  },
}));

vi.mock('@/lib/bot-api', () => ({
  botApi: {
    get: mock.getBot,
    listProjects: mock.listProjects,
  },
  botBindingApi: {
    list: mock.listBindings,
    create: mock.createBinding,
    update: mock.updateBinding,
    remove: mock.removeBinding,
    knownActors: mock.listKnownActors,
    knownChannelActors: mock.listKnownChannelActors,
  },
  botConnectorApi: {
    list: mock.listConnectors,
    create: mock.createConnector,
    update: mock.updateConnector,
    remove: mock.removeConnector,
    enable: mock.enableConnector,
    disable: mock.disableConnector,
  },
  botSkillApi: {
    list: mock.listSkills,
    create: mock.createSkill,
    update: mock.updateSkill,
    validate: mock.validateSkill,
    test: mock.testSkill,
    enable: mock.enableSkill,
    disable: mock.disableSkill,
    listVersions: mock.listVersions,
    rollback: mock.rollbackSkill,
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
      value={value ?? ''}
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

function makeBinding(overrides: Partial<BotChatBinding> = {}): BotChatBinding {
  return {
    id: 1,
    bot_id: 1,
    channel_id: 7,
    external_chat_id: 'chat-1',
    external_chat_name: '设计群',
    external_thread_id: '',
    purpose: 'task',
    trigger_mode: 'mention',
    reply_policy: 'final_only',
    status: 'active',
    last_message_at: '2026-12-20T08:00:00Z',
    default_project_id: 3,
    allowlist: ['alice', 'bob'],
    enabled: true,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeKnownActor(overrides: Partial<BotKnownActor> = {}): BotKnownActor {
  return {
    actor_ext_id: 'ou_actor',
    actor_name: '',
    last_seen_at: '2026-12-20T08:00:00Z',
    sources: ['observe'],
    is_owner: false,
    allowed: false,
    ...overrides,
  };
}

function makeChannel(overrides: Partial<ImBotChannel> = {}): ImBotChannel {
  return {
    id: 7,
    channel_type: 'lark',
    name: '团队飞书',
    connection_mode: 'stream',
    status: 'active',
    has_credential: true,
    online: true,
    online_status: 'online',
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeRequest(overrides: Partial<ImBotPendingChat> = {}): ImBotPendingChat {
  return {
    id: 11,
    channel_id: 7,
    chat_ext_id: 'chat-new',
    chat_name: '新群',
    status: 'pending',
    project_id: null,
    ...overrides,
  };
}

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 1,
    owner_type: 'user',
    owner_id: 1,
    name: '运营助手',
    description: '',
    avatar: '',
    default_project_id: 3,
    main_workspace_id: null,
    status: 'active',
    settings: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeConnector(overrides: Partial<BotConnector> = {}): BotConnector {
  return {
    id: 4,
    bot_id: 1,
    kind: 'integration',
    key: 'github',
    name: 'GitHub',
    description: '',
    target_ref: 'github',
    credential_ref: 'vault:secret/github',
    allowed_operations: ['listIssues'],
    approval_mode: 'sensitive',
    enabled: true,
    metadata: {},
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeSkill(overrides: Partial<BotAsset> = {}): BotAsset {
  return {
    id: 9,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    kind: 'skill',
    key: 'summarize',
    name: 'summarize',
    description: '',
    content: '总结工单',
    scope: 'bot',
    project_id: null,
    status: 'active',
    enabled: true,
    locked: false,
    current_version: 2,
    eval_cases: [],
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeVersion(overrides: Partial<BotAssetVersion> = {}): BotAssetVersion {
  return {
    id: 1,
    asset_id: 9,
    bot_id: 1,
    version: 1,
    content: '旧内容',
    diff: '',
    summary: '初始版本',
    author: 'owner',
    source_type: 'manual',
    source_ref: 'ui',
    base_version: 0,
    status: 'applied',
    eval_status: 'skipped',
    eval_result: '',
    created_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

async function renderPanel() {
  const { BotConnectionsPanel } = await import('./bot-connections-panel');
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <BotConnectionsPanel botId={1} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

function selectWithOption(root: HTMLElement, optionLabel: string): HTMLSelectElement {
  const found = within(root)
    .getAllByRole('combobox')
    .find((el) =>
      Array.from((el as HTMLSelectElement).options).some((o) =>
        o.textContent?.includes(optionLabel),
      ),
    );
  if (!found) throw new Error(`select containing option "${optionLabel}" not found`);
  return found as HTMLSelectElement;
}

describe('BotConnectionsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mock.bindings = [];
    mock.channels = [];
    mock.requests = [];
    mock.bot = makeBot();
    mock.projects = [
      {
        bot_id: 1,
        project_id: 3,
        is_default: true,
        role: 'member',
        created_at: '',
        project_name: 'Alpha',
      },
    ];
    mock.connectors = [];
    mock.skills = [];
    mock.versions = {};
    mock.knownActors = [];
    mock.knownChannelActors = [];
    mock.listBindings.mockImplementation(() => Promise.resolve(mock.bindings));
    mock.listKnownActors.mockImplementation(() => Promise.resolve(mock.knownActors));
    mock.listKnownChannelActors.mockImplementation(() => Promise.resolve(mock.knownChannelActors));
    mock.listChannels.mockImplementation(() => Promise.resolve(mock.channels));
    mock.listChatRequests.mockImplementation(() => Promise.resolve(mock.requests));
    mock.getBot.mockImplementation(() => Promise.resolve(mock.bot));
    mock.listProjects.mockImplementation(() => Promise.resolve(mock.projects));
    mock.approveChatRequest.mockResolvedValue({ legacyFallback: false });
    mock.rejectChatRequest.mockResolvedValue(undefined);
    mock.listConnectors.mockImplementation(() => Promise.resolve(mock.connectors));
    mock.listSkills.mockImplementation(() => Promise.resolve(mock.skills));
    mock.listVersions.mockImplementation((_botId: unknown, skillId: number) =>
      Promise.resolve(mock.versions[skillId] ?? []),
    );
    mock.createBinding.mockResolvedValue(makeBinding());
    mock.updateBinding.mockResolvedValue(makeBinding());
    mock.removeBinding.mockResolvedValue(undefined);
    mock.createConnector.mockResolvedValue(makeConnector());
    mock.updateConnector.mockResolvedValue(makeConnector());
    mock.removeConnector.mockResolvedValue(undefined);
    mock.enableConnector.mockResolvedValue(makeConnector());
    mock.disableConnector.mockResolvedValue(makeConnector());
    mock.createSkill.mockResolvedValue({});
    mock.updateSkill.mockResolvedValue({});
    mock.validateSkill.mockResolvedValue({
      valid: true,
      errors: [],
      warnings: [],
      content_bytes: 12,
    });
    mock.testSkill.mockResolvedValue({
      passed: true,
      validation: { valid: true, errors: [], warnings: [], content_bytes: 12 },
      eval_status: 'skipped',
      eval_result: '',
      case_count: 0,
      rendered: 'ok',
      skill_id: 9,
      skill_key: 'summarize',
      skill_version: 2,
      audit_event_id: 1,
    });
    mock.enableSkill.mockResolvedValue(makeSkill());
    mock.disableSkill.mockResolvedValue(makeSkill());
    mock.rollbackSkill.mockResolvedValue({});
  });

  it('shows binding chat, channel, mode, policy, status, project, allowlist and last active', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding()];
    await renderPanel();

    const card = await screen.findByTestId('binding-1');
    expect(within(card).getByText('设计群')).toBeInTheDocument();
    expect(within(card).getByText(/团队飞书/)).toBeInTheDocument();
    expect(within(card).getByText('已启用')).toBeInTheDocument();
    expect(within(card).getByText('创建任务')).toBeInTheDocument();
    expect(within(card).getByText(/触发方式: @ 提及/)).toBeInTheDocument();
    expect(within(card).getByText(/回复策略: 仅最终回复/)).toBeInTheDocument();
    expect(within(card).getByText(/默认项目: Alpha/)).toBeInTheDocument();
    expect(within(card).getByText(/允许名单: alice, bob/)).toBeInTheDocument();
    expect(within(card).getByText(/最近活跃:/)).toBeInTheDocument();
  });

  it('lists Owner channel connections including multiple same-type connections', async () => {
    mock.channels = [
      makeChannel(),
      makeChannel({ id: 8, name: '备用飞书', online: false, online_status: 'offline' }),
    ];
    mock.bindings = [makeBinding()];
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');
    fireEvent.click(await within(section).findByRole('button', { name: '新建绑定' }));

    expect(await within(section).findByRole('option', { name: /团队飞书 · 飞书 \/ Lark · 在线/ })).toBeInTheDocument();
    expect(within(section).getByRole('option', { name: /备用飞书 · 飞书 \/ Lark · 离线/ })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '管理渠道连接' })).toHaveAttribute(
      'href',
      '/settings?tab=imbot',
    );
  });

  it('creates a binding from a channel connection, known chat, policy and allowlist', async () => {
    mock.channels = [
      makeChannel(),
      makeChannel({ id: 9, name: '备用机器人', channel_type: 'telegram' }),
    ];
    mock.projects = [
      {
        bot_id: 1,
        project_id: 5,
        is_default: false,
        role: 'member',
        created_at: '',
        project_name: 'Beta',
      },
    ].map((p) => ({ ...p, is_default: p.project_id === 5 })) as typeof mock.projects;
    mock.requests = [
      makeRequest({ id: 12, channel_id: 9, chat_ext_id: 'chat-new', chat_name: '新群' }),
    ];
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');
    fireEvent.click(await within(section).findByRole('button', { name: '新建绑定' }));
    await within(section).findByRole('option', { name: /备用机器人/ });

    fireEvent.change(selectWithOption(section, '备用机器人'), { target: { value: '9' } });
    fireEvent.change(selectWithOption(section, '新群'), { target: { value: 'chat-new' } });
    fireEvent.change(selectWithOption(section, '创建任务'), { target: { value: 'task' } });
    fireEvent.change(selectWithOption(section, '始终响应'), { target: { value: 'always' } });
    expect(within(section).getByRole('note')).toHaveTextContent('多个 Bot 同群时');
    fireEvent.change(selectWithOption(section, '进度 + 最终回复'), {
      target: { value: 'progress_and_final' },
    });
    fireEvent.change(selectWithOption(section, 'Beta'), { target: { value: '5' } });
    fireEvent.change(within(section).getByLabelText('允许名单'), { target: { value: 'u1, u2,u1' } });
    fireEvent.click(within(section).getByRole('button', { name: '添加用户' }));
    expect(within(section).getByText('Owner 永远允许；空名单 = 仅 Owner。')).toBeInTheDocument();
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));

    await waitFor(() =>
      expect(mock.createBinding).toHaveBeenCalledWith(1, {
        channel_id: 9,
        external_chat_id: 'chat-new',
        external_chat_name: '新群',
        purpose: 'task',
        trigger_mode: 'always',
        reply_policy: 'progress_and_final',
        default_project_id: 5,
        allowlist: ['u1', 'u2'],
        status: 'active',
        enabled: true,
      }),
    );
  });

  it('edits policy, default project and allowlist, then toggles the binding', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding()];
    mock.projects = [
      {
        bot_id: 1,
        project_id: 3,
        is_default: true,
        role: 'member',
        created_at: '',
        project_name: 'Alpha',
      },
      {
        bot_id: 1,
        project_id: 8,
        is_default: false,
        role: 'member',
        created_at: '',
        project_name: 'Beta',
      },
    ];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');

    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    fireEvent.change(selectWithOption(card, 'Beta'), { target: { value: '8' } });
    fireEvent.change(selectWithOption(card, '始终响应'), { target: { value: 'always' } });
    fireEvent.change(selectWithOption(card, '进度 + 最终回复'), {
      target: { value: 'progress_and_final' },
    });
    fireEvent.click(within(card).getByRole('button', { name: '移除 alice' }));
    fireEvent.change(within(card).getByLabelText('允许名单'), { target: { value: 'carol' } });
    fireEvent.click(within(card).getByRole('button', { name: '添加用户' }));
    fireEvent.click(within(card).getByRole('button', { name: '保存' }));

    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, {
        purpose: 'task',
        trigger_mode: 'always',
        reply_policy: 'progress_and_final',
        default_project_id: 8,
        allowlist: ['bob', 'carol'],
      }),
    );

    fireEvent.click(within(card).getByRole('switch', { name: '启用或停用' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, {
        status: 'disabled',
        enabled: false,
      }),
    );
  });

  it('approves a pending chat request with Bot binding policy', async () => {
    mock.channels = [makeChannel()];
    mock.requests = [makeRequest()];
    await renderPanel();
    const reqCard = await screen.findByTestId('pending-request-11');

    fireEvent.click(within(reqCard).getByRole('button', { name: '批准' }));
    fireEvent.change(selectWithOption(reqCard, '创建任务'), { target: { value: 'task' } });
    fireEvent.change(selectWithOption(reqCard, '始终响应'), { target: { value: 'always' } });
    fireEvent.change(selectWithOption(reqCard, '进度 + 最终回复'), {
      target: { value: 'progress_and_final' },
    });
    fireEvent.change(within(reqCard).getByLabelText('允许名单'), { target: { value: 'u1' } });
    fireEvent.click(within(reqCard).getByRole('button', { name: '添加用户' }));
    fireEvent.click(within(reqCard).getByRole('button', { name: '批准并绑定' }));

    await waitFor(() =>
      expect(mock.approveChatRequest).toHaveBeenCalledWith(
        11,
        expect.objectContaining({
          bot_id: 1,
          channel_id: 7,
          external_chat_id: 'chat-new',
          external_chat_name: '新群',
          purpose: 'task',
          trigger_mode: 'always',
          reply_policy: 'progress_and_final',
          default_project_id: 3,
          allowlist: ['u1'],
        }),
      ),
    );
  });

  it('creates the Bot binding after legacy approve falls back', async () => {
    mock.channels = [makeChannel()];
    mock.requests = [makeRequest()];
    mock.approveChatRequest.mockResolvedValue({ legacyFallback: true });
    await renderPanel();
    const reqCard = await screen.findByTestId('pending-request-11');

    fireEvent.click(within(reqCard).getByRole('button', { name: '批准' }));
    fireEvent.click(within(reqCard).getByRole('button', { name: '批准并绑定' }));

    await waitFor(() => expect(mock.createBinding).toHaveBeenCalledTimes(1));
    expect(mock.createBinding).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        channel_id: 7,
        external_chat_id: 'chat-new',
        purpose: 'main',
        trigger_mode: 'mention',
        reply_policy: 'final_only',
        default_project_id: 3,
        status: 'active',
        enabled: true,
      }),
    );
  });

  it('shows the known actors panel with sender IDs, statuses, sources and copy actions', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding({ owner_actor_id: 'ou_owner', allowlist: ['alice'] })];
    mock.knownActors = [
      makeKnownActor({
        actor_ext_id: 'ou_owner',
        actor_name: '群主',
        is_owner: true,
        allowed: false,
        sources: ['observe'],
      }),
      makeKnownActor({
        actor_ext_id: 'wxid_denied',
        is_owner: false,
        allowed: false,
        sources: ['audit_denied'],
        last_seen_at: '2026-12-19T08:00:00Z',
      }),
      makeKnownActor({
        actor_ext_id: 'alice',
        actor_name: 'Alice',
        is_owner: false,
        allowed: true,
        sources: ['chat_request', 'observe'],
        last_seen_at: '2026-12-18T08:00:00Z',
      }),
    ];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');
    const toggle = within(card).getByRole('button', { name: '已知成员' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');

    const panel = await within(card).findByTestId('known-actors-1');
    const ownerRow = await within(panel).findByTestId('known-actor-ou_owner');
    expect(within(ownerRow).getByText('群主')).toBeInTheDocument();
    expect(within(ownerRow).getByText('Owner')).toBeInTheDocument();
    expect(within(ownerRow).getByText('群观察')).toBeInTheDocument();
    expect(within(ownerRow).queryByRole('button', { name: '设为 Owner' })).not.toBeInTheDocument();

    const deniedRow = within(panel).getByTestId('known-actor-wxid_denied');
    expect(within(deniedRow).getByText('未授权')).toBeInTheDocument();
    expect(within(deniedRow).getByText('被拒绝')).toBeInTheDocument();
    expect(within(deniedRow).getByRole('button', { name: '设为 Owner' })).toBeInTheDocument();
    expect(within(deniedRow).getByRole('button', { name: '加入白名单' })).toBeInTheDocument();

    const allowedRow = within(panel).getByTestId('known-actor-alice');
    expect(within(allowedRow).getByText('已允许')).toBeInTheDocument();
    expect(within(allowedRow).getByText('会话请求')).toBeInTheDocument();
    expect(within(allowedRow).getByRole('button', { name: '移出白名单' })).toBeInTheDocument();
    expect(within(panel).getAllByRole('button', { name: '复制发送者 ID' })).toHaveLength(3);

    fireEvent.click(toggle);
    expect(within(card).queryByTestId('known-actors-1')).not.toBeInTheDocument();
  });

  it('sets a known actor as Owner through the binding PATCH', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding({ owner_actor_id: 'ou_owner', allowlist: ['alice'] })];
    mock.knownActors = [
      makeKnownActor({ actor_ext_id: 'wxid_denied', is_owner: false, allowed: false }),
    ];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');
    fireEvent.click(within(card).getByRole('button', { name: '已知成员' }));
    const row = await within(card).findByTestId('known-actor-wxid_denied');
    fireEvent.click(within(row).getByRole('button', { name: '设为 Owner' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, { owner_actor_id: 'wxid_denied' }),
    );
  });

  it('adds and removes known actors from the allowlist through the binding PATCH', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding({ allowlist: ['alice'] })];
    mock.knownActors = [
      makeKnownActor({ actor_ext_id: 'wxid_denied', allowed: false }),
      makeKnownActor({ actor_ext_id: 'alice', allowed: true }),
    ];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');
    fireEvent.click(within(card).getByRole('button', { name: '已知成员' }));
    const deniedRow = await within(card).findByTestId('known-actor-wxid_denied');
    fireEvent.click(within(deniedRow).getByRole('button', { name: '加入白名单' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, {
        allowlist: ['alice', 'wxid_denied'],
      }),
    );
    mock.updateBinding.mockClear();
    const aliceRow = within(card).getByTestId('known-actor-alice');
    await waitFor(() =>
      expect(within(aliceRow).getByRole('button', { name: '移出白名单' })).not.toBeDisabled(),
    );
    fireEvent.click(within(aliceRow).getByRole('button', { name: '移出白名单' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, { allowlist: [] }),
    );
  });

  it('shows the pending request actor_ext_id with copy and owner hint', async () => {
    mock.channels = [makeChannel()];
    mock.requests = [makeRequest({ id: 11, actor_ext_id: 'wxid_pending' })];
    await renderPanel();
    const reqCard = await screen.findByTestId('pending-request-11');
    const actorLine = within(reqCard).getByTestId('pending-actor-11');
    expect(actorLine).toHaveTextContent('wxid_pending');
    expect(
      within(actorLine).getByRole('button', { name: '复制发送者 ID' }),
    ).toBeInTheDocument();
    fireEvent.click(within(reqCard).getByRole('button', { name: '批准' }));
    expect(
      within(reqCard).getByText(/wxid_pending 将设为该绑定的 Owner/),
    ).toBeInTheDocument();
  });

  it('suggests known actors in the binding edit allowlist editor', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding({ allowlist: [] })];
    mock.knownActors = [
      makeKnownActor({
        actor_ext_id: 'wxid_new',
        actor_name: '新成员',
        sources: ['audit_denied'],
      }),
    ];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');
    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    expect(
      await within(card).findByText(
        '空名单仅允许 Owner。可从已知成员中点选加入，或把实际发送者「设为 Owner」。',
      ),
    ).toBeInTheDocument();
    fireEvent.click(await within(card).findByRole('button', { name: /新成员 · wxid_new/ }));
    expect(within(card).getByRole('button', { name: '移除 wxid_new' })).toBeInTheDocument();
    fireEvent.click(within(card).getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(
        1,
        1,
        expect.objectContaining({ allowlist: ['wxid_new'] }),
      ),
    );
  });

  it('keeps the new binding form collapsed until toggled, and collapses on cancel or submit', async () => {
    mock.channels = [makeChannel()];
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');
    expect(within(section).queryByTestId('new-binding-form')).not.toBeInTheDocument();

    fireEvent.click(await within(section).findByRole('button', { name: '新建绑定' }));
    expect(within(section).getByTestId('new-binding-form')).toBeInTheDocument();
    fireEvent.click(within(section).getByRole('button', { name: '取消' }));
    expect(within(section).queryByTestId('new-binding-form')).not.toBeInTheDocument();

    fireEvent.click(within(section).getByRole('button', { name: '新建绑定' }));
    await within(section).findByRole('option', { name: /团队飞书/ });
    fireEvent.change(selectWithOption(section, '团队飞书'), { target: { value: '7' } });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    await waitFor(() => expect(mock.createBinding).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(within(section).queryByTestId('new-binding-form')).not.toBeInTheDocument(),
    );
    expect(within(section).getByRole('button', { name: '新建绑定' })).toBeInTheDocument();
  });

  it('shows a clear multi-Bot group error from the server', async () => {
    mock.channels = [makeChannel()];
    mock.createBinding.mockRejectedValueOnce(
      new ApiError(409, 'multiple bots cannot use trigger_mode always', {
        error: { code: 'BOT_CHAT_BINDING_MULTI_BOT_TRIGGER_MODE', message: 'conflict' },
      }),
    );
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');
    fireEvent.click(await within(section).findByRole('button', { name: '新建绑定' }));
    await within(section).findByRole('option', { name: /团队飞书/ });

    fireEvent.change(selectWithOption(section, '团队飞书'), { target: { value: '7' } });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));

    await waitFor(() =>
      expect(within(section).getByRole('alert')).toHaveTextContent(
        '多个 Bot 同群时仅支持「@ 提及」或「仅观察」，不允许「始终响应」。',
      ),
    );
    expect(mock.createBinding).toHaveBeenCalledTimes(1);
  });

  it('shows empty states when there are no channel connections or bindings', async () => {
    await renderPanel();
    expect(await screen.findByText('暂无 IM 绑定。')).toBeInTheDocument();
    expect(
      screen.queryByText('还没有渠道连接，请先在「设置 → IM 接入」新建连接。'),
    ).not.toBeInTheDocument();
    fireEvent.click(await screen.findByRole('button', { name: '新建绑定' }));
    expect(
      await screen.findByText('还没有渠道连接，请先在「设置 → IM 接入」新建连接。'),
    ).toBeInTheDocument();
  });

  it('shows a no-permission state when IM bindings are forbidden', async () => {
    mock.listBindings.mockRejectedValueOnce(
      new ApiError(403, 'forbidden', { error: { code: 'FORBIDDEN', message: 'forbidden' } }),
    );
    await renderPanel();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      '你没有权限管理该 Bot 的 IM 绑定。',
    );
    const section = screen.getByTestId('bot-im-bindings');
    expect(within(section).queryByRole('button', { name: '添加' })).not.toBeInTheDocument();
  });

  it('shows a permission denied prompt when binding updates are forbidden', async () => {
    mock.channels = [makeChannel()];
    mock.bindings = [makeBinding()];
    mock.updateBinding.mockRejectedValue(
      new ApiError(403, 'forbidden', { error: { code: 'FORBIDDEN', message: 'forbidden' } }),
    );
    await renderPanel();
    const card = await screen.findByTestId('binding-1');

    fireEvent.click(within(card).getByRole('switch', { name: '启用或停用' }));
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(
        '无权限执行此操作，请确认该 Bot 与配置属于当前用户。',
      ),
    );
  });

  it('never renders plaintext secrets and rejects them as credential references', async () => {
    mock.connectors = [
      makeConnector(),
      makeConnector({
        id: 5,
        key: 'leaky',
        name: 'Leaky',
        credential_ref: 'ghp_plainTextSecret123456',
      }),
    ];
    await renderPanel();

    const card = await screen.findByTestId('connector-4');
    expect(within(card).getByText('vault:secret/github')).toBeInTheDocument();
    expect(screen.queryByText(/ghp_plainTextSecret123456/)).not.toBeInTheDocument();
    expect(within(screen.getByTestId('connector-5')).getByText('已隐藏（非凭据引用）')).toBeInTheDocument();

    const section = screen.getByTestId('bot-connector-grants');
    fireEvent.change(within(section).getByLabelText('目标引用'), { target: { value: 'github' } });
    fireEvent.change(within(section).getByLabelText('允许操作'), {
      target: { value: 'listIssues' },
    });
    fireEvent.change(within(section).getByLabelText('凭据引用'), {
      target: { value: 'ghp_plainTextSecret123456' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));

    await waitFor(() =>
      expect(within(section).getByRole('alert')).toHaveTextContent(
        '仅允许凭据引用，禁止填写明文密钥。',
      ),
    );
    expect(mock.createConnector).not.toHaveBeenCalled();

    fireEvent.change(within(section).getByLabelText('凭据引用'), {
      target: { value: 'vault:secret/github-2' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    await waitFor(() =>
      expect(mock.createConnector).toHaveBeenCalledWith(1, {
        kind: 'integration',
        key: undefined,
        target_ref: 'github',
        credential_ref: 'vault:secret/github-2',
        allowed_operations: ['listIssues'],
        approval_mode: 'sensitive',
      }),
    );
  });

  it('surfaces server-side secret rejection and credential ownership denial', async () => {
    mock.connectors = [makeConnector()];
    mock.createConnector.mockRejectedValueOnce(
      new ApiError(400, 'sensitive', { error: { code: 'BOT_CONNECTOR_SENSITIVE' } }),
    );
    await renderPanel();
    const section = screen.getByTestId('bot-connector-grants');

    fireEvent.change(within(section).getByLabelText('目标引用'), { target: { value: 'github' } });
    fireEvent.change(within(section).getByLabelText('允许操作'), {
      target: { value: 'listIssues' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    await waitFor(() =>
      expect(within(section).getByRole('alert')).toHaveTextContent(
        '检测到明文密钥，已阻止保存；请改用凭据引用。',
      ),
    );

    mock.createConnector.mockRejectedValueOnce(
      new ApiError(403, 'credential denied', {
        error: { code: 'BOT_CONNECTOR_CREDENTIAL_DENIED' },
      }),
    );
    fireEvent.change(within(section).getByLabelText('凭据引用'), {
      target: { value: 'credential:42' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    await waitFor(() =>
      expect(within(section).getByRole('alert')).toHaveTextContent(
        '该凭据引用属于其他用户，已被拒绝。',
      ),
    );
  });

  it('edits connector target, operations and credential reference', async () => {
    mock.connectors = [makeConnector()];
    await renderPanel();
    const card = await screen.findByTestId('connector-4');

    expect(within(card).getByText('GitHub')).toBeInTheDocument();
    expect(within(card).getByText('已启用')).toBeInTheDocument();
    expect(within(card).getByText(/listIssues/)).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    fireEvent.change(within(card).getByLabelText('目标引用'), { target: { value: 'github' } });
    fireEvent.change(within(card).getByLabelText('允许操作'), {
      target: { value: 'listIssues, createIssue' },
    });
    fireEvent.change(within(card).getByLabelText('凭据引用'), {
      target: { value: 'vault:secret/github-new' },
    });
    fireEvent.click(within(card).getByRole('button', { name: '保存' }));

    await waitFor(() =>
      expect(mock.updateConnector).toHaveBeenCalledWith(1, 4, {
        target_ref: 'github',
        credential_ref: 'vault:secret/github-new',
        allowed_operations: ['listIssues', 'createIssue'],
        approval_mode: 'sensitive',
      }),
    );
  });

  it('creates, validates, tests, edits, toggles and versions a skill', async () => {
    mock.skills = [makeSkill()];
    mock.versions = {
      9: [
        makeVersion({ id: 2, version: 2, content: '总结工单', summary: '第二版' }),
        makeVersion({ id: 1, version: 1, content: '旧内容', summary: '初始版本' }),
      ],
    };
    await renderPanel();
    const card = await screen.findByTestId('skill-9');

    expect(within(card).getByText('summarize')).toBeInTheDocument();
    expect(within(card).getByText('v2')).toBeInTheDocument();
    expect(within(card).getByText('已启用')).toBeInTheDocument();

    mock.validateSkill.mockResolvedValueOnce({
      valid: false,
      errors: ['内容过长'],
      warnings: ['建议补充示例'],
      content_bytes: 20,
    });
    fireEvent.click(within(card).getByRole('button', { name: '校验' }));
    await waitFor(() => expect(mock.validateSkill).toHaveBeenCalledWith(1, 9));
    expect(await within(card).findByText('内容过长')).toBeInTheDocument();
    expect(within(card).getByText('建议补充示例')).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('button', { name: '测试' }));
    await waitFor(() => expect(mock.testSkill).toHaveBeenCalledWith(1, 9, {}));
    expect(await within(card).findByText(/测试通过/)).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('button', { name: '编辑 Skill' }));
    fireEvent.change(within(card).getByLabelText('Skill 内容'), {
      target: { value: '新的 Skill 内容' },
    });
    fireEvent.change(within(card).getByLabelText('修改说明'), {
      target: { value: '更新说明' },
    });
    fireEvent.click(within(card).getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(mock.updateSkill).toHaveBeenCalledWith(1, 9, {
        content: '新的 Skill 内容',
        summary: '更新说明',
        base_version: 2,
      }),
    );

    fireEvent.click(within(card).getByRole('switch', { name: '启用或停用' }));
    await waitFor(() => expect(mock.disableSkill).toHaveBeenCalledWith(1, 9));

    fireEvent.click(within(card).getByRole('button', { name: '版本' }));
    await waitFor(() => expect(mock.listVersions).toHaveBeenCalledWith(1, 9));
    expect(await within(card).findByText('第二版')).toBeInTheDocument();
    expect(within(card).getByText('初始版本')).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('button', { name: '回滚到 v1' }));
    await waitFor(() => expect(mock.rollbackSkill).toHaveBeenCalledWith(1, 9, 1));
  });

  it('creates a skill and requires content', async () => {
    await renderPanel();
    const section = screen.getByTestId('bot-skills');

    fireEvent.change(within(section).getByLabelText('Skill 标识'), { target: { value: 'new-skill' } });
    fireEvent.change(within(section).getByLabelText('Skill 内容（文本或结构化 JSON）'), {
      target: { value: '处理退款' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '创建 Skill' }));

    await waitFor(() =>
      expect(mock.createSkill).toHaveBeenCalledWith(1, {
        key: 'new-skill',
        content: '处理退款',
        scope: 'bot',
        project_id: undefined,
      }),
    );

    mock.createSkill.mockClear();
    fireEvent.change(within(section).getByLabelText('Skill 内容（文本或结构化 JSON）'), {
      target: { value: '   ' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '创建 Skill' }));
    await waitFor(() =>
      expect(within(section).getByRole('alert')).toHaveTextContent('请填写 Skill 内容。'),
    );
    expect(mock.createSkill).not.toHaveBeenCalled();
  });

  it('shows a clear prompt when a skill operation is denied', async () => {
    mock.skills = [makeSkill()];
    mock.disableSkill.mockRejectedValue(
      new ApiError(403, 'policy denied', { error: { code: 'BOT_POLICY_DENIED' } }),
    );
    await renderPanel();
    const card = await screen.findByTestId('skill-9');

    fireEvent.click(within(card).getByRole('switch', { name: '启用或停用' }));
    await waitFor(() =>
      expect(within(card).getByRole('alert')).toHaveTextContent(
        '无权限执行此操作，请确认该 Bot 与配置属于当前用户。',
      ),
    );
  });
});
