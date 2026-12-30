import { useState, useEffect } from 'react';
import { Link, useParams, useNavigate, useSearch } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { Eye, EyeOff, PanelLeftOpen, Plus, Search } from 'lucide-react';
import { cn } from '@/lib/utils';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import { useOwnerGrouping } from '@/lib/hooks/use-owner-grouping';
import { useAppStore } from '@/stores/app';
import { NewProjectDialog } from '@/components/dialogs/new-project-dialog';
import { OwnerGroupSection } from '@/components/shared/owner-group-section';
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet';
import { Button } from '@/components/ui/button';
import { ProjectDetailPage } from './project-detail-page';
import type { Project } from '@/types/api';

export function ProjectLayout() {
  const { t } = useTranslation('projects');
  const [showHidden, setShowHidden] = useState(false);
  const statusFilter = showHidden ? 'active,hidden' : 'active';
  const { projects, isLoading } = useProjectsWithStats(statusFilter);
  const { lastOpenedProject, setLastOpenedProject } = useAppStore();
  const [search, setSearch] = useState('');
  const [newProjectOpen, setNewProjectOpen] = useState(false);
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const navigate = useNavigate();

  // Filter by search, then order alphabetically by name (dictionary order).
  // Sorting the filtered list here drives both the flat list and the grouped
  // view below (useOwnerGrouping preserves item order within each group).
  const filtered = (projects ?? [])
    .filter((p) => p.name.toLowerCase().includes(search.toLowerCase()))
    .sort((a, b) => a.name.localeCompare(b.name));

  const grouping = useOwnerGrouping(filtered);

  const params = useParams({ strict: false });
  const selectedProjectId = (params as Record<string, string | undefined>).id;
  const selectedProject = (projects ?? []).find((p) => String(p.id) === selectedProjectId);

  // Deep link from elsewhere in the app (?tab=memory / legacy ?tab=settings).
  // The tab bar lives in ProjectDetailPage, which is mounted here rather than
  // by the route, so the search params have to be read at this level and
  // passed down. Legacy ?tab=kanban falls back to the default 资源与配置 tab.
  const deepLink = useSearch({ strict: false }) as { tab?: string; section?: string };
  const initialTab =
    deepLink.tab === 'memory'
      ? 'memory'
      : deepLink.tab === 'settings' || deepLink.section
        ? 'settings'
        : 'sessions';

  // Record last opened project
  useEffect(() => {
    if (selectedProjectId) {
      setLastOpenedProject(selectedProjectId);
    }
  }, [selectedProjectId, setLastOpenedProject]);

  // Redirect when no project selected
  useEffect(() => {
    if (selectedProjectId || isLoading || !projects) return;

    // Try last opened
    if (lastOpenedProject && projects.some((p) => String(p.id) === lastOpenedProject)) {
      navigate({ to: '/projects/$id', params: { id: lastOpenedProject }, replace: true });
      return;
    }

    // Try first item
    if (projects.length > 0) {
      navigate({ to: '/projects/$id', params: { id: String(projects[0].id) }, replace: true });
      return;
    }
  }, [selectedProjectId, isLoading, projects, lastOpenedProject, navigate]);

  const renderProjectItem = (project: Project) => {
    const isActive = selectedProjectId === String(project.id);
    const isHidden = project.status === 'hidden';

    // Color hierarchy (see docs/design-system.md):
    //   sidebar bg          warm-muted          (group container)
    //   project default     warm-surface        (white card, lifts above sidebar)
    //   project hover       warm-canvas         (subtle off-white for affordance)
    //   project selected    brand-soft + 3px brand left rail
    // Owner identity is conveyed by the OwnerGroupSection header (chevron +
    // icon + label color), not by tinting every project row.
    return (
      <div key={project.id} className={cn('group relative mx-1 mb-0.5', isHidden && 'opacity-50')}>
        <Link
          to="/projects/$id"
          params={{ id: String(project.id) }}
          onClick={() => setMobileListOpen(false)}
          className={cn(
            'block border-l-[3px] px-2.5 py-2 rounded-r-md transition-colors duration-150',
            isActive
              ? 'border-l-brand bg-brand-soft'
              : 'border-l-transparent bg-warm-surface hover:bg-warm-canvas hover:border-l-warm-text-muted/30'
          )}
        >
          {/* Row 1: Name */}
          <div className="flex items-center justify-between gap-2 min-w-0">
            <span className="text-sm font-medium truncate text-warm-text">
              {project.name}
            </span>
          </div>

          {/* Row 2: Description */}
          {project.description && project.description.trim() && (
            <div className="text-[11px] text-warm-text-muted/70 truncate mt-0.5">
              {project.description}
            </div>
          )}
        </Link>
      </div>
    );
  };

  // Project rail content — shared by the desktop sidebar and the mobile
  // slide-over so both stay in sync.
  const sidebarContent = (
    <>
        {/* Header — fixed 40px so it lines up exactly with the right-hand tab
            bar (project-detail-page) and the workspace header; both are h-10. */}
        <div className="flex h-10 shrink-0 items-center justify-between px-3 border-b border-warm-border">
          <span className="text-sm font-semibold text-warm-text">{t('title')}</span>
          <div className="flex items-center gap-0.5">
            <button
              className={cn(
                'p-0.5 rounded transition-colors',
                showHidden
                  ? 'text-brand hover:bg-brand-soft'
                  : 'text-warm-text-muted hover:bg-warm-border/50 hover:text-warm-text'
              )}
              aria-label={showHidden ? t('detail.hideHidden') : t('detail.showHidden')}
              title={showHidden ? t('detail.hideHidden') : t('detail.showHidden')}
              onClick={() => setShowHidden(!showHidden)}
            >
              {showHidden ? <Eye className="w-3.5 h-3.5" /> : <EyeOff className="w-3.5 h-3.5" />}
            </button>
            <button
              className="p-0.5 rounded hover:bg-warm-border/50 text-warm-text-muted hover:text-warm-text transition-colors"
              aria-label={t('detail.newProject')}
              title={t('detail.newProject')}
              onClick={() => setNewProjectOpen(true)}
            >
              <Plus className="w-4 h-4" />
            </button>
          </div>
        </div>

        {/* Search */}
        <div className="px-2 py-1.5 border-b border-warm-border">
          <div className="flex items-center gap-1.5 bg-warm-surface border border-warm-border rounded-md px-2 py-1">
            <Search className="w-3.5 h-3.5 text-warm-text-muted shrink-0" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('list.searchPlaceholder')}
              className="flex-1 text-xs outline-none bg-transparent text-warm-text placeholder:text-warm-text-muted"
            />
          </div>
        </div>

        {/* Project list */}
        <div className="flex-1 overflow-y-auto py-1.5">
          {isLoading ? (
            <div className="px-3 py-4 text-xs text-warm-text-muted text-center">{t('common:actions.loading')}</div>
          ) : filtered.length === 0 ? (
            <div className="px-3 py-4 text-xs text-warm-text-muted text-center">
              {search ? t('common:status.noMatchingResults') : t('list.empty')}
            </div>
          ) : (
            grouping.mode === 'flat' ? (
              filtered.map(renderProjectItem)
            ) : (
              grouping.groups.map((g) => (
                <OwnerGroupSection
                  key={g.key}
                  ownerKey={g.key}
                  label={g.label}
                  icon={g.icon}
                  count={g.items.length}
                  storageKey={`projects:${g.key}`}
                >
                  {g.items.map(renderProjectItem)}
                </OwnerGroupSection>
              ))
            )
          )}
        </div>
    </>
  );

  return (
    <div className="flex h-full">
      {/* Left sidebar - Project list (desktop) */}
      <aside className="hidden w-64 shrink-0 flex-col border-r border-warm-border bg-warm-muted md:flex">
        {sidebarContent}
      </aside>

      {/* Right content - Project detail */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Mobile: pick a project from a slide-over instead of a fixed rail. */}
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-warm-border bg-warm-muted px-2 md:hidden">
          <Button
            variant="ghost"
            size="icon"
            onClick={() => setMobileListOpen(true)}
            className="h-8 w-8 shrink-0"
            aria-label={t('title')}
            title={t('title')}
          >
            <PanelLeftOpen className="h-4 w-4" />
          </Button>
          <span className="min-w-0 flex-1 truncate text-sm font-medium text-warm-text">
            {selectedProject?.name ?? t('title')}
          </span>
          <Button
            variant="ghost"
            size="icon"
            onClick={() => setNewProjectOpen(true)}
            className="h-8 w-8 shrink-0"
            aria-label={t('detail.newProject')}
            title={t('detail.newProject')}
          >
            <Plus className="h-4 w-4" />
          </Button>
        </div>

        <div className="min-h-0 flex-1">
          {selectedProjectId ? (
            <ProjectDetailPage
              key={selectedProjectId}
              projectId={selectedProjectId}
              initialTab={initialTab}
              initialSettingsSection={deepLink.section}
            />
          ) : isLoading ? (
          <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
            {t('common:actions.loading')}
          </div>
        ) : (projects ?? []).length === 0 ? (
          <div className="flex flex-col items-center justify-center h-full gap-3 text-muted-foreground">
            <p className="text-sm">{t('list.empty')}</p>
            <button
              onClick={() => setNewProjectOpen(true)}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm bg-info text-white rounded-md hover:bg-info/90 transition-colors"
            >
              <Plus className="w-4 h-4" />
              {t('list.createProject')}
            </button>
          </div>
        ) : null}
        </div>
      </div>

      {/* Mobile project switcher */}
      <Sheet open={mobileListOpen} onOpenChange={setMobileListOpen}>
        <SheetContent side="left" className="w-4/5 max-w-xs gap-0 p-0">
          <SheetTitle className="sr-only">{t('title')}</SheetTitle>
          <div className="flex h-full flex-col overflow-hidden bg-warm-muted">
            {sidebarContent}
          </div>
        </SheetContent>
      </Sheet>

      <NewProjectDialog open={newProjectOpen} onOpenChange={setNewProjectOpen} />
    </div>
  );
}
