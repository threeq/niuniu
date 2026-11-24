import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronRight } from 'lucide-react';
import { CredentialList } from '@/components/integrations/CredentialList';
import { ProviderList } from '@/components/integrations/ProviderList';
import { DataSourcesPanel } from '@/components/integrations/data-sources-panel';
import { ConnectionsPanel } from '@/components/integrations/ConnectionsPanel';
import { IntegrationActivityPanel } from '@/components/integrations/IntegrationActivityPanel';
import { IntegrationDraftPanel } from '@/components/integrations/IntegrationDraftPanel';
import { OperationFunctionsPanel } from '@/components/integrations/OperationFunctionsPanel';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { cn } from '@/lib/utils';

// Two user-facing entries — 连接 and 数据源 — because those are the only two
// things a user thinks about. The machinery that used to be five equal tabs
// (providers, credentials, drafts, activity, functions) still exists, but lives
// under 高级: a pending draft is surfaced in chat, and the rest is diagnostics.
export function IntegrationsPage() {
  const { t } = useTranslation('settings');
  const [advancedOpen, setAdvancedOpen] = useState(false);

  return (
    <div className="mx-auto flex w-full max-w-4xl flex-col gap-6 p-6">
      <header className="flex flex-col gap-1">
        <h1 className="text-xl font-semibold text-warm-text">{t('integrations.pageTitle')}</h1>
        <p className="text-sm text-warm-text-muted">{t('integrations.pageDescription')}</p>
      </header>

      <section
        aria-labelledby="integration-guide-title"
        className="rounded-lg border border-warm-border bg-warm-muted p-4"
      >
        <h2 id="integration-guide-title" className="text-sm font-medium text-warm-text">
          {t('integrations.guide.title')}
        </h2>
        <ol className="mt-2 flex list-decimal flex-col gap-1 pl-5 text-sm text-warm-text-muted">
          <li>{t('integrations.guide.step1')}</li>
          <li>{t('integrations.guide.step2')}</li>
          <li>{t('integrations.guide.step3')}</li>
        </ol>
        <p className="mt-2 text-sm text-warm-text-muted">{t('integrations.guide.manual')}</p>
      </section>

      <Tabs defaultValue="connections" className="flex flex-col gap-4">
        <TabsList>
          <TabsTrigger value="connections">{t('integrations.tabConnections')}</TabsTrigger>
          <TabsTrigger value="dataSources">{t('integrations.tabDataSources')}</TabsTrigger>
        </TabsList>

        <TabsContent value="connections" className="flex flex-col gap-4">
          <ConnectionsPanel />
        </TabsContent>

        <TabsContent value="dataSources" className="flex flex-col gap-4">
          <DataSourcesPanel />
        </TabsContent>
      </Tabs>

      <section className="rounded-lg border border-warm-border">
        <button
          type="button"
          onClick={() => setAdvancedOpen((v) => !v)}
          className="flex w-full items-center gap-2 p-3 text-left text-sm font-medium text-warm-text"
        >
          <ChevronRight
            className={cn('h-3.5 w-3.5 transition-transform', advancedOpen && 'rotate-90')}
            aria-hidden="true"
          />
          {t('integrations.advanced')}
          <span className="font-normal text-warm-text-muted">
            {t('integrations.advancedHint')}
          </span>
        </button>
        {advancedOpen && (
          <div className="flex flex-col gap-4 border-t border-warm-border p-3">
            <IntegrationDraftPanel />
            <ProviderList />
            <CredentialList />
            <IntegrationActivityPanel />
            <OperationFunctionsPanel />
          </div>
        )}
      </section>
    </div>
  );
}
