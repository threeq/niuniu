import { describe, it, expect } from 'vitest';
import { buildRows, type SessionVirtualListProps, type SidebarSessionGroup } from './workspace-sidebar-rows';
import type { Session, Project } from '@/types/api';
import { makeSession } from '@/test/session-fixture';

function ws(id: number, parentSessionId?: number): Session {
  return makeSession({
    id: String(id),
    session_id: id,
    parent_session_id: parentSessionId ?? null,
  });
}

function group(key: string, botId: number | null, sessions: Session[]): SidebarSessionGroup {
  return { key, label: key, botId, sessions };
}

function baseProps(over: Partial<SessionVirtualListProps>): SessionVirtualListProps {
  return {
    scrollRef: { current: null },
    orderedProjectKeys: [],
    groupsByProject: new Map(),
    getProject: (k) => ({ id: 1, name: k } as Project),
    isProjectExpanded: () => true,
    onToggleProjectExpand: () => {},
    isParentCollapsed: () => false,
    onToggleParentCollapse: () => {},
    isSubgroupCollapsed: () => false,
    onToggleSubgroupCollapse: () => {},
    ...over,
  };
}

// Compact summary of a row list for readable assertions:
//   H:<projKey>             -> project header
//   G:<projKey>:<groupKey>  -> Bot / plain subgroup header
//   C<depth>:<sessionId>[*] -> card at depth, * = last child
function summarize(rows: ReturnType<typeof buildRows>): string[] {
  return rows.map((r) => {
    if (r.kind === 'header') return `H:${r.projKey}`;
    if (r.kind === 'subgroup') return `G:${r.projKey}:${r.key.split(':').slice(2).join(':')}`;
    return `C${r.depth}:${r.ws.id}${r.isLast ? '*' : ''}`;
  });
}

describe('buildRows', () => {
  it('flattens an expanded project with a bot subgroup and headerless plain sessions', () => {
    const groups1 = [
      group('bot:5', 5, [ws(1), ws(2, 1), ws(3, 1)]),
      group('plain', null, [ws(4)]),
    ];
    const groups2 = [group('plain', null, [ws(6)])];
    const rows = buildRows(
      baseProps({
        orderedProjectKeys: ['p1', 'p2'],
        groupsByProject: new Map([
          ['p1', groups1],
          ['p2', groups2],
        ]),
        isProjectExpanded: (k) => k === 'p1', // p2 collapsed
      }),
    );

    expect(summarize(rows)).toEqual([
      'H:p1',
      'G:p1:bot:5',
      'C0:1', // parent A
      'C1:2', // child B
      'C1:3*', // child C (last)
      'C0:4', // plain session: no group header
      'H:p2', // collapsed -> no cards
    ]);
    const parent = rows.find((r) => r.kind === 'card' && r.ws.id === '1');
    expect(parent && parent.kind === 'card' && parent.hasChildren).toBe(true);
    expect(rows.filter((r) => r.kind === 'subgroup').map((r) => r.botId)).toEqual([5]);
  });

  it('omits children when the parent is collapsed', () => {
    const rows = buildRows(
      baseProps({
        orderedProjectKeys: ['p1'],
        groupsByProject: new Map([['p1', [group('plain', null, [ws(1), ws(2, 1)])]]]),
        isParentCollapsed: (id) => id === '1',
      }),
    );

    expect(summarize(rows)).toEqual(['H:p1', 'C0:1']);
    const parent = rows.find((r) => r.kind === 'card');
    expect(parent && parent.kind === 'card' && parent.collapsed).toBe(true);
  });

  it('omits cards of a collapsed bot subgroup but keeps its header', () => {
    const rows = buildRows(
      baseProps({
        orderedProjectKeys: ['p1'],
        groupsByProject: new Map([
          [
            'p1',
            [group('bot:5', 5, [ws(1), ws(2)]), group('plain', null, [ws(3)])],
          ],
        ]),
        isSubgroupCollapsed: (projKey, groupKey) => projKey === 'p1' && groupKey === 'bot:5',
      }),
    );

    expect(summarize(rows)).toEqual(['H:p1', 'G:p1:bot:5', 'C0:3']);
    const subgroup = rows.find((r) => r.kind === 'subgroup');
    expect(subgroup && subgroup.kind === 'subgroup' && subgroup.collapsed).toBe(true);
  });

  it('emits only headers when all projects are collapsed', () => {
    const rows = buildRows(
      baseProps({
        orderedProjectKeys: ['p1', 'p2'],
        groupsByProject: new Map([
          ['p1', [group('plain', null, [ws(1)])]],
          ['p2', [group('plain', null, [ws(2)])]],
        ]),
        isProjectExpanded: () => false,
      }),
    );
    expect(summarize(rows)).toEqual(['H:p1', 'H:p2']);
  });
});
