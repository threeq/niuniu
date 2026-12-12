import { Suspense, lazy, useCallback, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Download, Loader2, PackagePlus, RefreshCw, Save, Send, X } from 'lucide-react';
import { api, ApiError } from '@/lib/api';
import { cn } from '@/lib/utils';
import { fetchFileWithProgress, saveBlobToLocal } from '@/lib/download-file';
import { Button } from '@/components/ui/button';
import { getFileContentUrl } from '@/lib/workspace-file-url';
import { useThemeStore } from '@/stores/theme-store';
import {
  useWorkspacePanelStore,
  type ContentViewerTarget,
} from '@/stores/workspace-panel-store';
import { useWorkspaceComments, isPending } from '@/lib/hooks/use-workspace-comments';
import { useWorkspaceDiff } from '@/lib/hooks/use-workspace-diff';
import { useCanvasBridge } from '@/hooks/use-canvas-bridge';
import type { WorkspaceComment } from '@/types/api';
import type { CanvasExporter } from '@/components/canvas/embedded-canvas-panel';
import { isMarkdownFile, isTextLikeFile, extOf, RICH_PREVIEW_EXTS } from '@/lib/file-type';
import { FilePreview } from '../components/file-preview';
import { DiffPane } from './changes-panel';
import { CodeFileView } from './code-file-view';
import { DiffViewer } from './diff-viewer';
import type { ComposeTarget } from './diff-comments';
import { checkpointApi } from '@/lib/api';

// The diagram editors are heavy; only pull them in when a diagram is opened.
const ExcalidrawCanvas = lazy(() => import('@/components/canvas/excalidraw-canvas'));
const DrawioCanvas = lazy(() => import('@/components/canvas/drawio-canvas'));

type ViewMode = 'unified' | 'split';

interface ContentViewerPanelProps {
  workspaceId: string;
  target: ContentViewerTarget;
}

function baseName(path: string): string {
  const parts = path.split('/');
  return parts[parts.length - 1] || path;
}

// A /tree/main path for a worktree file looks like `.worktrees/<name>/<rel>`.
// Resolving it yields the repo (worktree) name + worktree-relative path, which
// the comment API (repo/file_path) and the source-persist API both need.
function resolveWorktreePath(path: string): { worktree: string; relPath: string } | null {
  const m = path.match(/^\.worktrees\/([^/]+)\/(.+)$/);
  if (!m) return null;
  return { worktree: m[1], relPath: m[2] };
}

// The last path segment of an absolute worktree path is the `.worktrees` subdir
// (handles both `/` and `\` separators).
function worktreeSubdir(worktreePath: string): string {
  const parts = worktreePath.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? '';
}

async function fetchRawText(workspaceId: string, path: string): Promise<string> {
  const res = await fetch(getFileContentUrl(workspaceId, path, 'raw'), { credentials: 'include' });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.text();
}

/**
 * ContentViewerPanel is the central reading area between chat and the right-side
 * panels. It renders exactly one target — a file (previewed or commentable), a
 * git diff, or an editable diagram — replacing the old file modal + changes
 * focus mode.
 */
