import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Bot as BotIcon } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { BotStatusBadge } from '@/components/bots/bot-badge';
import { BotAutomationsPanel } from '@/components/bots/bot-automations-panel';
import { useBots } from '@/lib/hooks/use-bots';

export function BotsSettings() {
  const { t } = useTranslation('bots');
  const { data: bots, isLoading } = useBots();
  const [selectedId, setSelectedId] = useState<number | null>(null);

  const list = bots ?? [];
  const selected = list.find((b) => b.id === selectedId) ?? list[0] ?? null;

  return (
    <div className="flex flex-col gap-4" data-testid="bots-settings">
      <div className="rounded-md border bg-warm-surface p-4">
        <h3 className="flex items-center gap-2 text-base font-semibold text-foreground">
          <BotIcon className="h-4 w-4" aria-hidden="true" />
          {t('automation.title')}
        </h3>
        <p className="mt-1 text-sm text-muted-foreground">{t('automation.description')}</p>
      </div>

      {isLoading && <p className="text-sm text-muted-foreground">{t('sidebar.loading')}</p>}

      {!isLoading && list.length === 0 && (
        <div className="rounded-md border border-dashed p-4 text-sm text-muted-foreground">
          {t('sidebar.empty')}
        </div>
      )}

      {list.length > 0 && (
        <div className="flex flex-col gap-4 md:flex-row">
          <div className="flex shrink-0 flex-col gap-1 md:w-56" role="list" aria-label={t('sidebar.sectionTitle')}>
            {list.map((bot) => (
              <div key={bot.id} role="listitem">
                <Button
                  type="button"
                  variant={selected?.id === bot.id ? 'secondary' : 'ghost'}
                  className="h-auto w-full justify-between gap-2 px-2 py-2 text-left text-sm"
                  onClick={() => setSelectedId(bot.id)}
                >
                  <span className="min-w-0 truncate">{bot.name}</span>
                  <BotStatusBadge status={bot.status} />
                </Button>
              </div>
            ))}
          </div>
          <div className="min-w-0 flex-1 rounded-md border p-3">
            {selected && <BotAutomationsPanel botId={selected.id} />}
          </div>
        </div>
      )}
    </div>
  );
}
