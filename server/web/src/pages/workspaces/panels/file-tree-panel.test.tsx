import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server-node';
import { FileTreePanel } from './file-tree-panel';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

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
      http.get('*/workspaces/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/workspaces/42/files', () =>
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
      http.get('*/workspaces/42/tree/main', () => HttpResponse.json(TREE)),
      http.get('*/workspaces/42/files', () => HttpResponse.json({ files: [] })),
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
      http.get('*/workspaces/42/tree/main', () => {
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