export function ContentViewerPanel({ workspaceId, target }: ContentViewerPanelProps) {
  const { t } = useTranslation('workspaces');
  const closeViewer = useWorkspacePanelStore((s) => s.closeContentViewer);
  // Refresh bumps a counter that file bodies watch: clicking it must re-fetch
  // the file from disk, not serve the previous render (query cache / browser
  // HTTP cache would otherwise show stale content after the agent edits it).
  const [refreshTick, setRefreshTick] = useState(0);
  const refresh = useCallback(() => setRefreshTick((n) => n + 1), []);

  const path = 'path' in target ? target.path : '';
  // The header shows the full workspace-relative path: a bare file name is
  // ambiguous — different directories hold same-named files. The directory
  // part renders dimmed and ellipsizes first, so the file name survives
  // tight widths.
  const dirEnd = path.lastIndexOf('/');
  const dirPart = dirEnd >= 0 ? path.slice(0, dirEnd + 1) : '';
  const filePart = dirEnd >= 0 ? path.slice(dirEnd + 1) : path;

  return (
    <div className="flex h-full min-w-0 flex-col bg-card">
      {/* Header: path/title + per-kind actions + close */}
      <div className="flex h-8 shrink-0 items-center gap-2 border-b border-border px-3">
        <span className="flex min-w-0 flex-1 items-center font-mono text-xs" title={path}>
          {dirPart && <span className="min-w-0 truncate text-muted-foreground">{dirPart}</span>}
          <span className="shrink-0 text-foreground">{filePart}</span>
        </span>
        {target.kind === 'commit-diff' && (
          <span
            className="shrink-0 rounded-md bg-muted px-1.5 py-px font-mono text-[10px] text-muted-foreground"
            title={target.commit}
          >
            {target.shortHash}
          </span>
        )}
        {/* Files and diagrams (excalidraw/drawio) can be submitted as an
            artifact or downloaded straight from the viewer header. */}
        {(target.kind === 'file' || target.kind === 'canvas' || target.kind === 'drawio') && (
          <FileHeaderActions workspaceId={workspaceId} path={path} name={baseName(path)} />
        )}
        {target.kind === 'file' && (
          <button
            type="button"
            onClick={refresh}
            aria-label={t('contentViewer.refresh')}
            title={t('contentViewer.refresh')}
            className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
          >
            <RefreshCw className="h-4 w-4" />
          </button>
        )}
        <button
          type="button"
          onClick={() => closeViewer(workspaceId)}
          aria-label={t('filePreview.close')}
          title={t('filePreview.close')}
          className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      {/* Body — children own their scroll so per-view scrollbars stay pinned. */}
      <div className="min-h-0 flex-1 overflow-hidden">
        {target.kind === 'file' && (
          <FileBody
            workspaceId={workspaceId}
            path={path}
            jumpToLine={target.line}
            refreshTick={refreshTick}
          />
        )}
        {target.kind === 'diff' && (
          <CodeView workspaceId={workspaceId} repo={target.repo} relPath={path} allowDiff showDownload />
        )}
        {target.kind === 'commit-diff' && (
          <CommitDiffBody
            workspaceId={workspaceId}
            repo={target.repo}
            worktree={target.worktree}
            commit={target.commit}
            path={path}
          />
        )}
        {target.kind === 'checkpoint-diff' && (
          <CheckpointDiffBody
            workspaceId={workspaceId}
            checkpointId={target.checkpointId}
            path={path}
            repoName={target.repoName}
          />
        )}
        {target.kind === 'canvas' && (
          <DiagramEditor workspaceId={workspaceId} path={path} kind="canvas" />
        )}
        {target.kind === 'drawio' && (
          <DiagramEditor workspaceId={workspaceId} path={path} kind="drawio" />
        )}
      </div>
    </div>
  );
}

/** File body: commentable code view when it's a text file in a worktree, else
 *  the generic type-dispatched preview. */
function FileBody({
  workspaceId,
  path,
  jumpToLine,
  refreshTick,
}: {
  workspaceId: string;
  path: string;
  /** 1-based line to reveal, when opened from a content-search hit. */
  jumpToLine?: number;
  /** Bumped by the header refresh button; re-fetches the file from disk. */
  refreshTick: number;
}) {
  const wt = resolveWorktreePath(path);
  // Comments anchor on (repo, file_path). Worktree files use the worktree name
  // as repo + the worktree-relative path; workspace-root files (e.g. .mcp.json,
  // CLAUDE.md) use an empty repo + their workspace-relative path. Both are
  // commentable and can be sent to the agent, so any text-viewable file — in a
  // worktree or at the workspace root — supports annotations.
  const repo = wt ? wt.worktree : '';
  const relPath = wt ? wt.relPath : path;

  // Markdown gets a rendered-preview / raw-source toggle; the source side is a
  // commentable full-file view, so markdown too can be annotated.
  if (isMarkdownFile(path)) {
    return (
      <MarkdownFileBody
        workspaceId={workspaceId}
        path={path}
        repo={repo}
        relPath={relPath}
        jumpToLine={jumpToLine}
        refreshTick={refreshTick}
      />
    );
  }
  // Any other text/code file (json, config, code, …) becomes a commentable
  // full-file view; rich formats (images/pdf/office) fall back to the
  // type-dispatched preview. `allowDiff={false}` keeps it a plain content view.
  if (isTextLikeFile(path)) {
    return (
      <CodeView
        workspaceId={workspaceId}
        repo={repo}
        relPath={relPath}
        rawPath={path}
        allowDiff={false}
        jumpToLine={jumpToLine}
        refreshTick={refreshTick}
      />
    );
  }
  return (
    <div className="h-full overflow-auto">
      {/* The `_ts` param cache-busts the browser's `max-age=3600` on the raw
          endpoint so a refresh after the agent edits the file re-downloads it;
          the key remounts the (stateful) type-dispatched renderer clean. */}
      <FilePreview
        key={refreshTick}
        workspaceId={workspaceId}
        path={path}
        cacheBust={refreshTick > 0 ? refreshTick : undefined}
      />
    </div>
  );
}

