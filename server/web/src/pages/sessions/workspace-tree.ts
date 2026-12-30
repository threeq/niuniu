import type { Session } from '@/types/api';

// Sidebar parent/child hierarchy from the unified Session model:
// a session is a CHILD when its `parent_session_id` points at another
// session present in the same list. Flattened to TWO levels (the sidebar is
// narrow); grandchildren re-parent onto their top-most present ancestor.

export interface SessionTreeNode {
  ws: Session;
  children: Session[];
}

function parentIdOf(ws: Session): string | null {
  return ws.parent_session_id != null ? String(ws.parent_session_id) : null;
}

export function buildWorkspaceTree(sessions: Session[]): SessionTreeNode[] {
  const byId = new Map<string, Session>();
  for (const ws of sessions) {
    byId.set(String(ws.id), ws);
  }

  const isChild = (ws: Session): boolean => {
    const pk = parentIdOf(ws);
    if (pk == null) return false;
    const parent = byId.get(pk);
    return parent != null && String(parent.id) !== String(ws.id);
  };

  const topAncestor = (ws: Session): Session => {
    let cur = ws;
    const seen = new Set<string>([String(cur.id)]);
    for (;;) {
      const pk = parentIdOf(cur);
      if (pk == null) return cur;
      const parent = byId.get(pk);
      if (!parent || String(parent.id) === String(cur.id) || seen.has(String(parent.id))) return cur;
      seen.add(String(parent.id));
      cur = parent;
    }
  };

  const nodes: SessionTreeNode[] = [];
  const nodeByWsId = new Map<string, SessionTreeNode>();

  for (const ws of sessions) {
    if (!isChild(ws)) {
      const node: SessionTreeNode = { ws, children: [] };
      nodes.push(node);
      nodeByWsId.set(String(ws.id), node);
    }
  }
  for (const ws of sessions) {
    if (!isChild(ws)) continue;
    const root = topAncestor(ws);
    const node = nodeByWsId.get(String(root.id));
    if (node) {
      node.children.push(ws);
    } else {
      const orphan: SessionTreeNode = { ws, children: [] };
      nodes.push(orphan);
      nodeByWsId.set(String(ws.id), orphan);
    }
  }
  return nodes;
}

export function buildDescendantMap(sessions: Session[]): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const node of buildWorkspaceTree(sessions)) {
    if (node.children.length > 0) {
      map.set(
        String(node.ws.id),
        node.children.map((c) => String(c.id)),
      );
    }
  }
  return map;
}
