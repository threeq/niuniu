import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { WorkspaceToolbar } from './workspace-toolbar';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, ...rest }: React.AnchorHTMLAttributes<HTMLAnchorElement>) => (
    <a {...rest}>{children}</a>
  ),
  useNavigate: () => vi.fn(),
}));
import type { Session } from '@/types/api';

const diffState = vi.hoisted(() => ({ totalFiles: 0 }));

vi.mock('@/lib/hooks/use-workspace-diff', () => ({
  useWorkspaceDiff: () => ({
    repos: [],
    totalFiles: diffState.totalFiles,
    totalAdditions: 0,
    totalDeletions: 0,
    totalAhead: 0,
    baseBranches: [],
    isLoading: false,
  }),
}));

vi.mock('@/lib/hooks/use-memory', () => ({
  useExtractMemory: () => ({ mutate: vi.fn(), isPending: false }),
  useExtractStatus: () => ({ isSuccess: false }),
}));

vi.mock('./panels/workspace-data-drawer', () => ({
  WorkspaceDataButton: () => null,
}));

const WORKSPACE = {
  id: '42',
  session_id: 42,
  name: 'demo',
  title: 'demo',
  kind: 'agent',
  status: 'queued',
  is_archived: 0,
  worktrees: [],
} as unknown as Session;

function renderToolbar() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <WorkspaceToolbar session={WORKSPACE} onOpenSearch={() => {}} />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  diffState.totalFiles = 0;
});

describe('WorkspaceToolbar changes indicator', () => {
  it('puts a red dot on the changes toggle when the worktree has changes', () => {
    diffState.totalFiles = 3;
    renderToolbar();

    const changesButton = screen.getByRole('button', { name: '变更' });
    expect(within(changesButton).getByTestId('changes-indicator')).toBeInTheDocument();
  });

  it('leaves the changes toggle unmarked when there is nothing to review', () => {
    diffState.totalFiles = 0;
    renderToolbar();

    expect(screen.queryByTestId('changes-indicator')).not.toBeInTheDocument();
  });

  it('offers the unified schedules panel toggle', () => {
    renderToolbar();

    const button = screen.getByRole('button', { name: '定时任务' });
    expect(button).toBeInTheDocument();
    fireEvent.click(button);
  });
});
