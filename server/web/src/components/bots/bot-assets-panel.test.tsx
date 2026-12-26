import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type {
  BotAsset,
  BotAssetVersion,
  BotAuditEvent,
} from '@/types/bot';

const state = vi.hoisted(() => ({
  assets: [] as BotAsset[],
  versions: [] as BotAssetVersion[],
  pending: [] as BotAssetVersion[],
  audit: [] as BotAuditEvent[],
  create: vi.fn(),
  update: vi.fn(),
  rollback: vi.fn(),
  approve: vi.fn(),
  reject: vi.fn(),
  promote: vi.fn(),
  diff: vi.fn(),
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBotAssets: () => ({ data: state.assets, isLoading: false }),
  useBotAssetVersions: () => ({ data: state.versions, isLoading: false }),
  useBotPendingAssetVersions: () => ({ data: state.pending }),
  useBotAuditEvents: () => ({ data: state.audit }),
  useCreateBotAsset: () => ({ mutateAsync: state.create, isPending: false }),
  useUpdateBotAsset: () => ({ mutateAsync: state.update, isPending: false }),
  useRollbackBotAsset: () => ({ mutateAsync: state.rollback, isPending: false }),
  useApproveBotAssetVersion: () => ({ mutateAsync: state.approve, isPending: false }),
  useRejectBotAssetVersion: () => ({ mutateAsync: state.reject, isPending: false }),
  usePromoteBotAutomationDraft: () => ({ mutateAsync: state.promote, isPending: false }),
}));

vi.mock('@/lib/bot-api', () => ({
  botAssetApi: { diff: state.diff },
}));

