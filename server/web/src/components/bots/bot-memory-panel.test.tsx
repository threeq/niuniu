import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';
import type {
  BotAgentNativeMemory,
  BotLocalMemory,
  BotMemory,
  BotMemoryListParams,
  BotMemoryOverview,
  BotMemoryVersion,
  BotProjectMemoryContext,
  BotSessionMemory,
} from '@/types/bot';
import type { Memory } from '@/types/api';

const state = vi.hoisted(() => ({
  overview: makeOverview(),
  overviewParams: [] as unknown[],
  overviewLoading: false,
  overviewError: false,
  memories: [] as BotMemory[],
  projectBotMemories: [] as BotMemory[],
  runMemories: [] as BotMemory[],
  versions: [] as BotMemoryVersion[],
  projects: [{ project_id: 3, project_name: '项目 A' }] as Array<{ project_id: number; project_name: string }>,
  runs: [{ id: 11, input_summary: '运行一', trigger_type: 'manual' }],
  listParams: [] as Array<BotMemoryListParams | undefined>,
  session: makeSession(),
  sessionParams: [] as Array<number | undefined>,
  agent: makeAgent(),
  agentParams: [] as Array<Record<string, unknown> | undefined>,
  local: makeLocal(),
  localParams: [] as Array<number | undefined>,
  projectContext: makeProjectContext(),
  projectContextParams: [] as Array<{ projectId?: number; workspaceId?: number }>,
  projectMemories: {
    3: [makeProjectMemory({ id: 31, title: '历史决策', content: '统一项目记忆内容' })],
    4: [makeProjectMemory({ id: 41, title: '项目 B 记忆', content: '项目 B 内容' })],
  } as Record<number, Memory[]>,
  projectMemoryQueries: [] as number[],
  create: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  restore: vi.fn(),
  upkeep: vi.fn(),
  undo: vi.fn(),
  resetSession: vi.fn(),
  deleteAgent: vi.fn(),
  diffVersion: vi.fn(),
  projectList: vi.fn(),
  projectUpdate: vi.fn(),
  projectDelete: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotMemories: (_botId: unknown, params?: BotMemoryListParams) => {
    state.listParams.push(params);
    let data = state.memories;
    if (params?.scope === 'project') data = state.projectBotMemories;
    else if (params?.scope === 'run') data = state.runMemories;
    return { data, isLoading: false, isError: false, refetch: vi.fn() };
  },
  useBotMemoryVersions: () => ({ data: state.versions }),
  useBotProjects: () => ({ data: state.projects }),
  useBotRuns: () => ({ data: state.runs }),
  useCreateBotMemory: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotMemory: () => ({ mutateAsync: state.update, isPending: false }),
  useDeleteBotMemory: () => ({ mutateAsync: state.remove, isPending: false }),
  useRestoreBotMemory: () => ({ mutateAsync: state.restore, isPending: false }),
  useRunBotMemoryUpkeep: () => ({ mutateAsync: state.upkeep, isPending: false }),
  useUndoBotMemoryVersion: () => ({ mutateAsync: state.undo, isPending: false }),
  useBotMemoryOverview: (_botId: unknown, params?: unknown) => {
    state.overviewParams.push(params);
    return {
      data: state.overviewError || state.overviewLoading ? undefined : state.overview,
      isLoading: state.overviewLoading,
      isError: state.overviewError,
      refetch: vi.fn(),
      isFetching: false,
    };
  },
  useBotSessionMemory: (_botId: unknown, workspaceId?: number) => {
    state.sessionParams.push(workspaceId);
    return { data: state.session, isLoading: false, isError: false };
  },
  useResetBotSessionMemory: () => ({ mutateAsync: state.resetSession, isPending: false }),
  useBotAgentNativeMemory: (_botId: unknown, params?: Record<string, unknown>) => {
    state.agentParams.push(params);
    return { data: state.agent, isLoading: false, isError: false };
  },
  useDeleteBotAgentNativeMemory: () => ({ mutateAsync: state.deleteAgent, isPending: false }),
  useBotLocalMemory: (_botId: unknown, workspaceId?: number) => {
    state.localParams.push(workspaceId);
    return { data: state.local, isLoading: false, isError: false };
  },
  useBotProjectMemoryContext: (_botId: unknown, projectId?: number, workspaceId?: number) => {
    state.projectContextParams.push({ projectId, workspaceId });
    return { data: state.projectContext, isLoading: false };
  },
}));

