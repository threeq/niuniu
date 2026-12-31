import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { toast } from 'sonner';
import { NewProjectDialog } from './new-project-dialog';
import * as apiModule from '@/lib/api';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}));

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>();
  return { ...actual, apiFetch: vi.fn() };
});

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const existingRepos = [
  { id: 10, name: 'alpha', path: '/repos/alpha', default_branch: 'develop' },
] as any;

const createdRepo = { id: 20, name: 'beta', path: '/repos/beta', default_branch: 'main' } as any;

const mockScenes = [
  { id: 101, display_name: '数据分析', slug: 'data-analysis', description: '分析场景', source: 'builtin' },
  { id: 102, display_name: '写作舱', slug: 'writing-studio', description: '', source: 'builtin' },
] as any;

function mockApiFetch(options: {
  projectPost?: (body: any) => Promise<any>;
  bindPost?: (endpoint: string, body: any) => Promise<any>;
} = {}) {
  const mock = vi.mocked(apiModule.apiFetch);
  mock.mockReset();
  mock.mockImplementation(async (endpoint: string, init?: any) => {
    if (endpoint === '/projects') {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (options.projectPost) return options.projectPost(body) as any;
      return { id: 11, name: body.name } as any;
    }
    if (endpoint.startsWith('/projects/') && endpoint.endsWith('/repositories')) {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (options.bindPost) return options.bindPost(endpoint, body) as any;
      return {} as any;
    }
    throw new Error(`unexpected apiFetch ${endpoint}`);
  });
}

