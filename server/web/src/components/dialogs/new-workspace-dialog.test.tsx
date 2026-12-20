import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { NewWorkspaceDialog } from './new-workspace-dialog';
import * as apiModule from '@/lib/api';

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>();
  return { ...actual, apiFetch: vi.fn() };
});

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const projects = [
  { id: 7, name: 'Proj A' },
  { id: 8, name: 'Proj B' },
] as any;

const issues = [
  { id: 42, title: 'Fix login', project_id: 7, project_name: 'Proj A', lifecycle_status: 'todo' },
] as any;

const inheritRepos = {
  repos: [
    {
      repository: { id: 10, name: 'alpha', path: '/x', default_branch: 'main' },
      branches: ['main'],
      preferred_branch: 'main',
    },
  ],
} as any;

/**
 * New flow: a workspace is ALWAYS bound to an issue. The dialog asks for
 * project → issue; with no issue picked, the typed name becomes a new issue's
 * title. Repositories/scenes/owner are inherited from the project server-side
 * (the dialog offers neither a repo picker nor an owner picker).
 */
describe('NewWorkspaceDialog (issue-bound flow)', () => {
  beforeEach(() => {
    vi.spyOn(apiModule.api, 'get').mockImplementation((path: string) => {
      if (path === '/projects') return Promise.resolve(projects);
      return Promise.resolve([]);
    });
    vi.spyOn(apiModule.api, 'listAvailableIssuesForWorkspace').mockResolvedValue(issues);
    vi.spyOn(apiModule.api, 'getProjectWorkspaceDefaults').mockResolvedValue(inheritRepos);
    vi.spyOn(apiModule.api, 'createWorkspace').mockResolvedValue({ id: 'ws-new' } as any);
    vi.spyOn(apiModule.api, 'listRepositories').mockResolvedValue([]);
    vi.spyOn(apiModule.api, 'createRepository').mockResolvedValue({
      id: 20,
      name: 'beta',
      path: '/repos/beta',
      default_branch: 'main',
    } as any);
    const fetchMock = vi.mocked(apiModule.apiFetch);
    fetchMock.mockReset();
    fetchMock.mockImplementation(async (endpoint: string) => {
      if (endpoint === '/projects') return { id: 11, name: '项目新' } as any;
      if (endpoint === '/projects/11/repositories') return {} as any;
      throw new Error(`unexpected apiFetch ${endpoint}`);
    });
  });

  afterEach(() => vi.restoreAllMocks());

  async function pickProject(projectId: string) {
    const select = document.querySelector('#projectSelect') as HTMLSelectElement;
    await waitFor(() => expect(select.querySelector(`option[value="${projectId}"]`)).toBeInTheDocument());
    const user = userEvent.setup();
    await user.selectOptions(select, projectId);
    return user;
  }

  it('requires a project before creating', async () => {
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} />));
    const submit = await screen.findByRole('button', { name: '创建' });
    expect(submit).toBeDisabled();
  });

  it('offers DeepSeek Harness in the engine picker', async () => {
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} />));
    expect(await screen.findByText('DeepSeek Harness')).toBeInTheDocument();
  });

  it('preselects the project default engine (dsh) and creates with it', async () => {
    vi.mocked(apiModule.api.getProjectWorkspaceDefaults).mockResolvedValue({
      ...inheritRepos,
      default_cli_type: 'dsh',
    });

    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} />));
    await pickProject('7');

    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'DeepSeek Harness' })).toHaveAttribute(
        'aria-checked',
        'true'
      )
    );

    const user = userEvent.setup();
    await user.type(screen.getByPlaceholderText(/会话名称|Session name/i), 'dsh session');
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(apiModule.api.createWorkspace).toHaveBeenCalledTimes(1));
    const payload = vi.mocked(apiModule.api.createWorkspace).mock.calls[0][0] as any;
    expect(payload.cli_type).toBe('dsh');
  });

  it('creates with project_id + name when no issue is picked (name becomes the new issue title)', async () => {
    const onCreated = vi.fn();
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = await pickProject('7');

    // Inherited defaults are shown read-only.
    await waitFor(() => expect(screen.getByText(/alpha/)).toBeInTheDocument());

    await user.type(screen.getByPlaceholderText(/会话名称|Session name/i), '订单服务重构');
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(apiModule.api.createWorkspace).toHaveBeenCalledTimes(1));
    const payload = vi.mocked(apiModule.api.createWorkspace).mock.calls[0][0] as any;
    expect(payload.project_id).toBe(7);
    expect(payload.name).toBe('订单服务重构');
    // No issue picked → the server creates one; no issue_id in the payload.
    expect(payload.issue_id).toBeUndefined();
    // Owner is inferred from the project server-side — never sent.
    expect(payload.owner).toBeUndefined();
    // Repositories are inherited, never hand-picked here.
    expect(payload.repos).toEqual([]);
    // The caller opens the newly created workspace.
    await waitFor(() => expect(onCreated).toHaveBeenCalledWith('ws-new'));
  });

  it('creates bound to the picked issue, and fills the name from its title', async () => {
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} />));
    const user = await pickProject('7');

    // Open the issue picker and select #42.
    await user.click(screen.getByRole('button', { name: /选择问题|Select.*issue/i }));
    await user.click(await screen.findByText('Fix login'));

    const nameInput = screen.getByPlaceholderText(/会话名称|Session name/i) as HTMLInputElement;
    expect(nameInput.value).toBe('Fix login');

    await user.click(screen.getByRole('button', { name: '创建' }));
    await waitFor(() => expect(apiModule.api.createWorkspace).toHaveBeenCalledTimes(1));
    const payload = vi.mocked(apiModule.api.createWorkspace).mock.calls[0][0] as any;
    expect(payload.project_id).toBe(7);
    expect(payload.issue_id).toBe(42);
  });

  it('clears a picked issue when the project changes', async () => {
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} />));
    const user = await pickProject('7');

    await user.click(screen.getByRole('button', { name: /选择问题|Select.*issue/i }));
    await user.click(await screen.findByText('Fix login'));
    expect(screen.getByText(/#42 Fix login/)).toBeInTheDocument();

    const select = document.querySelector('#projectSelect') as HTMLSelectElement;
    await user.selectOptions(select, '8');
    // Issue belongs to project 7 — it must not survive a project switch.
    await waitFor(() => expect(screen.queryByText(/#42 Fix login/)).not.toBeInTheDocument());
  });

  it('can create a new project with repositories inline, then creates the workspace under it', async () => {
    vi.mocked(apiModule.api.listRepositories).mockResolvedValue([
      { id: 10, name: 'gamma', path: '/repos/gamma', default_branch: 'develop' },
    ] as any);
    const onCreated = vi.fn();
    render(withQuery(<NewWorkspaceDialog open={true} onOpenChange={() => {}} onCreated={onCreated} />));
    const user = userEvent.setup();

    const select = document.querySelector('#projectSelect') as HTMLSelectElement;
    const newProjectOption = await screen.findByRole('option', { name: '+ 新建项目' });
    await user.selectOptions(select, newProjectOption);

    await user.type(await screen.findByLabelText(/新项目名称/), '项目新');
    await user.click(await screen.findByRole('checkbox', { name: 'gamma' }));

    await user.click(screen.getByRole('button', { name: /新增仓库/ }));
    await user.type(screen.getByPlaceholderText('输入本地路径或远程 Git 地址'), '/repos/beta');
    await user.click(screen.getByRole('button', { name: '添加' }));

    await user.type(screen.getByPlaceholderText(/会话名称|Session name/i), '新会话');
    await user.click(screen.getByRole('button', { name: '创建' }));

    await waitFor(() => expect(apiModule.api.createWorkspace).toHaveBeenCalledTimes(1));

    const fetchMock = vi.mocked(apiModule.apiFetch);
    const projectCall = fetchMock.mock.calls.find(([endpoint]) => endpoint === '/projects');
    expect(projectCall).toBeTruthy();
    const projectBody = JSON.parse(String(projectCall![1]?.body));
    expect(projectBody.name).toBe('项目新');
    // No resolved caller id in tests → owner omitted so the server defaults it.
    expect(projectBody.owner).toBeUndefined();

    const bindCalls = fetchMock.mock.calls.filter(([endpoint]) => endpoint === '/projects/11/repositories');
    expect(bindCalls).toHaveLength(2);
    const bindBodies = bindCalls.map(([, init]) => JSON.parse(String(init?.body)));
    expect(bindBodies).toEqual([
      { repository_id: 10, default_branch: 'develop' },
      { repository_id: 20, default_branch: 'main' },
    ]);

    expect(apiModule.api.createRepository).toHaveBeenCalledWith(
      expect.objectContaining({ path: '/repos/beta', auto_init: true, name: 'beta' })
    );

    const payload = vi.mocked(apiModule.api.createWorkspace).mock.calls[0][0] as any;
    expect(payload.project_id).toBe(11);
    expect(payload.name).toBe('新会话');
    expect(payload.repos).toEqual([]);
    await waitFor(() => expect(onCreated).toHaveBeenCalledWith('ws-new'));
  });
});
