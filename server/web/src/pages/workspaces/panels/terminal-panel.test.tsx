import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';

const mocks = vi.hoisted(() => ({
  reconnect: vi.fn(),
  apiFetch: vi.fn(),
}));

vi.mock('@/lib/hooks/use-terminal', () => ({
  useTerminal: () => ({
    terminalRef: { current: null },
    isConnected: true,
    isReconnecting: false,
    reconnect: mocks.reconnect,
    write: vi.fn(),
    resize: vi.fn(),
  }),
}));

vi.mock('@/lib/api', () => ({
  apiFetch: mocks.apiFetch,
}));

vi.mock('@/stores/theme-store', () => ({
  useThemeStore: (selector?: (s: { resolvedTheme: string }) => unknown) => {
    const state = { resolvedTheme: 'light' };
    return selector ? selector(state) : state;
  },
}));

async function importPanel() {
  const mod = await import('./terminal-panel');
  return mod.TerminalPanel;
}

function renderPanel(ui: React.ReactElement) {
  return render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
}

describe('TerminalPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.apiFetch.mockResolvedValue({});
  });

  it('shows connection state and reconnects on demand', async () => {
    const TerminalPanel = await importPanel();
    renderPanel(<TerminalPanel workspaceId="42" />);

    expect(screen.getByText('终端')).toBeInTheDocument();
    expect(screen.getByText('已连接')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '重连' }));
    expect(mocks.reconnect).toHaveBeenCalledTimes(1);
  });

  it('restarts the terminal through the API then reconnects', async () => {
    const TerminalPanel = await importPanel();
    renderPanel(<TerminalPanel workspaceId="42" />);

    fireEvent.click(screen.getByRole('button', { name: '重启' }));
    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalledTimes(1));
    expect(mocks.apiFetch).toHaveBeenCalledWith('/workspaces/42/terminal/restart', {
      method: 'POST',
      suppressError: true,
    });
    expect(mocks.reconnect).toHaveBeenCalledTimes(1);
  });
});