/** Checkpoint diff body: one file's diff inside a hidden-ref checkpoint step. The
 *  step's per-file diffs (parent..snapshot) are fetched once by checkpoint row id
 *  and cached; this selects the requested file and renders it read-only (no inline
 *  comments — a checkpoint is a historical snapshot, not the live worktree). */
function CheckpointDiffBody({
  workspaceId,
  checkpointId,
  path,
  repoName,
}: {
  workspaceId: string;
  checkpointId: number;
  path: string;
  repoName: string;
}) {
  const { t } = useTranslation('workspaces');
  const { data, isLoading, error } = useQuery({
    queryKey: ['checkpoint-diff', workspaceId, checkpointId],
    queryFn: () => checkpointApi.diff(workspaceId, checkpointId),
    staleTime: 60_000,
  });
  if (isLoading) return <CenterNote>{t('panels.loading')}</CenterNote>;
  if (error) return <CenterNote>{t('panels.changes.diff.loadError')}</CenterNote>;
  const fd = data?.files.find((f) => f.path === path);
  if (!fd) return <CenterNote>{t('panels.changes.diff.noDiff')}</CenterNote>;
  return (
    <div className="h-full overflow-auto">
      <DiffViewer fileDiff={fd} repoName={repoName} mode="unified" disableCollapse />
    </div>
  );
}

/** Commit diff body: one file's diff as introduced by a specific commit. Read-only
 *  — the commit is a historical snapshot, not the live worktree that review
 *  comments anchor to. Shares its query key with the Changes panel's commit
 *  history view, so expanding a commit warms the cache this body reads. */
function CommitDiffBody({
  workspaceId,
  repo,
  worktree,
  commit,
  path,
}: {
  workspaceId: string;
  /** Repository display name (DiffViewer breadcrumb). */
  repo: string;
  /** Worktree directory name — what the commit endpoints address. */
  worktree: string;
  commit: string;
  path: string;
}) {
  const { t } = useTranslation('workspaces');
  const { data, isLoading, error } = useQuery({
    queryKey: ['tree-commit-diff', workspaceId, worktree, commit],
    queryFn: () => api.getWorktreeCommitDiff(workspaceId, worktree, commit),
    staleTime: 5 * 60_000,
  });
  if (isLoading) return <CenterNote>{t('panels.loading')}</CenterNote>;
  if (error) return <CenterNote>{t('panels.changes.diff.loadError')}</CenterNote>;
  const fd = (data ?? []).find((f) => f.path === path || f.old_path === path);
  if (!fd) return <CenterNote>{t('panels.changes.diff.noDiff')}</CenterNote>;
  return (
    <div className="h-full overflow-auto">
      <DiffViewer fileDiff={fd} repoName={repo} mode="unified" />
    </div>
  );
}

/** 提交为产物 + 下载 — carried over from the retired file modal header. */
/** Download one workspace file (raw bytes) with progress + completion toast.
 *  Shared by the viewer header and the diff view's own toolbar so a diff can
 *  download the underlying file without switching to the file tab. */
