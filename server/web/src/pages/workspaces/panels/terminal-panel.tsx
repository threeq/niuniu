import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { RefreshCw, RotateCcw } from 'lucide-react';
import { toast } from 'sonner';
import { apiFetch } from '@/lib/api';
import { useTerminal } from '@/lib/hooks/use-terminal';
import { useTerminalStore } from '@/stores/terminal-store';
import { useThemeStore } from '@/stores/theme-store';
import { LIGHT_TERMINAL_THEME, DARK_TERMINAL_THEME } from '@/lib/terminal-themes';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';

interface TerminalPanelProps {
  workspaceId: string;
}

export function TerminalPanel({ workspaceId }: TerminalPanelProps) {
  const { t } = useTranslation('workspaces');
  const { terminalRef, isConnected, isReconnecting, reconnect } = useTerminal({ workspaceId });
  const resolvedTheme = useThemeStore((s) => s.resolvedTheme);
  const [restarting, setRestarting] = useState(false);

  // Fix 2: Clean up terminal resources when panel unmounts
  useEffect(() => {
    return () => {
      const store = useTerminalStore.getState();
      const terminal = store.getTerminal(workspaceId);
      if (terminal) {
        terminal.dispose();
      }
      store.disconnect(workspaceId);
    };
  }, [workspaceId]);

  const handleRestart = async () => {
    if (restarting) return;
    setRestarting(true);
    try {
      await apiFetch(`/workspaces/${workspaceId}/terminal/restart`, {
        method: 'POST',
        suppressError: true,
      });
      reconnect();
    } catch (err) {
      toast.error(`${t('terminalPanel.restartFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setRestarting(false);
    }
  };

  const termBg = resolvedTheme === 'dark' ? DARK_TERMINAL_THEME.background : LIGHT_TERMINAL_THEME.background;

  return (
    <div className="flex flex-col h-full" style={{ background: termBg }}>
      {/* Header bar */}
      <div className="flex items-center justify-between px-3 py-1.5 border-b border-border bg-background/80 shrink-0">
        <span className="text-xs font-medium text-foreground">{t('terminalPanel.title')}</span>
        <div className="flex items-center gap-1.5">
          <span
            className={cn(
              'h-2 w-2 rounded-full',
              isReconnecting
                ? 'bg-warning animate-pulse'
                : isConnected
                ? 'bg-success'
                : 'bg-destructive',
            )}
          />
          <span className="text-xs text-muted-foreground">
            {isReconnecting
              ? t('terminalPanel.reconnecting')
              : isConnected
                ? t('terminalPanel.connected')
                : t('terminalPanel.disconnected')}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6"
            aria-label={t('terminalPanel.reconnect')}
            title={t('terminalPanel.reconnect')}
            onClick={reconnect}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6"
            aria-label={t('terminalPanel.restart')}
            title={t('terminalPanel.restart')}
            disabled={restarting}
            onClick={() => void handleRestart()}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
      </div>

      {/* Terminal area */}
      <div ref={terminalRef} className="flex-1 min-h-0 overflow-hidden p-1" />
    </div>
  );
}
