import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import type { Project } from '@/types/api'
import { ProjectMemoryTab } from '../project/memory-tab'
import { ProjectSettingsTab } from '../project/settings-tab'
import { ProjectSessionsTab } from '../project/sessions-tab'

type ProjectTab = 'sessions' | 'settings' | 'memory'

interface ProjectDetailPageProps {
  projectId: string
  // Deep-link entry point: which top-level tab (and, for settings, which
  // sub-section) to open on mount. Legacy `?tab=kanban` links fall back to the
  // default sessions tab since the project board was removed.
  initialTab?: 'kanban' | 'memory' | 'settings' | 'sessions'
  initialSettingsSection?: string
}

function resolveInitialTab(
  initialTab: ProjectDetailPageProps['initialTab'],
  initialSettingsSection?: string,
): ProjectTab {
  if (initialTab === 'memory') return 'memory'
  if (initialTab === 'settings' || initialSettingsSection) return 'settings'
  return 'sessions'
}

const PROJECT_TABS: ProjectTab[] = ['sessions', 'settings', 'memory']

export function ProjectDetailPage({
  projectId,
  initialTab,
  initialSettingsSection,
}: ProjectDetailPageProps) {
  const { t } = useTranslation('projects')
  const [activeTab, setActiveTab] = useState<ProjectTab>(() => resolveInitialTab(initialTab, initialSettingsSection))
  const projectIdNum = parseInt(projectId, 10)

  const { data: project, isLoading } = useQuery({
    queryKey: ['project', projectId],
    queryFn: () => api.get<Project>(`/projects/${projectId}`),
    retry: 1,
  })

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('common:actions.loading')}
      </div>
    )
  }

  if (!project) {
    return (
      <div className="flex items-center justify-center h-full text-muted-foreground text-sm">
        {t('detail.notFound')}
      </div>
    )
  }

  return (
    <div className="flex flex-col h-full">
      {/* Fixed 40px chrome row (matches the workspace header height). */}
      <div className="flex h-10 shrink-0 items-center gap-1 overflow-x-auto border-b border-warm-border bg-warm-muted px-2 sm:px-4 md:overflow-visible">
        {PROJECT_TABS.map((tab) => (
          <button
            key={tab}
            onClick={() => setActiveTab(tab)}
            className={`h-full flex items-center px-2 text-sm font-medium border-b-2 -mb-px transition-colors shrink-0 sm:px-3 ${
              activeTab === tab
                ? 'border-b-info text-info'
                : 'border-b-transparent text-muted-foreground hover:text-foreground'
            }`}
          >
            {t(`detail.tabs.${tab}`)}
          </button>
        ))}
      </div>

      {/* Tab content */}
      <div className="flex-1 min-w-0 overflow-hidden">
        {activeTab === 'sessions' && (
          <div className="h-full overflow-y-auto">
            <ProjectSessionsTab projectId={projectIdNum} />
          </div>
        )}
        {activeTab === 'memory' && (
          <div className="h-full overflow-y-auto">
            <ProjectMemoryTab projectId={projectIdNum} owner={project.owner} />
          </div>
        )}
        {activeTab === 'settings' && (
          <div className="h-full overflow-y-auto">
            <ProjectSettingsTab
              projectId={projectIdNum}
              initialSection={initialSettingsSection}
            />
          </div>
        )}
      </div>
    </div>
  )
}
