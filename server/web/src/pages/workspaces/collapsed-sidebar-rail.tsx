import { useMemo } from 'react';
import { useNavigate, useRouterState } from '@tanstack/react-router';
import { Bot as BotIcon, PanelLeftOpen } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { useBots } from '@/lib/hooks/use-bots';
import { BotAvatar } from '@/components/bots/bot-badge';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';

/** Narrow rail shown when the session sidebar is collapsed. Keeps expand and
 *  the Bot entry reachable without forcing the user to reopen the full sidebar. */
export function CollapsedSidebarRail() {
  const { t } = useTranslation('workspaces');
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const toggleSidebar = useWorkspacePanelStore((s) => s.toggleSidebar);
  const { data: bots } = useBots();

  const activeBotId = useMemo(() => {
    const m = pathname.match(/^\/bots\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  const targetBot = useMemo(() => {
    const list = bots ?? [];
    return (
      (activeBotId ? list.find((b) => String(b.id) === activeBotId) : undefined) ??
      list.find((b) => b.status === 'active') ??
      list[0]
    );
  }, [bots, activeBotId]);

  const handleBotEntry = () => {
    if (targetBot) {
      navigate({ to: '/bots/$id', params: { id: String(targetBot.id) } });
    } else {
      toggleSidebar();
    }
  };

  const isBotActive = !!targetBot && activeBotId === String(targetBot.id);

  return (
    <div className="flex w-9 shrink-0 flex-col items-center gap-1 border-r border-warm-border bg-warm-muted py-2">
      <button
        type="button"
        onClick={toggleSidebar}
        aria-label={t('sidebar.collapse.expand')}
        title={t('sidebar.collapse.expand')}
        className="grid h-7 w-7 place-items-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
      >
        <PanelLeftOpen className="w-4 h-4" />
      </button>
      <Button
        type="button"
        variant="ghost"
        size="icon"
        onClick={handleBotEntry}
        aria-label={t('sidebar.botsEntry')}
        title={targetBot ? targetBot.name : t('sidebar.botsEntry')}
        data-testid="collapsed-bot-entry"
        className={cn(
          'h-7 w-7 shrink-0 rounded',
          isBotActive
            ? 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
            : 'text-muted-foreground hover:bg-accent hover:text-foreground',
        )}
      >
        {targetBot ? (
          <BotAvatar bot={targetBot} className="h-5 w-5" />
        ) : (
          <BotIcon className="w-4 h-4" aria-hidden />
        )}
      </Button>
    </div>
  );
}