function FileDownloadButton({
  workspaceId,
  path,
  name,
}: {
  workspaceId: string;
  path: string;
  name: string;
}) {
  const { t } = useTranslation('workspaces');
  // Download feedback: the bare `<a download>` this replaces gave the webview
  // no signal at all — no progress, no completion, no failure.
  const [downloading, setDownloading] = useState(false);
  const [progress, setProgress] = useState(100);

  const handleDownload = async () => {
    if (downloading) return;
    setDownloading(true);
    setProgress(100);
    try {
      // Built at CLICK time with a cache-buster: the raw endpoint sets
      // max-age=3600 and some webviews ignore fetch's cache mode for
      // subresources, so a render-time URL could still hand back the previous
      // version of the file.
      const url = `${getFileContentUrl(workspaceId, path, 'raw')}&_ts=${Date.now()}`;
      const blob = await fetchFileWithProgress(url, setProgress);
      saveBlobToLocal(blob, name);
      toast.success(t('filePreview.downloadDone', { name }));
    } catch {
      toast.error(t('filePreview.downloadFailed'));
    } finally {
      setDownloading(false);
    }
  };

  return (
    <Button
      variant="outline"
      size="sm"
      className="h-6 shrink-0 gap-1 px-2 text-xs"
      onClick={handleDownload}
      disabled={downloading}
      title={t('filePreview.download')}
      aria-label={t('filePreview.download')}
    >
      {downloading ? (
        <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
      ) : (
        <Download className="h-3.5 w-3.5" aria-hidden="true" />
      )}
      <span className="hidden sm:inline">
        {downloading
          ? progress < 100
            ? `${progress}%`
            : t('filePreview.downloading')
          : t('filePreview.download')}
      </span>
    </Button>
  );
}

function FileHeaderActions({
  workspaceId,
  path,
  name,
}: {
  workspaceId: string;
  path: string;
  name: string;
}) {
  const { t } = useTranslation('workspaces');
  const queryClient = useQueryClient();
  const [submitting, setSubmitting] = useState(false);

  const handleSubmitArtifact = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      await api.post(`/workspaces/${workspaceId}/artifacts`, { path, title: name });
      await queryClient.invalidateQueries({ queryKey: ['workspace-artifacts', workspaceId] });
      toast.success(t('filePreview.submitArtifactDone', { name }));
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : t('filePreview.submitArtifactFailed');
      toast.error(msg || t('filePreview.submitArtifactFailed'));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        className="h-6 shrink-0 gap-1 px-2 text-xs"
        onClick={handleSubmitArtifact}
        disabled={submitting}
      >
        <PackagePlus className="h-3.5 w-3.5" aria-hidden="true" />
        <span className="hidden sm:inline">{t('filePreview.submitArtifact')}</span>
      </Button>
      <FileDownloadButton workspaceId={workspaceId} path={path} name={name} />
    </>
  );
}

/** A small unified/split toggle shared by the diff + commentable-file views. */
function ViewModeToggle({ mode, onChange }: { mode: ViewMode; onChange: (m: ViewMode) => void }) {
  const { t } = useTranslation('workspaces');
  return (
    <div className="flex rounded-lg bg-muted p-0.5 text-[11.5px]">
      {(['unified', 'split'] as ViewMode[]).map((m) => (
        <button
          key={m}
          type="button"
          onClick={() => onChange(m)}
          className={cn(
            'rounded-md px-2.5 py-1 transition-colors',
            mode === m
              ? 'bg-background font-medium text-foreground shadow-sm'
              : 'text-muted-foreground hover:text-foreground',
          )}
        >
          {t(m === 'unified' ? 'panels.changes.viewUnified' : 'panels.changes.viewSplit')}
        </button>
      ))}
    </div>
  );
}

/** Per-file comment queue wiring shared by the code view and the markdown
 *  source view: filters the workspace comments to this file and exposes
 *  queue/send/send-all handlers with the same toasts. */