function makeAsset(overrides: Partial<BotAsset> = {}): BotAsset {
  return {
    id: 7,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    kind: 'soul_learned',
    key: 'default',
    name: 'default',
    description: '',
    content: '回答保持简洁',
    scope: 'bot',
    project_id: null,
    status: 'active',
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
    asset_id: 7,
    bot_id: 1,
    version: 1,
    content: '回答保持简洁',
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

function makeAudit(overrides: Partial<BotAuditEvent> = {}): BotAuditEvent {
  return {
    id: 1,
    bot_id: 1,
    owner_type: 'user',
    owner_id: 0,
    event_type: 'asset_update',
    actor: 'bot',
    source_type: 'bot_reflection',
    source_ref: 'run:9',
    asset_id: 7,
    asset_kind: 'soul_learned',
    asset_key: 'default',
    version: 2,
    outcome: 'allowed',
    reason: '',
    details: '{"content_bytes":32,"eval_status":"passed"}',
    created_at: '2026-12-20T00:00:00Z',
    ...overrides,
  };
}

async function renderAssetsPanel() {
  const { BotAssetsPanel } = await import('./bot-assets-panel');
  return render(
    <I18nextProvider i18n={i18n}>
      <BotAssetsPanel botId={1} />
    </I18nextProvider>,
  );
}

describe('BotAssetsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.assets = [makeAsset()];
    state.versions = [];
    state.pending = [];
    state.audit = [];
    state.rollback.mockReset().mockResolvedValue({});
    state.approve.mockReset().mockResolvedValue({});
    state.reject.mockReset().mockResolvedValue({});
    state.promote.mockReset().mockResolvedValue({
      automation: { id: 12, name: '周报自动化' },
      draft: makeAsset({ kind: 'automation_draft', key: 'weekly' }),
      created: true,
      draft_version: 1,
    });
    state.diff.mockReset().mockResolvedValue({
      asset_id: 7,
      from_version: 0,
      to_version: 1,
      from_content: '',
      to_content: '回答保持简洁',
      diff: '+ 回答保持简洁',
    });
  });

  it('shows version author/source/time, eval results and failed-rollback status', async () => {
    state.versions = [
      makeVersion({
        id: 2,
        version: 3,
        status: 'failed',
        eval_status: 'failed',
        eval_result: 'case 0: missing required text "必须"',
        summary: '新增风格规则',
        author: 'bot',
        source_type: 'bot_reflection',
        source_ref: 'run:9',
        created_at: '2026-12-21T00:00:00Z',
      }),
      makeVersion({ id: 1, version: 1, status: 'applied', eval_status: 'skipped' }),
    ];
    await renderAssetsPanel();
    fireEvent.click(screen.getByRole('button', { name: /SOUL-learned · default/ }));

    await waitFor(() => expect(screen.getByText('新增风格规则')).toBeInTheDocument());
    expect(screen.getAllByText('作者: bot').length).toBeGreaterThan(0);
    expect(screen.getAllByText('来源: bot_reflection').length).toBeGreaterThan(0);
    expect(screen.getByText('run:9')).toBeInTheDocument();
    expect(screen.getByText('评估未通过，已保留旧版本。')).toBeInTheDocument();
    expect(screen.getByText(/missing required text/)).toBeInTheDocument();
    expect(screen.getByText('评估失败')).toBeInTheDocument();

    // Only applied non-current versions can be rolled back.
    const rollbackButtons = screen.getAllByRole('button', { name: '回滚' });
    expect(rollbackButtons).toHaveLength(1);
    fireEvent.click(rollbackButtons[0]);
    await waitFor(() => expect(state.rollback).toHaveBeenCalledWith({ assetId: 7, version: 1 }));
  });

  it('loads and toggles diffs for a version', async () => {
    state.versions = [makeVersion({ id: 1, version: 1, summary: '初始版本' })];
    await renderAssetsPanel();
    fireEvent.click(screen.getByRole('button', { name: /SOUL-learned · default/ }));
    await waitFor(() => expect(screen.getByText('初始版本')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: '查看 Diff' }));
    await waitFor(() => expect(screen.getByText('+ 回答保持简洁')).toBeInTheDocument());
    expect(state.diff).toHaveBeenCalledWith(1, 7, 0, 1);
    fireEvent.click(screen.getByRole('button', { name: '收起 Diff' }));
    expect(screen.queryByText('+ 回答保持简洁')).not.toBeInTheDocument();
  });

  it('shows self-modification audit details and handles pending proposals', async () => {
    state.audit = [
      makeAudit({ id: 5, event_type: 'memory_restore', asset_kind: '', asset_key: '', version: 0, details: '{"memory_id":3}' }),
      makeAudit({ id: 6, event_type: 'asset_rollback', details: '{"target_version":1}' }),
    ];
    state.pending = [
      makeVersion({
        id: 9,
        version: 2,
        status: 'pending',
        summary: '来自网页的提案',
        source_type: 'external_web',
        source_ref: 'https://example.test',
        diff: '+ 外部内容',
      }),
    ];
    await renderAssetsPanel();

    expect(screen.getByText('恢复记忆')).toBeInTheDocument();
    expect(screen.getByText('回滚版本')).toBeInTheDocument();
    expect(screen.getByText(/"memory_id": 3/)).toBeInTheDocument();
    expect(screen.getByText(/"target_version": 1/)).toBeInTheDocument();

    expect(screen.getByText('来自网页的提案')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '批准' }));
    await waitFor(() => expect(state.approve).toHaveBeenCalledWith(9));
  });

  it('promotes an automation_draft asset into a formal automation', async () => {
    state.assets = [
      makeAsset({
        id: 11,
        kind: 'automation_draft',
        key: 'weekly',
        name: 'weekly',
        content: '{"name":"周报自动化","action_spec":{"type":"send_main_message","message":"周报"}}',
      }),
    ];
    await renderAssetsPanel();
    fireEvent.click(screen.getByRole('button', { name: /自动化草稿 · weekly/ }));
    fireEvent.click(screen.getByRole('button', { name: '转为正式自动化' }));
    await waitFor(() => expect(state.promote).toHaveBeenCalledWith(11));
  });
});
