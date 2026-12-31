import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Folder, File, ChevronRight, ChevronDown, Clapperboard, Loader2, RefreshCw, Search, X } from 'lucide-react';
import {
  keepPreviousData,
  useIsFetching,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useVirtualizer } from '@tanstack/react-virtual';
import { useTranslation } from 'react-i18next';
import { api } from '@/lib/api';
import type { TreeItem } from '@/types/api';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useWorkspacePanelStore, contentTargetForPath, isVideoProjectPath } from '@/stores/workspace-panel-store';
import { ArtifactPanelContainer } from './artifact-panel-container';

interface FileTreePanelProps {
  workspaceId: string;
}

/** Row height in px — every tree row is a fixed single line, so this is exact
 *  and the list needs no measurement pass. */
const ROW_HEIGHT = 22;

/** Below this many visible rows, mount them all (see CodeSurface for the same
 *  reasoning: windowing a screenful of rows is pure overhead). */
const VIRTUALIZE_THRESHOLD = 100;

/** File-name search hits one request per keystroke otherwise; 150ms is enough
 *  to coalesce typing without making the list feel laggy. */
const SEARCH_DEBOUNCE_MS = 150;

function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delayMs);
    return () => clearTimeout(timer);
  }, [value, delayMs]);
  return debounced;
}

function buildEndpoint(workspaceId: string, path: string): string {
  const base = `/sessions/${workspaceId}/tree/main`;
  return path ? `${base}?path=${encodeURIComponent(path)}` : base;
}

function treeQuery(workspaceId: string, path: string) {
  return {
    queryKey: ['tree', workspaceId, 'main', path],
    queryFn: async () => {
      const res = await api.get<{ path: string; items: TreeItem[] }>(
        buildEndpoint(workspaceId, path),
      );
      return res.items ?? [];
    },
    staleTime: 30_000,
  };
}

/** One rendered line of the tree: a real entry, or a placeholder for a
 *  directory that is loading or turned out to be empty. */
type Row =
  | { kind: 'item'; key: string; item: TreeItem; depth: number }
  | { kind: 'note'; key: string; depth: number; text: 'loading' | 'empty' };

/**
 * Flatten the expanded tree into a linear row list.
 *
 * The old panel recursed through `TreeNode` components, each holding its own
 * `useState` + `useQuery`. That is what made large directories expensive: every
 * entry in every expanded directory was a mounted component with a subscription,
 * whether or not it was on screen. Here expansion state and children live in the
 * panel, the tree is flattened once, and the list windows — so a 1000-entry
 * directory costs 1000 array entries and ~30 DOM nodes.
 */
function flatten(
  items: TreeItem[],
  depth: number,
  expanded: Set<string>,
  childrenOf: Map<string, TreeItem[] | undefined>,
  out: Row[],
) {
  for (const item of items) {
    out.push({ kind: 'item', key: item.path, item, depth });
    if (item.type !== 'dir' || !expanded.has(item.path)) continue;
    const kids = childrenOf.get(item.path);
    if (kids === undefined) {
      out.push({ kind: 'note', key: `${item.path}::loading`, depth: depth + 1, text: 'loading' });
    } else if (kids.length === 0) {
      out.push({ kind: 'note', key: `${item.path}::empty`, depth: depth + 1, text: 'empty' });
    } else {
      flatten(kids, depth + 1, expanded, childrenOf, out);
    }
  }
}

