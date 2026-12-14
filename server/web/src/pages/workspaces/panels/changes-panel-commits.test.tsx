import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server-node';
import { ChangesPanel } from './changes-panel';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

// The files view links out to the repository; these tests mount no router, so
// stub Link as a plain anchor (same approach as workspace-sidebar.test.tsx).
vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    className,
    title,
  }: {
    children?: React.ReactNode;
    to?: string;
    className?: string;
    title?: string;
  }) => (
    <a href={to} className={className} title={title}>
      {children}
    </a>
  ),
}));

const HASH = 'a'.repeat(40);

// The repo display name and its worktree directory deliberately differ: the
// commit endpoints address worktrees by directory name (the basename of
// worktree_path), not by repository name.
const REPO = {
  name: 'acme',
  repository_id: 7,
  worktree_path: 'E:/wt/acme-main',
  base_branch: 'main',
  current_branch: 'ws/main',
  files: [],
};

const COMMIT = {
  hash: HASH,
  author: 'Tester',
  date: '2026-12-12 10:00:00 +0800',
  message: 'feat: commit history view',
};

const COMMIT_DETAIL = {
  hash: HASH,
  short_hash: 'aaaaaaa',
  author: 'Tester',
  author_email: 'tester@example.com',
  date: COMMIT.date,
  message: 'feat: commit history view\n\nLonger body line',
  files_changed: [],
};

const COMMIT_DIFF = [
  {
    path: 'src/app.ts',
    status: 'modified',
    additions: 2,
    deletions: 1,
    hunks: [
      {
        old_start: 1,
        old_count: 1,
        new_start: 1,
        new_count: 2,
        lines: [
          { type: 'delete', content: 'old line', old_line: 1 },
          { type: 'add', content: 'new line', new_line: 1 },
          { type: 'add', content: 'another line', new_line: 2 },
        ],
      },
    ],
  },
];

function renderPanel() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ChangesPanel workspaceId="42" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  useWorkspacePanelStore.setState({ contentViewer: {}, changesFileSearch: {} });
  server.use(
    http.get('*/api/workspaces/42/diff', () => HttpResponse.json([REPO])),
    http.get('*/api/workspaces/42', () =>
      HttpResponse.json({ id: '42', name: 'ws', worktrees: [] }),
    ),
    http.get('*/api/workspaces/42/comments', () => HttpResponse.json([])),
    http.get('*/api/workspaces/42/checkpoints', () =>
      HttpResponse.json({ workspace_id: 42, checkpoints: [] }),
    ),
    http.get('*/api/workspaces/42/worktrees/acme-main/commits', () =>
      HttpResponse.json([COMMIT]),
    ),
    http.get(`*/api/workspaces/42/worktrees/acme-main/commits/${HASH}`, () =>
      HttpResponse.json(COMMIT_DETAIL),
    ),
    http.get(`*/api/workspaces/42/worktrees/acme-main/commits/${HASH}/diff`, () =>
      HttpResponse.json(COMMIT_DIFF),
    ),
  );
});

describe('ChangesPanel files view repo header', () => {
  it('uses one box icon as the repo open/close toggle', async () => {
    server.use(
      http.get('*/api/workspaces/42/diff', () =>
        HttpResponse.json([
          {
            ...REPO,
            files: [
              {
                path: 'src/a.ts',
                status: 'modified',
                additions: 1,
                deletions: 0,
                hunks: [],
              },
            ],
          },
        ]),
      ),
    );
    renderPanel();

    const repoTitle = await screen.findByText('acme');
    const header = repoTitle.closest('button');
    expect(header).not.toBeNull();
    // Expanded: an open box is the only state icon — no chevron.
    expect(header!.querySelector('.lucide-package-open')).not.toBeNull();
    expect(header!.querySelector('.lucide-chevron-right')).toBeNull();
    expect(screen.getByText('a.ts')).toBeInTheDocument();

    fireEvent.click(header!);

    // Collapsed: the box closes and the file list hides.
    expect(header!.querySelector('.lucide-package')).not.toBeNull();
    expect(header!.querySelector('.lucide-package-open')).toBeNull();
    expect(screen.queryByText('a.ts')).not.toBeInTheDocument();
  });
});

describe('ChangesPanel commit history view', () => {
  it('lists commits, expands a commit, and opens a changed file', async () => {
    renderPanel();

    fireEvent.click(await screen.findByRole('tab', { name: '提交' }));

    // Commit subject is the row label; the full hash lives in the title.
    const subject = await screen.findByText('feat: commit history view');
    fireEvent.click(subject);

    // Expanding loads the full message and the per-file diff.
    expect(await screen.findByText(/Longer body line/)).toBeInTheDocument();
    const file = await screen.findByText('src/app.ts');
    expect(await screen.findByText('+2')).toBeInTheDocument();

    fireEvent.click(file);

    await waitFor(() =>
      expect(useWorkspacePanelStore.getState().contentViewer['42']).toEqual({
        kind: 'commit-diff',
        repo: 'acme',
        worktree: 'acme-main',
        commit: HASH,
        shortHash: 'aaaaaaa',
        path: 'src/app.ts',
      }),
    );
  });

  it('shows an empty note when a repo has no commits ahead of base', async () => {
    server.use(
      http.get('*/api/workspaces/42/worktrees/acme-main/commits', () => HttpResponse.json([])),
    );
    renderPanel();

    fireEvent.click(await screen.findByRole('tab', { name: '提交' }));

    expect(await screen.findByText('没有领先基线的提交')).toBeInTheDocument();
  });

  it('hides the checkpoints tab when the workspace has no checkpoints', async () => {
    renderPanel();

    // The files view is up; an always-empty checkpoints view must not take a
    // slot in the tab strip.
    expect(await screen.findByRole('tab', { name: '文件 (0)' })).toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: '检查点' })).not.toBeInTheDocument();
  });

  it('shows the changed-file total on the files tab title', async () => {
    server.use(
      http.get('*/api/workspaces/42/diff', () =>
        HttpResponse.json([
          {
            ...REPO,
            files: [
              {
                path: 'src/a.ts',
                status: 'modified',
                additions: 1,
                deletions: 0,
                hunks: [],
              },
              {
                path: 'src/b.ts',
                status: 'added',
                additions: 2,
                deletions: 0,
                hunks: [],
              },
            ],
          },
        ]),
      ),
    );
    renderPanel();

    expect(await screen.findByRole('tab', { name: '文件 (2)' })).toBeInTheDocument();
  });

  it('shows the checkpoint timeline in its own tab when checkpoints exist', async () => {
    server.use(
      http.get('*/api/workspaces/42/checkpoints', () =>
        HttpResponse.json({
          workspace_id: 42,
          checkpoints: [
            {
              step: 1,
              kind: 'manual',
              gate_status: 'pass',
              label: 'snapshot one',
              created_at: '2026-12-12T10:00:00Z',
              repos: [],
            },
          ],
        }),
      ),
    );
    renderPanel();

    fireEvent.click(await screen.findByRole('tab', { name: '检查点' }));

    expect(await screen.findByText('snapshot one')).toBeInTheDocument();
  });
});