function useFileCommentActions(workspaceId: string, repo: string, relPath: string) {
  const { t } = useTranslation('workspaces');
  const { comments, queueComment, sendComment, sendAllPending, setResolved } =
    useWorkspaceComments(workspaceId);
  // The Changes-panel "resolved N/M" chip hides resolved comments here, so the
  // threads left in the viewer (diff lines, file view, outdated banner) are the
  // open ones. Counts on the toolbar/tree keep reading the full list upstream.
  const hideResolved = useWorkspacePanelStore(
    (s) => s.hideResolvedComments?.[workspaceId] ?? false,
  );
  const fileComments = comments
    .filter((c) => c.repo === repo && c.file_path === relPath)
    .filter((c) => !hideResolved || !c.resolved);
  const pendingCount = fileComments.filter(isPending).length;
  const [sendingAll, setSendingAll] = useState(false);

  // A ComposeTarget carries the side and, for a deleted line, the client-side
  // snapshot the server cannot take itself (the old side is not on disk).
  const toInput = (target: ComposeTarget, content: string) => ({
    repo,
    file_path: relPath,
    line_number: target.line,
    content,
    side: target.side,
    context_lines: target.context ? JSON.stringify(target.context) : undefined,
  });

  const handleQueue = (target: ComposeTarget, content: string) =>
    queueComment(toInput(target, content)).then(() => {
      toast.success(t('panels.changes.comments.queued'));
    });
  const handleSend = (target: ComposeTarget, content: string) =>
    sendComment(toInput(target, content)).then(() => {
      toast.success(t('panels.changes.comments.sentOne'));
    });
  const handleSetResolved = (commentId: number, resolved: boolean) =>
    setResolved(commentId, resolved).then(() => {
      toast.success(
        t(
          resolved
            ? 'panels.changes.comments.verdict.markedResolved'
            : 'panels.changes.comments.verdict.reopened',
        ),
      );
    });
  const handleSendAll = async () => {
    setSendingAll(true);
    try {
      const { sent, failed } = await sendAllPending();
      if (failed > 0) toast.error(t('panels.changes.comments.sentPartial', { sent, failed }));
      else toast.success(t('panels.changes.comments.sentAll', { count: sent }));
    } finally {
      setSendingAll(false);
    }
  };

  return {
    fileComments,
    pendingCount,
    sendingAll,
    handleQueue,
    handleSend,
    handleSetResolved,
    handleSendAll,
  };
}

/** The "send N queued comments to agent" button; renders nothing when empty.
 *  Compact: icon + count, full label in the tooltip/aria-label. */
function SendQueueButton({
  pendingCount,
  sending,
  onClick,
}: {
  pendingCount: number;
  sending: boolean;
  onClick: () => void;
}) {
  const { t } = useTranslation('workspaces');
  if (pendingCount === 0) return null;
  const label = t('panels.changes.comments.sendQueue', { count: pendingCount });
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      className="h-6 gap-1 rounded-full px-2 text-[11px] font-medium text-muted-foreground hover:text-foreground"
      onClick={onClick}
      disabled={sending}
      title={label}
      aria-label={label}
    >
      <Send className="h-3 w-3" />
      <span className="tabular-nums">{pendingCount}</span>
    </Button>
  );
}

type MarkdownMode = 'preview' | 'source';

/** Markdown body: a rendered-preview / raw-source toggle. Preview reuses the
 *  rich markdown renderer; source is the same commentable full-file view as
 *  code, so markdown source can be annotated and sent to the agent. */
