import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ProjectSettingsTab } from './settings-tab';
import * as apiModule from '@/lib/api';

vi.mock('@/lib/use-is-project-admin', () => ({ useIsProjectAdmin: () => true }));
vi.mock('@/lib/hooks/use-cli-availability', () => ({
  useAvailableCliTypes: () => ['claude'],
}));

vi.mock('./cleanup-policy-card', () => ({
  ProjectCleanupPolicyCard: () => <div data-testid="cleanup-card" />,
}));
vi.mock('@/components/projects/ProjectDataSourcesPanel', () => ({
  ProjectDataSourcesPanel: () => <div data-testid="data-sources-panel" />,
}));
vi.mock('@/components/projects/ProjectKnowledgeBasesPanel', () => ({
  ProjectKnowledgeBasesPanel: () => <div data-testid="knowledge-bases-panel" />,
}));
vi.mock('@/components/dialogs/delete-project-dialog', () => ({
  DeleteProjectDialog: () => null,
}));

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const project = {
  id: 7,
  name: 'Demo',
  description: 'desc',
  status: 'active',
  owner: { type: 'user', id: 1 },
  default_cli_type: 'claude',
};

function mockApi() {
  vi.spyOn(apiModule.api, 'get').mockResolvedValue(project as any);
  vi.spyOn(apiModule.api, 'listProjectRepositories').mockResolvedValue([] as any);
  vi.spyOn(apiModule.api, 'listRepositories').mockResolvedValue([] as any);
  vi.spyOn(apiModule.api, 'listEnvProviders').mockResolvedValue([] as any);
}

describe('ProjectSettingsTab', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    mockApi();
  });

  it('only exposes 资源与配置 sections and never renders removed board/task panels', async () => {
    render(withQuery(<ProjectSettingsTab projectId={7} />));

    expect(await screen.findByRole('heading', { name: '基本信息' })).toBeInTheDocument();

    const nav = within(screen.getByRole('navigation'))
      .getAllByRole('button')
      .map((b) => b.textContent);
    expect(nav).toEqual(['基本信息', '仓库', '资源', '会话清理', '危险操作']);
    for (const removed of ['标签', '看板', '任务来源', '自动完成', 'IM 机器人']) {
      expect(screen.queryByRole('button', { name: removed })).not.toBeInTheDocument();
    }
    for (const testId of ['data-sources-panel', 'knowledge-bases-panel', 'cleanup-card']) {
      expect(screen.queryByTestId(testId)).not.toBeInTheDocument();
    }
  });

  it('falls back to the basic section for removed deep-link sections like ?section=board', async () => {
    render(withQuery(<ProjectSettingsTab projectId={7} initialSection="board" />));

    expect(await screen.findByRole('heading', { name: '基本信息' })).toBeInTheDocument();
    expect(screen.getByText('项目名称')).toBeInTheDocument();
  });

  it('keeps repos, externalSources, cleanup and danger sections reachable', async () => {
    const user = userEvent.setup();
    render(withQuery(<ProjectSettingsTab projectId={7} />));
    await screen.findByRole('heading', { name: '基本信息' });

    await user.click(screen.getByRole('button', { name: '资源' }));
    expect(await screen.findByTestId('data-sources-panel')).toBeInTheDocument();
    expect(screen.getByTestId('knowledge-bases-panel')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '会话清理' }));
    expect(await screen.findByTestId('cleanup-card')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '危险操作' }));
    expect(await screen.findByRole('button', { name: '删除项目' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '仓库' }));
    expect(await screen.findByText('关联仓库')).toBeInTheDocument();
  });
});
