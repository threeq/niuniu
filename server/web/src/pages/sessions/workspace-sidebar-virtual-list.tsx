import { useRef, useState, useLayoutEffect } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { useNavigate } from '@tanstack/react-router';
import { Bot as BotIcon, ChevronDown, ChevronRight, Folder, FolderOpen, Layers, Plus, SquareArrowOutUpRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { WorkspaceCard } from './workspace-sidebar-card';
import { getProjectColorStyles } from '@/lib/project-color';
import { buildRows, type Row, type SessionVirtualListProps } from './workspace-sidebar-rows';

export type { Row, SessionVirtualListProps } from './workspace-sidebar-rows';

const VIRTUALIZE_THRESHOLD = 60;

export function SessionVirtualList(props: SessionVirtualListProps) {
  const { t } = useTranslation('sessions');
  const navigate = useNavigate();
  const listRef = useRef<HTMLDivElement | null>(null);
  const rows = buildRows(props);

  const isSelected = (id: string) => props.selectedIds?.has(Number(id)) ?? false;
  const isActive = (id: string) => String(props.activeSessionId) === String(id);

  const renderRow = (row: Row) => {
    if (row.kind === 'header') {
      const pcs = getProjectColorStyles(row.project.color);
      const canOpenProject = row.project.id >= 0;
      return (
        <div className="group flex items-center justify-between w-full py-2 px-1 rounded-md hover:bg-accent transition-colors">
          <button
            type="button"
            onClick={() => props.onToggleProjectExpand(row.projKey)}
            aria-expanded={row.expanded}
            className="flex items-center gap-1.5 min-w-0 flex-1 text-left"
          >
            {row.expanded ? (
              <FolderOpen className={cn('w-3.5 h-3.5 shrink-0', pcs.text)} aria-hidden />
            ) : (
              <Folder className="w-3.5 h-3.5 shrink-0 text-muted-foreground" aria-hidden />
            )}
            <span className={cn('text-xs font-semibold truncate', row.expanded ? pcs.text : 'text-muted-foreground')}>
              {row.project.name}
            </span>
          </button>
          <span className="flex items-center gap-1 shrink-0">
            {canOpenProject && props.onNewSessionInProject && (
              <button
                type="button"
                onClick={() => props.onNewSessionInProject?.(row.project)}
                aria-label={t('sidebar.newSessionInProject', { project: row.project.name })}
                title={t('sidebar.newSessionInProject', { project: row.project.name })}
                className="p-0.5 rounded text-muted-foreground opacity-0 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-warm-border hover:text-foreground transition-colors"
              >
                <Plus className="w-3.5 h-3.5" />
              </button>
            )}
            {canOpenProject && (
              <button
                type="button"
                onClick={() => navigate({ to: '/projects/$id', params: { id: String(row.project.id) } })}
                aria-label={t('sidebar.openProject')}
                title={t('sidebar.openProject')}
                className="p-0.5 rounded text-muted-foreground opacity-0 group-hover:opacity-100 focus-visible:opacity-100 hover:bg-warm-border hover:text-foreground transition-colors"
              >
                <SquareArrowOutUpRight className="w-3.5 h-3.5" />
              </button>
            )}
            <span className="text-[11px] text-muted-foreground font-mono tabular-nums">{row.count}</span>
          </span>
        </div>
      );
    }
    if (row.kind === 'subgroup') {
      return (
        <div data-testid={`session-subgroup-${row.projectId}-${row.botId ?? 'plain'}`}>
          <button
            type="button"
            onClick={() => props.onToggleSubgroupCollapse(row.projKey, row.groupKey)}
            aria-expanded={!row.collapsed}
            aria-label={t(row.collapsed ? 'sidebar.group.expand' : 'sidebar.group.collapse', { label: row.label })}
            title={t(row.collapsed ? 'sidebar.group.expand' : 'sidebar.group.collapse', { label: row.label })}
            className="flex w-full items-center gap-1.5 px-1 py-1 rounded text-[11px] font-medium text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
          >
            {row.collapsed ? (
              <ChevronRight className="w-3 h-3 shrink-0" aria-hidden />
            ) : (
              <ChevronDown className="w-3 h-3 shrink-0" aria-hidden />
            )}
            {row.botId != null ? (
              <BotIcon className="w-3 h-3 shrink-0 text-brand" aria-hidden />
            ) : (
              <Layers className="w-3 h-3 shrink-0" aria-hidden />
            )}
            <span className="min-w-0 flex-1 truncate text-left">{row.label}</span>
            <span className="shrink-0 font-mono tabular-nums text-[10px]">{row.count}</span>
          </button>
        </div>
      );
    }
    if (row.depth === 0) {
      return (
        <div className="flex items-start">
          {row.hasChildren ? (
            <button
              type="button"
              onClick={() => props.onToggleParentCollapse(row.parentId)}
              aria-expanded={!row.collapsed}
              aria-label={t(row.collapsed ? 'sidebar.tree.expand' : 'sidebar.tree.collapse')}
              className="shrink-0 mt-2 p-0.5 rounded text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
            >
              {row.collapsed ? <ChevronRight className="w-3 h-3" /> : <ChevronDown className="w-3 h-3" />}
            </button>
          ) : (
            <span className="w-4 shrink-0" aria-hidden />
          )}
          <div className="flex-1 min-w-0">
            <WorkspaceCard
              ws={row.ws}
              project={row.project}
              isActive={isActive(String(row.ws.id))}
              selectMode={props.selectMode}
              selected={isSelected(String(row.ws.id))}
              onToggleSelect={props.onToggleSelect}
            />
          </div>
        </div>
      );
    }
    return (
      <div className="ml-4 flex items-stretch">
        <div className="relative w-5 shrink-0" aria-hidden>
          <span className={cn('absolute top-0 left-2 w-px bg-warm-border', row.isLast ? 'h-1/2' : 'h-full')} />
          <span className="absolute top-1/2 left-2 right-0 h-px bg-warm-border" />
        </div>
        <div className="flex-1 min-w-0">
          <WorkspaceCard
            ws={row.ws}
            project={row.project}
            isActive={isActive(String(row.ws.id))}
            selectMode={props.selectMode}
            selected={isSelected(String(row.ws.id))}
            onToggleSelect={props.onToggleSelect}
          />
        </div>
      </div>
    );
  };

  const { scrollRef } = props;
  const [viewportH, setViewportH] = useState(0);
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    setViewportH(el.clientHeight);
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => setViewportH(el.clientHeight));
    ro.observe(el);
    return () => ro.disconnect();
  }, [scrollRef]);

  const windowed = viewportH > 0 && rows.length > VIRTUALIZE_THRESHOLD;

  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => props.scrollRef.current,
    estimateSize: () => 48,
    overscan: 10,
    getItemKey: (i) => rows[i].key,
    scrollMargin: listRef.current?.offsetTop ?? 0,
    enabled: windowed,
  });

  if (!windowed) {
    return (
      <div ref={listRef} className="px-3">
        {rows.map((row) => (
          <div key={row.key} className={row.kind === 'header' ? 'py-1 border-b border-warm-border/40' : 'py-0.5'}>
            {renderRow(row)}
          </div>
        ))}
      </div>
    );
  }

  const items = virtualizer.getVirtualItems();
  return (
    <div ref={listRef} className="px-3">
      <div style={{ height: virtualizer.getTotalSize(), position: 'relative', width: '100%' }}>
        {items.map((vi) => {
          const row = rows[vi.index];
          return (
            <div
              key={vi.key}
              data-index={vi.index}
              ref={virtualizer.measureElement}
              style={{
                position: 'absolute',
                top: 0,
                left: 0,
                width: '100%',
                transform: `translateY(${vi.start - virtualizer.options.scrollMargin}px)`,
              }}
              className={row.kind === 'header' ? 'py-1 border-b border-warm-border/40' : 'py-0.5'}
            >
              {renderRow(row)}
            </div>
          );
        })}
      </div>
    </div>
  );
}
