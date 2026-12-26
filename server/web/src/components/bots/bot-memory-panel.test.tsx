import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type {
  BotMemory,
  BotMemoryLayersResponse,
  BotMemoryVersion,
  MemoryLayerSummary,
} from '@/types/bot';

const state = vi.hoisted(() => ({
  snapshot: null as BotMemoryLayersResponse | null,
  layersParams: [] as Array<string | undefined>,
  versions: [] as BotMemoryVersion[],
  projectVersions: [] as Array<Record<string, unknown>>,
  create: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  restore: vi.fn(),
  upkeep: vi.fn(),
  undo: vi.fn(),
  resetLayer: vi.fn(),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  restoreProject: vi.fn(),
  rollbackProject: vi.fn(),
  diffVersion: vi.fn(),
  refetch: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotMemoryLayers: (_botId: unknown, q?: string) => {
    state.layersParams.push(q);
    return {
      data: state.snapshot,
      isLoading: false,
      isFetching: false,
      refetch: state.refetch,
      dataUpdatedAt: Date.parse('2026-12-20T00:00:00Z'),
    };
  },
  useBotMemoryVersions: () => ({ data: state.versions, refetch: vi.fn() }),
  useBotProjects: () => ({ data: [{ project_id: 3, project_name: '项目 A' }] }),
  useCreateBotMemory: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotMemory: () => ({ mutateAsync: state.update, isPending: false }),
  useDeleteBotMemory: () => ({ mutateAsync: state.remove, isPending: false }),
  useRestoreBotMemory: () => ({ mutateAsync: state.restore, isPending: false }),
  useRunBotMemoryUpkeep: () => ({ mutateAsync: state.upkeep, isPending: false }),
  useUndoBotMemoryVersion: () => ({ mutateAsync: state.undo, isPending: false }),
  useResetBotMemoryLayer: () => ({ mutateAsync: state.resetLayer, isPending: false }),
  useUpdateBotProjectMemory: () => ({ mutateAsync: state.updateProject, isPending: false }),
  useDeleteBotProjectMemory: () => ({ mutateAsync: state.deleteProject, isPending: false }),
  useRestoreBotProjectMemory: () => ({ mutateAsync: state.restoreProject, isPending: false }),
  useRollbackBotProjectMemory: () => ({ mutateAsync: state.rollbackProject, isPending: false }),
}));

vi.mock('@/lib/bot-api', () => ({
  botMemoryApi: { diffVersion: state.diffVersion },
}));

