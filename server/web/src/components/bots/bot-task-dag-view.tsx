import { useId, useMemo, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, ChevronDown, Info, Maximize2, Minus, Plus, RotateCcw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { cn } from '@/lib/utils';
import { useBotTaskPlan } from '@/lib/hooks/use-bots';
import { buildSessionRoute } from '@/lib/bot-utils';
import { BotTaskStatusBadge, BotTaskTypeBadge } from './bot-badge';
import type { SessionDependencyView, SessionPlanNode } from '@/types/bot';

interface BotTaskDagViewProps {
  botId: number | string;
}

type LegendStatusKey = 'done' | 'running' | 'blocked' | 'failed' | 'pending';

const LEGEND_ITEMS: { key: LegendStatusKey; dot: string }[] = [
  { key: 'done', dot: 'bg-success' },
  { key: 'running', dot: 'bg-brand' },
  { key: 'blocked', dot: 'bg-warning' },
  { key: 'failed', dot: 'bg-destructive' },
  { key: 'pending', dot: 'bg-muted-foreground' },
];

function taskLegendStatus(node: SessionPlanNode): LegendStatusKey {
  if (node.status === 'done') return 'done';
  if (node.status === 'running') return 'running';
  if (node.status === 'failed') return 'failed';
  // Cancelled/archived tasks stay in the neutral pending bucket so the five
  // legend counts always add up to the total task count.
  if (node.status === 'cancelled' || node.status === 'archived') return 'pending';
  if (node.status === 'blocked' || isNodeBlocked(node)) return 'blocked';
  return 'pending';
}

function countLegendStatuses(tasks: SessionPlanNode[]): Record<LegendStatusKey, number> {
  const counts: Record<LegendStatusKey, number> = {
    done: 0,
    running: 0,
    blocked: 0,
    failed: 0,
    pending: 0,
  };
  for (const task of tasks) counts[taskLegendStatus(task)] += 1;
  return counts;
}

const NODE_WIDTH = 208;
// Node cards render fixed-height rows (title, meta, info, optional deps). Keep
// these heights in sync with the row classes in DagCanvas so the computed card
// and level heights always fit the full content without vertical clipping.
const NODE_CARD_PADDING_Y = 8; // py-2
const NODE_CARD_ROW_GAP = 4; // gap-1
const NODE_TITLE_ROW_HEIGHT = 20; // h-5
const NODE_META_ROW_HEIGHT = 24; // h-6 (badges add vertical padding)
const NODE_INFO_ROW_HEIGHT = 20; // h-5
const NODE_DEPS_ROW_HEIGHT = 24; // h-6 (chips add vertical padding)

function nodeCardHeight(hasDependencies: boolean): number {
  const rows = hasDependencies
    ? [NODE_TITLE_ROW_HEIGHT, NODE_META_ROW_HEIGHT, NODE_INFO_ROW_HEIGHT, NODE_DEPS_ROW_HEIGHT]
    : [NODE_TITLE_ROW_HEIGHT, NODE_META_ROW_HEIGHT, NODE_INFO_ROW_HEIGHT];
  return (
    NODE_CARD_PADDING_Y * 2 +
    rows.reduce((sum, height) => sum + height, 0) +
    (rows.length - 1) * NODE_CARD_ROW_GAP
  );
}

const NODE_BASE_HEIGHT = nodeCardHeight(false);
const H_GAP = 24;
const V_GAP = 44;
const PADDING = 16;
const MAX_VISIBLE_DEPS = 3;
const MIN_ZOOM = 0.5;
const MAX_ZOOM = 2;
const ZOOM_STEP = 0.25;

// Edge direction matches task semantics: `upstream` must finish before
// `downstream` can start.
interface DagEdge {
  upstream: number;
  downstream: number;
  onFailure: string;
}

interface LayoutNode {
  node: SessionPlanNode;
  level: number;
  x: number;
  y: number;
  width: number;
  height: number;
}

interface DagLayout {
  levels: LayoutNode[][];
  nodes: LayoutNode[];
  nodeById: Map<number, SessionPlanNode>;
  positions: Map<number, LayoutNode>;
  edges: DagEdge[];
  width: number;
  height: number;
}

function dependencyIds(node: SessionPlanNode): number[] {
  if (node.depends_on_session_ids && node.depends_on_session_ids.length > 0) {
    return node.depends_on_session_ids;
  }
  return (node.depends_on ?? []).map((dep) => dep.depends_on_session_id);
}

function collectEdges(tasks: SessionPlanNode[], planEdges?: SessionDependencyView[]): DagEdge[] {
  const taskIds = new Set(tasks.map((task) => task.session_id));
  const seen = new Set<string>();
  const edges: DagEdge[] = [];
  const add = (upstream: number, downstream: number, onFailure = 'block') => {
    if (!taskIds.has(upstream) || !taskIds.has(downstream) || upstream === downstream) return;
    const key = `${upstream}>${downstream}`;
    if (seen.has(key)) return;
    seen.add(key);
    edges.push({ upstream, downstream, onFailure });
  };

  for (const edge of planEdges ?? []) {
    add(edge.depends_on_session_id, edge.session_id, edge.on_failure);
  }
  for (const task of tasks) {
    for (const dep of task.depends_on ?? []) {
      add(dep.depends_on_session_id, task.session_id, dep.on_failure);
    }
    if (!task.depends_on || task.depends_on.length === 0) {
      for (const depId of task.depends_on_session_ids ?? []) {
        add(depId, task.session_id);
      }
    }
  }
  return edges;
}

function assignLevels(tasks: SessionPlanNode[], edges: DagEdge[]): Map<number, number> {
  const byId = new Map<number, SessionPlanNode>();
  for (const task of tasks) byId.set(task.session_id, task);

  const upstreamOf = new Map<number, number[]>();
  for (const edge of edges) {
    const list = upstreamOf.get(edge.downstream) ?? [];
    list.push(edge.upstream);
    upstreamOf.set(edge.downstream, list);
  }

  const levels = new Map<number, number>();
  const visiting = new Set<number>();

  const resolve = (id: number): number => {
    const cached = levels.get(id);
    if (cached !== undefined) return cached;
    if (!byId.has(id)) return 0;
    if (visiting.has(id)) return 0;
    visiting.add(id);
    const deps = (upstreamOf.get(id) ?? []).filter((depId) => byId.has(depId));
    const level = deps.length === 0 ? 0 : 1 + Math.max(...deps.map((depId) => resolve(depId)));
    visiting.delete(id);
    levels.set(id, level);
    return level;
  };

  for (const task of tasks) resolve(task.session_id);
  return levels;
}

function visibleDependencyIds(
  node: SessionPlanNode,
  edges: DagEdge[],
  nodeById: Map<number, SessionPlanNode>,
): number[] {
  const ids = new Set<number>();
  for (const id of dependencyIds(node)) {
    if (nodeById.has(id)) ids.add(id);
  }
  for (const edge of edges) {
    if (edge.downstream === node.session_id && nodeById.has(edge.upstream)) {
      ids.add(edge.upstream);
    }
  }
  return Array.from(ids);
}

function buildLayout(tasks: SessionPlanNode[], edges: DagEdge[]): DagLayout {
  const nodeById = new Map<number, SessionPlanNode>();
  for (const task of tasks) nodeById.set(task.session_id, task);

  const groups: SessionPlanNode[][] = [];
  if (tasks.length > 0) {
    const levelMap = assignLevels(tasks, edges);
    const maxLevel = Math.max(...Array.from(levelMap.values()));
    for (let level = 0; level <= maxLevel; level += 1) groups.push([]);
    for (const task of tasks) {
      groups[levelMap.get(task.session_id) ?? 0].push(task);
    }
    for (const group of groups) group.sort((a, b) => a.session_id - b.session_id);
  }

  const upstreamEdges = new Map<number, number[]>();
  for (const edge of edges) {
    const list = upstreamEdges.get(edge.downstream) ?? [];
    list.push(edge.upstream);
    upstreamEdges.set(edge.downstream, list);
  }

  // Place each level under the average horizontal center of its parents so
  // edges stay short and chains line up vertically instead of every row being
  // centered independently across the full canvas width.
  const levelTops: number[] = [];
  const levelHeights: number[] = [];
  let cursorY = PADDING;
  for (let level = 0; level < groups.length; level += 1) {
    const group = groups[level];
    const rowHeight = Math.max(
      ...group.map((node) =>
        nodeCardHeight(visibleDependencyIds(node, edges, nodeById).length > 0),
      ),
    );
    levelTops.push(cursorY);
    levelHeights.push(rowHeight);
    cursorY += rowHeight + V_GAP;
  }

  const levels: LayoutNode[][] = [];
  const placedById = new Map<number, LayoutNode>();

  for (let level = 0; level < groups.length; level += 1) {
    const group = groups[level];
    const height = levelHeights[level];
    const desired = group.map((node) => {
      const parentIds = level === 0 ? [] : (upstreamEdges.get(node.session_id) ?? []);
      const parentNodes = parentIds
        .map((id) => placedById.get(id))
        .filter((item): item is LayoutNode => Boolean(item));
      const desiredX =
        parentNodes.length > 0
          ? parentNodes.reduce((sum, item) => sum + item.x + item.width / 2, 0) /
              parentNodes.length -
            NODE_WIDTH / 2
          : 0;
      return { node, desiredX };
    });

    if (level > 0) {
      desired.sort((a, b) => a.desiredX - b.desiredX || a.node.session_id - b.node.session_id);
    }

    let nextFreeX = -Infinity;
    const placed: LayoutNode[] = desired.map(({ node, desiredX }, index) => {
      const naturalX = level === 0 ? PADDING + index * (NODE_WIDTH + H_GAP) : desiredX;
      const x = Math.max(PADDING, naturalX, nextFreeX);
      nextFreeX = x + NODE_WIDTH + H_GAP;
      const item: LayoutNode = {
        node,
        level,
        x,
        y: levelTops[level],
        width: NODE_WIDTH,
        height,
      };
      placedById.set(node.session_id, item);
      return item;
    });
    levels.push(placed);
  }

  const nodes = levels.flat();
  const positions = new Map<number, LayoutNode>();
  for (const item of nodes) positions.set(item.node.session_id, item);

  const width =
    Math.max(PADDING * 2 + NODE_WIDTH, ...nodes.map((item) => item.x + item.width + PADDING));
  const height =
    groups.length === 0
      ? PADDING * 2
      : PADDING * 2 +
        levelHeights.reduce((sum, value) => sum + value, 0) +
        Math.max(0, groups.length - 1) * V_GAP;

  return { levels, nodes, nodeById, positions, edges, width, height };
}

function collectChain(
  nodeId: number | null,
  edges: DagEdge[],
): { ancestors: Set<number>; descendants: Set<number> } {
  const ancestors = new Set<number>();
  const descendants = new Set<number>();
  if (nodeId === null) return { ancestors, descendants };

  const walkUp = (current: number) => {
    for (const edge of edges) {
      if (edge.downstream !== current) continue;
      if (ancestors.has(edge.upstream) || edge.upstream === nodeId) continue;
      ancestors.add(edge.upstream);
      walkUp(edge.upstream);
    }
  };
  const walkDown = (current: number) => {
    for (const edge of edges) {
      if (edge.upstream !== current) continue;
      if (descendants.has(edge.downstream) || edge.downstream === nodeId) continue;
      descendants.add(edge.downstream);
      walkDown(edge.downstream);
    }
  };
  walkUp(nodeId);
  walkDown(nodeId);
  return { ancestors, descendants };
}

function edgePath(from: LayoutNode, to: LayoutNode): string {
  const x1 = from.x + from.width / 2;
  const y1 = from.y + from.height;
  const x2 = to.x + to.width / 2;
  const y2 = to.y;
  if (y2 >= y1) {
    const midY = y1 + (y2 - y1) / 2;
    return `M ${x1} ${y1} C ${x1} ${midY}, ${x2} ${midY}, ${x2} ${y2}`;
  }
  // Defensive: cyclic data (backend rejects cycles) falls back to a side curve
  // so the edge is still visible instead of overlapping the nodes.
  const bulge = 36;
  return `M ${x1} ${y1} C ${x1 + bulge} ${y1 + bulge}, ${x2 + bulge} ${y2 - bulge}, ${x2} ${y2}`;
}

function isNodeBlocked(node: SessionPlanNode): boolean {
  const waitingIds = node.blocked_by?.length ? node.blocked_by : (node.waiting_on ?? []);
  return (
    node.blocked ||
    Boolean(node.blocked_reason) ||
    waitingIds.length > 0 ||
    node.dependencies_satisfied === false
  );
}

function nodeStateClass(node: SessionPlanNode, blocked: boolean): string {
  if (blocked) return 'border-warning/50 bg-warning/10 hover:bg-warning/15';
  if (node.status === 'running') return 'border-brand/40 bg-brand-soft hover:bg-brand-soft';
  if (node.status === 'done') return 'border-success/40 bg-warm-surface';
  if (node.status === 'failed') return 'border-destructive/40 bg-warm-surface';
  return 'border-warm-border bg-warm-surface';
}

function formatNodeUpdatedAt(value: string | undefined, locale: string): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  try {
    return date.toLocaleString(locale, {
      month: 'numeric',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  } catch {
    return date.toLocaleString();
  }
}

interface DagCanvasProps {
  layout: DagLayout;
  hoveredId: number | null;
  onHover: (id: number | null) => void;
  onOpen: (id: number) => void;
}

function DagCanvas({ layout, hoveredId, onHover, onOpen }: DagCanvasProps) {
  const { t, i18n } = useTranslation('bots');
  const rawId = useId();
  const markerId = `dag-arrow-${rawId.replace(/[^a-zA-Z0-9_-]/g, '')}`;
  const activeMarkerId = `${markerId}-active`;

  const { ancestors, descendants } = useMemo(
    () => collectChain(hoveredId, layout.edges),
    [hoveredId, layout.edges],
  );

  const highlightedNodes = useMemo(() => {
    const set = new Set<number>();
    if (hoveredId === null) return set;
    set.add(hoveredId);
    for (const id of ancestors) set.add(id);
    for (const id of descendants) set.add(id);
    return set;
  }, [hoveredId, ancestors, descendants]);

  return (
    <div
      className="relative"
      data-testid="bot-task-dag-graph"
      style={{ width: layout.width, height: layout.height }}
    >
      <svg
        className="pointer-events-none absolute inset-0"
        width={layout.width}
        height={layout.height}
        viewBox={`0 0 ${layout.width} ${layout.height}`}
        aria-hidden="true"
        data-testid="dag-edges"
      >
        <defs>
          <marker
            id={markerId}
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 9 5 L 0 9 z" className="fill-muted-foreground" />
          </marker>
          <marker
            id={activeMarkerId}
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 9 5 L 0 9 z" className="fill-brand" />
          </marker>
        </defs>
        {layout.edges.map((edge) => {
          const from = layout.positions.get(edge.upstream);
          const to = layout.positions.get(edge.downstream);
          if (!from || !to) return null;
          const active =
            hoveredId !== null &&
            highlightedNodes.has(edge.upstream) &&
            highlightedNodes.has(edge.downstream);
          const dimmed = hoveredId !== null && !active;
          return (
            <path
              key={`${edge.upstream}-${edge.downstream}`}
              data-testid={`dag-edge-${edge.upstream}-${edge.downstream}`}
              data-highlighted={active ? 'true' : undefined}
              data-dimmed={dimmed ? 'true' : undefined}
              d={edgePath(from, to)}
              fill="none"
              strokeWidth={2}
              strokeDasharray={edge.onFailure === 'continue' ? '5 4' : undefined}
              markerEnd={`url(#${active ? activeMarkerId : markerId})`}
              className={cn(
                'transition-colors',
                active ? 'stroke-brand' : 'stroke-muted-foreground/60',
                dimmed && 'opacity-30',
              )}
            />
          );
        })}
      </svg>

      {layout.levels.map((levelNodes, level) => {
        const levelTop = levelNodes[0]?.y ?? PADDING;
        const levelHeight = levelNodes[0]?.height ?? NODE_BASE_HEIGHT;
        return (
          <div
            key={level}
            data-testid={`dag-level-${level}`}
            className="absolute left-0"
            style={{
              top: levelTop,
              width: layout.width,
              height: levelHeight,
            }}
          >
            {levelNodes.map((layoutNode) => {
              const { node, x, width, height } = layoutNode;
              const depIds = visibleDependencyIds(node, layout.edges, layout.nodeById);
              const visibleDepIds = depIds.slice(0, MAX_VISIBLE_DEPS);
              const hiddenDepIds = depIds.slice(MAX_VISIBLE_DEPS);
              const waitingIds = node.blocked_by?.length
                ? node.blocked_by
                : (node.waiting_on ?? []);
              const blocked = isNodeBlocked(node);
              const blockedReasonKey =
                node.blocked_reason ||
                (node.blocked_by && node.blocked_by.length > 0
                  ? 'upstream_failed'
                  : 'waiting_dependencies');
              const inChain = hoveredId !== null && highlightedNodes.has(node.session_id);
              const dimmed = hoveredId !== null && !inChain;
              const progressText = node.latest_progress?.content?.trim() ?? '';
              const statusHint = node.ready
                ? t('dagView.readyHint')
                : node.auto_start
                  ? t('dagView.autoStartHint')
                  : t('dagView.noProgress');
              const tooltipParts = [
                `#${node.session_id} ${node.title}`,
                t(`status.task.${node.status}`, { defaultValue: node.status }),
                blocked
                  ? t(`dag.blockedReason.${blockedReasonKey}`, {
                      defaultValue: t('dag.blockedReason.blocked'),
                    })
                  : null,
                depIds.length > 0
                  ? `${t('taskPanel.dependsOn')}: ${depIds.map((id) => `#${id}`).join(', ')}`
                  : null,
              ].filter(Boolean);

              return (
                <Button
                  key={node.session_id}
                  type="button"
                  variant="ghost"
                  data-testid={`dag-node-${node.session_id}`}
                  data-level={level}
                  data-highlighted={inChain ? 'true' : undefined}
                  data-dimmed={dimmed ? 'true' : undefined}
                  aria-label={t('dagView.openSession', { id: node.session_id })}
                  title={tooltipParts.join(' · ')}
                  onClick={() => onOpen(node.session_id)}
                  onMouseEnter={() => onHover(node.session_id)}
                  onMouseLeave={() => onHover(null)}
                  onFocus={() => onHover(node.session_id)}
                  onBlur={() => onHover(null)}
                  style={{ left: x, top: 0, width, height }}
                  className={cn(
                    'absolute flex flex-col items-stretch justify-start gap-1 whitespace-normal rounded-md border px-2.5 py-2 text-left font-normal transition-colors focus-visible:ring-2 focus-visible:ring-brand',
                    nodeStateClass(node, blocked),
                    dimmed && 'opacity-40',
                    inChain && 'ring-2 ring-brand',
                  )}
                >
                  <span className="flex h-5 items-center gap-1.5">
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                      #{node.session_id}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                      {node.title}
                    </span>
                  </span>
                  <span className="flex h-6 items-center gap-1.5 text-[11px] text-muted-foreground">
                    <BotTaskTypeBadge type={node.task_type} />
                    <BotTaskStatusBadge status={node.status} />
                    <span
                      className="min-w-0 flex-1 truncate text-right"
                      data-testid={`dag-node-updated-${node.session_id}`}
                    >
                      {t('taskPanel.updatedAt', {
                        time: formatNodeUpdatedAt(node.last_activity_at, i18n.language),
                      })}
                    </span>
                  </span>
                  {blocked ? (
                    <span className="flex h-5 items-center gap-1 text-[11px] text-warning">
                      <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                      <span className="min-w-0 flex-1 truncate">
                        {t(`dag.blockedReason.${blockedReasonKey}`, {
                          defaultValue: t('dag.blockedReason.blocked'),
                        })}
                      </span>
                      {waitingIds.length > 0 && (
                        <span className="max-w-24 shrink-0 truncate text-muted-foreground">
                          {t('taskPanel.waitingOn', {
                            ids: waitingIds.map((id) => `#${id}`).join(', '),
                          })}
                        </span>
                      )}
                    </span>
                  ) : progressText ? (
                    <span
                      className="block h-5 truncate text-[11px] leading-5 text-muted-foreground"
                      data-testid={`dag-node-progress-${node.session_id}`}
                      title={progressText}
                    >
                      {t('dagView.progressLabel')}: {progressText}
                    </span>
                  ) : (
                    <span className="block h-5 truncate text-[11px] leading-5 text-muted-foreground">
                      {statusHint}
                    </span>
                  )}
                  {depIds.length > 0 && (
                    <span className="flex h-6 flex-nowrap items-center gap-1 overflow-hidden text-[11px] text-muted-foreground">
                      <span className="shrink-0">{t('taskPanel.dependsOn')}</span>
                      {visibleDepIds.map((depId) => (
                        <span
                          key={depId}
                          className="shrink-0 rounded bg-muted px-1 py-px font-mono tabular-nums"
                          title={layout.nodeById.get(depId)?.title}
                        >
                          #{depId}
                        </span>
                      ))}
                      {hiddenDepIds.length > 0 && (
                        <span
                          className="shrink-0 rounded bg-muted px-1 py-px font-mono tabular-nums"
                          data-testid={`dag-node-deps-more-${node.session_id}`}
                          title={hiddenDepIds
                            .map((id) => `#${id} ${layout.nodeById.get(id)?.title ?? ''}`.trim())
                            .join(', ')}
                        >
                          {t('dagView.moreDeps', { count: hiddenDepIds.length })}
                        </span>
                      )}
                    </span>
                  )}
                </Button>
              );
            })}
          </div>
        );
      })}
    </div>
  );
}

interface DagStageListProps {
  layout: DagLayout;
  onOpen: (id: number) => void;
  collapsedLevels: Set<number>;
  onToggleStage: (level: number) => void;
}

function DagStageList({
  layout,
  onOpen,
  collapsedLevels,
  onToggleStage,
}: DagStageListProps) {
  const { t, i18n } = useTranslation('bots');
  const idBase = useId().replace(/[^a-zA-Z0-9_-]/g, '');

  return (
    <div className="flex flex-col gap-3" data-testid="bot-task-dag-stages">
      {layout.levels.map((levelNodes, level) => {
        const nodes = [...levelNodes]
          .map((item) => item.node)
          .sort((a, b) => a.session_id - b.session_id);
        const collapsed = collapsedLevels.has(level);
        const panelId = `dag-stage-panel-${idBase}-${level}`;
        const metaParts: string[] = [];
        if (nodes.length > 1) metaParts.push(t('dagView.stageParallel', { count: nodes.length }));
        else metaParts.push(t('dagView.stageSingleTask', { count: nodes.length }));
        if (level > 0) metaParts.push(t('dagView.stageWaiting'));
        else if (nodes.length === 1) metaParts.push(t('dagView.stageStart'));

        return (
          <section
            key={level}
            data-testid={`dag-level-${level}`}
            className="flex flex-col gap-1.5"
          >
            <Button
              type="button"
              variant="ghost"
              data-testid={`dag-stage-toggle-${level}`}
              aria-expanded={!collapsed}
              aria-controls={panelId}
              aria-label={
                collapsed
                  ? t('dagView.expandStage', { index: level + 1 })
                  : t('dagView.collapseStage', { index: level + 1 })
              }
              onClick={() => onToggleStage(level)}
              className="flex h-auto w-full items-center justify-between gap-1 whitespace-normal rounded-md px-0.5 py-1 text-left font-normal transition-colors hover:bg-warm-muted"
            >
              <span className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                <ChevronDown
                  className={cn(
                    'h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform',
                    collapsed && '-rotate-90',
                  )}
                  aria-hidden="true"
                />
                <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-brand-soft px-1.5 font-mono text-[11px] tabular-nums text-brand">
                  {level + 1}
                </span>
                <span data-testid={`dag-stage-title-${level}`}>
                  {t('dagView.stageTitle', { index: level + 1 })}
                </span>
              </span>
              {metaParts.length > 0 && (
                <span
                  className="text-[11px] font-normal text-muted-foreground"
                  data-testid={`dag-stage-meta-${level}`}
                >
                  {metaParts.join(' · ')}
                </span>
              )}
            </Button>

            {!collapsed && (
              <div
                id={panelId}
                className="flex flex-col gap-1.5"
                data-testid={`dag-stage-panel-${level}`}
              >
              {nodes.map((node) => {
                const depIds = visibleDependencyIds(node, layout.edges, layout.nodeById);
                const visibleDepIds = depIds.slice(0, MAX_VISIBLE_DEPS);
                const hiddenDepIds = depIds.slice(MAX_VISIBLE_DEPS);
                const waitingIds = node.blocked_by?.length
                  ? node.blocked_by
                  : (node.waiting_on ?? []);
                const blocked = isNodeBlocked(node);
                const blockedReasonKey =
                  node.blocked_reason ||
                  (node.blocked_by && node.blocked_by.length > 0
                    ? 'upstream_failed'
                    : 'waiting_dependencies');
                const progressText = node.latest_progress?.content?.trim() ?? '';
                const statusHint = node.ready
                  ? t('dagView.readyHint')
                  : node.auto_start
                    ? t('dagView.autoStartHint')
                    : t('dagView.noProgress');
                const tooltipParts = [
                  `#${node.session_id} ${node.title}`,
                  t(`status.task.${node.status}`, { defaultValue: node.status }),
                  blocked
                    ? t(`dag.blockedReason.${blockedReasonKey}`, {
                        defaultValue: t('dag.blockedReason.blocked'),
                      })
                    : null,
                  depIds.length > 0
                    ? `${t('taskPanel.dependsOn')}: ${depIds.map((id) => `#${id}`).join(', ')}`
                    : null,
                ].filter(Boolean);

                return (
                  <Button
                    key={node.session_id}
                    type="button"
                    variant="ghost"
                    data-testid={`dag-node-${node.session_id}`}
                    data-level={level}
                    aria-label={t('dagView.openSession', { id: node.session_id })}
                    title={tooltipParts.join(' · ')}
                    onClick={() => onOpen(node.session_id)}
                    className={cn(
                      'flex h-auto w-full flex-col items-stretch justify-start gap-1 whitespace-normal rounded-md border px-2.5 py-2 text-left font-normal transition-colors hover:bg-warm-muted focus-visible:ring-2 focus-visible:ring-brand',
                      nodeStateClass(node, blocked),
                    )}
                  >
                    <span className="flex items-center gap-1.5">
                      <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                        #{node.session_id}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                        {node.title}
                      </span>
                      <BotTaskTypeBadge type={node.task_type} />
                      <BotTaskStatusBadge status={node.status} />
                    </span>
                    <span
                      className="truncate text-[11px] text-muted-foreground"
                      data-testid={`dag-node-updated-${node.session_id}`}
                    >
                      {t('taskPanel.updatedAt', {
                        time: formatNodeUpdatedAt(node.last_activity_at, i18n.language),
                      })}
                    </span>
                    {blocked ? (
                      <span className="flex items-center gap-1 text-[11px] text-warning">
                        <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                        <span className="min-w-0 flex-1 truncate">
                          {t(`dag.blockedReason.${blockedReasonKey}`, {
                            defaultValue: t('dag.blockedReason.blocked'),
                          })}
                        </span>
                        {waitingIds.length > 0 && (
                          <span className="shrink-0 text-muted-foreground">
                            {t('taskPanel.waitingOn', {
                              ids: waitingIds.map((id) => `#${id}`).join(', '),
                            })}
                          </span>
                        )}
                      </span>
                    ) : progressText ? (
                      <span
                        className="truncate text-[11px] text-muted-foreground"
                        data-testid={`dag-node-progress-${node.session_id}`}
                        title={progressText}
                      >
                        {t('dagView.progressLabel')}: {progressText}
                      </span>
                    ) : (
                      <span className="truncate text-[11px] text-muted-foreground">
                        {statusHint}
                      </span>
                    )}
                    {depIds.length > 0 && (
                      <span className="flex flex-nowrap items-center gap-1 overflow-hidden text-[11px] text-muted-foreground">
                        <span className="shrink-0">{t('taskPanel.dependsOn')}</span>
                        {visibleDepIds.map((depId) => (
                          <span
                            key={depId}
                            className="shrink-0 rounded bg-muted px-1 py-px font-mono tabular-nums"
                            title={layout.nodeById.get(depId)?.title}
                          >
                            #{depId}
                          </span>
                        ))}
                        {hiddenDepIds.length > 0 && (
                          <span
                            className="shrink-0 rounded bg-muted px-1 py-px font-mono tabular-nums"
                            data-testid={`dag-node-deps-more-${node.session_id}`}
                            title={hiddenDepIds
                              .map((id) => `#${id} ${layout.nodeById.get(id)?.title ?? ''}`.trim())
                              .join(', ')}
                          >
                            {t('dagView.moreDeps', { count: hiddenDepIds.length })}
                          </span>
                        )}
                      </span>
                    )}
                  </Button>
                );
              })}
              </div>
            )}
          </section>
        );
      })}
    </div>
  );
}

interface DagGraphProps {
  layout: DagLayout;
  onOpen: (id: number) => void;
}

function DagGraph({ layout, onOpen }: DagGraphProps) {
  const { t } = useTranslation('bots');
  const [zoom, setZoom] = useState(1);
  const [hoveredId, setHoveredId] = useState<number | null>(null);

  const zoomIn = () => setZoom((value) => Math.min(MAX_ZOOM, Number((value + ZOOM_STEP).toFixed(2))));
  const zoomOut = () => setZoom((value) => Math.max(MIN_ZOOM, Number((value - ZOOM_STEP).toFixed(2))));
  const resetZoom = () => setZoom(1);

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-1" data-testid="bot-task-dag-toolbar">
        <Button
          type="button"
          variant="outline"
          size="icon"
          aria-label={t('dagView.zoomOut')}
          data-testid="dag-zoom-out"
          disabled={zoom <= MIN_ZOOM}
          onClick={zoomOut}
        >
          <Minus className="h-4 w-4" aria-hidden="true" />
        </Button>
        <span
          className="min-w-10 text-center font-mono text-[11px] tabular-nums text-muted-foreground"
          data-testid="dag-zoom-level"
        >
          {Math.round(zoom * 100)}%
        </span>
        <Button
          type="button"
          variant="outline"
          size="icon"
          aria-label={t('dagView.zoomIn')}
          data-testid="dag-zoom-in"
          disabled={zoom >= MAX_ZOOM}
          onClick={zoomIn}
        >
          <Plus className="h-4 w-4" aria-hidden="true" />
        </Button>
        <Button
          type="button"
          variant="outline"
          size="icon"
          aria-label={t('dagView.zoomReset')}
          data-testid="dag-zoom-reset"
          disabled={zoom === 1}
          onClick={resetZoom}
        >
          <RotateCcw className="h-4 w-4" aria-hidden="true" />
        </Button>
      </div>

      <div
        className="overflow-auto rounded-md border border-warm-border bg-warm-canvas p-1"
        data-testid="bot-task-dag-scroll"
      >
        <div
          style={{ width: layout.width * zoom, height: layout.height * zoom }}
          data-testid="bot-task-dag-viewport"
        >
          <div
            className="relative origin-top-left"
            data-testid="bot-task-dag-graph-wrap"
            data-zoom={zoom}
            style={{
              width: layout.width,
              height: layout.height,
              transform: `scale(${zoom})`,
            }}
          >
            <DagCanvas layout={layout} hoveredId={hoveredId} onHover={setHoveredId} onOpen={onOpen} />
          </div>
        </div>
      </div>
    </div>
  );
}

export function BotTaskDagView({ botId }: BotTaskDagViewProps) {
  const { t } = useTranslation('bots');
  const navigate = useNavigate();
  const [graphOpen, setGraphOpen] = useState(false);
  const [statusFilter, setStatusFilter] = useState<LegendStatusKey | null>(null);
  const [collapsedLevels, setCollapsedLevels] = useState<Set<number>>(() => new Set());
  const { data: plan, isLoading } = useBotTaskPlan(botId);

  const tasks = useMemo(() => plan?.tasks ?? [], [plan]);
  const legendCounts = useMemo(() => countLegendStatuses(tasks), [tasks]);
  const filteredTasks = useMemo(
    () =>
      statusFilter === null
        ? tasks
        : tasks.filter((task) => taskLegendStatus(task) === statusFilter),
    [tasks, statusFilter],
  );
  const edges = useMemo(() => collectEdges(filteredTasks, plan?.edges), [filteredTasks, plan]);
  const layout = useMemo(() => buildLayout(filteredTasks, edges), [filteredTasks, edges]);

  const toggleStage = (level: number) => {
    setCollapsedLevels((prev) => {
      const next = new Set(prev);
      if (next.has(level)) next.delete(level);
      else next.add(level);
      return next;
    });
  };

  const toggleStatusFilter = (key: LegendStatusKey) => {
    setStatusFilter((prev) => (prev === key ? null : key));
  };

  if (isLoading) {
    return (
      <p className="p-1 text-xs text-muted-foreground" data-testid="bot-task-dag-view-loading">
        {t('dagView.loading')}
      </p>
    );
  }

  if (tasks.length === 0) {
    return (
      <div
        className="flex flex-col gap-1 p-1 text-xs text-muted-foreground"
        data-testid="bot-task-dag-view-empty"
      >
        <span className="font-medium text-foreground">{t('dagView.empty')}</span>
        <span>{t('dagView.emptyHint')}</span>
      </div>
    );
  }

  const openSession = (id: number) => {
    navigate(buildSessionRoute(id));
  };

  return (
    <div className="flex flex-col gap-3" data-testid="bot-task-dag-view">
      <div className="flex items-center justify-between gap-2">
        <span
          className="min-w-0 text-[11px] text-muted-foreground"
          data-testid="bot-task-dag-summary"
        >
          {statusFilter === null
            ? t('dagView.stageSummary', { count: tasks.length, stages: layout.levels.length })
            : t('dagView.filteredSummary', {
                label: t(`dagView.legend.${statusFilter}`),
                count: filteredTasks.length,
                total: tasks.length,
                stages: layout.levels.length,
              })}
        </span>
        {filteredTasks.length > 0 && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="dag-expand"
            aria-label={t('dagView.expand')}
            title={t('dagView.expand')}
            onClick={() => setGraphOpen(true)}
          >
            <Maximize2 className="h-4 w-4" aria-hidden="true" />
            {t('dagView.expand')}
          </Button>
        )}
      </div>

      <div
        className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground"
        data-testid="bot-task-dag-legend"
      >
        {LEGEND_ITEMS.map(({ key, dot }) => {
          const label = t(`dagView.legend.${key}`);
          const countText = t('dagView.legendCount', { label, count: legendCounts[key] });
          const active = statusFilter === key;
          return (
            <Button
              key={key}
              type="button"
              variant="ghost"
              data-testid={`bot-task-dag-legend-${key}`}
              aria-pressed={active}
              aria-label={countText}
              title={countText}
              onClick={() => toggleStatusFilter(key)}
              className={cn(
                'inline-flex h-auto items-center gap-1 whitespace-nowrap rounded-full border px-2 py-0.5 text-[11px] font-normal transition-colors',
                active
                  ? 'border-brand/50 bg-brand-soft text-foreground hover:bg-brand-soft hover:text-foreground'
                  : 'border-transparent bg-transparent text-muted-foreground hover:bg-warm-muted hover:text-foreground',
              )}
            >
              <span
                className={cn('inline-block h-2 w-2 shrink-0 rounded-full', dot)}
                aria-hidden="true"
              />
              <span>{label}</span>
              <span
                className="font-mono tabular-nums text-foreground"
                data-testid={`bot-task-dag-legend-count-${key}`}
              >
                {legendCounts[key]}
              </span>
            </Button>
          );
        })}
      </div>

      {filteredTasks.length === 0 ? (
        <div
          className="flex flex-col items-start gap-2 rounded-md border border-warm-border bg-warm-muted px-2.5 py-2 text-xs text-muted-foreground"
          data-testid="bot-task-dag-filter-empty"
        >
          <div className="flex flex-col gap-0.5">
            <span className="font-medium text-foreground">{t('dagView.filterEmpty')}</span>
            <span className="text-[11px]">{t('dagView.filterEmptyHint')}</span>
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="bot-task-dag-clear-filter"
            onClick={() => setStatusFilter(null)}
          >
            {t('dagView.clearFilter')}
          </Button>
        </div>
      ) : (
        <>
          {layout.edges.length === 0 && (
            <div
              className="flex items-start gap-1.5 rounded-md border border-warm-border bg-warm-muted px-2.5 py-2 text-xs text-muted-foreground"
              data-testid="bot-task-dag-no-dependencies"
            >
              <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <div className="flex flex-col gap-0.5">
                <span className="font-medium text-foreground">{t('dagView.noDependencies')}</span>
                <span className="text-[11px]">{t('dagView.noDependenciesHint')}</span>
              </div>
            </div>
          )}

          <DagStageList
            layout={layout}
            onOpen={openSession}
            collapsedLevels={collapsedLevels}
            onToggleStage={toggleStage}
          />
        </>
      )}

      <Dialog open={graphOpen} onOpenChange={setGraphOpen}>
        <DialogContent className="max-w-5xl">
          <DialogHeader>
            <DialogTitle>{t('dagView.fullscreenTitle')}</DialogTitle>
            <DialogDescription>{t('dagView.fullscreenDescription')}</DialogDescription>
          </DialogHeader>
          <DagGraph layout={layout} onOpen={openSession} />
        </DialogContent>
      </Dialog>
    </div>
  );
}
