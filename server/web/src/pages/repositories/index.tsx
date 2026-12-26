import { useState, useEffect, useRef, useMemo, useCallback } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { RefreshCw, Settings, GitBranch, FileText, File, Folder, GitBranchIcon, FolderGit2, Save, Terminal as TerminalIcon, ChevronDown, ChevronRight, ChevronLeft, Search, Globe, Monitor, Plus, Undo2, Check, AlertCircle, GitCommitHorizontal, ArrowDownToLine, ArrowUpFromLine } from 'lucide-react';
import { VSCodeIcon } from '@/components/ui/vscode-icon';
import { useParams } from '@tanstack/react-router';
import i18n from '@/i18n';
import { api } from '@/lib/api';
import { confirm } from '@/lib/confirm';
import { toast } from 'sonner';
import { FilePreviewByUrl } from '@/pages/workspaces/components/file-preview';
import { getRepoFileContentUrl } from '@/lib/repo-file-url';
import { openInVSCode } from '@/lib/vscode';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import type { Repository, RepositoryStats, FileEntry, WorktreeWithWorkspace, GraphCommit, BranchTree, CommitDetail, FileLogEntry } from '@/types/api';
import { cn } from '@/lib/utils';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { getAccessToken } from '@/stores/auth-store';
import { useThemeStore } from '@/stores/theme-store';
import { LIGHT_TERMINAL_THEME, DARK_TERMINAL_THEME } from '@/lib/terminal-themes';
import { TERMINAL_FONT_FAMILY } from '@/lib/terminal-font';
import { computeGraphLayout } from '@/lib/commit-graph';
import { DiffViewer } from '@/pages/workspaces/panels/diff-viewer';
import type { GitFileDiff } from '@/lib/hooks/use-file-diff';
import { RepoGitIdentitySection } from './repo-git-identity-section';
import { RepoSearchBox, RepoSearchResults, FileHistorySidebar } from './repo-file-search';

type Tab = 'files' | 'branches' | 'worktrees' | 'settings';

export function RepositoryDetailPage() {
  const { t } = useTranslation('repositories');
  const params = useParams({ strict: false });
  const id = (params as Record<string, string | undefined>).id!;
  const [activeTab, setActiveTab] = useState<Tab>('branches');
  const [terminalOpen, setTerminalOpen] = useState(false);

  const tabs: { id: Tab; label: string; icon: typeof FileText }[] = [
    { id: 'files', label: t('detail.tabs.files'), icon: FileText },
    { id: 'branches', label: t('detail.tabs.branches'), icon: GitBranchIcon },
    { id: 'worktrees', label: t('detail.tabs.worktrees'), icon: FolderGit2 },
    { id: 'settings', label: t('detail.tabs.settings'), icon: Settings },
  ];

  const { data: repository, isLoading, refetch } = useQuery<Repository>({
    queryKey: ['repository', id],
    queryFn: () => api.get<Repository>(`/repositories/${id}`),
    enabled: !!id,
  });

  const { data: stats } = useQuery<RepositoryStats>({
    queryKey: ['repository', id, 'stats'],
    queryFn: () => api.get<RepositoryStats>(`/repositories/${id}/stats`),
    enabled: !!id,
  });

  const handleOpenInVSCode = () => {
    if (repository?.path) {
      openInVSCode(repository.path).catch(() => {})
    }
  };

  return (
    <div className="h-full flex flex-col bg-background">
      {/* Header */}
      <div className="flex items-center justify-between gap-2 border-b bg-card px-3 py-2 sm:px-4 sm:py-3">
        <div className="flex min-w-0 items-center gap-2 sm:gap-3">
          <GitBranch className="w-4 h-4 shrink-0 text-muted-foreground" />
          <h1 className="truncate font-semibold text-foreground">
            {isLoading ? t('common:actions.loading') : repository?.name}
          </h1>
          {repository?.default_branch && (
            <span className="hidden shrink-0 rounded bg-muted px-2 py-0.5 text-xs text-muted-foreground sm:inline">
              {repository.default_branch}
            </span>
          )}
        </div>
        <div className="flex items-center gap-2">
          {stats && (
            <div className="mr-2 hidden items-center gap-4 text-xs text-muted-foreground sm:flex">
              <span>{stats.total_commits} {t('detail.header.commitsSuffix')}</span>
              <span>{stats.total_branches} {t('detail.header.branchesSuffix')}</span>
              <span>{stats.total_contributors} {t('detail.header.contributorsSuffix')}</span>
            </div>
          )}
          <Button variant="ghost" size="sm" className="h-8 w-8 p-0" onClick={() => refetch()} title={t('detail.header.refresh')}>
            <RefreshCw className="w-4 h-4" />
          </Button>
          <Button variant="ghost" size="sm" className="h-8 w-8 p-0" onClick={handleOpenInVSCode} title={t('detail.header.openInVSCode')} disabled={!repository?.path}>
            <VSCodeIcon className="w-4 h-4" />
          </Button>
          <Button variant={terminalOpen ? 'default' : 'ghost'} size="sm" className="h-8 w-8 p-0" onClick={() => setTerminalOpen(!terminalOpen)} title={t('detail.header.terminal')}>
            <TerminalIcon className="w-4 h-4" />
          </Button>
        </div>
      </div>

      {/* Tab Navigation */}
      <div className="flex items-center gap-1 overflow-x-auto bg-card border-b px-2 sm:px-4">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            onClick={() => setActiveTab(tab.id)}
            className={cn(
              'flex items-center gap-2 px-3 py-2 text-sm font-medium border-b-2 -mb-px transition-colors',
              activeTab === tab.id
                ? 'border-info text-info'
                : 'border-transparent text-muted-foreground hover:text-foreground'
            )}
          >
            <tab.icon className="w-4 h-4" />
            {tab.label}
          </button>
        ))}
      </div>

      {/* Tab Content + Terminal */}
      <div className="flex-1 min-h-0 flex flex-col">
        <div className="flex-1 min-h-0 overflow-hidden">
          {activeTab === 'files' && <RepoFilesTab repoId={id!} />}
          {activeTab === 'branches' && <RepoBranchesTab repoId={id!} repoName={repository?.name ?? ''} />}
          {activeTab === 'worktrees' && <RepoWorktreesTab repoId={id!} />}
          {activeTab === 'settings' && <RepoSettingsTab repoId={id!} repository={repository} />}
        </div>
        {terminalOpen && <RepoTerminalPanel repoId={id!} onClose={() => setTerminalOpen(false)} />}
      </div>
    </div>
  );
}

// ==================== Branches Tab (3-panel: tree + graph + detail) ====================

/**
 * One file's line-level diff from a commit, shown in the center pane in place of
 * the graph (the detail sidebar is `w-72` — nowhere near enough for a diff).
 *
 * This is the whole of #689 item 4: `DiffViewer` already existed and the
 * commit-detail view already knew which files changed; the two were simply never
 * connected, so a commit's actual content was unreadable in-app.
 *
 * Comments are deliberately not wired: they anchor to a WORKSPACE worktree, and
 * this is a bare repository view with no workspace to attach them to. Passing no
 * comment callbacks makes DiffViewer render read-only.
 */