vi.mock('@/lib/bot-api', () => ({
  botMemoryApi: { diffVersion: state.diffVersion },
}));

vi.mock('@/lib/memory-api', () => ({
  memoryApi: {
    listForProject: (projectId: number) => {
      state.projectMemoryQueries.push(projectId);
      state.projectList(projectId);
      return Promise.resolve(state.projectMemories[projectId] ?? []);
    },
    update: (id: number, input: unknown) => {
      state.projectUpdate(id, input);
      return Promise.resolve({});
    },
    delete: (id: number) => {
      state.projectDelete(id);
      return Promise.resolve(undefined);
    },
  },
}));

function makeMemory(overrides: Partial<BotMemory>): BotMemory {
  return {
    id: 1,
    bot_id: 7,
    owner_type: 'user',
    owner_id: 0,
    scope: 'bot',
    scope_id: 0,
    kind: 'note',
    content: '回答保持简洁',
    confidence: 0.85,
    source_type: 'manual',
    source_ref: '',
    credential_ref: '',
    version: 1,
    superseded_by: null,
    expires_at: null,
    expired_at: null,
    last_used_at: null,
    deleted_at: null,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeVersion(overrides: Partial<BotMemoryVersion>): BotMemoryVersion {
  return {
    id: 10,
    bot_id: 7,
    version: 1,
    kind: 'upkeep',
    summary: '',
    diff: '',
    before_snapshot: [],
    after_snapshot: [],
    author: 'system',
    source_type: 'memory_upkeep',
    source_ref: 'upkeep',
    base_version: 0,
    status: 'applied',
    created_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

function makeOverview(): BotMemoryOverview {
  const zero = { active: 0, expired: 0, deleted: 0, superseded: 0, total: 0 };
  return {
    bot_id: 7,
    generated_at: '2026-12-26T00:00:00Z',
    layers: [
      { key: 'bot', available: true, read_only: false, controllable: false, counts: { ...zero, active: 2, deleted: 1, total: 3 } },
      { key: 'project', available: true, read_only: false, controllable: false, counts: { ...zero, active: 2, total: 2 } },
      { key: 'run', available: true, read_only: false, controllable: false, counts: { ...zero, active: 1, total: 1 } },
      { key: 'session', available: true, read_only: true, controllable: true, counts: { ...zero, active: 4, total: 4 }, storage_paths: ['~/.niuniu-agent/projects/x'] },
      { key: 'agent_native', available: true, read_only: true, controllable: true, counts: { ...zero, active: 1, expired: 1, total: 2 }, storage_paths: ['~/.niuniu-agent/memory'] },
      { key: 'other', available: true, read_only: true, controllable: false, counts: { ...zero, active: 2, total: 2 }, storage_paths: ['~/.claude/projects/x/memory'] },
    ],
    context: {
      workspace_id: 100,
      workspace_name: '主对话',
      workspace_path: '~/.niuniu/users/1/workspaces/100',
      is_main: true,
      project_id: 3,
      run_id: null,
      scopes: [],
      injected_memory_count: 1,
      injected_memory_ids: [1],
      session_available: true,
      agent_native_available: true,
    },
    projects: [
      { project_id: 3, project_name: '项目 A', is_default: true, unified_memory_count: 1, bot_memory_count: 1 },
      { project_id: 4, project_name: '项目 B', is_default: false, unified_memory_count: 1, bot_memory_count: 0 },
    ],
    runs: [
      {
        id: 11,
        task_id: 21,
        task_title: '任务一',
        task_status: 'running',
        project_id: 3,
        project_name: '项目 A',
        status: 'running',
        trigger_type: 'manual',
        trigger_ref: '',
        input_summary: '运行一',
        output_summary: '输出结果',
        error: '',
        created_at: '2026-12-26T00:00:00Z',
        updated_at: '2026-12-26T00:00:00Z',
        workspace_id: 200,
        counts: { ...zero, active: 1, total: 1 },
      },
    ],
    workspaces: [
      { id: 100, name: '主对话', is_main: true },
      { id: 200, name: '任务工作区', is_main: false, task_title: '任务一', task_id: 21 },
    ],
  };
}

function makeSession(): BotSessionMemory {
  return {
    workspace_id: 100,
    workspace_name: '主对话',
    workspace_path: '~/.niuniu/users/1/workspaces/100',
    is_main: true,
    available: true,
    storage_path: '~/.niuniu-agent/projects/x',
    session_state: { summary: '正在处理任务', items: ['保留'] },
    impression: '用户偏好简洁回复',
    todos: [
      { content: '完成面板', status: 'in_progress' },
      { content: '写测试', status: 'completed' },
    ],
    history: [
      { name: '2026-12-26-a.json', size: 120, updated_at: '2026-12-26T00:00:00Z', preview: '{"message":"archived"}', truncated: false },
    ],
    history_total: 1,
    files: [],
    updated_at: '2026-12-26T00:00:00Z',
    counts: { active: 4, expired: 0, deleted: 0, superseded: 0, total: 4 },
  };
}

function makeAgent(): BotAgentNativeMemory {
  return {
    layers: [
      {
        layer: 'user',
        storage_path: '~/.niuniu-agent/memory',
        available: true,
        counts: { active: 1, expired: 0, deleted: 0, superseded: 0, total: 1 },
        entries: [
          {
            id: 'pref',
            file: 'pref.md',
            layer: 'user',
            title: '咖啡偏好',
            type: 'user',
            domain: 'preference',
            tags: ['coffee'],
            lifecycle: 'open',
            effective_lifecycle: 'open',
            active: true,
            created_at: '2026-12-01T00:00:00Z',
            updated_at: '2026-12-20T00:00:00Z',
            content: '用户喜欢美式咖啡',
            storage_path: '~/.niuniu-agent/memory/pref.md',
          },
        ],
      },
      {
        layer: 'project',
        storage_path: '~/workspace/.niuniu-agent/memory',
        available: true,
        counts: { active: 0, expired: 1, deleted: 0, superseded: 0, total: 1 },
        entries: [
          {
            id: 'gotcha',
            file: 'gotcha.md',
            layer: 'project',
            title: '项目坑点',
            type: 'gotcha',
            domain: 'environment',
            tags: [],
            lifecycle: 'open',
            effective_lifecycle: 'expired',
            active: false,
            expires_at: '2026-01-01T00:00:00Z',
            updated_at: '2026-12-02T00:00:00Z',
            content: '旧环境问题',
            storage_path: '~/workspace/.niuniu-agent/memory/gotcha.md',
          },
        ],
      },
    ],
    total: 2,
    counts: { active: 1, expired: 1, deleted: 0, superseded: 0, total: 2 },
    read_only: true,
    controllable: true,
  };
}

function makeLocal(): BotLocalMemory {
  return {
    workspace_id: 100,
    workspace_name: '主对话',
    is_main: true,
    available: true,
    sources: [
      {
        key: 'claude_auto_memory',
        storage_path: '~/.claude/projects/x/memory',
        available: true,
        included_in_context: false,
        managed_by_niuniu: false,
        read_only: true,
        entry_count: 1,
        entries: [
          { name: 'claude-note.md', storage_path: '~/.claude/projects/x/memory/claude-note.md', size: 24, updated_at: '2026-12-26T00:00:00Z', preview: '# note\nclaude auto memory', truncated: false },
        ],
      },
      {
        key: 'workspace_instructions',
        storage_path: '~/.niuniu/users/1/workspaces/100',
        available: true,
        included_in_context: true,
        managed_by_niuniu: false,
        read_only: true,
        entry_count: 1,
        entries: [
          { name: 'CLAUDE.md', storage_path: '~/.niuniu/users/1/workspaces/100/CLAUDE.md', size: 22, updated_at: '2026-12-26T00:00:00Z', preview: '# project instructions', truncated: false },
        ],
      },
    ],
    total: 2,
    counts: { active: 2, expired: 0, deleted: 0, superseded: 0, total: 2 },
  };
}

function makeProjectContext(): BotProjectMemoryContext {
  return {
    project_id: 3,
    project_name: '项目 A',
    available: true,
    workspace_id: 100,
    workspace_name: '主对话',
    is_main: true,
    storage_path: '~/.niuniu/users/1/workspaces/100/.learnings.generated.md',
    learnings_file: {
      exists: true,
      path: '~/.niuniu/users/1/workspaces/100/.learnings.generated.md',
      size: 36,
      updated_at: '2026-12-26T00:00:00Z',
      content: '# Project Memory\n- 发布前先跑测试',
      truncated: false,
    },
  };
}

function makeProjectMemory(overrides: Partial<Memory>): Memory {
  return {
    id: 30,
    owner_type: 'user',
    owner_id: 0,
    project_id: 3,
    workspace_id: null,
    mem_type: 'decision',
    title: '历史决策',
    content: '内容',
    source: 'mcp',
    source_path: '',
    version: 1,
    pending_review: false,
    stale_reason: '',
    deleted_at: null,
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

async function renderMemoryPanel() {
  const { BotMemoryPanel } = await import('./bot-memory-panel');
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <BotMemoryPanel botId={7} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('BotMemoryPanel layered memory center', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.overview = makeOverview();
    state.overviewParams = [];
    state.overviewLoading = false;
    state.overviewError = false;
    state.memories = [];
    state.projectBotMemories = [];
    state.runMemories = [];
    state.versions = [];
    state.listParams = [];
    state.session = makeSession();
    state.sessionParams = [];
    state.agent = makeAgent();
    state.agentParams = [];
    state.local = makeLocal();
    state.localParams = [];
    state.projectContext = makeProjectContext();
    state.projectContextParams = [];
    state.projectMemoryQueries = [];
    state.projectMemories = {
      3: [makeProjectMemory({ id: 31, title: '历史决策', content: '统一项目记忆内容' })],
      4: [makeProjectMemory({ id: 41, project_id: 4, title: '项目 B 记忆', content: '项目 B 内容' })],
    };
    state.create.mockReset().mockResolvedValue({ memory: makeMemory({}), deduplicated: false });
    state.update.mockReset().mockResolvedValue(makeMemory({}));
    state.remove.mockReset().mockResolvedValue(undefined);
    state.restore.mockReset().mockResolvedValue(makeMemory({}));
    state.upkeep.mockReset().mockResolvedValue({
      changed: true, scanned: 4, expired: 1, merged: 1, restored: 0, active: 2, summary: 'upkeep done',
    });
    state.undo.mockReset().mockResolvedValue({
      changed: true, scanned: 4, expired: 0, merged: 0, restored: 1, active: 3, summary: 'undo done',
      version: { ...makeVersion({ id: 20, version: 2, kind: 'undo' }) },
    });
    state.diffVersion.mockReset().mockResolvedValue({
      version_id: 10, version: 1, kind: 'upkeep', summary: 'expired=1',
      diff: '+ v1 status=expired', before_snapshot: [], after_snapshot: [],
    });
    state.resetSession.mockReset().mockResolvedValue({
      workspace_id: 100, targets: ['state', 'impression', 'history', 'todos'], cleared: ['session-state.json'], audit_event_id: 99,
    });
    state.deleteAgent.mockReset().mockResolvedValue({ deleted: true, layer: 'user', id: 'pref', audit_event_id: 88 });
    state.projectList.mockReset();
    state.projectUpdate.mockReset().mockResolvedValue({});
    state.projectDelete.mockReset().mockResolvedValue(undefined);
  });

  it('renders the overview with all six layers, injected summary and injected badge', async () => {
    state.memories = [makeMemory({ id: 1, content: '偏好简洁回答' })];
    await renderMemoryPanel();

    expect(screen.getByText('当前上下文已注入 1 条记忆')).toBeInTheDocument();
    for (const key of ['bot', 'project', 'run', 'session', 'agent_native', 'other']) {
      expect(screen.getByTestId(`memory-overview-layer-${key}`)).toBeInTheDocument();
      expect(screen.getByTestId(`memory-layer-${key}`)).toBeInTheDocument();
    }
    const botLayer = screen.getByTestId('bot-memory-bot-layer');
    expect(within(botLayer).getByText('偏好简洁回答')).toBeInTheDocument();
    expect(within(botLayer).getByTestId('bot-memory-injected-1')).toBeInTheDocument();
    expect(within(screen.getByTestId('memory-layer-session')).getByText('只读')).toBeInTheDocument();
  });

  it('collapses and expands layers', async () => {
    await renderMemoryPanel();
    const sessionLayer = screen.getByTestId('memory-layer-session');
    expect(within(sessionLayer).getByTestId('bot-memory-session-layer')).toBeInTheDocument();
    const header = within(sessionLayer).getAllByRole('button')[0];
    fireEvent.click(header);
    await waitFor(() => expect(screen.queryByTestId('bot-memory-session-layer')).not.toBeInTheDocument());
    fireEvent.click(header);
    await waitFor(() => expect(screen.getByTestId('bot-memory-session-layer')).toBeInTheDocument());
  });

  it('shows bot layer memory metadata, search, inactive filter, core protection and management', async () => {
    state.memories = [
      makeMemory({ id: 1, content: '偏好简洁回答', confidence: 0.9, source_type: 'user_correction', source_ref: 'msg:1' }),
      makeMemory({ id: 2, content: '已删除事实', deleted_at: '2026-12-21T00:00:00Z' }),
      makeMemory({ id: 3, content: '核心身份', kind: 'core' }),
      makeMemory({ id: 4, scope: 'user', content: '用户偏好' }),
    ];
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-bot-layer');

    expect(within(layer).getByText('偏好简洁回答')).toBeInTheDocument();
    expect(within(layer).getByText('置信度 90%')).toBeInTheDocument();
    expect(within(layer).getByText(/来源: user_correction/)).toBeInTheDocument();
    expect(within(layer).getByText('已删除')).toBeInTheDocument();

    fireEvent.change(within(layer).getByLabelText('搜索记忆'), { target: { value: '简洁' } });
    await waitFor(() =>
      expect(state.listParams.some((p) => p?.q === '简洁')).toBe(true),
    );

    fireEvent.click(within(layer).getByRole('checkbox'));
    await waitFor(() =>
      expect(
        state.listParams.some(
          (p) => p?.include_deleted === true && p?.include_inactive === true && p?.include_superseded === true,
        ),
      ).toBe(true),
    );

    // Core memories cannot be edited or deleted.
    expect(within(layer).getByRole('button', { name: '核心记忆受保护' })).toBeDisabled();

    // User-scope delete needs confirmation.
    fireEvent.click(within(screen.getByTestId('bot-memory-item-4')).getByRole('button', { name: '删除记忆' }));
    await waitFor(() => expect(screen.getByText('删除用户记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getAllByRole('button', { name: '删除记忆' }).at(-1)!);
    await waitFor(() => expect(state.remove).toHaveBeenCalledWith({ memoryId: 4, confirm: true }));

    fireEvent.click(within(layer).getByRole('button', { name: '恢复记忆' }));
    await waitFor(() => expect(state.restore).toHaveBeenCalledWith(2));

    // Inline edit dialog.
    fireEvent.click(within(layer).getAllByRole('button', { name: '编辑记忆' })[0]);
    await waitFor(() => expect(screen.getByText('编辑记忆')).toBeInTheDocument());
    fireEvent.change(within(screen.getByRole('dialog')).getByLabelText('记忆内容'), { target: { value: '更新后的记忆' } });
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }));
    await waitFor(() =>
      expect(state.update).toHaveBeenCalledWith({
        memoryId: 1,
        content: '更新后的记忆',
        kind: 'note',
      }),
    );
  });

  it('creates a bot memory in the selected scope', async () => {
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-bot-layer');
    fireEvent.change(within(layer).getByLabelText('记忆内容'), { target: { value: '新记忆内容' } });
    fireEvent.change(within(layer).getByLabelText('记忆类型'), { target: { value: 'core' } });
    fireEvent.click(within(layer).getByRole('button', { name: '添加记忆' }));
    await waitFor(() =>
      expect(state.create).toHaveBeenCalledWith({
        scope: 'bot',
        content: '新记忆内容',
        kind: 'core',
      }),
    );
  });

  it('shows memory upkeep results, version diff and undo', async () => {
    state.versions = [makeVersion({ id: 10, version: 1, kind: 'upkeep', summary: '过期 1 条' })];
    await renderMemoryPanel();
    const upkeep = screen.getByTestId('bot-memory-upkeep');

    fireEvent.click(within(upkeep).getByRole('button', { name: '运行整理' }));
    await waitFor(() => expect(state.upkeep).toHaveBeenCalled());
    await waitFor(() =>
      expect(within(upkeep).getByText('扫描 4 条 · 过期 1 条 · 合并 1 条 · 生效 2 条')).toBeInTheDocument(),
    );

    fireEvent.click(within(upkeep).getByRole('button', { name: '查看 Diff' }));
    await waitFor(() => expect(within(upkeep).getByText('+ v1 status=expired')).toBeInTheDocument());
    expect(state.diffVersion).toHaveBeenCalledWith(7, 10);

    fireEvent.click(within(upkeep).getByRole('button', { name: '撤销' }));
    await waitFor(() => expect(state.undo).toHaveBeenCalledWith(10));
  });

  it('renders project layer with unified memories, learnings file, search and management', async () => {
    state.projectBotMemories = [
      makeMemory({ id: 51, scope: 'project', scope_id: 3, content: 'Bot 项目约定' }),
    ];
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-project-layer');

    await waitFor(() => expect(state.projectList).toHaveBeenCalledWith(3));
    expect(await within(layer).findByText('历史决策')).toBeInTheDocument();
    expect(within(layer).getByText('统一项目记忆内容')).toBeInTheDocument();
    expect(within(layer).getByText(/发布前先跑测试/)).toBeInTheDocument();
    expect(within(layer).getByText('Bot 项目约定')).toBeInTheDocument();

    fireEvent.change(within(layer).getByLabelText('搜索项目记忆'), { target: { value: '不存在' } });
    await waitFor(() => expect(within(layer).queryByText('历史决策')).not.toBeInTheDocument());
    fireEvent.change(within(layer).getByLabelText('搜索项目记忆'), { target: { value: '' } });
    await waitFor(() => expect(within(layer).getByText('历史决策')).toBeInTheDocument());

    // Edit unified project memory.
    fireEvent.click(within(layer).getByRole('button', { name: '编辑项目记忆' }));
    await waitFor(() => expect(screen.getByText('编辑项目记忆')).toBeInTheDocument());
    fireEvent.change(within(screen.getByRole('dialog')).getByLabelText('标题'), { target: { value: '新标题' } });
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }));
    await waitFor(() =>
      expect(state.projectUpdate).toHaveBeenCalledWith(31, expect.objectContaining({ title: '新标题' })),
    );

    // Delete unified project memory with confirmation.
    fireEvent.click(within(screen.getByTestId('project-memory-item-31')).getByRole('button', { name: '删除记忆' }));
    await waitFor(() => expect(screen.getByText('删除项目记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getAllByRole('button', { name: '删除记忆' }).at(-1)!);
    await waitFor(() => expect(state.projectDelete).toHaveBeenCalledWith(31));
  });

  it('renders run layer with running context, memories, search and workspace session link', async () => {
    state.runMemories = [
      makeMemory({ id: 61, scope: 'run', scope_id: 11, content: 'RUN-INTERMEDIATE-1', kind: 'note' }),
    ];
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-run-layer');

    expect(within(layer).getByText('运行中')).toBeInTheDocument();
    expect(within(layer).getByText('任务一')).toBeInTheDocument();
    expect(within(layer).getByText('输出结果')).toBeInTheDocument();
    expect(await within(layer).findByText('RUN-INTERMEDIATE-1')).toBeInTheDocument();

    fireEvent.change(within(layer).getByLabelText('搜索 Run 记忆…'), { target: { value: '中间' } });
    await waitFor(() =>
      expect(state.listParams.some((p) => p?.scope === 'run' && p?.q === '中间')).toBe(true),
    );

    fireEvent.click(within(layer).getByRole('button', { name: '查看该 workspace 会话记忆' }));
    await waitFor(() => expect(state.sessionParams).toContain(200));
    await waitFor(() =>
      expect(state.overviewParams.some((p) => (p as { workspace_id?: number } | undefined)?.workspace_id === 200)).toBe(true),
    );
  });

  it('renders session layer and resets selected targets with confirmation', async () => {
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-session-layer');

    expect(within(layer).getByText(/正在处理任务/)).toBeInTheDocument();
    expect(within(layer).getByText('用户偏好简洁回复')).toBeInTheDocument();
    expect(within(layer).getByText('完成面板')).toBeInTheDocument();
    expect(within(layer).getByText('进行中')).toBeInTheDocument();
    expect(within(layer).getByText('2026-12-26-a.json')).toBeInTheDocument();

    fireEvent.click(within(layer).getByRole('button', { name: '重置会话上下文 / 清理' }));
    await waitFor(() => expect(screen.getByText('清理会话记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: '确认清理' }));
    await waitFor(() =>
      expect(state.resetSession).toHaveBeenCalledWith({
        workspace_id: undefined,
        targets: ['state', 'impression', 'history', 'todos'],
        confirm: true,
      }),
    );
  });

  it('renders agent native memory with storage paths, search and controlled delete', async () => {
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-agent-layer');

    expect(within(layer).getByText('user 层（全局）')).toBeInTheDocument();
    expect(within(layer).getByText('project 层（当前 workspace）')).toBeInTheDocument();
    expect(within(layer).getByText('咖啡偏好')).toBeInTheDocument();
    expect(within(layer).getByText('项目坑点')).toBeInTheDocument();
    expect(within(layer).getAllByText('~/.niuniu-agent/memory').length).toBeGreaterThan(0);
    expect(within(layer).getByText(/用户喜欢美式咖啡/)).toBeInTheDocument();

    fireEvent.change(within(layer).getByLabelText('搜索 Agent 原生记忆'), { target: { value: '咖啡' } });
    await waitFor(() => expect(state.agentParams.some((p) => p?.q === '咖啡')).toBe(true));

    fireEvent.click(within(layer).getAllByRole('button', { name: '删除该记忆' })[0]);
    await waitFor(() => expect(screen.getByText('删除 Agent 原生记忆？')).toBeInTheDocument());
    expect(within(screen.getByRole('alertdialog')).getByText(/pref\.md/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole('button', { name: '删除该记忆' }).at(-1)!);
    await waitFor(() =>
      expect(state.deleteAgent).toHaveBeenCalledWith({
        workspace_id: undefined,
        layer: 'user',
        id: 'pref',
        confirm: true,
      }),
    );
  });

  it('renders other local memory sources with inclusion markers', async () => {
    await renderMemoryPanel();
    const layer = screen.getByTestId('bot-memory-other-layer');

    expect(within(layer).getByText('Claude auto-memory')).toBeInTheDocument();
    expect(within(layer).getByText('工作区指令文件')).toBeInTheDocument();
    expect(within(layer).getByText('未纳入当前上下文')).toBeInTheDocument();
    expect(within(layer).getByText('已纳入上下文')).toBeInTheDocument();
    expect(within(layer).getByText('claude-note.md')).toBeInTheDocument();
    expect(within(layer).getByText('CLAUDE.md')).toBeInTheDocument();
  });

  it('shows loading and error states for the overview', async () => {
    state.overviewLoading = true;
    const { unmount } = await renderMemoryPanel();
    expect(screen.getByText('正在加载分层记忆…')).toBeInTheDocument();
    unmount();

    state.overviewLoading = false;
    state.overviewError = true;
    await renderMemoryPanel();
    expect(screen.getByText('加载分层记忆失败')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
  });
});