vi.mock('@/lib/memory-api', () => ({
  memoryApi: { versions: vi.fn(async () => state.projectVersions) },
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

function makeLayer(key: MemoryLayerSummary['key'], overrides: Partial<MemoryLayerSummary> = {}): MemoryLayerSummary {
  return {
    key,
    scope: key,
    count: 1,
    active_count: 1,
    status_counts: { active: 1 },
    updated_at: '2026-12-20T00:00:00Z',
    ownership: key === 'other_engine' ? 'external' : key === 'agent_native' ? 'agent' : key === 'session' ? 'session' : key,
    writer: 'test-writer',
    load_timing: key === 'session' ? 'session_resume' : 'session_start',
    injected: key !== 'other_engine',
    editable: ['bot', 'project', 'run'].includes(key),
    clearable: ['session', 'agent_native'].includes(key),
    ...overrides,
  };
}

function makeSnapshot(overrides: Partial<BotMemoryLayersResponse> = {}): BotMemoryLayersResponse {
  return {
    bot_id: 7,
    generated_at: '2026-12-20T00:00:00Z',
    layers: [
      makeLayer('bot'),
      makeLayer('project'),
      makeLayer('run'),
      makeLayer('session'),
      makeLayer('agent_native'),
      makeLayer('other_engine', { ownership: 'external', writer: 'claude_code_auto_memory', load_timing: 'external_engine_session_start', injected: false }),
    ],
    bot_memories: [],
    project_memories: [],
    learnings_files: [],
    runs: [],
    sessions: [],
    agent_native: {
      user_layer: { dir: '/home/.niuniu-agent/memory', exists: false, entries: [] },
      project_layers: [],
    },
    other_engines: [],
    ...overrides,
  };
}

async function renderMemoryPanel() {
  const { BotMemoryPanel } = await import('./bot-memory-panel');
  return render(
    <I18nextProvider i18n={i18n}>
      <BotMemoryPanel botId={7} />
    </I18nextProvider>,
  );
}

describe('BotMemoryPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.snapshot = makeSnapshot();
    state.layersParams = [];
    state.versions = [];
    state.projectVersions = [];
    state.create.mockReset().mockResolvedValue({ memory: makeMemory({}), deduplicated: false });
    state.update.mockReset().mockResolvedValue(makeMemory({}));
    state.remove.mockReset().mockResolvedValue(undefined);
    state.restore.mockReset().mockResolvedValue(makeMemory({}));
    state.upkeep.mockReset().mockResolvedValue({
      changed: true,
      scanned: 4,
      expired: 1,
      merged: 1,
      restored: 0,
      active: 2,
      summary: 'upkeep done',
    });
    state.undo.mockReset().mockResolvedValue({
      changed: true,
      scanned: 4,
      expired: 0,
      merged: 0,
      restored: 1,
      active: 3,
      summary: 'undo done',
      version: { ...makeVersion({ id: 20, version: 2, kind: 'undo' }) },
    });
    state.resetLayer.mockReset().mockResolvedValue({
      layer: 'session',
      target: 'all',
      workspace_ids: [20],
      removed_files: 2,
      removed_rows: 1,
      removed_entries: 1,
      audit_event_id: 99,
    });
    state.updateProject.mockReset().mockResolvedValue({});
    state.deleteProject.mockReset().mockResolvedValue(undefined);
    state.restoreProject.mockReset().mockResolvedValue({});
    state.rollbackProject.mockReset().mockResolvedValue({});
    state.diffVersion.mockReset().mockResolvedValue({
      version_id: 10,
      version: 1,
      kind: 'upkeep',
      summary: 'expired=1',
      diff: '+ v1 status=expired',
      before_snapshot: [],
      after_snapshot: [],
    });
  });

  it('shows bot layer boundary metadata, statuses and global search', async () => {
    state.snapshot = makeSnapshot({
      bot_memories: [
        makeMemory({ id: 1, content: '偏好简洁回答', confidence: 0.9, source_type: 'user_correction', source_ref: 'msg:1' }),
        makeMemory({ id: 2, content: '已删除事实', deleted_at: '2026-12-21T00:00:00Z' }),
        makeMemory({ id: 3, content: '核心身份', kind: 'core' }),
      ],
    });
    await renderMemoryPanel();

    expect(screen.getByText('偏好简洁回答')).toBeInTheDocument();
    expect(screen.getByText('置信度 90%')).toBeInTheDocument();
    expect(screen.getByText(/来源: user_correction/)).toBeInTheDocument();
    expect(screen.getByText('msg:1')).toBeInTheDocument();
    expect(screen.getByText('已删除')).toBeInTheDocument();

    const meta = screen.getByTestId('memory-layer-meta-bot');
    expect(meta).toHaveTextContent('归属');
    expect(meta).toHaveTextContent('写入者');
    expect(meta).toHaveTextContent('加载时机');
    expect(meta).toHaveTextContent('是否注入上下文');
    expect(meta).toHaveTextContent('是，自动注入上下文');

    fireEvent.change(screen.getByLabelText('搜索记忆'), { target: { value: '简洁' } });
    await waitFor(() => {
      expect(state.layersParams[state.layersParams.length - 1]).toBe('简洁');
    });

    const protectedButton = screen.getByRole('button', { name: '核心记忆受保护' });
    expect(protectedButton).toBeDisabled();
  });

  it('edits a bot memory inline and confirms user-scope deletion/restore', async () => {
    state.snapshot = makeSnapshot({
      bot_memories: [
        makeMemory({ id: 4, scope: 'user', content: '用户偏好' }),
        makeMemory({ id: 5, content: '已删除条目', deleted_at: '2026-12-21T00:00:00Z' }),
      ],
    });
    await renderMemoryPanel();

    const item = screen.getByTestId('bot-memory-item-4');
    fireEvent.click(within(item).getByRole('button', { name: '编辑' }));
    fireEvent.change(within(item).getByLabelText('记忆内容'), { target: { value: '更新后的用户偏好' } });
    fireEvent.click(within(item).getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(state.update).toHaveBeenCalledWith({
        memoryId: 4,
        input: { content: '更新后的用户偏好', kind: 'note' },
      }),
    );

    fireEvent.click(within(item).getByRole('button', { name: '删除记忆' }));
    await waitFor(() => expect(screen.getByText('删除用户记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getAllByRole('button', { name: '删除记忆' }).at(-1)!);
    await waitFor(() => expect(state.remove).toHaveBeenCalledWith({ memoryId: 4, confirm: true }));

    fireEvent.click(screen.getByRole('button', { name: '恢复记忆' }));
    await waitFor(() => expect(state.restore).toHaveBeenCalledWith(5));
  });

  it('shows memory upkeep results, version diff and undo', async () => {
    state.versions = [makeVersion({ id: 10, version: 1, kind: 'upkeep', summary: '过期 1 条' })];
    await renderMemoryPanel();

    fireEvent.click(screen.getByRole('button', { name: '运行整理' }));
    await waitFor(() => expect(state.upkeep).toHaveBeenCalled());
    await waitFor(() =>
      expect(screen.getByText('扫描 4 条 · 过期 1 条 · 合并 1 条 · 生效 2 条')).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByRole('button', { name: '查看 Diff' }));
    await waitFor(() => expect(screen.getByText('+ v1 status=expired')).toBeInTheDocument());
    expect(state.diffVersion).toHaveBeenCalledWith(7, 10);

    fireEvent.click(screen.getByRole('button', { name: '撤销' }));
    await waitFor(() => expect(state.undo).toHaveBeenCalledWith(10));
  });

  it('creates a memory in the selected scope', async () => {
    await renderMemoryPanel();
    fireEvent.change(screen.getByLabelText('记忆内容'), { target: { value: '新记忆内容' } });
    fireEvent.change(screen.getByLabelText('记忆类型'), { target: { value: 'core' } });
    fireEvent.click(screen.getByRole('button', { name: '添加记忆' }));
    await waitFor(() =>
      expect(state.create).toHaveBeenCalledWith({
        scope: 'bot',
        content: '新记忆内容',
        kind: 'core',
      }),
    );
  });

  it('renders project, run, session, agent-native and other-engine layers and supports resets', async () => {
    state.projectVersions = [
      {
        id: 1,
        memory_id: 31,
        version: 1,
        mem_type: 'decision',
        title: '旧版约定',
        content: 'v1',
        source: 'manual',
        source_path: '',
        created_at: '2026-12-19T00:00:00Z',
      },
    ];
    state.snapshot = makeSnapshot({
      bot_memories: [
        makeMemory({ id: 51, scope: 'run', scope_id: 11, content: 'RUN-SCOPE-MEMORY' }),
      ],
      project_memories: [
        {
          id: 31,
          owner_type: 'user',
          owner_id: 0,
          project_id: 3,
          project_name: '项目 A',
          workspace_id: 20,
          mem_type: 'decision',
          title: '项目约定',
          content: 'UNIFIED-PROJECT-CONTENT',
          source: 'extract',
          source_path: 'src/a.ts',
          version: 2,
          superseded_by: null,
          pending_review: false,
          stale_reason: '',
          status: 'active',
          deleted_at: null,
          created_at: '2026-12-20T00:00:00Z',
          updated_at: '2026-12-20T00:00:00Z',
        },
      ],
      learnings_files: [
        {
          workspace_id: 20,
          workspace_name: '任务工作区',
          workspace_path: '/tmp/ws',
          project_id: 3,
          path: '/tmp/ws/.learnings.generated.md',
          exists: true,
          content: '# Project Memory\nLEARNINGS-CONTENT',
          size: 40,
          updated_at: '2026-12-20T00:00:00Z',
        },
      ],
      runs: [
        {
          run_id: 11,
          status: 'running',
          trigger_type: 'bot',
          trigger_ref: 'task:9',
          task_id: 9,
          task_title: '层级任务',
          task_status: 'running',
          project_id: 3,
          project_name: '项目 A',
          workspace_id: 20,
          workspace_name: '任务工作区',
          input_summary: '输入摘要',
          output_summary: '',
          error: '',
          cost_usd: 0.5,
          input_tokens: 10,
          output_tokens: 5,
          created_at: '2026-12-20T00:00:00Z',
          updated_at: '2026-12-20T00:00:00Z',
          memory_ids: [51],
          memories: [makeMemory({ id: 51, scope: 'run', scope_id: 11, content: 'RUN-SCOPE-MEMORY' })],
          todos: [{ content: '步骤 A', status: 'in_progress' }],
          steps: [{ agent_task_id: 't1', subject: '子步骤', description: '', status: 'completed' }],
        },
      ],
      sessions: [
        {
          workspace_id: 20,
          workspace_name: '任务工作区',
          workspace_path: '/tmp/ws',
          is_main: false,
          project_id: 3,
          cli_type: 'niuniu',
          session_id: 'sess-1',
          session_status: 'idle',
          state_dir: '/home/.niuniu-agent/projects/tmp-ws',
          session_state: {
            path: '/home/.niuniu-agent/projects/tmp-ws/session-state.json',
            exists: true,
            updated_at: '2026-12-20T00:00:00Z',
            goal: 'COMPACT-GOAL',
            key_decisions: ['决定一'],
            open_items: ['待办一'],
            compactions: 2,
          },
          db_snapshots: [
            {
              session_id: 'sess-1',
              last_user_msg: 'DB-LAST-USER-MSG',
              last_context_tokens: 1234,
              snapshot_at: '2026-12-20T00:00:00Z',
            },
          ],
          history: [
            { file: '100-0000.json', at: 1700000000, role: 'user', text: 'HISTORY-TEXT', updated_at: '2026-12-20T00:00:00Z' },
          ],
          history_total: 1,
          snapshots: [
            { id: 's1', saved_at: '2026-12-20T00:00:00Z', updated_at: '2026-12-20T00:00:00Z', message_count: 3, preview: 'SNAPSHOT-PREVIEW', path: '/tmp/s1.json' },
          ],
          snapshots_total: 1,
          messages: [
            { id: 'm1', role: 'user', event_type: 'text', content: 'SESSION-MESSAGE-CONTENT', created_at: '2026-12-20T00:00:00Z' },
          ],
          messages_total: 1,
          impression: { path: '/tmp/impression.md', exists: true, content: 'IMPRESSION-CONTENT', updated_at: '2026-12-20T00:00:00Z' },
          todos: [{ content: 'SESSION-TODO', status: 'pending' }],
        },
      ],
      agent_native: {
        user_layer: {
          dir: '/home/.niuniu-agent/memory',
          exists: true,
          entries: [
            {
              id: 'user-pref',
              title: '用户偏好',
              type: 'user',
              content: 'USER-NATIVE-CONTENT',
              lifecycle: 'open',
              status: 'active',
              layer: 'user',
              path: '/home/.niuniu-agent/memory/user-pref.md',
              source: 'memory_save',
            },
          ],
        },
        project_layers: [
          {
            workspace_id: 20,
            workspace_name: '任务工作区',
            workspace_path: '/tmp/ws',
            dir: '/tmp/ws/.niuniu-agent/memory',
            exists: true,
            entries: [
              {
                id: 'rule',
                title: 'Native Rule',
                type: 'gotcha',
                content: 'PROJECT-NATIVE-CONTENT',
                lifecycle: 'open',
                status: 'active',
                layer: 'project',
                path: '/tmp/ws/.niuniu-agent/memory/rule.md',
                source: 'memory_save',
              },
            ],
            impression: { path: '/tmp/impression.md', exists: true, content: 'IMPRESSION-CONTENT', updated_at: '2026-12-20T00:00:00Z' },
            todos: [],
          },
        ],
      },
      other_engines: [
        {
          engine: 'claude',
          workspace_id: 20,
          workspace_name: '任务工作区',
          workspace_path: '/tmp/ws',
          path: '/home/.claude/projects/-tmp-ws/memory',
          dirs: ['/home/.claude/projects/-tmp-ws/memory'],
          exists: true,
          entries: [
            {
              name: 'claude-topic',
              title: 'Claude Topic',
              description: 'OTHER-ENGINE-DESC',
              content: 'CLAUDE-BODY',
              path: '/home/.claude/projects/-tmp-ws/memory/claude-topic.md',
            },
          ],
        },
      ],
    });

    await renderMemoryPanel();

    // Project layer
    fireEvent.mouseDown(screen.getByTestId('memory-tab-project'));
    await waitFor(() => expect(screen.getByText('UNIFIED-PROJECT-CONTENT')).toBeInTheDocument());
    expect(screen.getByText('项目约定')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '查看内容' }));
    expect(screen.getByText(/LEARNINGS-CONTENT/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '版本历史' }));
    await waitFor(() => expect(screen.getByRole('button', { name: '回滚到此版本' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: '回滚到此版本' }));
    await waitFor(() => expect(state.rollbackProject).toHaveBeenCalledWith({ id: 31, version: 1 }));

    // Run layer
    fireEvent.mouseDown(screen.getByTestId('memory-tab-run'));
    await waitFor(() => expect(screen.getByText(/层级任务/)).toBeInTheDocument());
    expect(screen.getAllByText(/输入摘要/).length).toBeGreaterThan(0);
    expect(screen.getByText('RUN-SCOPE-MEMORY')).toBeInTheDocument();
    expect(screen.getByText('步骤 A')).toBeInTheDocument();
    expect(screen.getByText('子步骤')).toBeInTheDocument();

    // Session layer + reset
    fireEvent.mouseDown(screen.getByTestId('memory-tab-session'));
    await waitFor(() => expect(screen.getByText('COMPACT-GOAL')).toBeInTheDocument());
    expect(screen.getByText('DB-LAST-USER-MSG')).toBeInTheDocument();
    expect(screen.getByText('HISTORY-TEXT')).toBeInTheDocument();
    expect(screen.getByText('SNAPSHOT-PREVIEW')).toBeInTheDocument();
    expect(screen.getByText('SESSION-MESSAGE-CONTENT')).toBeInTheDocument();
    expect(screen.getByText('SESSION-TODO')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '清理 Session 记忆' }));
    await waitFor(() => expect(screen.getByText('确认清理 Session 记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: '确认清理' }));
    await waitFor(() =>
      expect(state.resetLayer).toHaveBeenCalledWith({
        layer: 'session',
        target: 'all',
        workspace_id: 20,
        confirm: true,
      }),
    );

    // Agent native layer + reset
    fireEvent.mouseDown(screen.getByTestId('memory-tab-agent_native'));
    await waitFor(() => expect(screen.getByText('USER-NATIVE-CONTENT')).toBeInTheDocument());
    expect(screen.getByText('PROJECT-NATIVE-CONTENT')).toBeInTheDocument();
    expect(screen.getByText('IMPRESSION-CONTENT')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '清理项目层' }));
    await waitFor(() => expect(screen.getByText('确认清理 Agent 原生记忆？')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: '确认清理' }));
    await waitFor(() =>
      expect(state.resetLayer).toHaveBeenCalledWith({
        layer: 'agent_native',
        target: 'project',
        workspace_id: 20,
        confirm: true,
      }),
    );

    // Other engine layer (read-only, not included in context)
    fireEvent.mouseDown(screen.getByTestId('memory-tab-other_engine'));
    await waitFor(() => expect(screen.getByText('Claude Topic')).toBeInTheDocument());
    expect(screen.getByText('OTHER-ENGINE-DESC')).toBeInTheDocument();
    expect(screen.getByText(/未纳入 Niuniu 上下文/)).toBeInTheDocument();
  });
});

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