function CommitFileDiffPane({
  repoName,
  path,
  shortHash,
  diff,
  isLoading,
  onBack,
}: {
  repoName: string;
  path: string;
  shortHash: string;
  diff?: GitFileDiff[];
  isLoading: boolean;
  onBack: () => void;
}) {
  const { t } = useTranslation('repositories');
  const [mode, setMode] = useState<'unified' | 'split'>('unified');
  const fileDiff = diff?.find((f) => f.path === path);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-2 px-3 py-1.5 border-b border-[#313244] bg-[#1e1e2e] shrink-0">
        <button
          type="button"
          onClick={onBack}
          className="flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-[#a6adc8] hover:bg-[#313244] hover:text-[#cdd6f4]"
        >
          <ChevronLeft className="w-3.5 h-3.5" />
          {t('detail.branches.backToGraph')}
        </button>
        <code className="text-xs font-mono text-[#89b4fa]">{shortHash}</code>
        <div className="ml-auto flex rounded-lg bg-[#313244] p-0.5 text-[11px]">
          {(['unified', 'split'] as const).map((m) => (
            <button
              key={m}
              type="button"
              onClick={() => setMode(m)}
              className={cn(
                'rounded-md px-2 py-0.5 transition-colors',
                mode === m ? 'bg-[#1e1e2e] font-medium text-[#cdd6f4]' : 'text-[#6c7086] hover:text-[#cdd6f4]',
              )}
            >
              {t(m === 'unified' ? 'detail.branches.diffUnified' : 'detail.branches.diffSplit')}
            </button>
          ))}
        </div>
      </div>
      <div className="min-h-0 flex-1">
        {isLoading ? (
          <div className="flex h-full items-center justify-center text-sm text-[#6c7086]">
            {t('common:actions.loading')}
          </div>
        ) : fileDiff ? (
          <DiffViewer fileDiff={fileDiff} repoName={repoName} mode={mode} />
        ) : (
          <div className="flex h-full items-center justify-center text-sm text-[#6c7086]">
            {t('detail.branches.noDiffForFile')}
          </div>
        )}
      </div>
    </div>
  );
}