export function FileTreePanel({ workspaceId }: FileTreePanelProps) {
  const { t } = useTranslation('sessions');
  const queryClient = useQueryClient();
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [searchInput, setSearchInput] = useState('');
  const [view, setView] = useState<'files' | 'deliverables'>('files');
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const openViewer = useWorkspacePanelStore((s) => s.openContentViewer);
  const viewerTarget = useWorkspacePanelStore((s) => s.contentViewer[workspaceId] ?? null);
  const selectedPath =
    viewerTarget && 'path' in viewerTarget && viewerTarget.kind !== 'diff'
      ? viewerTarget.path
      : null;

  // Switching workspaces must not carry the previous tree's expansion state or
  // search text — both belong to a different worktree.
  useEffect(() => {
    setExpanded(new Set());
    setSearchInput('');
    setView('files');
  }, [workspaceId]);

  const root = useQuery({ ...treeQuery(workspaceId, ''), enabled: view === 'files' });

  const trimmedSearch = searchInput.trim();
  const debouncedSearch = useDebouncedValue(trimmedSearch, SEARCH_DEBOUNCE_MS);
  const searchResults = useQuery({
    // Namespaced separately from ['tree', …] so the tree prefix stays a clean
    // "everything for this workspace" invalidations target.
    queryKey: ['tree-search', workspaceId, debouncedSearch],
    queryFn: async () => {
      const res = await api.searchWorkspaceFiles(workspaceId, debouncedSearch, 200);
      return (res.files ?? []).filter((f) => !f.isDir);
    },
    enabled: debouncedSearch.length > 0,
    staleTime: 15_000,
    placeholderData: keepPreviousData,
  });

  const treeFetching = useIsFetching({ queryKey: ['tree', workspaceId] });
  const searchFetching = useIsFetching({ queryKey: ['tree-search', workspaceId] });
  const fetching = treeFetching + searchFetching > 0;

  // Invalidate rather than refetch the root alone: active queries include every
  // expanded directory (and, while searching, the search results), so a refresh
  // updates the whole view instead of just the top level.
  const refresh = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ['tree', workspaceId] });
    void queryClient.invalidateQueries({ queryKey: ['tree-search', workspaceId] });
    void queryClient.invalidateQueries({ queryKey: ['session-artifacts', workspaceId] });
  }, [queryClient, workspaceId]);

  // One query per expanded directory, driven by state rather than by a mounted
  // component per node. Children stay cached (and the rows stay stable) when a
  // directory is collapsed and re-expanded.
  const expandedPaths = useMemo(() => [...expanded].sort(), [expanded]);
  const childQueries = useQueries({
    queries: expandedPaths.map((p) => ({ ...treeQuery(workspaceId, p), enabled: view === 'files' })),
  });

  // Video projects keep their structured editor, but reached by context from
  // video-project/ rather than a standalone toolbar panel.
  const hasVideoProject = useMemo(
    () => (root.data ?? []).some((item) => isVideoProjectPath(item.path)),
    [root.data],
  );

  const childrenOf = useMemo(() => {
    const m = new Map<string, TreeItem[] | undefined>();
    expandedPaths.forEach((p, i) => m.set(p, childQueries[i]?.data));
    return m;
  }, [expandedPaths, childQueries]);

  const rows = useMemo(() => {
    const out: Row[] = [];
    flatten(root.data ?? [], 0, expanded, childrenOf, out);
    return out;
  }, [root.data, expanded, childrenOf]);

  const toggle = useCallback((path: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (!next.delete(path)) next.add(path);
      return next;
    });
  }, []);

  const windowed = rows.length > VIRTUALIZE_THRESHOLD;
  // TanStack Virtual's API returns functions the compiler can't memoize
  // safely; it documents skipping memoization for this hook as expected.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    getItemKey: (i) => rows[i].key,
    overscan: 15,
    enabled: windowed,
  });

  const renderRow = (row: Row) => {
    if (row.kind === 'note') {
      return (
        <div
          className="text-xs text-muted-foreground"
          style={{ paddingLeft: `${8 + row.depth * 16}px`, lineHeight: `${ROW_HEIGHT}px` }}
        >
          {row.text === 'loading' ? 'Loading…' : 'Empty'}
        </div>
      );
    }
    const { item } = row;
    const selected = item.type === 'file' && item.path === selectedPath;
    const isOpen = expanded.has(item.path);
    return (
      <div
        onClick={() =>
          item.type === 'dir'
            ? toggle(item.path)
            : openViewer(workspaceId, contentTargetForPath(item.path, item.name))
        }
        className={cn(
          'flex items-center gap-1 select-none cursor-pointer',
          selected ? 'bg-brand-soft' : 'hover:bg-accent',
        )}
        style={{ paddingLeft: `${8 + row.depth * 16}px`, height: `${ROW_HEIGHT}px` }}
      >
        {item.type === 'dir' ? (
          <>
            {isOpen ? (
              <ChevronDown className="h-3 w-3 text-muted-foreground shrink-0" />
            ) : (
              <ChevronRight className="h-3 w-3 text-muted-foreground shrink-0" />
            )}
            <Folder className="h-3.5 w-3.5 text-info shrink-0" />
          </>
        ) : (
          <>
            <span className="w-3 shrink-0" />
            <File className="h-3.5 w-3.5 text-muted-foreground shrink-0" />
          </>
        )}
        <span
          className={cn('text-xs truncate', selected ? 'font-medium text-brand' : 'text-foreground')}
        >
          {item.name}
        </span>
      </div>
    );
  };

  const searching = trimmedSearch.length > 0;

  const renderSearchBody = () => {
    // The debounce window counts as loading too, otherwise typing briefly shows
    // the previous query's hits as if they were the current ones.
    if (trimmedSearch !== debouncedSearch || searchResults.isFetching) {
      return (
        <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
          {t('panels.loading')}
        </div>
      );
    }
    if (searchResults.isError) {
      return (
        <div className="px-3 py-4 text-xs text-destructive">
          {t('panels.fileTree.searchFailed')}
        </div>
      );
    }
    const files = searchResults.data ?? [];
    if (files.length === 0) {
      return (
        <div className="flex items-center justify-center py-8 text-xs text-muted-foreground">
          {t('panels.fileTree.noMatches')}
        </div>
      );
    }
    return (
      <div className="flex-1 overflow-y-auto py-1">
        {files.map((f) => (
          <button
            key={f.path}
            type="button"
            title={f.path}
            onClick={() => openViewer(workspaceId, contentTargetForPath(f.path, f.name))}
            className="flex w-full flex-col gap-0.5 px-2 py-1 text-left hover:bg-accent"
          >
            <span className="flex min-w-0 items-center gap-1.5">
              <File className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="truncate text-xs text-foreground">{f.name}</span>
            </span>
            <span className="flex min-w-0 items-center gap-1.5">
              <span className="w-3.5 shrink-0" />
              <span className="truncate font-mono text-[11px] text-muted-foreground">
                {f.path}
              </span>
            </span>
          </button>
        ))}
      </div>
    );
  };

  const renderTreeBody = () => {
    if (root.isLoading) {
      return (
        <div className="flex items-center justify-center py-8 text-xs text-muted-foreground">
          Loading…
        </div>
      );
    }
    if (root.error) {
      return (
        <div className="px-3 py-4 text-xs text-destructive">
          {root.error instanceof Error ? root.error.message : 'Failed to load files'}
        </div>
      );
    }
    if (rows.length === 0) {
      return (
        <div className="flex items-center justify-center py-8 text-xs text-muted-foreground">
          Empty workspace
        </div>
      );
    }
    return (
      <div ref={scrollRef} className="flex-1 overflow-y-auto py-1">
        {windowed ? (
          <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
            {virtualizer.getVirtualItems().map((vi) => (
              <div
                key={vi.key}
                className="absolute left-0 top-0 w-full"
                style={{ height: vi.size, transform: `translateY(${vi.start}px)` }}
              >
                {renderRow(rows[vi.index])}
              </div>
            ))}
          </div>
        ) : (
          rows.map((row) => <div key={row.key}>{renderRow(row)}</div>)
        )}
      </div>
    );
  };

  return (
    <Tabs
      value={view}
      onValueChange={(v) => setView(v as 'files' | 'deliverables')}
      className="flex h-full min-h-0 flex-col bg-card"
    >
      <TabsList className="h-auto w-full shrink-0 justify-start gap-0 rounded-none border-b border-border px-1">
        <TabsTrigger value="files" className="flex-1 px-2 py-1 text-xs">
          {t('panels.fileTree.tabs.allFiles')}
        </TabsTrigger>
        <TabsTrigger value="deliverables" className="flex-1 px-2 py-1 text-xs">
          {t('panels.fileTree.tabs.deliverables')}
        </TabsTrigger>
      </TabsList>

      <TabsContent value="files" className="mt-0 flex min-h-0 flex-1 flex-col focus-visible:outline-none">
        <div className="flex shrink-0 items-center gap-1 border-b border-border px-2 py-1.5">
          <div className="relative min-w-0 flex-1">
            <Search
              className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
              aria-hidden="true"
            />
            <input
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape') setSearchInput('');
              }}
              placeholder={t('panels.fileTree.searchPlaceholder')}
              aria-label={t('panels.fileTree.searchPlaceholder')}
              autoComplete="off"
              spellCheck={false}
              className="w-full rounded-md border border-border bg-background py-1 pl-7 pr-7 text-xs outline-none focus:border-ring"
            />
            {searchInput && (
              <button
                type="button"
                onClick={() => setSearchInput('')}
                title={t('panels.fileTree.clearSearch')}
                aria-label={t('panels.fileTree.clearSearch')}
                className="absolute right-1.5 top-1/2 grid h-5 w-5 -translate-y-1/2 place-items-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            )}
          </div>
          {hasVideoProject && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => openViewer(workspaceId, { kind: 'video-project' })}
              title={t('videoProduct.editProject')}
              aria-label={t('videoProduct.editProject')}
              className="h-6 shrink-0 gap-1 px-1.5 text-xs text-muted-foreground hover:text-foreground"
            >
              <Clapperboard className="h-3.5 w-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">{t('videoProduct.editProject')}</span>
            </Button>
          )}
          <button
            type="button"
            onClick={refresh}
            title={t('panels.fileTree.refresh')}
            aria-label={t('panels.fileTree.refresh')}
            className="grid h-6 w-6 shrink-0 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
          >
            <RefreshCw
              className={cn('h-3.5 w-3.5', fetching && 'animate-spin')}
              aria-hidden="true"
            />
          </button>
        </div>
        {searching ? renderSearchBody() : renderTreeBody()}
      </TabsContent>

      <TabsContent value="deliverables" className="mt-0 min-h-0 flex-1 overflow-hidden focus-visible:outline-none">
        <ArtifactPanelContainer workspaceId={workspaceId} variant="viewer" />
      </TabsContent>
    </Tabs>
  );
}
