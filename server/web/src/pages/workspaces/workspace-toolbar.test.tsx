import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { WorkspaceToolbar } from './workspace-toolbar';
import type { Workspace } from '@/types/api';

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
  name: 'demo',
  issue_id: 0,
  is_archived: 0,
  worktrees: [],
} as unknown as Workspace;

function renderToolbar() {
  render(<WorkspaceToolbar workspace={WORKSPACE} onOpenSearch={() => {}} />);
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
