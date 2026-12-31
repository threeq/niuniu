import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import i18n from '@/i18n';
import { server } from '@/mocks/server-node';
import { fetchFileWithProgress, saveBlobToLocal } from '@/lib/download-file';

import { ContentViewerPanel } from './content-viewer-panel';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import type { GitDiffLine } from '@/lib/hooks/use-file-diff';

vi.mock('@/lib/download-file', () => ({
  fetchFileWithProgress: vi.fn(async () => new Blob(['file-bytes'])),
  saveBlobToLocal: vi.fn(),
}));

vi.mock('./video-product-panel', () => ({
  VideoProductPanel: () => <div data-testid="video-product-panel" />,
}));

// Files opened from the changes list carry a Diff/File toggle; rich-preview
// formats (markdown, images, pdf, …) must additionally offer the rendered
// Preview tab, while plain code files must not (it would duplicate File).

const label = (key: string) => i18n.t(`contentViewer.${key}`, { ns: 'sessions' });

const hunk = (lines: GitDiffLine[]) => ({
  old_start: 1,
  old_count: lines.filter((l) => l.type !== 'add').length,
  new_start: 1,
  new_count: lines.filter((l) => l.type !== 'delete').length,
  lines,
});

const diffResponse = (files: { path: string; hunks: ReturnType<typeof hunk>[] }[]) => [
  {
    name: 'acme',
    repository_id: 0, // unresolved group: the viewer renders the inline hunks, no repo-diff fetch
    worktree_path: 'E:/wt/acme',
    base_branch: 'main',
    current_branch: 'dev',
    files: files.map((f) => ({
      path: f.path,
      status: 'modified',
      additions: 1,
      deletions: 0,
      hunks: f.hunks,
    })),
  },
];

function mount(target: { repo: string; path: string }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ContentViewerPanel workspaceId="w1" target={{ kind: 'diff', ...target }} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  server.use(
    http.get('*/api/sessions/w1/diff', () =>
      HttpResponse.json(
        diffResponse([
          {
            path: 'docs/report.md',
            hunks: [hunk([{ type: 'add', content: '# Report body', new_line: 1 }])],
          },
          {
            path: 'main.go',
            hunks: [hunk([{ type: 'add', content: 'package main', new_line: 1 }])],
          },
        ]),
      ),
    ),
    http.get('*/api/sessions/w1', () =>
      HttpResponse.json({ id: 'w1', name: 'w', worktrees: [] }),
    ),
    http.get('*/api/sessions/w1/comments', () => HttpResponse.json([])),
    http.get('*/api/sessions/w1/file-content', ({ request }) => {
      const path = new URL(request.url).searchParams.get('path') ?? '';
      if (path.endsWith('report.md')) {
        return HttpResponse.text('# Preview Heading\n\nrendered body');
      }
      return HttpResponse.text('package main', { headers: { 'Content-Type': 'text/plain' } });
    }),
  );
});

describe('ContentViewerPanel header', () => {
  it('shows the full file path, not just the file name', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel
          workspaceId="w1"
          target={{ kind: 'file', path: '.worktrees/acme/.github/workflows/release.yml' }}
        />
      </QueryClientProvider>,
    );

    // A bare file name is ambiguous — different dirs hold same-named files —
    // so the header must render the full workspace-relative path.
    expect(
      screen.getByTitle('.worktrees/acme/.github/workflows/release.yml'),
    ).toBeInTheDocument();
    expect(screen.getByText('release.yml')).toBeInTheDocument();
    expect(screen.getByText('.worktrees/acme/.github/workflows/')).toBeInTheDocument();
  });
});

describe('CodeView preview tab (diff-opened files)', () => {
  it('offers Preview for a markdown file and renders it on click', async () => {
    const user = userEvent.setup();
    mount({ repo: 'acme', path: 'docs/report.md' });

    const previewTab = await screen.findByText(label('viewPreview'));
    expect(await screen.findByText(/Report body/)).toBeInTheDocument();

    await user.click(previewTab);
    expect(await screen.findByText('Preview Heading')).toBeInTheDocument();
    expect(screen.getByText('rendered body')).toBeInTheDocument();
    // The rendered side replaces the diff, it does not append to it.
    expect(screen.queryByText(/Report body/)).not.toBeInTheDocument();
  });

  it('offers no Preview tab for a plain code file', async () => {
    mount({ repo: 'acme', path: 'main.go' });

    expect(await screen.findByText(/package main/)).toBeInTheDocument();
    expect(screen.queryByText(label('viewPreview'))).not.toBeInTheDocument();
  });

  it('falls back to the diff view when Preview is active and the target switches to a code file', async () => {
    const user = userEvent.setup();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel workspaceId="w1" target={{ kind: 'diff', repo: 'acme', path: 'docs/report.md' }} />
      </QueryClientProvider>,
    );

    await user.click(await screen.findByText(label('viewPreview')));
    expect(await screen.findByText('Preview Heading')).toBeInTheDocument();

    // The panel isn't keyed by path: switching files keeps CodeView mounted with
    // its mode state, so a stale 'preview' on a code file must land on a
    // renderable mode instead of a blank pane.
    rerender(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel workspaceId="w1" target={{ kind: 'diff', repo: 'acme', path: 'main.go' }} />
      </QueryClientProvider>,
    );

    await waitFor(() => expect(screen.getByText(/package main/)).toBeInTheDocument());
    expect(screen.queryByText('Preview Heading')).not.toBeInTheDocument();
    // The tab strip itself is gone for the code file — the stale mode must not
    // keep highlighting a tab that no longer exists.
    expect(screen.queryByText(label('viewPreview'))).not.toBeInTheDocument();
  });
});

