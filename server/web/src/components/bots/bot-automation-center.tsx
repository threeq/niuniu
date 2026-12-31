import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { ScheduleOverviewPanel } from '@/components/schedules/schedule-overview-panel';
import type { ScheduleOverviewItem } from '@/types/schedule-overview';
import { BotAutomationsPanel } from './bot-automations-panel';

export type BotAutomationTab = 'rules' | 'schedules';

interface BotAutomationCenterProps {
  botId: number | string;
  /** Tab opened first (used by deep links / entry points). */
  initialTab?: BotAutomationTab;
  /** External locator for schedule items that live outside this panel (e.g. project/system jobs). */
  onLocateItem?: (item: ScheduleOverviewItem) => void;
}

export function BotAutomationCenter({
  botId,
  initialTab = 'rules',
  onLocateItem,
}: BotAutomationCenterProps) {
  const { t } = useTranslation('bots');
  const [tab, setTab] = useState<BotAutomationTab>(initialTab);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  return (
    <Tabs
      value={tab}
      onValueChange={(value) => setTab(value as BotAutomationTab)}
      className="flex flex-col gap-1"
      data-testid="bot-automation-center"
    >
      <TabsList aria-label={t('automationCenter.title')}>
        <TabsTrigger value="rules">{t('automationCenter.tabs.rules')}</TabsTrigger>
        <TabsTrigger value="schedules">{t('automationCenter.tabs.schedules')}</TabsTrigger>
      </TabsList>
      <TabsContent value="rules">
        <BotAutomationsPanel botId={botId} />
      </TabsContent>
      <TabsContent value="schedules">
        <ScheduleOverviewPanel
          scope="bot"
          botId={botId}
          onLocateItem={onLocateItem}
          onOpenAutomation={() => setTab('rules')}
        />
      </TabsContent>
    </Tabs>
  );
}
