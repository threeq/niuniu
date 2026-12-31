import { useEffect, useRef, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { Plus } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSessions } from '@/lib/hooks/use-sessions';
import { useBots } from '@/lib/hooks/use-bots';
import { useAppStore } from '@/stores/app';
import { useAuthStore } from '@/stores/auth-store';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { useIsMobile } from '@/hooks/use-media-query';
import { SessionSidebar } from './session-sidebar';
import { CollapsedSidebarRail } from './collapsed-sidebar-rail';
import { NewSessionDialog } from '@/components/dialogs/new-session-dialog';
import { OwnerFilter } from '@/components/shared/owner-filter';
import type { OwnerRef } from '@/types/org';

export function SessionListPage() {
  const { t } = useTranslation('sessions');
  const { sessions, isLoading } = useSessions();
  const { lastOpenedWorkspace, lastOpenedSessionKind, lastOpenedBotId } = useAppStore();
  const { data: bots, isLoading: botsLoading } = useBots();
  const navigate = useNavigate();
  const restoreAttemptedRef = useRef(false);
  const [newWsOpen, setNewWsOpen] = useState(false);
  const currentUser = useAuthStore((s) => s.user);
  const userId = currentUser?.id ?? 0;
  const [ownerFilter, setOwnerFilter] = useState<OwnerRef[] | 'all'>('all');
  const isSidebarOpen = useWorkspacePanelStore((s) => s.isSidebarOpen);
  const isMobile = useIsMobile();

  useEffect(() => {
    if (isLoading || !sessions || restoreAttemptedRef.current) return;

    const kind = lastOpenedSessionKind ?? (lastOpenedWorkspace ? 'session' : null);

    if (kind === 'main' && lastOpenedBotId) {
      if (botsLoading) return;
      if (bots?.some((b) => String(b.id) === String(lastOpenedBotId))) {
        restoreAttemptedRef.current = true;
        navigate({ to: '/bots/$id', params: { id: String(lastOpenedBotId) }, replace: true });
        return;
      }
    }

    if (lastOpenedWorkspace && sessions.some((s) => String(s.id) === String(lastOpenedWorkspace))) {
      restoreAttemptedRef.current = true;
      navigate({ to: '/sessions/$sessionId', params: { sessionId: String(lastOpenedWorkspace) }, replace: true });
      return;
    }

    if (sessions.length > 0) {
      restoreAttemptedRef.current = true;
      navigate({ to: '/sessions/$sessionId', params: { sessionId: String(sessions[0].id) }, replace: true });
    }
  }, [
    isLoading,
    sessions,
    lastOpenedWorkspace,
    lastOpenedSessionKind,
    lastOpenedBotId,
    bots,
    botsLoading,
    navigate,
  ]);

  if (isLoading) {
    return (
      <div className="flex h-full">
        {!isMobile && (isSidebarOpen ? <SessionSidebar /> : <CollapsedSidebarRail />)}
        <div className="flex-1 flex items-center justify-center text-muted-foreground text-sm">
          {t('common:actions.loading')}
        </div>
      </div>
    );
  }

  if (sessions && sessions.length > 0) {
    return (
      <div className="flex h-full">
        {!isMobile && (isSidebarOpen ? <SessionSidebar /> : <CollapsedSidebarRail />)}
        <div className="flex-1" />
      </div>
    );
  }

  return (
    <div className="flex h-full">
      {!isMobile && (isSidebarOpen ? <SessionSidebar /> : <CollapsedSidebarRail />)}
      <div className="flex-1 flex flex-col items-center justify-center gap-3 text-muted-foreground">
        <OwnerFilter value={ownerFilter} onChange={setOwnerFilter} userId={userId} />
        <p className="text-sm">{t('list.empty')}</p>
        <button
          onClick={() => setNewWsOpen(true)}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm bg-info text-white rounded-md hover:bg-info/90 transition-colors"
        >
          <Plus className="w-4 h-4" />
          {t('list.createWorkspace')}
        </button>
        <NewSessionDialog
          open={newWsOpen}
          onOpenChange={setNewWsOpen}
          onCreated={(id) => navigate({ to: '/sessions/$sessionId', params: { sessionId: id } })}
        />
      </div>
    </div>
  );
}
