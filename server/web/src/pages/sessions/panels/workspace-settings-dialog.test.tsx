import { describe, it, expect, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Session } from '@/types/api';
import { WorkspaceSettingsDialog } from './workspace-settings-dialog';

const apiSpies = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  listEnvProviders: vi.fn(),
  listRepositories: vi.fn(),
  getRepositoryBranches: vi.fn(),
  setSessionEnvProvider: vi.fn(),
  addSessionRepository: vi.fn(),
}));

const sessionsSpies = vi.hoisted(() => ({
  deleteSession: vi.fn(),
  forceDeleteSession: vi.fn(),
  refetch: vi.fn(),
  archiveSession: vi.fn(),
  isDeleting: false,
  isArchiving: false,
}));

vi.mock('@/lib/api', () => ({ api: apiSpies }));
vi.mock('@/lib/hooks/use-sessions', () => ({ useSessions: () => sessionsSpies }));
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }));
vi.mock('@/components/dialogs/delete-workspace-dialog', () => ({
  DeleteWorkspaceDialog: () => null,
}));
vi.mock('./schedule-manager', () => ({ ScheduleManager: () => null }));
vi.mock('@/components/models/workspace-model-usage', () => ({
  WorkspaceModelUsage: () => null,
}));
vi.mock('@/components/dialogs/autohost-settings-dialog', () => ({
  AutohostSettingsDialog: () => null,
}));
vi.mock('./workspace-kbs-manager', () => ({ WorkspaceKBsManager: () => null }));

const workspace = {
  id: 1,
  name: 'test session',
  path: '/tmp/session',
  agent_status: 'idle',
} as unknown as Session;

async function renderDialog() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <WorkspaceSettingsDialog workspace={workspace} open hideTrigger />
      </I18nextProvider>
    </QueryClientProvider>,
  );
}

describe('WorkspaceSettingsDialog env section', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiSpies.get.mockImplementation((path: string) => {
      if (path.endsWith('/repositories')) return Promise.resolve([]);
      if (path.endsWith('/env')) {
        return Promise.resolve({
          env: { EXPLICIT_KEY: 'explicit-value' },
          explicit_env: { EXPLICIT_KEY: 'explicit-value' },
        });
      }
      return Promise.resolve({});
    });
    apiSpies.put.mockResolvedValue({});
    apiSpies.listEnvProviders.mockResolvedValue([]);
  });

  it('no longer exposes the legacy import-preset entry but keeps manual env vars working', async () => {
    await renderDialog();

    expect(await screen.findByDisplayValue('EXPLICIT_KEY')).toBeInTheDocument();
    expect(screen.queryByText(/从预设导入/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /从预设导入/ })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '添加' }));
    const keyInputs = screen.getAllByPlaceholderText('KEY');
    const valueInputs = screen.getAllByPlaceholderText('value');
    fireEvent.change(keyInputs[keyInputs.length - 1], { target: { value: 'NEW_KEY' } });
    fireEvent.change(valueInputs[valueInputs.length - 1], { target: { value: 'new-value' } });

    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() => expect(apiSpies.put).toHaveBeenCalled());
    expect(apiSpies.put).toHaveBeenCalledWith('/sessions/1/env', {
      env: {
        EXPLICIT_KEY: 'explicit-value',
        NEW_KEY: 'new-value',
      },
    });
  });
});