function MarkdownFileBody({
  workspaceId,
  path,
  repo,
  relPath,
  jumpToLine,
  refreshTick,
}: {
  workspaceId: string;
  path: string;
  repo: string;
  relPath: string;
  jumpToLine?: number;
  /** Bumped by the header refresh button; re-fetches the file from disk. */
  refreshTick: number;
}) {
  const { t } = useTranslation('workspaces');
  // A content-search hit points at a line of SOURCE, which the rendered preview
  // has no way to show — so open markdown on the source side when jumping.
  const [mode, setMode] = useState<MarkdownMode>(jumpToLine ? 'source' : 'preview');
  const {
    fileComments,
    pendingCount,
    sendingAll,
    handleQueue,
    handleSend,
    handleSetResolved,
    handleSendAll,
  } = useFileCommentActions(workspaceId, repo, relPath);

  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-border bg-card px-3 py-1.5">
        <div className="flex rounded-lg bg-muted p-0.5 text-[11.5px]">
          {(['preview', 'source'] as MarkdownMode[]).map((m) => (
            <button
              key={m}
              type="button"
              onClick={() => setMode(m)}
              className={cn(
                'rounded-md px-2.5 py-1 transition-colors',
                mode === m
                  ? 'bg-background font-medium text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {t(m === 'preview' ? 'contentViewer.viewPreview' : 'contentViewer.viewSource')}
            </button>
          ))}
        </div>
        <div className="ml-auto flex items-center gap-2">
          <SendQueueButton pendingCount={pendingCount} sending={sendingAll} onClick={handleSendAll} />
        </div>
      </div>
      <div className="min-h-0 flex-1">
        {mode === 'preview' ? (
          <div className="h-full overflow-auto">
            {/* `_ts` cache-bust + key: see FileBody's FilePreview comment. */}
            <FilePreview
              key={refreshTick}
              workspaceId={workspaceId}
              path={path}
              cacheBust={refreshTick > 0 ? refreshTick : undefined}
            />
          </div>
        ) : (
          <FileContentBody
            workspaceId={workspaceId}
            rawPath={path}
            repo={repo}
            relPath={relPath}
            comments={fileComments}
            onQueue={handleQueue}
            onSend={handleSend}
            onSetResolved={handleSetResolved}
            jumpToLine={jumpToLine}
            refreshTick={refreshTick}
          />
        )}
      </div>
    </div>
  );
}

type CodeMode = 'diff' | 'file' | 'preview';

/**
 * CodeView renders a repo file as a diff and/or its full content, with a
 * GitHub-style toggle between the two (when the file has a diff) and shared
 * per-line comment queue/send. Both modes flow through the DiffViewer, so the
 * horizontal scrollbar stays pinned to the pane bottom.
 *
 * Rich formats (markdown/image/pdf/office/html, per RICH_PREVIEW_EXTS) get a
 * third "preview" tab rendering the type-dispatched FilePreview — the raw file
 * view is unreadable or unrendered for those. Plain code files skip it: the
 * preview renderer would just duplicate the file view.
 */
function CodeView({
  workspaceId,
  repo,
  relPath,
  rawPath,
  allowDiff,
  jumpToLine,
  refreshTick,
  showDownload = false,
}: {
  workspaceId: string;
  repo: string;
  relPath: string;
  /** Exact workspace-root-relative path for the file tree; omitted for the
   *  changes list, where it's derived from the diff group's worktree path. */
  rawPath?: string;
  /** Show the diff/file toggle. Only the changes list (which always has a diff)
   *  enables it; the file tree opens a plain content view with no toggle. */
  allowDiff: boolean;
  /** 1-based line to reveal in file mode, from a content-search hit. */
  jumpToLine?: number;
  /** Bumped by the header refresh button; re-fetches the file from disk.
   *  Only meaningful with a rawPath (the file-tree content view). */
  refreshTick?: number;
  /** Show a raw-file download action in this view's own toolbar. The file-tree
   *  content view already has one in the viewer header, so it stays false
   *  there; the changes-list diff has no header action, so it enables it. */
  showDownload?: boolean;
}) {
  const { t } = useTranslation('workspaces');
  // A search hit anchors to a line in the FULL file, which the diff view may not
  // even contain (unchanged lines aren't in the diff) — so jump lands in file mode.
  const [mode, setMode] = useState<CodeMode>(allowDiff && !jumpToLine ? 'diff' : 'file');
  const [viewMode, setViewMode] = useState<ViewMode>('unified');

  // The changes-list diff group's `name` is the REPOSITORY name, not the
  // `.worktrees` subdir the file actually sits under — derive the subdir from
  // the group's absolute worktreePath so the file-content fetch hits a real path.
  const { repos } = useWorkspaceDiff(workspaceId);
  const group = repos.find((r) => r.name === repo);
  const fileRawPath =
    rawPath ??
    (group?.worktreePath
      ? `.worktrees/${worktreeSubdir(group.worktreePath)}/${relPath}`
      : `.worktrees/${repo}/${relPath}`);

  const {
    fileComments,
    pendingCount,
    sendingAll,
    handleQueue,
    handleSend,
    handleSetResolved,
    handleSendAll,
  } = useFileCommentActions(workspaceId, repo, relPath);

  const modes: CodeMode[] = RICH_PREVIEW_EXTS.has(extOf(fileRawPath))
    ? ['diff', 'file', 'preview']
    : ['diff', 'file'];
  // The panel isn't keyed by path, so CodeView stays mounted across file
  // switches; a stale 'preview' carried onto a file without the tab falls
  // back to the diff view instead of rendering an impossible mode.
  const activeMode: CodeMode = modes.includes(mode) ? mode : 'diff';

  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-border bg-card px-3 py-1.5">
        {allowDiff && (
          <div className="flex rounded-lg bg-muted p-0.5 text-[11.5px]">
            {modes.map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => setMode(m)}
                className={cn(
                  'rounded-md px-2.5 py-1 transition-colors',
                  activeMode === m
                    ? 'bg-background font-medium text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t(
                  m === 'diff'
                    ? 'contentViewer.viewDiff'
                    : m === 'file'
                      ? 'contentViewer.viewFile'
                      : 'contentViewer.viewPreview',
                )}
              </button>
            ))}
          </div>
        )}
        <div className="ml-auto flex items-center gap-2">
          {showDownload && (
            <FileDownloadButton
              workspaceId={workspaceId}
              path={fileRawPath}
              name={baseName(fileRawPath)}
            />
          )}
          <SendQueueButton pendingCount={pendingCount} sending={sendingAll} onClick={handleSendAll} />
          {activeMode === 'diff' && <ViewModeToggle mode={viewMode} onChange={setViewMode} />}
        </div>
      </div>
      <div className="min-h-0 flex-1">
        {activeMode === 'diff' ? (
          <DiffModeBody
            workspaceId={workspaceId}
            repo={repo}
            relPath={relPath}
            viewMode={viewMode}
            comments={fileComments}
            onQueue={handleQueue}
            onSend={handleSend}
            onSetResolved={handleSetResolved}
          />
        ) : activeMode === 'preview' ? (
          <div className="h-full overflow-auto">
            {/* `_ts` cache-bust + key: see FileBody's FilePreview comment. */}
            <FilePreview
              key={refreshTick}
              workspaceId={workspaceId}
              path={fileRawPath}
              cacheBust={refreshTick != null && refreshTick > 0 ? refreshTick : undefined}
            />
          </div>
        ) : (
          <FileContentBody
            workspaceId={workspaceId}
            rawPath={fileRawPath}
            repo={repo}
            relPath={relPath}
            comments={fileComments}
            onQueue={handleQueue}
            onSend={handleSend}
            onSetResolved={handleSetResolved}
            jumpToLine={jumpToLine}
            refreshTick={refreshTick}
          />
        )}
      </div>
    </div>
  );
}

