import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server-node';
import { CheckpointTimeline } from './checkpoint-timeline';

// The shared confirm host is mounted at the app root; here the promise-based
// dialog is stubbed so the test controls the user's answer.
const confirmMock = vi.hoisted(() => vi.fn());
vi.mock('@/lib/confirm', () => ({
  confirm: (...args: unknown[]) => confirmMock(...args),
}));

type Step = {
  step: number;
  kind: string;
  gate_status: string;
  label: string;
  created_at: string;
  repos: unknown[];
};

const makeStep = (step: number, label: string): Step => ({
  step,
  kind: 'manual',
  gate_status: '',
  label,
  created_at: '2026-12-12T10:00:00Z',
  repos: [],
});

function renderTimeline() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <CheckpointTimeline workspaceId="42" />
    </QueryClientProvider>,
  );
}

let checkpoints: Step[] = [];
const deletedSteps: number[] = [];

beforeEach(() => {
  checkpoints = [makeStep(1, 'snapshot one'), makeStep(2, 'snapshot two')];
  deletedSteps.length = 0;
  confirmMock.mockReset();
  confirmMock.mockResolvedValue(true);
  server.use(
    http.get('*/api/workspaces/42/checkpoints', () =>
      HttpResponse.json({ workspace_id: 42, checkpoints }),
    ),
    http.delete('*/api/workspaces/42/checkpoints/:step', ({ params }) => {
      const step = Number(params.step);
      deletedSteps.push(step);
      checkpoints = checkpoints.filter((c) => c.step !== step);
      return HttpResponse.json({ workspace_id: 42, step, deleted: true });
    }),
  );
});

describe('CheckpointTimeline delete', () => {
  it('confirms, deletes the step, and refreshes the timeline', async () => {
    renderTimeline();

    expect(await screen.findByText('snapshot two')).toBeInTheDocument();
    // Latest step first, so the first delete button belongs to step 2.
    fireEvent.click(screen.getAllByRole('button', { name: '删除' })[0]);

    await waitFor(() => expect(deletedSteps).toEqual([2]));
    expect(confirmMock).toHaveBeenCalledWith(
      expect.objectContaining({
        description: expect.stringContaining('step 2'),
        destructive: true,
      }),
    );
    await waitFor(() => expect(screen.queryByText('snapshot two')).not.toBeInTheDocument());
    expect(screen.getByText('snapshot one')).toBeInTheDocument();
  });

  it('does not delete when the confirmation is dismissed', async () => {
    confirmMock.mockResolvedValue(false);
    renderTimeline();

    expect(await screen.findByText('snapshot two')).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole('button', { name: '删除' })[0]);

    await waitFor(() => expect(confirmMock).toHaveBeenCalled());
    expect(deletedSteps).toEqual([]);
    expect(screen.getByText('snapshot two')).toBeInTheDocument();
  });
});
