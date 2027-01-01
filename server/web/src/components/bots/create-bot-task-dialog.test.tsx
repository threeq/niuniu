import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { makeSession } from '@/test/session-fixture';
import type { Bot, TaskSceneSelection } from '@/types/bot';
import type { Scene, Session } from '@/types/api';

const spies = vi.hoisted(() => ({
  createTaskAsync: vi.fn(),
  previewMutate: vi.fn(),
  previewReset: vi.fn(),
  previewState: {
    isPending: false,
    isError: false,
    data: undefined as TaskSceneSelection | undefined,
  },
  scenesState: {
    data: [] as Scene[],
    isLoading: false,
    isError: false,
  },
  tasks: [] as Session[],
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useCreateBotTask: () => ({ mutateAsync: spies.createTaskAsync, isPending: false }),
  usePreviewBotTaskSceneSelection: () => ({
    mutate: spies.previewMutate,
    reset: spies.previewReset,
    isPending: spies.previewState.isPending,
    isError: spies.previewState.isError,
    data: spies.previewState.data,
  }),
  useAccessibleScenes: () => spies.scenesState,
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

function makeScene(overrides: Partial<Scene> & { id: number; display_name: string }): Scene {
  return {
    owner: { type: 'user', id: 1 },
    slug: `scene-${overrides.id}`,
    description: '',
    tags: [],
    source: 'user',
    source_slug: `scene-${overrides.id}`,
    definition: { mcp: [], plugins: [], skills: [], subagents: [] } as unknown as Scene['definition'],
    content_hash: '',
    enabled: true,
    created_at: '',
    updated_at: '',
    ...overrides,
  } as Scene;
}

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
    spies.previewState = { isPending: false, isError: false, data: undefined };
    spies.scenesState = { data: [], isLoading: false, isError: false };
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
    expect(spies.createTaskAsync.mock.calls[0][0].auto_scene_selection).toBe(true);
    expect(spies.createTaskAsync.mock.calls[0][0].scene_ids).toBeUndefined();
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

describe('CreateBotTaskDialog scene selection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    spies.tasks = [];
    spies.previewState = { isPending: false, isError: false, data: undefined };
    spies.scenesState = { data: [], isLoading: false, isError: false };
  });

  it('defaults to auto mode, previews the selection and shows names, sources and reasons', async () => {
    spies.previewState = {
      isPending: false,
      isError: false,
      data: {
        mode: 'auto',
        fallback_used: true,
        fallback_reason: 'provider_binding_none',
        items: [
          { scene_id: 1, name: '默认文档', source: 'default' },
          {
            scene_id: 2,
            name: '运营周报助手',
            source: 'rule',
            reason: '命中关键词：周报',
            confidence: 0.75,
          },
        ],
      },
    };
    spies.createTaskAsync.mockResolvedValue({ id: 60 });
    renderDialog();

    expect(screen.getByTestId('task-scene-mode-auto')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('task-scene-mode-manual')).toHaveAttribute('aria-pressed', 'false');

    const titleInput = screen.getByLabelText('任务标题');
    fireEvent.change(titleInput, { target: { value: '帮我写运营周报' } });
    fireEvent.change(screen.getByLabelText('任务说明'), {
      target: { value: '总结本周运营数据' },
    });

    await waitFor(
      () =>
        expect(spies.previewMutate).toHaveBeenCalledWith(
          expect.objectContaining({
            title: '帮我写运营周报',
            description: '总结本周运营数据',
            project_id: 3,
            task_type: 'agent',
            auto_scene_selection: true,
          }),
        ),
      { timeout: 1500 },
    );

    const defaultChip = screen.getByTestId('task-scene-preview-item-1');
    expect(defaultChip).toHaveTextContent('默认文档');
    expect(defaultChip).toHaveTextContent('项目默认');

    const autoChip = screen.getByTestId('task-scene-preview-item-2');
    expect(autoChip).toHaveTextContent('运营周报助手');
    expect(autoChip).toHaveTextContent('自动推荐');
    expect(autoChip).toHaveTextContent('75%');
    expect(autoChip.getAttribute('title')).toContain('命中关键词：周报');
    expect(autoChip.getAttribute('title')).toContain('置信度 75%');

    // Submitting in auto mode keeps auto selection on and does not force scene_ids.
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));
    await waitFor(() => expect(spies.createTaskAsync).toHaveBeenCalled());
    expect(spies.createTaskAsync.mock.calls[0][0].auto_scene_selection).toBe(true);
    expect(spies.createTaskAsync.mock.calls[0][0].scene_ids).toBeUndefined();
  });

  it('shows a quiet fallback when preview fails and still creates the task', async () => {
    spies.previewState = { isPending: false, isError: true, data: undefined };
    spies.createTaskAsync.mockResolvedValue({ id: 61 });
    renderDialog();

    expect(screen.getByTestId('task-scene-preview-fallback')).toHaveTextContent(
      '将使用项目默认场景',
    );

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '预览失败的任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({ title: '预览失败的任务', auto_scene_selection: true }),
      ),
    );
  });

  it('shows loading and empty preview states without blocking submission', async () => {
    spies.previewState = { isPending: true, isError: false, data: undefined };
    renderDialog();
    expect(screen.getByTestId('task-scene-preview-loading')).toHaveTextContent(
      '正在根据任务内容选择场景',
    );

    spies.previewState = { isPending: false, isError: false, data: { mode: 'auto', items: [] } };
    const { unmount } = renderDialog();
    expect(screen.getByTestId('task-scene-preview-empty')).toHaveTextContent(
      '将使用项目默认场景',
    );
    unmount();
  });

  it('supports manual scene selection with search and submits scene_ids with auto disabled', async () => {
    spies.scenesState = {
      isLoading: false,
      isError: false,
      data: [
        makeScene({ id: 11, display_name: '运营周报助手', description: '撰写周报', tags: ['report'] }),
        makeScene({ id: 12, display_name: '邮件助手', description: '处理往来邮件', tags: ['mail'] }),
        makeScene({ id: 13, display_name: '数据分析', description: '分析运营数据', tags: ['data'] }),
      ],
    };
    spies.createTaskAsync.mockResolvedValue({ id: 62 });
    renderDialog();

    fireEvent.click(screen.getByTestId('task-scene-mode-manual'));
    expect(screen.getByTestId('task-scene-mode-manual')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('task-scene-option-11')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('搜索场景名称、描述或标签'), {
      target: { value: '周报' },
    });
    expect(screen.getByTestId('task-scene-option-11')).toBeInTheDocument();
    expect(screen.queryByTestId('task-scene-option-12')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('task-scene-option-11'));
    fireEvent.change(screen.getByLabelText('搜索场景名称、描述或标签'), { target: { value: '' } });
    fireEvent.click(screen.getByTestId('task-scene-option-13'));

    expect(screen.getByTestId('task-scene-manual-hint')).toHaveTextContent('已选择 2 个场景');

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '写周报并分析数据' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          title: '写周报并分析数据',
          scene_ids: [11, 13],
          auto_scene_selection: false,
        }),
      ),
    );
  });

  it('keeps manual mode usable when the scene list fails to load', async () => {
    spies.scenesState = { data: [], isLoading: false, isError: true };
    spies.createTaskAsync.mockResolvedValue({ id: 63 });
    renderDialog();

    fireEvent.click(screen.getByTestId('task-scene-mode-manual'));
    expect(screen.getByTestId('task-scene-list-failed')).toHaveTextContent('仍可直接创建任务');

    fireEvent.change(screen.getByLabelText('任务标题'), { target: { value: '无场景列表任务' } });
    fireEvent.click(screen.getByRole('button', { name: '创建任务' }));

    await waitFor(() =>
      expect(spies.createTaskAsync).toHaveBeenCalledWith(
        expect.objectContaining({ title: '无场景列表任务', scene_ids: [], auto_scene_selection: false }),
      ),
    );
  });
});
