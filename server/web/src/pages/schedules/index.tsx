import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from '@tanstack/react-router';
import { OwnerFilter } from '@/components/shared/owner-filter';
import { GlobalAutomationsPanel } from '@/components/schedules/global-automations-panel';
import { ScheduleOverviewPanel } from '@/components/schedules/schedule-overview-panel';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useAuthStore } from '@/stores/auth-store';
import type { OwnerRef } from '@/types/org';
import type { ScheduleOverviewItem } from '@/types/schedule-overview';

type AutomationCenterTab = 'rules' | 'schedules';

function ownerToParam(refs: OwnerRef[] | 'all'): string | undefined {
  if (refs === 'all' || refs.length === 0) return undefined;
  return `${refs[0].type}:${refs[0].id}`;
}

export function SchedulesPage() {
  const { t } = useTranslation('schedules');
  const navigate = useNavigate();
  const currentUser = useAuthStore((s) => s.user);
  const [tab, setTab] = useState<AutomationCenterTab>('rules');
  const [ownerFilter, setOwnerFilter] = useState<OwnerRef[] | 'all'>('all');
  const ownerParam = useMemo(() => ownerToParam(ownerFilter), [ownerFilter]);

  const handleLocateItem = (item: ScheduleOverviewItem) => {
    if (item.source === 'project_system' && item.project_id != null) {
      navigate({ to: '/projects/$id', params: { id: String(item.project_id) } });
    } else if (item.session_id != null) {
      navigate({ to: '/sessions/$sessionId', params: { sessionId: String(item.session_id) } });
    }
  };

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-4xl p-4 sm:p-6">
        <div className="mb-4 flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="text-lg font-semibold text-foreground">{t('global.title')}</h1>
            <p className="mt-0.5 text-sm text-muted-foreground">{t('global.subtitle')}</p>
          </div>
          <OwnerFilter
            value={ownerFilter}
            onChange={setOwnerFilter}
            userId={currentUser?.id ?? 0}
          />
        </div>

        <Tabs
          value={tab}
          onValueChange={(value) => setTab(value as AutomationCenterTab)}
          className="flex flex-col gap-4"
        >
          <TabsList aria-label={t('global.title')}>
            <TabsTrigger value="rules">{t('global.tabs.rules')}</TabsTrigger>
            <TabsTrigger value="schedules">{t('global.tabs.schedules')}</TabsTrigger>
          </TabsList>
          <TabsContent value="rules">
            <GlobalAutomationsPanel owner={ownerParam} />
          </TabsContent>
          <TabsContent value="schedules">
            <ScheduleOverviewPanel
              scope="global"
              owner={ownerParam}
              onLocateItem={handleLocateItem}
              onOpenAutomation={() => setTab('rules')}
            />
          </TabsContent>
        </Tabs>
      </div>
    </div>
  );
}