function RepoBranchesTab({ repoId, repoName }: { repoId: string; repoName: string }) {
  const { t } = useTranslation('repositories');
  const queryClient = useQueryClient();
  const [selectedCommit, setSelectedCommit] = useState<string | null>(null);
  // Which file's line-level diff is open in the commit view. Cleared whenever the
  // selected commit changes, so a path from the previous commit is never shown
  // against the new one.
  const [selectedCommitFile, setSelectedCommitFile] = useState<string | null>(null);
  const selectedCommitRepoRef = useRef(repoId);

  useEffect(() => {
    setSelectedCommit(null);
    setSelectedCommitFile(null);
    selectedCommitRepoRef.current = repoId;
  }, [repoId]);

  const selectCommit = (hash: string | null) => {
    setSelectedCommit(hash);
    setSelectedCommitFile(null);
    selectedCommitRepoRef.current = repoId;
  };
  const [branchFilter, setBranchFilter] = useState('');
  const [localExpanded, setLocalExpanded] = useState(true);
  const [remoteExpanded, setRemoteExpanded] = useState(true);
  const [changesExpanded, setChangesExpanded] = useState(true);
  const [showCreate, setShowCreate] = useState(false);
  const [newBranchName, setNewBranchName] = useState('');
  const [isCreating, setIsCreating] = useState(false);
  const [commitMessage, setCommitMessage] = useState('');
  const [isCommitting, setIsCommitting] = useState(false);
  const [isDiscarding, setIsDiscarding] = useState(false);
  // Per-branch in-flight marker: branch -> operation. Each row shows a pulsing
  // icon only while its own pull/push runs, so other rows stay clickable.
  const [branchOp, setBranchOp] = useState<Record<string, 'pull' | 'push' | 'checkout'>>({});

  const { data: branchTree, refetch: refetchTree } = useQuery<BranchTree>({
    queryKey: ['repository', repoId, 'branch-tree'],
    queryFn: () => api.get<BranchTree>(`/repositories/${repoId}/branch-tree`),
  });

  // Fetch the FULL commit set (no limit): lanes are only topologically correct
  // when computed over the whole DAG. Rendering is virtualized below, so even
  // 10k+ commits stay smooth and the header count reflects the true total.
  const { data: graphCommits } = useQuery<GraphCommit[]>({
    queryKey: ['repository', repoId, 'graph'],
    queryFn: () => api.get<GraphCommit[]>(`/repositories/${repoId}/graph`),
  });

  const { data: commitDetail } = useQuery<CommitDetail>({
    queryKey: ['repository', repoId, 'commit-detail', selectedCommit],
    queryFn: () => api.get<CommitDetail>(`/repositories/${repoId}/commits/${selectedCommit}`),
    enabled: !!selectedCommit && selectedCommitRepoRef.current === repoId,
  });

  // The commit's line-level diff (#689). Previously this view listed file names
  // only, so "what did this commit change" needed an external tool. Fetched
  // lazily — only once a file is actually opened — since a commit touching many
  // files can carry a large patch and the file list alone is the common case.
  const { data: commitDiff, isLoading: commitDiffLoading } = useQuery<GitFileDiff[]>({
    queryKey: ['repository', repoId, 'commit-diff', selectedCommit],
    queryFn: () => api.get<GitFileDiff[]>(`/repositories/${repoId}/commits/${selectedCommit}/diff`),
    enabled:
      !!selectedCommit && !!selectedCommitFile && selectedCommitRepoRef.current === repoId,
  });

  const { data: gitStatus, refetch: refetchStatus } = useQuery<{ modified: string[]; added: string[]; deleted: string[]; untracked: string[] }>({
    queryKey: ['repository', repoId, 'git-status'],
    queryFn: () => api.get(`/repositories/${repoId}/git/status`),
    refetchInterval: changesExpanded ? 5000 : false,
  });

  const allChanges = useMemo(() => {
    if (!gitStatus) return [];
    const files: { path: string; status: string }[] = [];
    gitStatus.modified?.forEach(p => files.push({ path: p, status: 'M' }));
    gitStatus.added?.forEach(p => files.push({ path: p, status: 'A' }));
    gitStatus.deleted?.forEach(p => files.push({ path: p, status: 'D' }));
    gitStatus.untracked?.forEach(p => files.push({ path: p, status: '?' }));
    return files;
  }, [gitStatus]);

  const handleCommitAll = async () => {
    if (!commitMessage.trim()) return;
    setIsCommitting(true);
    try {
      await api.post(`/repositories/${repoId}/commit`, { message: commitMessage });
      setCommitMessage('');
      refetchStatus();
      queryClient.invalidateQueries({ queryKey: ['repository', repoId, 'graph'] });
    } catch (err) {
      console.error('Failed to commit:', err);
    } finally {
      setIsCommitting(false);
    }
  };

  const handleDiscardAll = async () => {
    if (!(await confirm(t('detail.branches.confirmDiscardAll')))) return;
    setIsDiscarding(true);
    try {
      await api.post(`/repositories/${repoId}/discard`, {});
      refetchStatus();
    } catch (err) {
      console.error('Failed to discard:', err);
    } finally {
      setIsDiscarding(false);
    }
  };

  const handleDiscardFile = async (filePath: string) => {
    if (!(await confirm(t('detail.branches.confirmDiscardFile', { path: filePath })))) return;
    try {
      await api.post(`/repositories/${repoId}/discard-file`, { path: filePath });
      refetchStatus();
    } catch (err) {
      console.error('Failed to discard file:', err);
    }
  };

  const currentBranch = branchTree?.current_branch ?? '';
  const localBranches = (branchTree?.local_branches ?? []).filter(b => !branchFilter || b.toLowerCase().includes(branchFilter.toLowerCase()));
  const remoteBranches = (branchTree?.remote_branches ?? []).filter(b => !branchFilter || b.toLowerCase().includes(branchFilter.toLowerCase()));

  const layout = useMemo(() => graphCommits ? computeGraphLayout(graphCommits) : { nodes: [], edges: [], maxLane: 0 }, [graphCommits]);

  const ROW_HEIGHT = 28;
  const LANE_WIDTH = 16;
  const NODE_RADIUS = 4;
  const GRAPH_PADDING = 12;
  const graphWidth = Math.max(60, (layout.maxLane + 1) * LANE_WIDTH + GRAPH_PADDING * 2);

  // --- Virtualized rendering ---
  // The full DAG is computed above, but we only mount the rows/edges in (and
  // near) the viewport so the DOM stays tiny even for 10k+ commits. The scroll
  // container keeps full height; we render the window [visibleStart, visibleEnd)
  // plus an overscan buffer so edges crossing the viewport edge are not clipped.
  const graphScrollRef = useRef<HTMLDivElement>(null);
  const [graphScrollTop, setGraphScrollTop] = useState(0);
  const [graphViewportH, setGraphViewportH] = useState(0);
  // The center pane shows EITHER the graph or a commit's file diff, so the graph
  // scroll container is unmounted while a diff is open. `showCommitDiff` is in
  // the deps for that reason: without it the listeners would never re-attach on
  // the way back and the graph would render a frozen window.
  const showCommitDiff = !!selectedCommit && !!selectedCommitFile;
  useEffect(() => {
    const el = graphScrollRef.current;
    if (!el) return;
    const update = () => { setGraphScrollTop(el.scrollTop); setGraphViewportH(el.clientHeight); };
    update();
    el.addEventListener('scroll', update, { passive: true });
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => { el.removeEventListener('scroll', update); ro.disconnect(); };
  }, [layout.nodes.length, showCommitDiff]);
  const OVERSCAN = 12;
  const totalRows = layout.nodes.length;
  const visibleStart = Math.max(0, Math.floor(graphScrollTop / ROW_HEIGHT) - OVERSCAN);
  const visibleEnd = Math.min(totalRows, Math.ceil((graphScrollTop + (graphViewportH || 600)) / ROW_HEIGHT) + OVERSCAN);

  const handleCreateBranch = async () => {
    if (!newBranchName.trim()) return;
    setIsCreating(true);
    try {
      await api.post(`/repositories/${repoId}/branches`, { name: newBranchName });
      setNewBranchName('');
      setShowCreate(false);
      refetchTree();
    } catch (err) {
      console.error('Failed to create branch:', err);
    } finally {
      setIsCreating(false);
    }
  };

  const handleCheckout = async (name: string) => {
    try {
      await api.put(`/repositories/${repoId}/branches/checkout?name=${encodeURIComponent(name)}`, {});
      refetchTree();
    } catch (err) {
      console.error('Failed to checkout:', err);
    }
  };

  const runBranchOp = async (branch: string, op: 'pull' | 'push') => {
    setBranchOp((prev) => ({ ...prev, [branch]: op }));
    try {
      await api.post(`/repositories/${repoId}/${op}`, { branch });
      refetchTree();
      refetchStatus();
      queryClient.invalidateQueries({ queryKey: ['repository', repoId, 'graph'] });
      toast.success(
        t(op === 'pull' ? 'detail.branches.pullSuccess' : 'detail.branches.pushSuccess', { branch })
      );
    } catch (err) {
      const label = t(op === 'pull' ? 'detail.branches.pullFailed' : 'detail.branches.pushFailed');
      toast.error(`${label}: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBranchOp((prev) => {
        const next = { ...prev };
        delete next[branch];
        return next;
      });
    }
  };

  // Remote branch -> local: fetch it and make a local tracking branch current.
  // Same per-row in-flight marker as pull/push so only this row pulses.
  const handleCheckoutRemote = async (remoteBranch: string) => {
    setBranchOp((prev) => ({ ...prev, [remoteBranch]: 'checkout' }));
    try {
      const res = await api.put<{ branch?: string }>(
        `/repositories/${repoId}/branches/checkout-remote?name=${encodeURIComponent(remoteBranch)}`,
        {},
      );
      refetchTree();
      refetchStatus();
      queryClient.invalidateQueries({ queryKey: ['repository', repoId, 'graph'] });
      toast.success(
        t('detail.branches.checkoutRemoteSuccess', { branch: res?.branch || remoteBranch }),
      );
    } catch (err) {
      toast.error(
        `${t('detail.branches.checkoutRemoteFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    } finally {
      setBranchOp((prev) => {
        const next = { ...prev };
        delete next[remoteBranch];
        return next;
      });
    }
  };

  const handleDeleteBranch = async (name: string) => {
    if (!(await confirm(t('detail.branches.confirmDeleteBranch', { name })))) return;
    try {
      await api.delete(`/repositories/${repoId}/branches?name=${encodeURIComponent(name)}`);
      refetchTree();
    } catch (err) {
      console.error('Failed to delete branch:', err);
    }
  };

  const fileStatusLabel = (status: string) => {
    switch (status) {
      case 'A': return { label: 'A', color: 'text-green-400' };
      case 'M': return { label: 'M', color: 'text-yellow-400' };
      case 'D': return { label: 'D', color: 'text-red-400' };
      case 'R': return { label: 'R', color: 'text-blue-400' };
      default: return { label: status, color: 'text-gray-400' };
    }
  };

  return (
    <div className="flex h-full flex-col bg-[#1e1e2e] md:flex-row">
      {/* Left: Branch tree sidebar */}
      <div className="flex max-h-40 w-full shrink-0 flex-col border-b border-[#313244] bg-[#181825] md:max-h-none md:w-52 md:border-b-0 md:border-r">
        {/* Search + Add */}
        <div className="p-2 border-b border-[#313244]">
          <div className="flex items-center gap-1">
            <div className="relative flex-1">
              <Search className="absolute left-2 top-1/2 -translate-y-1/2 w-3 h-3 text-[#6c7086]" />
              <input
                type="text"
                placeholder={t('detail.branches.filterPlaceholder')}
                value={branchFilter}
                onChange={(e) => setBranchFilter(e.target.value)}
                className="w-full bg-[#313244] text-[#cdd6f4] text-xs rounded pl-6 pr-2 py-1.5 border border-[#45475a] focus:border-[#89b4fa] focus:outline-none placeholder-[#6c7086]"
              />
            </div>
            <button
              onClick={() => setShowCreate(!showCreate)}
              className="p-1.5 rounded hover:bg-[#313244] text-[#6c7086] hover:text-[#cdd6f4]"
              title={t('detail.branches.newBranch')}
            >
              <Plus className="w-3.5 h-3.5" />
            </button>
          </div>
          {showCreate && (
            <div className="mt-2 flex gap-1">
              <input
                type="text"
                placeholder={t('detail.branches.branchNamePlaceholder')}
                value={newBranchName}
                onChange={(e) => setNewBranchName(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && handleCreateBranch()}
                className="flex-1 bg-[#313244] text-[#cdd6f4] text-xs rounded px-2 py-1 border border-[#45475a] focus:border-[#89b4fa] focus:outline-none"
                autoFocus
              />
              <button
                onClick={handleCreateBranch}
                disabled={isCreating}
                className="text-xs px-2 py-1 rounded bg-[#89b4fa] text-[#1e1e2e] hover:bg-[#74c7ec] disabled:opacity-50"
              >
                {t('detail.branches.createBranch')}
              </button>
            </div>
          )}
        </div>

        <div className="flex-1 overflow-auto text-xs">
          {/* Git Changes — shown first */}
          <div className="border-b border-[#313244]">
            <button
              onClick={() => setChangesExpanded(!changesExpanded)}
              className="flex items-center gap-1 w-full px-2 py-1 text-[#a6adc8] hover:bg-[#313244]"
            >
              {changesExpanded ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
              <AlertCircle className="w-3 h-3" />
              <span>{t('detail.branches.changes')}</span>
              {allChanges.length > 0 && (
                <span className="ml-auto text-[10px] bg-[#f38ba8] text-[#1e1e2e] rounded-full px-1.5 leading-4 font-medium">
                  {allChanges.length}
                </span>
              )}
            </button>
            {changesExpanded && (
              <div>
                {allChanges.length > 0 ? (
                  <>
                    {/* Commit input + rollback */}
                    <div className="px-2 py-1.5 border-b border-[#313244]">
                      <div className="flex gap-1">
                        <input
                          type="text"
                          placeholder={t('detail.branches.commitPlaceholder')}
                          value={commitMessage}
                          onChange={(e) => setCommitMessage(e.target.value)}
                          onKeyDown={(e) => e.key === 'Enter' && handleCommitAll()}
                          className="flex-1 bg-[#313244] text-[#cdd6f4] text-[10px] rounded px-1.5 py-1 border border-[#45475a] focus:border-[#89b4fa] focus:outline-none placeholder-[#6c7086]"
                        />
                        <button
                          onClick={handleCommitAll}
                          disabled={isCommitting || !commitMessage.trim()}
                          className="p-1 rounded bg-[#a6e3a1] text-[#1e1e2e] hover:bg-[#94e2d5] disabled:opacity-50"
                          title={t('detail.branches.commit')}
                        >
                          <Check className="w-3 h-3" />
                        </button>
                        <button
                          onClick={handleDiscardAll}
                          disabled={isDiscarding}
                          className="p-1 rounded hover:bg-[#f38ba8]/20 text-[#f38ba8] disabled:opacity-50"
                          title={t('detail.branches.discardAll')}
                        >
                          <Undo2 className="w-3 h-3" />
                        </button>
                      </div>
                    </div>

                    {/* File list */}
                    <div className="max-h-48 overflow-auto">
                      {allChanges.map((file) => {
                        const statusColors: Record<string, string> = { M: 'text-[#f9e2af]', A: 'text-[#a6e3a1]', D: 'text-[#f38ba8]', '?': 'text-[#6c7086]' };
                        return (
                          <div
                            key={file.path}
                            className="flex items-center gap-1 pl-4 pr-2 py-0.5 hover:bg-[#313244] group"
                          >
                            <span className={cn('font-mono w-3 text-center shrink-0 text-[10px]', statusColors[file.status] || 'text-[#6c7086]')}>
                              {file.status}
                            </span>
                            <span className="text-[#cdd6f4] truncate flex-1 text-[11px]" title={file.path}>
                              {file.path.split('/').pop()}
                            </span>
                            <button
                              onClick={(e) => { e.stopPropagation(); handleDiscardFile(file.path); }}
                              className="hidden group-hover:block text-[#f38ba8] hover:text-[#eba0ac] shrink-0"
                              title={t('detail.branches.discardFile')}
                            >
                              <Undo2 className="w-2.5 h-2.5" />
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  </>
                ) : (
                  <div className="px-4 py-2 text-[10px] text-[#6c7086]">{t('detail.branches.noChanges')}</div>
                )}
              </div>
            )}
          </div>

          {/* HEAD */}
          <div className="px-2 py-1.5 text-[#6c7086] flex items-center gap-1">
            <Monitor className="w-3 h-3" />
            <span>{t('detail.branches.head')}</span>
          </div>

          {/* Local branches */}
          <div>
            <button
              onClick={() => setLocalExpanded(!localExpanded)}
              className="flex items-center gap-1 w-full px-2 py-1 text-[#a6adc8] hover:bg-[#313244]"
            >
              {localExpanded ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
              <Monitor className="w-3 h-3" />
              <span>{t('detail.branches.local')}</span>
            </button>
            {localExpanded && localBranches.map((branch) => (
              <div
                key={branch}
                className={cn(
                  'flex items-center gap-1 pl-6 pr-2 py-1 cursor-pointer group',
                  branch === currentBranch ? 'bg-[#313244] text-[#89b4fa]' : 'text-[#cdd6f4] hover:bg-[#313244]'
                )}
                onDoubleClick={() => handleCheckout(branch)}
              >
                <GitBranchIcon className="w-3 h-3 shrink-0" />
                <span className="truncate flex-1">{branch}</span>
                {branch === currentBranch && (
                  <span className="text-[10px] text-[#6c7086]">*</span>
                )}
                {/* Per-branch pull/push: hover the row to reveal. */}
                <span className="hidden group-hover:flex items-center gap-0.5 shrink-0">
                  <button
                    onClick={(e) => { e.stopPropagation(); void runBranchOp(branch, 'pull'); }}
                    disabled={!!branchOp[branch]}
                    className="text-[#89b4fa] hover:text-[#74c7ec] disabled:opacity-50"
                    title={t('detail.branches.pull')}
                  >
                    <ArrowDownToLine className={cn('w-3 h-3', branchOp[branch] === 'pull' && 'animate-pulse')} />
                  </button>
                  <button
                    onClick={(e) => { e.stopPropagation(); void runBranchOp(branch, 'push'); }}
                    disabled={!!branchOp[branch]}
                    className="text-[#a6e3a1] hover:text-[#94e2d5] disabled:opacity-50"
                    title={t('detail.branches.push')}
                  >
                    <ArrowUpFromLine className={cn('w-3 h-3', branchOp[branch] === 'push' && 'animate-pulse')} />
                  </button>
                </span>
                {branch !== currentBranch && (
                  <button
                    onClick={(e) => { e.stopPropagation(); handleDeleteBranch(branch); }}
                    className="hidden group-hover:block text-[#f38ba8] hover:text-[#eba0ac] text-[10px]"
                    title={t('detail.branches.delete')}
                  >
                    ×
                  </button>
                )}
              </div>
            ))}
          </div>

          {/* Remote branches */}
          {remoteBranches.length > 0 && (
            <div>
              <button
                onClick={() => setRemoteExpanded(!remoteExpanded)}
                className="flex items-center gap-1 w-full px-2 py-1 text-[#a6adc8] hover:bg-[#313244]"
              >
                {remoteExpanded ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
                <Globe className="w-3 h-3" />
                <span>{t('detail.branches.remote')}</span>
              </button>
              {remoteExpanded && remoteBranches.map((branch) => (
                <div
                  key={branch}
                  className="flex items-center gap-1 pl-6 pr-2 py-1 text-[#a6adc8] hover:bg-[#313244] cursor-default group"
                >
                  <GitBranchIcon className="w-3 h-3 shrink-0 text-[#a6e3a1]" />
                  <span className="truncate flex-1">{branch}</span>
                  {/* Bring the remote branch down as a local tracking branch and
                      make it current (fetch + switch -c --track / ff-only). */}
                  <button
                    onClick={(e) => { e.stopPropagation(); void handleCheckoutRemote(branch); }}
                    disabled={!!branchOp[branch]}
                    className="hidden group-hover:block text-[#89b4fa] hover:text-[#74c7ec] disabled:opacity-50"
                    title={t('detail.branches.checkoutRemote')}
                  >
                    <ArrowDownToLine className={cn('w-3 h-3', branchOp[branch] === 'checkout' && 'animate-pulse')} />
                  </button>
                </div>
              ))}
            </div>
          )}

        </div>
      </div>

      {/* Center: git graph, or the selected commit file's line-level diff */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {showCommitDiff ? (
          <CommitFileDiffPane
            repoName={repoName}
            path={selectedCommitFile!}
            shortHash={commitDetail?.short_hash ?? selectedCommit!.slice(0, 7)}
            diff={commitDiff}
            isLoading={commitDiffLoading}
            onBack={() => setSelectedCommitFile(null)}
          />
        ) : (
          <>
            {/* Graph toolbar */}
            <div className="flex items-center justify-between px-3 py-1.5 border-b border-[#313244] bg-[#1e1e2e] shrink-0">
          <div className="flex items-center gap-2 text-xs text-[#a6adc8]">
            <GitBranchIcon className="w-3.5 h-3.5" />
            <span>{t('detail.branches.commitsCount', { count: graphCommits?.length ?? 0 })}</span>
          </div>
          <button
            onClick={() => { refetchTree(); queryClient.invalidateQueries({ queryKey: ['repository', repoId, 'graph'] }); refetchStatus(); }}
            className="p-1 rounded hover:bg-[#313244] text-[#6c7086] hover:text-[#cdd6f4]"
            title={t('detail.header.refresh')}
          >
            <RefreshCw className="w-3.5 h-3.5" />
          </button>
        </div>

        {/* Graph content */}
        <div ref={graphScrollRef} className="flex-1 min-h-0 overflow-auto">
          {layout.nodes.length > 0 ? (
            <div className="relative" style={{ minHeight: layout.nodes.length * ROW_HEIGHT }}>
              {/* SVG edges + nodes */}
              <svg
                className="absolute left-0 top-0 pointer-events-none"
                width={graphWidth}
                height={layout.nodes.length * ROW_HEIGHT}
                style={{ zIndex: 1 }}
              >
                {/* Continuous edges from child commit to parent commit.
                    Only edges that cross the visible window are mounted. */}
                {layout.edges
                  .filter((edge) =>
                    Math.max(edge.fromRow, edge.toRow) >= visibleStart &&
                    Math.min(edge.fromRow, edge.toRow) < visibleEnd
                  )
                  .map((edge) => {
                  const ekey = `e-${edge.fromRow}-${edge.toRow}-${edge.fromLane}-${edge.toLane}`;
                  const x1 = GRAPH_PADDING + edge.fromLane * LANE_WIDTH;
                  const y1 = edge.fromRow * ROW_HEIGHT + ROW_HEIGHT / 2;
                  const x2 = GRAPH_PADDING + edge.toLane * LANE_WIDTH;
                  const y2 = edge.toRow * ROW_HEIGHT + ROW_HEIGHT / 2;

                  if (x1 === x2) {
                    return <line key={ekey} x1={x1} y1={y1} x2={x2} y2={y2} stroke={edge.color} strokeWidth={2} opacity={0.8} />;
                  }

                  // Curve at the start then go straight down to the target
                  const curveEnd = Math.min(y1 + ROW_HEIGHT, y2);
                  const midY = (y1 + curveEnd) / 2;

                  if (curveEnd >= y2) {
                    // Short edge: just a bezier curve
                    return <path key={ekey} d={`M ${x1} ${y1} C ${x1} ${midY}, ${x2} ${midY}, ${x2} ${y2}`} stroke={edge.color} strokeWidth={2} fill="none" opacity={0.8} />;
                  }

                  // Long edge: curve to the target lane, then straight down
                  return (
                    <path
                      key={ekey}
                      d={`M ${x1} ${y1} C ${x1} ${midY}, ${x2} ${midY}, ${x2} ${curveEnd} L ${x2} ${y2}`}
                      stroke={edge.color} strokeWidth={2} fill="none" opacity={0.8}
                    />
                  );
                })}

                {/* Commit nodes (drawn on top of edges) — visible window only */}
                {layout.nodes.slice(visibleStart, visibleEnd).map((node, i) => {
                  const rowIdx = visibleStart + i;
                  const cx = GRAPH_PADDING + node.lane * LANE_WIDTH;
                  const cy = rowIdx * ROW_HEIGHT + ROW_HEIGHT / 2;
                  const isMerge = node.commit.parents && node.commit.parents.length > 1;
                  return (
                    <circle
                      key={node.commit.hash}
                      cx={cx} cy={cy} r={NODE_RADIUS + (isMerge ? 1 : 0)}
                      fill={node.commit.is_current ? '#1e1e2e' : node.color}
                      stroke={node.color}
                      strokeWidth={node.commit.is_current ? 2.5 : 1.5}
                    />
                  );
                })}
              </svg>

              {/* Commit info rows — visible window only */}
              {layout.nodes.slice(visibleStart, visibleEnd).map((node, i) => {
                const rowIdx = visibleStart + i;
                return (
                <div
                  key={node.commit.hash}
                  className={cn(
                    'flex items-center absolute w-full cursor-pointer',
                    selectedCommit === node.commit.hash ? 'bg-[#313244]' : 'hover:bg-[#313244]/50'
                  )}
                  style={{ height: ROW_HEIGHT, top: rowIdx * ROW_HEIGHT, paddingLeft: graphWidth + 8 }}
                  onClick={() => selectCommit(node.commit.hash)}
                >
                  <div className="flex items-center gap-1.5 min-w-0 flex-1">
                    {node.commit.refs && node.commit.refs.length > 0 && node.commit.refs.map((ref) => {
                      const isLocal = !ref.startsWith('origin/');
                      const isCurrent = node.commit.is_current && isLocal;
                      return (
                        <span
                          key={ref}
                          className={cn(
                            'text-[10px] px-1.5 py-0 rounded font-medium shrink-0 leading-4',
                            isCurrent
                              ? 'bg-[#89b4fa] text-[#1e1e2e]'
                              : isLocal
                                ? 'bg-[#a6e3a1]/20 text-[#a6e3a1] border border-[#a6e3a1]/40'
                                : 'bg-[#89b4fa]/20 text-[#89b4fa] border border-[#89b4fa]/40'
                          )}
                        >
                          {ref}
                        </span>
                      );
                    })}
                    <span className="text-[13px] text-[#cdd6f4] truncate">{node.commit.message}</span>
                  </div>
                  <div className="flex items-center gap-3 shrink-0 ml-3 pr-3">
                    <span className="text-xs text-[#6c7086] w-20 text-right truncate">{node.commit.author}</span>
                    <span className="text-xs text-[#6c7086] w-20 text-right">{formatRelativeTime(node.commit.date)}</span>
                  </div>
                </div>
                );
              })}
            </div>
          ) : (
            <div className="flex items-center justify-center h-full text-[#6c7086] text-sm">
              {graphCommits ? t('detail.branches.noCommits') : t('common:actions.loading')}
            </div>
          )}
        </div>
          </>
        )}
      </div>

      {/* Right: Commit detail panel */}
      {selectedCommit && commitDetail && (
        <div className="flex h-64 w-full shrink-0 flex-col overflow-hidden border-t border-[#313244] bg-[#181825] md:h-auto md:w-72 md:border-l md:border-t-0">
          {/* Files changed. Each row opens that file's line-level diff in the
              center pane — the detail sidebar is far too narrow to hold a diff,
              and the graph is the thing the reader is done with once they have
              picked a file. */}
          <div className="p-3 border-b border-[#313244] shrink-0">
            <div className="text-xs text-[#6c7086] mb-2">{t('detail.branches.filesChanged')}</div>
            <div className="space-y-0.5 max-h-40 overflow-auto">
              {commitDetail.files_changed?.map((file) => {
                const st = fileStatusLabel(file.status);
                const active = selectedCommitFile === file.path;
                return (
                  <button
                    key={file.path}
                    type="button"
                    onClick={() => setSelectedCommitFile(active ? null : file.path)}
                    title={file.path}
                    className={cn(
                      'flex w-full items-center gap-1.5 text-xs py-0.5 px-1 rounded text-left',
                      active ? 'bg-[#313244]' : 'hover:bg-[#313244]/60',
                    )}
                  >
                    <span className={cn('font-mono w-3 text-center shrink-0', st.color)}>{st.label}</span>
                    <span className={cn('truncate', active ? 'text-[#89b4fa]' : 'text-[#cdd6f4]')}>
                      {file.path.split('/').pop()}
                    </span>
                  </button>
                );
              })}
              {(!commitDetail.files_changed || commitDetail.files_changed.length === 0) && (
                <div className="text-[#6c7086] text-xs">{t('detail.branches.noFilesChanged')}</div>
              )}
            </div>
          </div>

          {/* Commit info */}
          <div className="p-3 flex-1 overflow-auto">
            <div className="text-sm text-[#cdd6f4] font-medium mb-3 leading-snug">
              {commitDetail.message}
            </div>
            <div className="space-y-2 text-xs">
              <div>
                <span className="text-[#6c7086]">{t('detail.branches.commitInfo.commit')}</span>
                <code className="ml-2 text-[#89b4fa] font-mono">{commitDetail.short_hash}</code>
              </div>
              <div>
                <span className="text-[#6c7086]">{t('detail.branches.commitInfo.author')}</span>
                <span className="ml-2 text-[#cdd6f4]">{commitDetail.author}</span>
              </div>
              <div>
                <span className="text-[#6c7086]">{t('detail.branches.commitInfo.email')}</span>
                <span className="ml-2 text-[#a6adc8]">{commitDetail.author_email}</span>
              </div>
              <div>
                <span className="text-[#6c7086]">{t('detail.branches.commitInfo.date')}</span>
                <span className="ml-2 text-[#a6adc8]">{commitDetail.date}</span>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

// ==================== Repository Terminal ====================

function RepoTerminalPanel({ repoId, onClose }: { repoId: string; onClose: () => void }) {
  const { t } = useTranslation('repositories');
  const terminalRef = useRef<HTMLDivElement>(null);
  const terminalInstanceRef = useRef<Terminal | null>(null);
  const [isConnected, setIsConnected] = useState(false);
  const resolvedTheme = useThemeStore((s) => s.resolvedTheme);

  useEffect(() => {
    if (!terminalRef.current) return;

    const palette = resolvedTheme === 'dark' ? DARK_TERMINAL_THEME : LIGHT_TERMINAL_THEME;
    const terminal = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: TERMINAL_FONT_FAMILY,
      theme: palette,
    });

    const fitAddon = new FitAddon();
    terminal.loadAddon(fitAddon);
    terminal.loadAddon(new WebLinksAddon());
    terminal.open(terminalRef.current);
    fitAddon.fit();
    terminalInstanceRef.current = terminal;

    const token = getAccessToken();
    const tokenParam = token ? `?token=${encodeURIComponent(token)}` : '';
    const ws = new WebSocket(`/ws/repositories/${repoId}/terminal${tokenParam}`);
    ws.binaryType = 'arraybuffer';

    ws.onopen = () => setIsConnected(true);
    ws.onclose = () => setIsConnected(false);
    ws.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        terminal.write(new TextDecoder().decode(event.data));
      } else if (typeof event.data === 'string') {
        terminal.write(event.data);
      }
    };

    terminal.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(data);
    });

    const resizeObserver = new ResizeObserver(() => {
      fitAddon.fit();
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: terminal.cols, rows: terminal.rows }));
      }
    });
    resizeObserver.observe(terminalRef.current);

    return () => {
      resizeObserver.disconnect();
      ws.close();
      terminal.dispose();
      terminalInstanceRef.current = null;
    };
    // resolvedTheme intentionally omitted: initial palette set here; hot-swap handled below
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId]);

  // Hot-swap theme without recreating the terminal (preserves scrollback)
  useEffect(() => {
    if (terminalInstanceRef.current) {
      terminalInstanceRef.current.options.theme =
        resolvedTheme === 'dark' ? DARK_TERMINAL_THEME : LIGHT_TERMINAL_THEME;
    }
  }, [resolvedTheme]);

  const termBg = resolvedTheme === 'dark' ? DARK_TERMINAL_THEME.background : LIGHT_TERMINAL_THEME.background;

  return (
    <div className="flex flex-col border-t" style={{ height: 260 }}>
      <div className="flex items-center justify-between px-3 py-1 border-b border-border bg-background/80 shrink-0">
        <div className="flex items-center gap-2">
          <TerminalIcon className="w-3.5 h-3.5 text-muted-foreground" />
          <span className="text-xs font-medium text-foreground">{t('detail.terminal.title')}</span>
        </div>
        <div className="flex items-center gap-2">
          <span className={cn('h-2 w-2 rounded-full', isConnected ? 'bg-success' : 'bg-destructive')} />
          <span className="text-xs text-muted-foreground">{isConnected ? t('detail.terminal.connected') : t('detail.terminal.disconnected')}</span>
          <button onClick={onClose} className="text-muted-foreground hover:text-foreground text-xs px-1" title={t('detail.terminal.close')}>
            <ChevronDown className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>
      <div ref={terminalRef} className="flex-1 min-h-0 overflow-hidden p-1" style={{ background: termBg }} />
    </div>
  );
}

// ==================== Files Tab ====================

function RepoFilesTab({ repoId }: { repoId: string }) {
  const { t } = useTranslation('repositories');
  const [currentPath, setCurrentPath] = useState('');
  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  // Search input text vs the SUBMITTED query. Only the submitted one hits the
  // server: content search shells out to ripgrep, so firing per keystroke would
  // spawn a process per character.
  const [searchInput, setSearchInput] = useState('');
  const [submittedQuery, setSubmittedQuery] = useState('');
  // Results survive a trip back to the file list, so this is a view toggle
  // rather than a reason to discard them. Cleared only when the box is cleared.
  const [showResults, setShowResults] = useState(false);
  // History is a closable right rail; its selected commit renders in the main
  // content area, so both stay visible at once.
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyCommit, setHistoryCommit] = useState<FileLogEntry | null>(null);
  // Line to reveal in the opened file, set by a content-search hit.
  const [targetLine, setTargetLine] = useState<number | undefined>(undefined);
  const [jumpSeq, setJumpSeq] = useState(0);

  const { data: files, isLoading, refetch: refetchFiles } = useQuery<FileEntry[]>({
    queryKey: ['repository', repoId, 'files', currentPath],
    queryFn: () => api.get<FileEntry[]>(`/repositories/${repoId}/files?path=${encodeURIComponent(currentPath)}`),
    enabled: !!repoId,
  });

  const { data: historyDiff, isLoading: historyDiffLoading } = useQuery<GitFileDiff>({
    queryKey: ['repository', repoId, 'file-history-diff', historyCommit?.hash, historyCommit?.path_at_commit],
    queryFn: () =>
      api.get<GitFileDiff>(
        `/repositories/${repoId}/files/history/${historyCommit!.hash}/diff?path=${encodeURIComponent(historyCommit!.path_at_commit)}`,
      ),
    enabled: !!historyCommit,
  });

  // Opening a different file invalidates any commit selected for the old one.
  // `line` comes from a content-search hit. The bumped counter is what makes
  // clicking the SAME hit twice re-scroll: the line number alone is unchanged,
  // so without it the jump effect would not re-run.
  const openFile = (path: string, line?: number) => {
    setSelectedFile(path);
    setTargetLine(line);
    setJumpSeq((n) => n + 1);
    setHistoryCommit(null);
  };

  const handleFileClick = (file: FileEntry) => {
    if (file.type === 'dir') {
      setCurrentPath(file.path);
      setSelectedFile(null);
      setHistoryCommit(null);
    } else {
      openFile(file.path);
    }
  };

  const handleNavigateUp = () => {
    const parts = currentPath.split('/').filter(Boolean);
    parts.pop();
    setCurrentPath(parts.join('/'));
    setSelectedFile(null);
    setHistoryCommit(null);
  };

  const clearSearch = () => {
    setSearchInput('');
    setSubmittedQuery('');
    setShowResults(false);
  };

  return (
    <div className="flex h-full flex-col md:flex-row">
      <div className="flex h-48 min-h-0 w-full shrink-0 flex-col border-b bg-card md:h-auto md:w-1/3 md:border-b-0 md:border-r">
        <RepoSearchBox
          value={searchInput}
          onChange={setSearchInput}
          onSubmit={() => {
            if (!searchInput.trim()) return;
            setSubmittedQuery(searchInput);
            setShowResults(true);
          }}
          onClear={clearSearch}
        />

        {showResults && submittedQuery ? (
          <div className="min-h-0 flex-1">
            <RepoSearchResults
              repoId={repoId}
              query={submittedQuery}
              onOpenFile={openFile}
              onBackToFiles={() => setShowResults(false)}
            />
          </div>
        ) : (
          <div className="min-h-0 flex-1 overflow-auto">
            {/* Once a search has run, offer a way back to its results. */}
            {submittedQuery && (
              <button
                type="button"
                onClick={() => setShowResults(true)}
                className="flex w-full items-center gap-1 border-b border-border px-3 py-1 text-left text-[11px] text-info hover:bg-accent"
              >
                <Search className="h-3 w-3" />
                {t('detail.files.searchBackToResults', { query: submittedQuery })}
              </button>
            )}
            <div className="flex items-center gap-1 px-3 py-2 border-b bg-muted">
              <button onClick={() => refetchFiles()} className="p-0.5 rounded hover:bg-accent text-muted-foreground hover:text-foreground shrink-0" title={t('detail.files.refresh')}><RefreshCw className="w-3.5 h-3.5" /></button>
              <button onClick={() => { setCurrentPath(''); setSelectedFile(null); setHistoryCommit(null); }} className="text-xs text-info hover:underline">root</button>
              {currentPath && (
                <>
                  <span className="text-muted-foreground">/</span>
                  {currentPath.split('/').filter(Boolean).map((part, i, arr) => (
                    <span key={i} className="flex items-center">
                      <span className="text-xs text-foreground">{part}</span>
                      {i < arr.length - 1 && <span className="text-muted-foreground">/</span>}
                    </span>
                  ))}
                  <button onClick={handleNavigateUp} className="ml-auto text-xs text-muted-foreground hover:text-foreground">{t('detail.files.navigateUp')}</button>
                </>
              )}
            </div>
            <div className="p-2">
              {isLoading ? (
                <div className="space-y-1">{[...Array(5)].map((_, i) => <div key={i} className="h-8 bg-muted rounded animate-pulse" />)}</div>
              ) : files && files.length > 0 ? (
                files.map((file) => (
                  <div key={file.path} onClick={() => handleFileClick(file)} className={cn('flex items-center gap-2 px-2 py-1.5 rounded cursor-pointer text-sm', selectedFile === file.path ? 'bg-info/10 text-info' : 'hover:bg-accent')}>
                    {file.type === 'dir' ? (
                      <Folder className="w-4 h-4 text-info shrink-0" />
                    ) : (
                      <File className="w-4 h-4 text-muted-foreground shrink-0" />
                    )}
                    <span className={cn('truncate', file.type === 'dir' && 'font-medium')}>{file.name}</span>
                    {file.type === 'file' && <span className="ml-auto text-xs text-muted-foreground shrink-0">{formatBytes(file.size)}</span>}
                  </div>
                ))
              ) : (
                <div className="text-center py-8 text-muted-foreground text-sm">{t('detail.files.emptyDir')}</div>
              )}
            </div>
          </div>
        )}
      </div>

      <div className="flex-1 min-h-0 flex flex-col bg-card">
        {selectedFile ? (
          <>
            <div className="flex shrink-0 items-center gap-2 border-b px-2 py-1.5">
              <span className="truncate text-xs text-muted-foreground">{selectedFile}</span>
              {/* A commit's diff is a sub-view of the file; offer a way back to
                  the plain content without closing the history rail. */}
              {historyCommit && (
                <button
                  type="button"
                  onClick={() => setHistoryCommit(null)}
                  className="flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <ChevronLeft className="h-3 w-3" />
                  {t('detail.files.contentTab')}
                </button>
              )}
              <button
                type="button"
                onClick={() => setHistoryOpen((v) => !v)}
                className={cn(
                  'ml-auto flex shrink-0 items-center gap-1 rounded px-2 py-0.5 text-[11px] transition-colors',
                  historyOpen ? 'bg-accent font-medium text-foreground' : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <GitCommitHorizontal className="h-3 w-3" />
                {t('detail.files.historyTab')}
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-auto">
              {historyCommit ? (
                historyDiffLoading ? (
                  <div className="flex h-full items-center justify-center text-xs text-muted-foreground">{t('detail.files.historyLoading')}</div>
                ) : historyDiff ? (
                  // Comments are not wired: they anchor to a workspace worktree,
                  // and this is a bare repository view. No callbacks = read-only.
                  <DiffViewer fileDiff={historyDiff} repoName="" mode="unified" />
                ) : (
                  <div className="flex h-full items-center justify-center text-xs text-muted-foreground">{t('detail.files.historyDiffEmpty')}</div>
                )
              ) : (
                <FilePreviewByUrl key={selectedFile} url={getRepoFileContentUrl(repoId, selectedFile)} path={selectedFile} targetLine={targetLine} targetKey={`${selectedFile}:${jumpSeq}`} />
              )}
            </div>
          </>
        ) : (
          <div className="flex items-center justify-center h-full text-muted-foreground text-sm">{t('detail.files.selectFile')}</div>
        )}
      </div>

      {selectedFile && historyOpen && (
        <FileHistorySidebar
          key={selectedFile}
          repoId={repoId}
          path={selectedFile}
          selectedHash={historyCommit?.hash}
          onSelect={setHistoryCommit}
          onClose={() => { setHistoryOpen(false); setHistoryCommit(null); }}
        />
      )}
    </div>
  );
}

// ==================== Worktrees Tab ====================

function RepoWorktreesTab({ repoId }: { repoId: string }) {
  const { t } = useTranslation('repositories');
  const [worktrees, setWorktrees] = useState<WorktreeWithWorkspace[]>([]);
  const [showCreate, setShowCreate] = useState(false);
  const [newWtPath, setNewWtPath] = useState('');
  const [newWtBranch, setNewWtBranch] = useState('');
  const [isLoading, setIsLoading] = useState(false);

  const fetchWorktrees = useCallback(async () => {
    try {
      const data = await api.get<WorktreeWithWorkspace[]>(`/repositories/${repoId}/worktrees`);
      setWorktrees(data || []);
    } catch (err) {
      console.error('Failed to fetch worktrees:', err);
    }
  }, [repoId]);

  useEffect(() => { fetchWorktrees(); }, [fetchWorktrees]);

  const handleCreateWorktree = async () => {
    if (!newWtPath.trim() || !newWtBranch.trim()) return;
    setIsLoading(true);
    try {
      await api.post(`/repositories/${repoId}/worktrees`, { path: newWtPath, branch: newWtBranch });
      setNewWtPath(''); setNewWtBranch(''); setShowCreate(false);
      fetchWorktrees();
    } catch (err) { console.error('Failed to create worktree:', err); }
    finally { setIsLoading(false); }
  };

  const handleRemoveWorktree = async (wt: WorktreeWithWorkspace) => {
    if (!wt.id) return;
    if (!(await confirm(t('detail.worktrees.confirmRemove', { path: wt.path })))) return;
    try { await api.delete(`/repositories/${repoId}/worktrees/${wt.id}`); fetchWorktrees(); }
    catch (err) { console.error('Failed to remove worktree:', err); }
  };

  return (
    <div className="h-full flex flex-col bg-card">
      <div className="flex items-center justify-between px-4 py-3 border-b">
        <h2 className="font-semibold">{t('detail.worktrees.title')}</h2>
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" className="h-8 w-8 p-0" onClick={() => fetchWorktrees()} title={t('detail.worktrees.refresh')}>
            <RefreshCw className="w-4 h-4" />
          </Button>
          <Button size="sm" onClick={() => setShowCreate(!showCreate)}>{showCreate ? t('common:actions.cancel') : t('detail.worktrees.create')}</Button>
        </div>
      </div>
      {showCreate && (
        <div className="flex flex-col gap-2 border-b bg-muted px-4 py-3 sm:flex-row sm:items-center">
          <Input placeholder={t('detail.worktrees.pathPlaceholder')} value={newWtPath} onChange={(e) => setNewWtPath(e.target.value)} className="w-full sm:w-64" />
          <Input placeholder={t('detail.worktrees.branchPlaceholder')} value={newWtBranch} onChange={(e) => setNewWtBranch(e.target.value)} className="w-full sm:w-40" />
          <Button size="sm" onClick={handleCreateWorktree} disabled={isLoading} className="shrink-0">{t('detail.worktrees.createButton')}</Button>
        </div>
      )}
      <div className="flex-1 overflow-auto p-4">
        {worktrees.length > 0 ? worktrees.map((wt) => (
          <div key={wt.path} className="mb-1 flex flex-wrap items-center justify-between gap-2 rounded px-3 py-2 hover:bg-accent">
            <div className="flex min-w-0 items-center gap-2">
              <FolderGit2 className="w-4 h-4 shrink-0 text-info" />
              <div className="min-w-0">
                <div className="truncate text-sm font-medium">{wt.branch}</div>
                <div className="truncate text-xs text-muted-foreground">{wt.path}</div>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {wt.workspace_id ? <span className="text-xs text-success bg-success/10 dark:bg-emerald-950/30 dark:text-emerald-300 px-2 py-0.5 rounded">{t('detail.worktrees.workspaceLabel', { path: wt.workspace_path })}</span> : <span className="text-xs text-muted-foreground">{t('detail.worktrees.noWorkspace')}</span>}
              {wt.has_changes && <span className="text-xs text-warning">{t('detail.worktrees.uncommittedChanges')}</span>}
              {wt.id && <Button variant="ghost" size="sm" className="h-7 text-xs text-destructive hover:text-destructive/80" onClick={() => handleRemoveWorktree(wt)}>{t('detail.worktrees.remove')}</Button>}
            </div>
          </div>
        )) : <div className="text-center py-8 text-muted-foreground">{t('detail.worktrees.empty')}</div>}
      </div>
    </div>
  );
}

// ==================== Settings Tab ====================

function RepoSettingsTab({ repoId, repository }: { repoId: string; repository?: Repository }) {
  const { t } = useTranslation('repositories');
  const [name, setName] = useState(repository?.name || '');
  const [gitRemote, setGitRemote] = useState(repository?.git_remote || '');
  const [defaultBranch, setDefaultBranch] = useState(repository?.default_branch || '');
  const [isSaving, setIsSaving] = useState(false);

  useEffect(() => {
    if (repository) { setName(repository.name); setGitRemote(repository.git_remote || ''); setDefaultBranch(repository.default_branch || ''); }
  }, [repository]);

  const handleSave = async () => {
    setIsSaving(true);
    try { await api.put(`/repositories/${repoId}`, { name, path: repository?.path, git_remote: gitRemote, default_branch: defaultBranch }); toast.success(t('detail.settings.saveSuccess')); }
    catch (err) { console.error('Failed to save:', err); toast.error(t('detail.settings.saveFailed')); }
    finally { setIsSaving(false); }
  };

  const handleDelete = async (deleteFiles: boolean) => {
    const msg = deleteFiles ? t('detail.settings.confirmDeleteWithFiles') : t('detail.settings.confirmDelete');
    if (!(await confirm({ description: msg, destructive: true }))) return;
    try { await api.delete(`/repositories/${repoId}${deleteFiles ? '?delete_directory=true' : ''}`); window.location.href = '/'; }
    catch (err) { console.error('Failed to delete:', err); toast.error(t('detail.settings.deleteFailed')); }
  };

  return (
    <div className="h-full overflow-auto bg-card">
      <div className="mx-auto max-w-2xl p-4 sm:p-6">
        <h2 className="text-lg font-semibold mb-6">{t('detail.settings.title')}</h2>
        <div className="space-y-6">
          <div><label className="block text-sm font-medium text-foreground mb-1">{t('detail.settings.name')}</label><Input value={name} onChange={(e) => setName(e.target.value)} /></div>
          <div><label className="block text-sm font-medium text-foreground mb-1">{t('detail.settings.path')}</label><Input value={repository?.path || ''} disabled className="bg-muted" /></div>
          <div><label className="block text-sm font-medium text-foreground mb-1">{t('detail.settings.remote')}</label><Input value={gitRemote} onChange={(e) => setGitRemote(e.target.value)} placeholder={t('detail.settings.remotePlaceholder')} /></div>
          <div><label className="block text-sm font-medium text-foreground mb-1">{t('detail.settings.defaultBranch')}</label><Input value={defaultBranch} onChange={(e) => setDefaultBranch(e.target.value)} /></div>
          <Button onClick={handleSave} disabled={isSaving}><Save className="w-4 h-4 mr-2" />{isSaving ? t('detail.settings.saving') : t('detail.settings.save')}</Button>
          <hr className="my-6" />
          <RepoGitIdentitySection repoId={repoId} />
          <hr className="my-6" />
          <div>
            <h3 className="text-sm font-semibold text-destructive mb-2">{t('detail.settings.dangerZone')}</h3>
            <div className="flex items-center gap-4">
              <Button variant="outline" size="sm" onClick={() => handleDelete(false)}>{t('detail.settings.deleteRepository')}</Button>
              <Button variant="destructive" size="sm" onClick={() => handleDelete(true)}>{t('detail.settings.deleteWithFiles')}</Button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// ==================== Helpers ====================

function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

function formatRelativeTime(dateStr: string): string {
  if (!dateStr) return '';
  const date = new Date(dateStr);
  const now = new Date();
  const diffMs = now.getTime() - date.getTime();
  const diffMin = Math.floor(diffMs / 60000);
  if (diffMin < 1) return i18n.t('repositories:time.now');
  if (diffMin < 60) return i18n.t('repositories:time.minutesAgo', { count: diffMin });
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return i18n.t('repositories:time.hoursAgo', { count: diffHour });
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 7) return i18n.t('repositories:time.daysAgo', { count: diffDay });
  return date.toLocaleDateString(i18n.language || 'zh-CN', { month: '2-digit', day: '2-digit' });
}
