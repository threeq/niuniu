import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { BotMemory, BotMemoryListParams, BotMemoryVersion } from '@/types/bot';

const state = vi.hoisted(() => ({
  memories: [] as BotMemory[],
  versions: [] as BotMemoryVersion[],
  listParams: [] as Array<BotMemoryListParams | undefined>,
  refetchMemories: vi.fn(),
  refetchVersions: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  restore: vi.fn(),
  upkeep: vi.fn(),
  undo: vi.fn(),
  diffVersion: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotMemories: (_botId: unknown, params?: BotMemoryListParams) => {
    state.listParams.push(params);
    return {
      data: state.memories,
      isLoading: false,
      isFetching: false,
      refetch: state.refetchMemories,
    };
  },
  useBotMemoryVersions: () => ({ data: state.versions, refetch: state.refetchVersions }),
  useBotProjects: () => ({ data: [{ project_id: 3, project_name: '项目 A' }] }),
  useBotRuns: () => ({ data: [{ id: 11, input_summary: '运行一', trigger_type: 'manual' }] }),
  useCreateBotMemory: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotMemory: () => ({ mutateAsync: state.update, isPending: false }),
  useDeleteBotMemory: () => ({ mutateAsync: state.remove, isPending: false }),
  useRestoreBotMemory: () => ({ mutateAsync: state.restore, isPending: false }),
  useRunBotMemoryUpkeep: () => ({ mutateAsync: state.upkeep, isPending: false }),
  useUndoBotMemoryVersion: () => ({ mutateAsync: state.undo, isPending: false }),
}));

vi.mock('@/lib/bot-api', () => ({
  botMemoryApi: { diffVersion: state.diffVersion },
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
    state.memories = [];
    state.versions = [];
    state.listParams = [];
    state.create.mockReset().mockResolvedValue({ memory: makeMemory({}), deduplicated: false });
    state.update.mockReset().mockResolvedValue(makeMemory({ version: 2 }));
    state.refetchMemories.mockReset().mockResolvedValue(undefined);
    state.refetchVersions.mockReset().mockResolvedValue(undefined);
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

  it('shows scope, source, confidence and status, and searches with q', async () => {
    state.memories = [
      makeMemory({ id: 1, content: '偏好简洁回答', confidence: 0.9, source_type: 'user_correction', source_ref: 'msg:1' }),
      makeMemory({ id: 2, content: '已删除事实', deleted_at: '2026-12-21T00:00:00Z' }),
      makeMemory({ id: 3, content: '核心身份', kind: 'core' }),
    ];
    await renderMemoryPanel();

    expect(screen.getByText('偏好简洁回答')).toBeInTheDocument();
    expect(screen.getByText('置信度 90%')).toBeInTheDocument();
    expect(screen.getByText(/来源: user_correction/)).toBeInTheDocument();
    expect(screen.getByText('msg:1')).toBeInTheDocument();
    expect(screen.getByText('已删除')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('搜索记忆'), { target: { value: '简洁' } });
    await waitFor(() => {
      const last = state.listParams[state.listParams.length - 1];
      expect(last?.q).toBe('简洁');
    });

    fireEvent.click(screen.getByRole('checkbox'));
    await waitFor(() => {
      const last = state.listParams[state.listParams.length - 1];
      expect(last?.include_deleted).toBe(true);
      expect(last?.include_inactive).toBe(true);
      expect(last?.include_superseded).toBe(true);
    });

    // Core memories cannot be deleted.
    const protectedButton = screen.getByRole('button', { name: '核心记忆受保护' });
    expect(protectedButton).toBeDisabled();
  });

  it('confirms user-scope deletion and restores deleted memories', async () => {
    state.memories = [
      makeMemory({ id: 4, scope: 'user', content: '用户偏好' }),
      makeMemory({ id: 5, content: '已删除条目', deleted_at: '2026-12-21T00:00:00Z' }),
    ];
    await renderMemoryPanel();

    fireEvent.click(screen.getAllByRole('button', { name: '删除记忆' })[0]);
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

  it('edits an active memory and refreshes the list on demand', async () => {
    state.memories = [
      makeMemory({ id: 8, content: '旧内容', kind: 'note', source_type: 'claude_auto_memory' }),
    ];
    await renderMemoryPanel();

    fireEvent.click(screen.getByRole('button', { name: '编辑记忆' }));
    fireEvent.change(screen.getByLabelText('编辑记忆内容'), { target: { value: '修正后的内容' } });
    fireEvent.change(screen.getByLabelText('编辑记忆类型'), { target: { value: 'preference' } });
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(state.update).toHaveBeenCalledWith({
        memoryId: 8,
        input: { content: '修正后的内容', kind: 'preference' },
      }),
    );

    fireEvent.click(screen.getByRole('button', { name: '刷新记忆' }));
    await waitFor(() => expect(state.refetchMemories).toHaveBeenCalled());
    expect(state.refetchVersions).toHaveBeenCalled();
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