describe('commit diff view', () => {
  it('renders the file diff introduced by a commit', async () => {
    const hash = 'a'.repeat(40);
    server.use(
      http.get(`*/api/sessions/w1/worktrees/acme-main/commits/${hash}/diff`, () =>
        HttpResponse.json([
          {
            path: 'src/app.ts',
            status: 'modified',
            additions: 1,
            deletions: 1,
            hunks: [
              hunk([
                { type: 'delete', content: 'old line', old_line: 1 },
                { type: 'add', content: 'new line', new_line: 1 },
              ]),
            ],
          },
        ]),
      ),
    );

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel
          workspaceId="w1"
          target={{
            kind: 'commit-diff',
            repo: 'acme',
            worktree: 'acme-main',
            commit: hash,
            shortHash: 'aaaaaaa',
            path: 'src/app.ts',
          }}
        />
      </QueryClientProvider>,
    );

    expect(await screen.findByText(/new line/)).toBeInTheDocument();
    expect(screen.getByText('aaaaaaa')).toBeInTheDocument();
  });
});

describe('diff view download', () => {
  it('downloads the underlying working-tree file from the diff toolbar', async () => {
    const user = userEvent.setup();
    mount({ repo: 'acme', path: 'docs/report.md' });

    const btn = await screen.findByTitle(i18n.t('filePreview.download', { ns: 'sessions' }));
    await user.click(btn);

    await waitFor(() => expect(fetchFileWithProgress).toHaveBeenCalled());
    const url = vi.mocked(fetchFileWithProgress).mock.calls[0][0] as string;
    expect(url).toContain('/api/sessions/w1/file-content');
    expect(decodeURIComponent(url)).toContain('.worktrees/acme/docs/report.md');
    expect(url).toContain('mode=raw');
    expect(saveBlobToLocal).toHaveBeenCalled();
  });
});

describe('video files in the content viewer', () => {
  function mountFile(path: string) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel workspaceId="w1" target={{ kind: 'file', path }} />
      </QueryClientProvider>,
    );
  }

  it('previews an mp4 with the native video player and downloads it from the header', async () => {
    const user = userEvent.setup();
    useWorkspacePanelStore.setState({ contentViewer: {} });
    const { container } = mountFile('video-project/output/final.mp4');

    expect(container.querySelector('video')).not.toBeNull();

    const btn = await screen.findByTitle(i18n.t('filePreview.download', { ns: 'sessions' }));
    await user.click(btn);

    await waitFor(() => expect(fetchFileWithProgress).toHaveBeenCalled());
    const url = vi.mocked(fetchFileWithProgress).mock.calls[0][0] as string;
    expect(url).toContain('/api/sessions/w1/file-content');
    expect(decodeURIComponent(url)).toContain('video-project/output/final.mp4');
    expect(url).toContain('mode=raw');
    expect(saveBlobToLocal).toHaveBeenCalled();
  });

  it('previews the other supported video containers', () => {
    for (const ext of ['webm', 'mov', 'ogv']) {
      const { container, unmount } = mountFile(`video-project/output/clip.${ext}`);
      expect(container.querySelector('video')).not.toBeNull();
      unmount();
    }
  });

  it('offers the video-project editor from a video-project/ file', async () => {
    const user = userEvent.setup();
    useWorkspacePanelStore.setState({ contentViewer: {} });
    mountFile('video-project/storyboard.json');

    const entry = await screen.findByRole('button', { name: '编辑视频项目' });
    await user.click(entry);
    expect(useWorkspacePanelStore.getState().contentViewer['w1']).toEqual({
      kind: 'video-project',
    });
  });

  it('renders VideoProductPanel when the video-project target is opened', () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ContentViewerPanel workspaceId="w1" target={{ kind: 'video-project' }} />
      </QueryClientProvider>,
    );
    expect(screen.getByTestId('video-product-panel')).toBeInTheDocument();
  });
});
