import { describe, it, expect } from 'vitest';
import type { Session } from '@/types/api';
import { makeSession } from '@/test/session-fixture';
import { buildWorkspaceTree, buildDescendantMap } from './workspace-tree';

function ws(id: number, opts: { parentSessionId?: number | null } = {}): Session {
  return makeSession({
    id: String(id),
    session_id: id,
    parent_session_id: opts.parentSessionId ?? null,
  });
}

describe('buildWorkspaceTree', () => {
  it('nests children under the parent session resolved via parent_session_id', () => {
    const list = [ws(5), ws(6, { parentSessionId: 5 }), ws(7, { parentSessionId: 5 })];
    const tree = buildWorkspaceTree(list);
    expect(tree).toHaveLength(1);
    expect(tree[0].ws.id).toBe('5');
    expect(tree[0].children.map((c) => c.id)).toEqual(['6', '7']);
  });

  it('flattens grandchildren onto the top-most present ancestor (2 levels)', () => {
    const list = [ws(1), ws(2, { parentSessionId: 1 }), ws(3, { parentSessionId: 2 })];
    const tree = buildWorkspaceTree(list);
    expect(tree).toHaveLength(1);
    expect(tree[0].ws.id).toBe('1');
    expect(tree[0].children.map((c) => c.id).sort()).toEqual(['2', '3']);
  });

  it('treats a child whose parent session is absent as a top-level root', () => {
    const list = [ws(6, { parentSessionId: 100 })];
    const tree = buildWorkspaceTree(list);
    expect(tree).toHaveLength(1);
    expect(tree[0].ws.id).toBe('6');
    expect(tree[0].children).toHaveLength(0);
  });

  it('preserves input order for roots and children', () => {
    const list = [
      ws(30),
      ws(10),
      ws(12, { parentSessionId: 10 }),
      ws(11, { parentSessionId: 10 }),
    ];
    const tree = buildWorkspaceTree(list);
    expect(tree.map((n) => n.ws.id)).toEqual(['30', '10']);
    expect(tree[1].children.map((c) => c.id)).toEqual(['12', '11']);
  });

  it('does not loop on a self-referential parent chain', () => {
    const list = [ws(1, { parentSessionId: 1 })];
    const tree = buildWorkspaceTree(list);
    expect(tree).toHaveLength(1);
    expect(tree[0].ws.id).toBe('1');
  });
});

describe('buildDescendantMap', () => {
  it('maps a parent session id to its direct child session ids', () => {
    const list = [
      ws(5),
      ws(6, { parentSessionId: 5 }),
      ws(7, { parentSessionId: 5 }),
      ws(8),
    ];
    const map = buildDescendantMap(list);
    expect(map.get('5')).toEqual(['6', '7']);
    expect(map.has('8')).toBe(false);
  });
});
