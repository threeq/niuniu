import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { Bot } from '@/types/bot';

const state = vi.hoisted(() => ({
  bots: [] as Bot[],
}));

vi.mock('@/lib/hooks/use-bots', () => ({
  useBots: () => ({ data: state.bots, isLoading: false }),
}));

vi.mock('@/components/bots/bot-automations-panel', () => ({
  BotAutomationsPanel: ({ botId }: { botId: number | string }) => (
    <div data-testid="automation-panel">bot:{botId}</div>
  ),
}));

function makeBot(id: number, name: string): Bot {
  return {
    id,
    owner_type: 'user',
    owner_id: 0,
    name,
    description: '',
    avatar: '',
    default_project_id: null,
    main_workspace_id: 100 + id,
    status: 'active',
    settings: {},
    created_at: '',
    updated_at: '',
  };
}

describe('BotsSettings', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.bots = [makeBot(1, '运营助手'), makeBot(2, '客服助手')];
  });

  it('lists bots and switches the automation panel to the selected bot', async () => {
    const { BotsSettings } = await import('./bots-settings');
    render(
      <I18nextProvider i18n={i18n}>
        <BotsSettings />
      </I18nextProvider>,
    );
    expect(screen.getByTestId('automation-panel')).toHaveTextContent('bot:1');
    fireEvent.click(screen.getByRole('button', { name: /客服助手/ }));
    expect(screen.getByTestId('automation-panel')).toHaveTextContent('bot:2');
  });

  it('shows an empty state when there are no bots', async () => {
    state.bots = [];
    const { BotsSettings } = await import('./bots-settings');
    render(
      <I18nextProvider i18n={i18n}>
        <BotsSettings />
      </I18nextProvider>,
    );
    expect(screen.getByText('还没有 Bot')).toBeInTheDocument();
    expect(screen.queryByTestId('automation-panel')).not.toBeInTheDocument();
  });
});
