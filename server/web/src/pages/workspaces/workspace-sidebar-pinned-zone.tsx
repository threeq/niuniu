import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Pin, ChevronDown, ChevronRight } from 'lucide-react';
import { cn } from '@/lib/utils';
import { useAuthStore } from '@/stores/auth-store';
import { usePinnedWorkspacesStore } from '@/stores/pinned-workspaces-store';
import { WorkspaceCard } from './workspace-sidebar-card';
import { buildWorkspaceTree, type WorkspaceTreeNode } from './workspace-tree';
import type { Workspace, Project } from '@/types/api';

// Whole-zone collapse, persisted per user (mirrors the priority zone's own
// per-user localStorage prefs). One boolean key — keep the surface small.
const COLLAPSE_KEY = 'sidebarPinnedCollapsed';
const collapseKeyFor = (uid: number) => `${COLLAPSE_KEY}:u${uid}`;

export interface PinnedZoneProps {
  workspaces: Workspace[]; // 父组件已按 scope + search 过滤
  projectsByKey: Map<string, Project>;
  projectKeyForWs: (ws: Workspace) => string;
  activeWorkspaceId?: string;
  /** Shared parent/child collapse state, so a pinned Epic's child sessions
   *  expand/collapse the same way they do in the project list. */
  isParentCollapsed: (parentId: string) => boolean;
  onToggleParentCollapse: (parentId: string) => void;
}

export function PinnedZone({
  workspaces,
  projectsByKey,
  projectKeyForWs,
  activeWorkspaceId,
  isParentCollapsed,
  onToggleParentCollapse,
}: PinnedZoneProps) {
  const { t } = useTranslation('workspaces');
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const pinnedIds = usePinnedWorkspacesStore((s) => s.pinnedIds);

  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(collapseKeyFor(currentUserId)) === '1';
    } catch {
      return false;
    }
  });
  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(collapseKeyFor(currentUserId), next ? '1' : '0');
      } catch {
        /* ignore */
      }
      return next;
    });
  };

  // Resolve pinned ids to the workspaces present in the current (filtered) list,
  // preserving pin order (most-recently-pinned first). A pinned workspace not in
  // the current scope/search view simply doesn't show until it's back in view.
  const pinned = useMemo(() => {
    const byId = new Map(workspaces.map((ws) => [String(ws.id), ws]));
    return pinnedIds
      .map((id) => byId.get(id))
      .filter((ws): ws is Workspace => ws !== undefined);
  }, [workspaces, pinnedIds]);

  // Parent/child hierarchy, built per project group exactly like the project
  // list does. A pinned Epic can then surface its child-task sessions beneath
  // it, with the same expand/collapse state as the main tree.
  const { nodeByWsId, rootIdByChildId } = useMemo(() => {
    const byKey = new Map<string, Workspace[]>();
    for (const ws of workspaces) {
      const key = projectKeyForWs(ws);
      const group = byKey.get(key);
      if (group) group.push(ws);
      else byKey.set(key, [ws]);
    }
    const nodeByWsId = new Map<string, WorkspaceTreeNode>();
    const rootIdByChildId = new Map<string, string>();
    for (const group of byKey.values()) {
      for (const node of buildWorkspaceTree(group)) {
        nodeByWsId.set(String(node.ws.id), node);
        for (const child of node.children) {
          rootIdByChildId.set(String(child.id), String(node.ws.id));
        }
      }
    }
    return { nodeByWsId, rootIdByChildId };
  }, [workspaces, projectKeyForWs]);

  const pinnedIdSet = useMemo(() => new Set(pinned.map((ws) => String(ws.id))), [pinned]);
  // A pinned child whose pinned ancestor is visible too is shown nested under
  // that ancestor — never twice in the same zone.
  const pinnedRoots = useMemo(
    () =>
      pinned.filter((ws) => {
        const rootId = rootIdByChildId.get(String(ws.id));
        return !rootId || !pinnedIdSet.has(rootId);
      }),
    [pinned, pinnedIdSet, rootIdByChildId],
  );

  if (pinned.length === 0) return null;

  return (
    <div
      data-sidebar-zone="pinned"
      className="px-3.5 py-2.5 border-b border-warm-border bg-gradient-to-b from-brand/[0.04] to-transparent"
    >
      <div className={cn('flex items-center justify-between', !collapsed && 'mb-2')}>
        <button
          type="button"
          onClick={toggleCollapsed}
          className="inline-flex items-center gap-1.5 text-[11px] font-semibold
                     uppercase tracking-wider text-foreground hover:text-foreground/80 transition-colors"
          aria-expanded={!collapsed}
        >
          {collapsed ? (
            <ChevronRight className="w-3 h-3 text-muted-foreground" />
          ) : (
            <ChevronDown className="w-3 h-3 text-muted-foreground" />
          )}
          <Pin className="w-3 h-3 text-brand" />
          {t('sidebar.pinned.zoneTitle')}
          <span className="px-1.5 py-0.5 rounded-full bg-brand/15 text-brand text-[10px] font-semibold">
            {pinned.length}
          </span>
        </button>
      </div>
      {!collapsed && (
        <div className="space-y-0.5">
          {pinnedRoots.map((ws) => {
            const children = nodeByWsId.get(String(ws.id))?.children ?? [];
            const hasChildren = children.length > 0;
            const parentCollapsed = hasChildren && isParentCollapsed(String(ws.id));
            return (
              <div key={ws.id}>
                <div className="flex items-start">
                  {hasChildren ? (
                    <button
                      type="button"
                      onClick={() => onToggleParentCollapse(String(ws.id))}
                      aria-expanded={!parentCollapsed}
                      aria-label={t(parentCollapsed ? 'sidebar.tree.expand' : 'sidebar.tree.collapse')}
                      className="shrink-0 mt-2 p-0.5 rounded text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                    >
                      {parentCollapsed ? (
                        <ChevronRight className="w-3 h-3" />
                      ) : (
                        <ChevronDown className="w-3 h-3" />
                      )}
                    </button>
                  ) : (
                    <span className="w-4 shrink-0" aria-hidden />
                  )}
                  <div className="flex-1 min-w-0">
                    <WorkspaceCard
                      ws={ws}
                      project={projectsByKey.get(projectKeyForWs(ws))}
                      isActive={String(activeWorkspaceId) === String(ws.id)}
                    />
                  </div>
                </div>
                {hasChildren &&
                  !parentCollapsed &&
                  children.map((child, i) => (
                    <div key={child.id} className="ml-4 flex items-stretch">
                      <div className="relative w-5 shrink-0" aria-hidden>
                        <span
                          className={cn(
                            'absolute top-0 left-2 w-px bg-warm-border',
                            i === children.length - 1 ? 'h-1/2' : 'h-full',
                          )}
                        />
                        <span className="absolute top-1/2 left-2 right-0 h-px bg-warm-border" />
                      </div>
                      <div className="flex-1 min-w-0">
                        <WorkspaceCard
                          ws={child}
                          project={projectsByKey.get(projectKeyForWs(child))}
                          isActive={String(activeWorkspaceId) === String(child.id)}
                        />
                      </div>
                    </div>
                  ))}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
