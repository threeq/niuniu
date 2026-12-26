import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import { ApiError } from '@/lib/api';
import type { BotAsset, BotAssetVersion, BotChatBinding, BotConnector } from '@/types/bot';

const mock = vi.hoisted(() => ({
  bindings: [] as BotChatBinding[],
  connectors: [] as BotConnector[],
  skills: [] as BotAsset[],
  versions: {} as Record<number, BotAssetVersion[]>,
  listBindings: vi.fn(),
  createBinding: vi.fn(),
  updateBinding: vi.fn(),
  removeBinding: vi.fn(),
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

vi.mock('@/lib/bot-api', () => ({
  botBindingApi: {
    list: mock.listBindings,
    create: mock.createBinding,
    update: mock.updateBinding,
    remove: mock.removeBinding,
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

function makeBinding(overrides: Partial<BotChatBinding> = {}): BotChatBinding {
  return {
    id: 1,
    bot_id: 1,
    channel_id: 7,
    external_chat_id: 'chat-1',
    external_thread_id: '',
    purpose: 'task',
    default_project_id: 3,
    allowlist: ['alice', 'bob'],
    enabled: true,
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

describe('BotConnectionsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mock.bindings = [];
    mock.connectors = [];
    mock.skills = [];
    mock.versions = {};
    mock.listBindings.mockImplementation(() => Promise.resolve(mock.bindings));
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

  it('shows IM binding purpose, default project, allowlist and enabled status', async () => {
    mock.bindings = [makeBinding()];
    await renderPanel();

    const card = await screen.findByTestId('binding-1');
    expect(within(card).getByText(/#7 · chat-1/)).toBeInTheDocument();
    expect(within(card).getByText('已启用')).toBeInTheDocument();
    expect(within(card).getByText('创建任务')).toBeInTheDocument();
    expect(within(card).getByText(/默认项目: #3/)).toBeInTheDocument();
    expect(within(card).getByText(/允许名单: alice, bob/)).toBeInTheDocument();
  });

  it('creates an IM binding with default project and allowlist', async () => {
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');

    fireEvent.change(within(section).getByLabelText('渠道 ID'), { target: { value: '9' } });
    fireEvent.change(within(section).getByLabelText('外部会话 ID'), {
      target: { value: 'chat-9' },
    });
    fireEvent.change(within(section).getByLabelText('默认项目'), { target: { value: '5' } });
    fireEvent.change(within(section).getByLabelText('允许名单'), {
      target: { value: 'u1, u2,u1' },
    });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));

    await waitFor(() =>
      expect(mock.createBinding).toHaveBeenCalledWith(1, {
        channel_id: 9,
        external_chat_id: 'chat-9',
        purpose: 'main',
        default_project_id: 5,
        allowlist: ['u1', 'u2'],
      }),
    );
  });

  it('edits default project and allowlist, and toggles a binding', async () => {
    mock.bindings = [makeBinding()];
    await renderPanel();
    const card = await screen.findByTestId('binding-1');

    fireEvent.click(within(card).getByRole('button', { name: '编辑' }));
    fireEvent.change(within(card).getByLabelText('默认项目'), { target: { value: '8' } });
    fireEvent.change(within(card).getByLabelText('允许名单'), { target: { value: 'carol' } });
    fireEvent.click(within(card).getByRole('button', { name: '保存' }));

    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, {
        purpose: 'task',
        default_project_id: 8,
        allowlist: ['carol'],
      }),
    );

    fireEvent.click(within(card).getByRole('switch', { name: '启用或停用' }));
    await waitFor(() =>
      expect(mock.updateBinding).toHaveBeenCalledWith(1, 1, { enabled: false }),
    );
  });

  it('blocks invalid channel/default project input with a clear prompt', async () => {
    await renderPanel();
    const section = screen.getByTestId('bot-im-bindings');

    fireEvent.change(within(section).getByLabelText('渠道 ID'), { target: { value: 'abc' } });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    expect((await screen.findAllByRole('alert'))[0]).toHaveTextContent('渠道 ID 必须为正整数。');
    expect(mock.createBinding).not.toHaveBeenCalled();

    mock.createBinding.mockClear();
    fireEvent.change(within(section).getByLabelText('渠道 ID'), { target: { value: '9' } });
    fireEvent.change(within(section).getByLabelText('默认项目'), { target: { value: 'x' } });
    fireEvent.click(within(section).getByRole('button', { name: '添加' }));
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('默认项目 ID 必须为正整数。'));
    expect(mock.createBinding).not.toHaveBeenCalled();
  });

  it('shows a permission denied prompt when binding updates are forbidden', async () => {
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
