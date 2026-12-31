import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server-node';
import { FileTreePanel } from './file-tree-panel';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

// The manifest fetch goes through fetch(); give it an absolute URL so MSW can
// intercept it under jsdom.
vi.mock('@/lib/workspace-file-url', () => ({
  getFileContentUrl: (id: string, path: string, mode?: string) =>
    `http://localhost/api/sessions/${id}/file-content?path=${encodeURIComponent(path)}&mode=${mode}`,
}));

const TREE = {
  path: '',
  items: [
    { name: 'src', path: 'src', type: 'dir', size: 0 },
    { name: 'README.md', path: 'README.md', type: 'file', size: 10 },
  ],
};

const SEARCH_HIT = {
  path: '.worktrees/niuniu-main/src/app.ts',
  name: 'app.ts',
  repo: 'niuniu-main',
  isDir: false,
};

function renderPanel(workspaceId = '42') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <FileTreePanel workspaceId={workspaceId} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  useWorkspacePanelStore.setState({ contentViewer: {} });
});

describe('FileTreePanel toolbar', () => {
  it('searches workspace files and opens a hit in the viewer', async () => {
    server.use(
      http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/sessions/42/files', () =>
        HttpResponse.json({ files: [SEARCH_HIT] }),
      ),
    );
    renderPanel();
    expect(await screen.findByText('README.md')).toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText('搜索文件…'), {
      target: { value: 'app' },
    });

    fireEvent.click(await screen.findByText('app.ts'));
    await waitFor(() =>
      expect(useWorkspacePanelStore.getState().contentViewer['42']).toMatchObject({
        kind: 'file',
        path: SEARCH_HIT.path,
      }),
    );
  });

  it('shows a no-match note when the search returns nothing', async () => {
    server.use(
      http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/sessions/42/files', () => HttpResponse.json({ files: [] })),
    );
    renderPanel();
    await screen.findByText('README.md');

    fireEvent.change(screen.getByPlaceholderText('搜索文件…'), {
      target: { value: 'missing' },
    });

    expect(await screen.findByText('没有匹配的文件')).toBeInTheDocument();
  });

  it('refreshes the tree when the refresh button is clicked', async () => {
    let treeCalls = 0;
    server.use(
      http.get('*/sessions/42/tree/main', () => {
        treeCalls += 1;
        return HttpResponse.json(TREE);
      }),
    );
    renderPanel();
    await screen.findByText('README.md');
    expect(treeCalls).toBe(1);

    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(treeCalls).toBe(2));
  });
});

describe('FileTreePanel deliverables view', () => {
  it('switches between all files and deliverables and opens a deliverable in the content viewer', async () => {
    const user = userEvent.setup();
    server.use(
      http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/api/sessions/42/file-content', () =>
        HttpResponse.json({
          artifacts: [
            { path: 'out/quarterly.pdf', title: 'Quarterly Report' },
            { path: 'charts/revenue.png' },
          ],
        }),
      ),
    );
    useWorkspacePanelStore.setState({ contentViewer: {} });
    renderPanel();
    expect(await screen.findByText('README.md')).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: '交付物' }));
    expect(await screen.findByRole('button', { name: /Quarterly Report/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /revenue\.png/ })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Quarterly Report/ }));
    await waitFor(() =>
      expect(useWorkspacePanelStore.getState().contentViewer['42']).toEqual({
        kind: 'file',
        path: 'out/quarterly.pdf',
        title: 'Quarterly Report',
      }),
    );

    await user.click(screen.getByRole('tab', { name: '全部文件' }));
    expect(await screen.findByText('README.md')).toBeInTheDocument();
  });

  it('shows the deliverables empty state when the manifest declares none', async () => {
    const user = userEvent.setup();
    server.use(
      http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/api/sessions/42/file-content', () => HttpResponse.json({ artifacts: [] })),
    );
    renderPanel();
    await screen.findByText('README.md');

    await user.click(screen.getByRole('tab', { name: '交付物' }));
    expect(await screen.findByText('暂无可预览的产物')).toBeInTheDocument();
  });
});

describe('FileTreePanel video-project context entry', () => {
  const TREE_WITH_VIDEO = {
    path: '',
    items: [
      ...TREE.items,
      { name: 'video-project', path: 'video-project', type: 'dir', size: 0 },
    ],
  };

  it('offers an edit entry when the workspace has a video-project directory', async () => {
    server.use(http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE_WITH_VIDEO)));
    useWorkspacePanelStore.setState({ contentViewer: {} });
    renderPanel();

    const entry = await screen.findByRole('button', { name: '编辑视频项目' });
    fireEvent.click(entry);
    expect(useWorkspacePanelStore.getState().contentViewer['42']).toEqual({
      kind: 'video-project',
    });
  });

  it('omits the edit entry when there is no video-project directory', async () => {
    server.use(http.get('*/sessions/42/tree/main', () => HttpResponse.json(TREE)));
    renderPanel();
    await screen.findByText('README.md');
    expect(screen.queryByRole('button', { name: '编辑视频项目' })).not.toBeInTheDocument();
  });
});
