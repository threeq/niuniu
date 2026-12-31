// Pure row-flattening for the session sidebar (project sections → Bot / plain
// session subgroups → session cards).
import type { RefObject } from 'react';

import { buildWorkspaceTree } from './workspace-tree';
import type { Session, Project } from '@/types/api';

export interface SidebarSessionGroup {
  /** Stable group key inside a project (bot:<id> or plain). */
  key: string;
  /** Display label: Bot name, or the no-Bot group label. */
  label: string;
  botId: number | null;
  sessions: Session[];
}

export type Row =
  | { kind: 'header'; key: string; projKey: string; project: Project; count: number; expanded: boolean }
  | { kind: 'subgroup'; key: string; projKey: string; projectId: number; groupKey: string; label: string; count: number; botId: number | null; collapsed: boolean }
  | {
      kind: 'card';
      key: string;
      ws: Session;
      project: Project;
      depth: 0 | 1;
      hasChildren: boolean;
      collapsed: boolean;
      isLast: boolean;
      parentId: string;
    };

export interface SessionVirtualListProps {
  scrollRef: RefObject<HTMLDivElement | null>;
  orderedProjectKeys: string[];
  groupsByProject: Map<string, SidebarSessionGroup[]>;
  /** Resolves a Project for a project key. */
  getProject: (projKey: string) => Project;
  activeSessionId?: string;
  selectMode?: boolean;
  selectedIds?: Set<number>;
  onToggleSelect?: (id: string) => void;
  isProjectExpanded: (projKey: string) => boolean;
  onToggleProjectExpand: (projKey: string) => void;
  /** Opens the new-session dialog pre-scoped to this project (header "+" button). */
  onNewSessionInProject?: (project: Project) => void;
  isParentCollapsed: (parentId: string) => boolean;
  onToggleParentCollapse: (parentId: string) => void;
  isSubgroupCollapsed: (projKey: string, groupKey: string) => boolean;
  onToggleSubgroupCollapse: (projKey: string, groupKey: string) => void;
}

export function buildRows(props: SessionVirtualListProps): Row[] {
  const rows: Row[] = [];
  for (const projKey of props.orderedProjectKeys) {
    const groups = props.groupsByProject.get(projKey) ?? [];
    const project = props.getProject(projKey);
    const total = groups.reduce((sum, g) => sum + g.sessions.length, 0);
    const expanded = props.isProjectExpanded(projKey);
    rows.push({ kind: 'header', key: `h:${projKey}`, projKey, project, count: total, expanded });
    if (!expanded) continue;
    for (const group of groups) {
      // Only Bot (agent) sessions form a collapsible group; plain sessions
      // render directly under the project without a group header.
      if (group.botId != null) {
        const collapsed = props.isSubgroupCollapsed(projKey, group.key);
        rows.push({
          kind: 'subgroup',
          key: `g:${projKey}:${group.key}`,
          projKey,
          projectId: project.id,
          groupKey: group.key,
          label: group.label,
          count: group.sessions.length,
          botId: group.botId,
          collapsed,
        });
        if (collapsed) continue;
      }
      for (const node of buildWorkspaceTree(group.sessions)) {
        const parentId = String(node.ws.id);
        const hasChildren = node.children.length > 0;
        const collapsed = hasChildren && props.isParentCollapsed(parentId);
        rows.push({
          kind: 'card', key: `c:${parentId}`, ws: node.ws, project, depth: 0,
          hasChildren, collapsed, isLast: false, parentId,
        });
        if (hasChildren && !collapsed) {
          node.children.forEach((child, i) => {
            rows.push({
              kind: 'card', key: `c:${child.id}`, ws: child, project, depth: 1,
              hasChildren: false, collapsed: false, isLast: i === node.children.length - 1,
              parentId,
            });
          });
        }
      }
    }
  }
  return rows;
}