describe('NewProjectDialog repositories', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({
      accessToken: null,
      refreshToken: null,
      isAuthenticated: true,
      user: { id: 1, username: 'u', display_name: 'U', role: 'user' },
    });
    vi.spyOn(apiModule.api, 'get').mockResolvedValue([] as any);
    vi.spyOn(apiModule.sceneApi, 'list').mockResolvedValue(mockScenes);
    vi.spyOn(apiModule.api, 'listRepositories').mockResolvedValue(existingRepos);
    vi.spyOn(apiModule.api, 'createRepository').mockResolvedValue(createdRepo);
    mockApiFetch();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    useAuthStore.setState({ user: null, isAuthenticated: false });
    useOrgStore.setState({ myOrgs: [] });
  });

  async function fillName(user: ReturnType<typeof userEvent.setup>, name: string) {
    const nameInput = await screen.findByLabelText(/^项目名称/);
    await user.type(nameInput, name);
    await waitFor(() => expect(screen.getByRole('button', { name: '创建' })).toBeEnabled());
  }

  it('links an existing repository and creates + links a new repository in one submit', async () => {
    const onOpenChange = vi.fn();
    const onCreated = vi.fn();
    render(withQuery(<NewProjectDialog open={true} onOpenChange={onOpenChange} onCreated={onCreated} />));
    const user = userEvent.setup();

    // Board/template selection is gone — only base project info is exposed.
    expect(screen.queryByLabelText(/项目模板/)).not.toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: /模板/ })).not.toBeInTheDocument();
    expect(screen.getByText('默认场景')).toBeInTheDocument();

    await fillName(user, '新项目');
    await user.click(await screen.findByRole('checkbox', { name: 'alpha' }));

    await user.click(screen.getByRole('button', { name: /新增仓库/ }));
    await user.type(screen.getByPlaceholderText('输入本地路径或远程 Git 地址'), '/repos/beta');
    await user.click(screen.getByRole('button', { name: '添加' }));

    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));

    const fetchMock = vi.mocked(apiModule.apiFetch);
    const projectCall = fetchMock.mock.calls.find(([endpoint]) => endpoint === '/projects');
    const projectBody = JSON.parse(String(projectCall![1]?.body));
    expect(projectBody).toMatchObject({
      name: '新项目',
      owner: { type: 'user', id: 1 },
    });
    expect(projectBody.blueprint_id).toBeUndefined();
    expect(projectBody.scene_ids).toBeUndefined();

    const bindBodies = fetchMock.mock.calls
      .filter(([endpoint]) => endpoint === '/projects/11/repositories')
      .map(([, init]) => JSON.parse(String(init?.body)));
    expect(bindBodies).toEqual([
      { repository_id: 10, default_branch: 'develop' },
      { repository_id: 20, default_branch: 'main' },
    ]);

    expect(apiModule.api.createRepository).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'beta',
        path: '/repos/beta',
        auto_init: true,
        owner: { type: 'user', id: 1 },
      })
    );
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('shows the duplicate-name error inline and does not create repositories', async () => {
    mockApiFetch({
      projectPost: async () => {
        throw new apiModule.ApiError(409, '项目名称已存在', {
          error: { code: 'PROJECT_NAME_TAKEN', message: '项目名称已存在' },
        });
      },
    });
    const onCreated = vi.fn();
    render(withQuery(<NewProjectDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = userEvent.setup();

    await fillName(user, '重复项目');
    await user.click(screen.getByRole('button', { name: '创建' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('重复项目');
    expect(alert).toHaveTextContent('已存在');
    expect(apiModule.api.createRepository).not.toHaveBeenCalled();
    expect(onCreated).not.toHaveBeenCalled();
  });

  it('keeps the project when a repository fails and warns with the failed repo name', async () => {
    mockApiFetch({
      bindPost: async (_endpoint, body) => {
        if (body.repository_id === 20) {
          throw new Error('GIT_IDENTITY_MISSING: git user.name not configured');
        }
        return {};
      },
    });
    const onCreated = vi.fn();
    render(withQuery(<NewProjectDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = userEvent.setup();

    await fillName(user, '项目新');
    await user.click(screen.getByRole('button', { name: /新增仓库/ }));
    await user.type(screen.getByPlaceholderText('输入本地路径或远程 Git 地址'), '/repos/beta');
    await user.click(screen.getByRole('button', { name: '添加' }));
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));
    expect(vi.mocked(toast.warning)).toHaveBeenCalledTimes(1);
    const message = vi.mocked(toast.warning).mock.calls[0][0] as string;
    expect(message).toContain('beta');
    expect(message).toContain('项目已创建');
  });

  it('clears existing repository picks when the owner changes but keeps staged new ones', async () => {
    useOrgStore.setState({
      myOrgs: [{ id: 2, name: 'Org X' } as any,],
    });
    vi.mocked(apiModule.api.listRepositories).mockImplementation(async (opts) => {
      if (opts?.owner?.type === 'org') {
        return [{ id: 30, name: 'org-repo', path: '/repos/org', default_branch: 'main' }] as any;
      }
      return existingRepos;
    });
    render(withQuery(<NewProjectDialog open={true} onOpenChange={() => {}} />));
    const user = userEvent.setup();

    await user.click(await screen.findByRole('checkbox', { name: 'alpha' }));
    await user.click(screen.getByRole('button', { name: /新增仓库/ }));
    await user.type(screen.getByPlaceholderText('输入本地路径或远程 Git 地址'), '/repos/beta');
    await user.click(screen.getByRole('button', { name: '添加' }));

    const ownerSelect = await screen.findByLabelText('所有者');
    await user.selectOptions(ownerSelect, 'org:2');

    await waitFor(() =>
      expect(apiModule.api.listRepositories).toHaveBeenCalledWith(
        expect.objectContaining({ owner: expect.objectContaining({ type: 'org', id: 2 }) })
      )
    );
    // Staged new repository survives the owner switch.
    expect(screen.getByText('beta')).toBeInTheDocument();

    await user.selectOptions(ownerSelect, 'user:1');
    const alphaCheckbox = await screen.findByRole('checkbox', { name: 'alpha' });
    await waitFor(() => expect(alphaCheckbox).not.toBeChecked());
  });

  it('sends the selected default scenes when creating a project', async () => {
    const onCreated = vi.fn();
    render(withQuery(<NewProjectDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = userEvent.setup();

    await fillName(user, '场景项目');
    await user.click(await screen.findByRole('checkbox', { name: '数据分析' }));
    await user.click(screen.getByRole('checkbox', { name: '写作舱' }));
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));
    const fetchMock = vi.mocked(apiModule.apiFetch);
    const projectCall = fetchMock.mock.calls.find(([endpoint]) => endpoint === '/projects');
    const projectBody = JSON.parse(String(projectCall![1]?.body));
    expect(projectBody.scene_ids).toEqual([101, 102]);
    expect(projectBody.blueprint_id).toBeUndefined();
  });

  it('still creates the project when scene loading fails', async () => {
    vi.mocked(apiModule.sceneApi.list).mockRejectedValue(new Error('scene list failed'));
    const onCreated = vi.fn();
    render(withQuery(<NewProjectDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = userEvent.setup();

    expect(await screen.findByRole('status')).toHaveTextContent('加载场景失败');
    await fillName(user, '降级项目');
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));
    const fetchMock = vi.mocked(apiModule.apiFetch);
    const projectCall = fetchMock.mock.calls.find(([endpoint]) => endpoint === '/projects');
    const projectBody = JSON.parse(String(projectCall![1]?.body));
    expect(projectBody.name).toBe('降级项目');
    expect(projectBody.scene_ids).toBeUndefined();
  });
});