/** Diff mode: resolves the repo group and renders the file's line-level diff. */
function DiffModeBody({
  workspaceId,
  repo,
  relPath,
  viewMode,
  comments,
  onQueue,
  onSend,
  onSetResolved,
}: {
  workspaceId: string;
  repo: string;
  relPath: string;
  viewMode: ViewMode;
  comments: WorkspaceComment[];
  onQueue: (target: ComposeTarget, content: string) => Promise<void>;
  onSend: (target: ComposeTarget, content: string) => Promise<void>;
  onSetResolved: (commentId: number, resolved: boolean) => Promise<void>;
}) {
  const { t } = useTranslation('workspaces');
  const { repos, isLoading } = useWorkspaceDiff(workspaceId);
  const repoGroup = repos.find((r) => r.name === repo) ?? null;
  if (isLoading && !repoGroup) return <CenterNote>{t('panels.loading')}</CenterNote>;
  if (!repoGroup) return <CenterNote>{t('panels.changes.diff.noDiff')}</CenterNote>;
  return (
    <DiffPane
      workspaceId={workspaceId}
      repo={repoGroup}
      path={relPath}
      viewMode={viewMode}
      comments={comments}
      onQueueComment={onQueue}
      onSendComment={onSend}
      onSetResolved={onSetResolved}
    />
  );
}

/** File mode: the file's FULL content as plain line-numbered code (no diff
 *  chrome) with per-line comments. */
function FileContentBody({
  workspaceId,
  rawPath,
  repo,
  relPath,
  comments,
  onQueue,
  onSend,
  onSetResolved,
  jumpToLine,
  refreshTick,
}: {
  workspaceId: string;
  rawPath: string;
  repo: string;
  relPath: string;
  comments: WorkspaceComment[];
  onQueue: (target: ComposeTarget, content: string) => Promise<void>;
  onSend: (target: ComposeTarget, content: string) => Promise<void>;
  onSetResolved: (commentId: number, resolved: boolean) => Promise<void>;
  jumpToLine?: number;
  /** Bumped by the header refresh button. In the query key so a bump makes a
   *  NEW query — the old cached copy is bypassed and the file re-fetches even
   *  inside the 15s staleTime window. */
  refreshTick?: number;
}) {
  const { t } = useTranslation('workspaces');
  const { data: text, isLoading, error } = useQuery({
    queryKey: ['content-viewer-file', workspaceId, rawPath, refreshTick ?? 0],
    queryFn: () => fetchRawText(workspaceId, rawPath),
    staleTime: 15_000,
  });

  if (isLoading) return <CenterNote>{t('filePreview.loading')}</CenterNote>;
  if (error || text == null) return <CenterNote>{t('filePreview.unsupported')}</CenterNote>;

  return (
    <CodeFileView
      content={text}
      repoName={repo}
      filePath={relPath}
      comments={comments}
      onQueueComment={onQueue}
      onSendComment={onSend}
      onSetResolved={onSetResolved}
      jumpToLine={jumpToLine}
    />
  );
}

