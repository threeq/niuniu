import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import type { ScheduleOverviewItem } from '@/types/schedule-overview';

const centerState = vi.hoisted(() => ({
  locateItem: vi.fn(),
  openAutomation: vi.fn(),
}));

vi.mock('./bot-automations-panel', () => ({
  BotAutomationsPanel: ({ botId }: { botId: number | string }) => (
    <div data-testid="rules-panel">{`rules:${String(botId)}`}</div>
  ),
}));

vi.mock('@/components/schedules/schedule-overview-panel', () => ({
  ScheduleOverviewPanel: ({
    scope,
    botId,
    onLocateItem,
    onOpenAutomation,
  }: {
    scope: string;
    botId?: number | string;
    onLocateItem?: (item: ScheduleOverviewItem) => void;
    onOpenAutomation?: (item: ScheduleOverviewItem) => void;
  }) => (
    <div data-testid="schedules-panel">
      {`${scope}:${String(botId)}`}
      <button type="button" onClick={() => onOpenAutomation?.({ source: 'bot_automation' } as ScheduleOverviewItem)}>
        locate-automation
      </button>
      <button type="button" onClick={() => onLocateItem?.({ source: 'project_system' } as ScheduleOverviewItem)}>
        locate-external
      </button>
    </div>
  ),
}));

async function renderCenter(props: React.ComponentProps<
  typeof import('./bot-automation-center').BotAutomationCenter
>) {
  const { BotAutomationCenter } = await import('./bot-automation-center');
  const Wrapper = () => (
    <I18nextProvider i18n={i18n}>
      <BotAutomationCenter {...props} />
    </I18nextProvider>
  );
  return render(<Wrapper />);
}

describe('BotAutomationCenter', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('defaults to the automation rules tab and switches between both tabs', async () => {
    await renderCenter({ botId: 1 });

    const rulesTab = screen.getByRole('tab', { name: '自动化规则' });
    const schedulesTab = screen.getByRole('tab', { name: '定时任务' });
    expect(rulesTab).toHaveAttribute('aria-selected', 'true');
    expect(schedulesTab).toHaveAttribute('aria-selected', 'false');
    expect(screen.getByTestId('rules-panel')).toHaveTextContent('rules:1');

    fireEvent.mouseDown(schedulesTab);
    fireEvent.click(schedulesTab);
    expect(await screen.findByTestId('schedules-panel')).toHaveTextContent('bot:1');
    expect(schedulesTab).toHaveAttribute('aria-selected', 'true');
    expect(rulesTab).toHaveAttribute('aria-selected', 'false');

    fireEvent.mouseDown(rulesTab);
    fireEvent.click(rulesTab);
    expect(await screen.findByTestId('rules-panel')).toBeInTheDocument();
  });

  it('honors an initialTab deep-link into the schedule tab', async () => {
    await renderCenter({ botId: 7, initialTab: 'schedules' });

    expect(screen.getByRole('tab', { name: '定时任务' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('schedules-panel')).toHaveTextContent('bot:7');
  });

  it('switches from a schedule automation item to the rules tab and forwards external locators', async () => {
    await renderCenter({ botId: 1, initialTab: 'schedules', onLocateItem: centerState.locateItem });

    fireEvent.click(screen.getByRole('button', { name: 'locate-external' }));
    expect(centerState.locateItem).toHaveBeenCalledWith({ source: 'project_system' });

    fireEvent.click(screen.getByRole('button', { name: 'locate-automation' }));
    expect(await screen.findByTestId('rules-panel')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: '自动化规则' })).toHaveAttribute('aria-selected', 'true');
  });
});
