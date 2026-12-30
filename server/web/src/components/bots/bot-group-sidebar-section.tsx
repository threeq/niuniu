import { useMemo, useState } from 'react';
import { Link, useNavigate, useRouterState } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, MessagesSquare, Plus, RefreshCw } from 'lucide-react';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { useBotGroups } from '@/lib/hooks/use-bots';
import { BotGroupDialog } from './bot-group-dialog';

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

export function BotGroupSidebarSection() {
  const { t } = useTranslation('bots');
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const navigate = useNavigate();
  const groupsQuery = useBotGroups();
  const groups = useMemo(() => groupsQuery.data ?? [], [groupsQuery.data]);
  const [collapsed, setCollapsed] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);

  const activeGroupId = useMemo(() => {
    const m = pathname.match(/^\/bot-groups\/(\d+)/);
    return m ? m[1] : null;
  }, [pathname]);

  return (
    <section
      className="px-3 py-2 border-b border-warm-border"
      data-testid="bot-group-sidebar-section"
      aria-label={t('groups.sidebarTitle')}
    >
      <div className="group flex items-center justify-between py-1">
        <button
          type="button"
          onClick={() => setCollapsed((v) => !v)}
          aria-expanded={!collapsed}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
        >
          {collapsed ? (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          ) : (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          )}
          <MessagesSquare className="h-3.5 w-3.5 shrink-0 text-brand" aria-hidden="true" />
          <span className="text-xs font-semibold text-foreground">{t('groups.sidebarTitle')}</span>
          <span className="text-[11px] font-mono tabular-nums text-muted-foreground">
            {groups.length}
          </span>
        </button>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-6 w-6 shrink-0"
          aria-label={t('groups.create')}
          title={t('groups.create')}
          onClick={() => setCreateOpen(true)}
          data-testid="sidebar-create-group-button"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </div>

      {!collapsed && (
        <div className="mt-1 flex flex-col gap-0.5">
          {groupsQuery.isLoading ? (
            <p className="px-1 py-2 text-xs text-muted-foreground">{t('groups.loading')}</p>
          ) : groupsQuery.isError ? (
            <div className="flex flex-col items-start gap-1.5 px-1 py-2">
              <p className="text-xs text-destructive-text" role="alert">
                {t('groups.loadFailed')}: {errorText(groupsQuery.error)}
              </p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => void groupsQuery.refetch()}
              >
                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                {t('groups.retry')}
              </Button>
            </div>
          ) : groups.length === 0 ? (
            <div className="flex flex-col items-start gap-1.5 px-1 py-2">
              <p className="text-xs font-medium text-muted-foreground">{t('groups.empty')}</p>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {t('groups.emptyHint')}
              </p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => setCreateOpen(true)}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                {t('groups.create')}
              </Button>
            </div>
          ) : (
            groups.map((group) => {
              const active = activeGroupId === String(group.id);
              return (
                <Link
                  key={group.id}
                  to="/bot-groups/$groupId"
                  params={{ groupId: String(group.id) }}
                  aria-current={active ? 'page' : undefined}
                  data-active={active ? 'true' : undefined}
                  data-testid={`group-sidebar-item-${group.id}`}
                  title={group.description || group.name}
                  className={cn(
                    'flex items-center gap-2 rounded-md px-2 py-1.5 text-xs transition-colors',
                    active
                      ? 'bg-brand-soft font-medium text-brand hover:bg-brand-soft'
                      : 'text-foreground hover:bg-accent',
                  )}
                >
                  <MessagesSquare
                    className={cn('h-3.5 w-3.5 shrink-0', active ? 'text-brand' : 'text-muted-foreground')}
                    aria-hidden="true"
                  />
                  <span className="min-w-0 flex-1 truncate">{group.name}</span>
                  <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">
                    {t('groups.memberCount', { count: group.member_count })}
                  </span>
                </Link>
              );
            })
          )}
        </div>
      )}

      <BotGroupDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        onSaved={(group) => {
          setCreateOpen(false);
          // Navigate to the new group page so the user can add members right away.
          void navigate({ to: '/bot-groups/$groupId', params: { groupId: String(group.id) } });
        }}
      />
    </section>
  );
}