/** Editable diagram (Excalidraw / draw.io) loaded from a worktree file, with
 *  save-back-to-file and send-to-agent actions. */
function DiagramEditor({
  workspaceId,
  path,
  kind,
}: {
  workspaceId: string;
  path: string;
  kind: 'canvas' | 'drawio';
}) {
  const { t } = useTranslation('workspaces');
  const dark = useThemeStore((s) => s.resolvedTheme) === 'dark';
  const queryClient = useQueryClient();
  const wt = resolveWorktreePath(path);
  const { send, sending } = useCanvasBridge(workspaceId);
  const [saving, setSaving] = useState(false);

  const exporterRef = useRef<CanvasExporter | null>(null);
  const registerExporter = useCallback((fn: CanvasExporter | null) => {
    exporterRef.current = fn;
  }, []);
  const runExport = useCallback(
    () => (exporterRef.current ? exporterRef.current() : Promise.resolve(null)),
    [],
  );

  const { data: content, isLoading, error } = useQuery({
    queryKey: ['content-viewer-diagram', workspaceId, path],
    queryFn: () => fetchRawText(workspaceId, path),
    staleTime: 30_000,
  });

  const nameNoExt = baseName(path).replace(/\.(excalidraw|drawio)$/i, '');

  const handleSave = async () => {
    if (!wt || saving) return;
    const exported = await runExport();
    if (!exported?.sourceContent) {
      toast.info(t('canvas.empty'));
      return;
    }
    setSaving(true);
    try {
      await api.writeWorktreeFile(workspaceId, wt.worktree, wt.relPath, exported.sourceContent);
      queryClient.setQueryData(['content-viewer-diagram', workspaceId, path], exported.sourceContent);
      toast.success(t('contentViewer.saved'));
    } catch {
      toast.error(t('contentViewer.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleSend = async () => {
    if (sending) return;
    const exported = await runExport();
    if (!exported) {
      toast.info(t('canvas.empty'));
      return;
    }
    await send({
      blob: exported.blob,
      filename: `${nameNoExt}.png`,
      prompt: t(kind === 'canvas' ? 'canvas.defaultPrompt' : 'drawio.defaultPrompt', { name: nameNoExt }),
      autoSend: true,
      source:
        wt && exported.sourceContent
          ? { worktree: wt.worktree, path: wt.relPath, content: exported.sourceContent }
          : undefined,
    });
  };

  const loadingKey = kind === 'canvas' ? 'canvas.loading' : 'drawio.loading';
  if (isLoading) return <CenterNote>{t(loadingKey)}</CenterNote>;
  if (error || content == null) return <CenterNote>{t('filePreview.unsupported')}</CenterNote>;

  return (
    <div className="flex h-full flex-col">
      <div className="relative min-h-0 flex-1">
        <Suspense fallback={<CenterNote>{t(loadingKey)}</CenterNote>}>
          {kind === 'canvas' ? (
            <ExcalidrawCanvas dark={dark} initialContent={content} registerExporter={registerExporter} />
          ) : (
            <DrawioCanvas dark={dark} initialContent={content} registerExporter={registerExporter} />
          )}
        </Suspense>
      </div>
      <div className="flex shrink-0 items-center justify-end gap-2 border-t border-border bg-warm-muted px-3 py-2">
        {wt && (
          <Button type="button" variant="outline" size="sm" className="h-7 gap-1.5" onClick={handleSave} disabled={saving}>
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
            {t('contentViewer.save')}
          </Button>
        )}
        <Button type="button" size="sm" className="h-7 gap-1.5" onClick={handleSend} disabled={sending}>
          {sending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
          {t('canvas.sendToAgent')}
        </Button>
      </div>
    </div>
  );
}

function CenterNote({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex h-full items-center justify-center px-6 text-center text-xs text-muted-foreground">
      {children}
    </div>
  );
}
