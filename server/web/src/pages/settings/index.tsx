import { useState, type ReactNode } from 'react'
import { useSearch, Link, useNavigate } from '@tanstack/react-router'
import {
  BadgeCheck,
  Bot,
  Building2,
  Cpu,
  GitBranch,
  Info,
  KeyRound,
  Layers,
  Library,
  Menu,
  MonitorCog,
  Plug,
  Settings2,
  Server,
  Share2,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  UserCog,
  type LucideIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetTrigger } from '@/components/ui/sheet'
import { AboutSettings } from './about-settings'
import { CapabilitySettings } from './capability-settings'
import { EnvSettings } from './env-settings'
import { ModelSettings } from './model-settings'
import { GeneralSettings } from './general-settings'
import { GitCredentialsSettings } from './git-credentials-settings'
import { GitIdentitySettings } from './git-identity-settings'
import { LicenseSettings } from './license-settings'
import { MobileAccessSettings } from './mobile-access'
import { SkillSettings } from './skill-settings'
import { AgentSettings } from './agent-settings'
import { SceneListPage } from '@/pages/scenes/scene-list-page'
import { SystemDepsSettings } from './system-deps-settings'
import { UsersSettings } from './users-settings'
import { IntegrationsPage } from './integrations'
import { WorkspaceCleanupSettings } from './workspace-cleanup-settings'
import { ShareSettings } from './share-settings'
import { ImBotSettings } from './imbot-settings'
import { SecurityTab } from './security/security-tab'
import { useOrgStore } from '@/stores/org-store'
import { useAuthStore } from '@/stores/auth-store'
import { useConfigStore } from '@/stores/config-store'
import { useLicenseStore } from '@/stores/license-store'

type SettingsTab = 'general' | 'users' | 'security' | 'providers' | 'models' | 'capability' | 'git-identity' | 'mobile-access' | 'system-deps' | 'skills' | 'integrations' | 'license' | 'share' | 'imbot' | 'workspace-cleanup' | 'about' | 'scenes' | 'agents'

interface TabVisibilityCtx {
  authEnabled: boolean
  isAdmin: boolean
  isOrgManagerSomewhere: boolean
}

// `hiddenInTabBar` keeps a tab resolvable via ?tab=<id> (e.g. desktop tray
// shortcut to mobile-access) while hiding the button from the visible tab row.
const tabs: { id: SettingsTab; labelKey: string; icon?: LucideIcon; visible?: (ctx: TabVisibilityCtx) => boolean; hiddenInTabBar?: boolean }[] = [
  { id: 'general', labelKey: 'tabs.general', icon: SlidersHorizontal },
  { id: 'system-deps', labelKey: 'tabs.systemDeps', icon: Cpu },
  { id: 'skills', labelKey: 'tabs.skills', icon: Sparkles },
  { id: 'scenes', labelKey: 'tabs.scenes', icon: Layers },
  { id: 'agents', labelKey: 'tabs.agents', icon: Bot },
  { id: 'providers', labelKey: 'tabs.providers', icon: Server },
  { id: 'models', labelKey: 'tabs.models', icon: Library },
  { id: 'capability', labelKey: 'tabs.capability', icon: KeyRound },
  { id: 'git-identity', labelKey: 'tabs.gitIdentity', icon: GitBranch },
  { id: 'users', labelKey: 'tabs.users', icon: UserCog, visible: ({ authEnabled, isAdmin }) => authEnabled && isAdmin },
  { id: 'security', labelKey: 'tabs.security', icon: ShieldCheck, visible: ({ authEnabled }) => authEnabled },
  { id: 'mobile-access', labelKey: 'tabs.mobileAccess', icon: MonitorCog, hiddenInTabBar: true },
  { id: 'integrations', labelKey: 'tabs.integrations', icon: Plug },
  { id: 'license', labelKey: 'tabs.license', icon: BadgeCheck, visible: ({ authEnabled, isAdmin }) => authEnabled && isAdmin },
  // 分享（团队版专属）：个人版（非 authEnabled）不显示。
  { id: 'share', labelKey: 'tabs.share', icon: Share2, visible: ({ authEnabled, isAdmin }) => authEnabled && isAdmin },
  { id: 'imbot', labelKey: 'tabs.imbot', icon: Bot },
  { id: 'workspace-cleanup', labelKey: 'tabs.workspaceCleanup', icon: Trash2 },
  { id: 'about', labelKey: 'tabs.about', icon: Info },
]

// Scenes and the agent registry are configuration screens: they render inside
// the Settings shell (left nav + content), not as standalone pages. "About" is
// intentionally not grouped here — it renders as a pinned footer entry.
const navGroups: { id: string; labelKey: string; tabIds: SettingsTab[] }[] = [
  { id: 'personal', labelKey: 'groups.personal', tabIds: ['general', 'security'] },
  { id: 'team', labelKey: 'groups.team', tabIds: ['users', 'share', 'license'] },
  { id: 'access', labelKey: 'groups.access', tabIds: ['imbot', 'integrations', 'capability'] },
  { id: 'resources', labelKey: 'groups.resources', tabIds: ['scenes', 'skills', 'agents'] },
  { id: 'models', labelKey: 'groups.models', tabIds: ['providers', 'models'] },
  { id: 'system', labelKey: 'groups.system', tabIds: ['system-deps', 'git-identity', 'workspace-cleanup'] },
]

// Map legacy ?tab values to their current home so old bookmarks/links don't
// silently fall back to "general". Returns undefined when the tab exists
// but is hidden for the current ctx.
const tabAliases: Record<string, string> = {
  // Git 凭证 used to be its own tab; merged into Git 署名 tab (now labeled
  // "Git") as a second section below the personal default email. Keep the
  // alias so old ?tab=git-credentials links still land on the right page.
  'git-credentials': 'git-identity',
  // Claude/Codex account login is now owned by System Dependencies. Keep old
  // query links useful without continuing to expose multi-account settings.
  'claude-accounts': 'system-deps',
  'codex-accounts': 'system-deps',
  // Provider usage stats merged into the model library page as its usage tab.
  'provider-usage': 'models',
  // Raw env presets no longer have a top-level tab; providers manage platform
  // env now, so old ?tab=env bookmarks land on the providers page.
  env: 'providers',
  // Bot management moved out of Settings into the Bot-first navigation; keep
  // old ?tab=bots bookmarks from landing on a blank page.
  bots: 'general',
}

function resolveTab(tab: string | undefined, ctx: TabVisibilityCtx): SettingsTab | undefined {
  if (!tab) return undefined
  const aliased = tabAliases[tab] ?? tab
  const match = tabs.find(t => t.id === aliased)
  if (!match) return undefined
  if (match.visible && !match.visible(ctx)) return undefined
  return match.id as SettingsTab
}

interface SettingsPageProps {
  children?: ReactNode
  orgsActive?: boolean
}

export function SettingsPage({ children, orgsActive = false }: SettingsPageProps) {
  const { t } = useTranslation('settings')
  const search = useSearch({ strict: false }) as { tab?: string }
  const navigate = useNavigate()
  const myOrgs = useOrgStore((s) => s.myOrgs)
  const authUser = useAuthStore((s) => s.user)
  const authEnabled = useConfigStore((s) => s.authEnabled)
  const isAdmin = authUser?.role === 'admin'
  const isOrgManagerSomewhere = myOrgs.some((o) => o.role === 'owner' || o.role === 'admin')
  const ctx: TabVisibilityCtx = { authEnabled, isAdmin, isOrgManagerSomewhere }
  // 多租户组织是功能分级能力：license 未启用 org 时隐藏组织入口（开源个人版）。
  const orgEnabled = useLicenseStore((s) => s.orgEnabled)
  const showOrgsLink = orgEnabled && authEnabled && (myOrgs.length > 0 || isAdmin)

  const [activeTab, setActiveTab] = useState<SettingsTab>(() => resolveTab(search.tab, ctx) ?? 'general')
  const [mobileNavOpen, setMobileNavOpen] = useState(false)

  // Re-sync when the URL ?tab changes (e.g. tray menu navigates here from
  // another page). Done as a render-time adjustment instead of a useEffect to
  // avoid the cascading render the eslint rule warns about.
  const [prevSearchTab, setPrevSearchTab] = useState(search.tab)
  if (search.tab !== prevSearchTab) {
    setPrevSearchTab(search.tab)
    const next = resolveTab(search.tab, ctx)
    if (next) setActiveTab(next)
  }

  const visibleTabs = tabs.filter(t => (!t.visible || t.visible(ctx)) && !t.hiddenInTabBar)
  const visibleTabById = new Map(visibleTabs.map((tab) => [tab.id, tab]))
  const activeTabMeta = tabs.find((tab) => tab.id === activeTab)
  const aboutTabMeta = tabs.find((tab) => tab.id === 'about')
  function handleTabClick(tabId: SettingsTab) {
    setActiveTab(tabId)
    void navigate({ to: '/settings', search: { tab: tabId } })
  }
  function renderAboutEntry(mobile: boolean) {
    if (!aboutTabMeta) return null
    const Icon = aboutTabMeta.icon ?? Info
    const selected = !children && activeTab === 'about'
    return (
      <Button
        type="button"
        variant="ghost"
        size="sm"
        aria-current={selected ? 'page' : undefined}
        onClick={() => {
          handleTabClick('about')
          if (mobile) setMobileNavOpen(false)
        }}
        className={cn(
          mobile ? 'h-10' : 'h-9',
          'w-full justify-start gap-2 px-2 text-left text-warm-text-muted',
          selected && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
        )}
      >
        <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
        <span className="truncate">{t(aboutTabMeta.labelKey)}</span>
      </Button>
    )
  }
  // Grouped nav entries shared by the desktop sidebar and the mobile drawer;
  // groups with nothing visible to show are dropped entirely.
  const navEntries = navGroups
    .map((group) => ({
      id: group.id,
      labelKey: group.labelKey,
      tabs: group.tabIds
        .map((id) => visibleTabById.get(id))
        .filter((tab): tab is (typeof visibleTabs)[number] => Boolean(tab)),
      hasOrgEntry: group.id === 'team' && showOrgsLink,
    }))
    .filter((group) => group.tabs.length > 0 || group.hasOrgEntry)

  return (
    <div className="flex h-full min-h-0 flex-col bg-warm-canvas">
      <div className="shrink-0 border-b border-warm-border bg-warm-surface px-4 py-4 sm:px-6 sm:py-5 lg:px-8">
        <div>
          <h1 className="text-2xl font-semibold text-warm-text">{t('page.title')}</h1>
          <p className="mt-1 text-sm text-warm-text-muted">{t('page.description')}</p>
        </div>
      </div>

      <div className="flex min-h-0 flex-1 flex-col lg:flex-row">
        {/* Mobile: the grouped sidebar would turn into a horizontally scrolling
            strip of tall vertical lists, so it collapses into a left drawer
            opened from a trigger that always shows the active tab. */}
        <div className="shrink-0 border-b border-warm-border bg-warm-surface px-4 py-3 md:hidden">
          <Sheet open={mobileNavOpen} onOpenChange={setMobileNavOpen}>
            <SheetTrigger asChild>
              <Button
                type="button"
                variant="outline"
                data-testid="settings-mobile-nav-trigger"
                className="h-11 w-full justify-between gap-2 px-3 text-sm font-normal"
              >
                <span className="flex min-w-0 items-center gap-2">
                  {(() => {
                    const Icon = orgsActive ? Building2 : activeTabMeta?.icon ?? Settings2
                    return <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                  })()}
                  <span className="truncate">
                    {orgsActive
                      ? t('page.orgsLink')
                      : activeTabMeta
                        ? t(activeTabMeta.labelKey)
                        : t('page.navLabel')}
                  </span>
                </span>
                <Menu className="h-4 w-4 shrink-0 text-warm-text-muted" aria-hidden="true" />
              </Button>
            </SheetTrigger>
            <SheetContent
              side="left"
              className="flex w-4/5 max-w-xs flex-col gap-0 border-warm-border bg-warm-surface p-0"
            >
              <SheetHeader className="border-b border-warm-border px-4 py-3 text-left">
                <SheetTitle className="text-sm font-semibold text-warm-text">
                  {t('page.navLabel')}
                </SheetTitle>
              </SheetHeader>
              <nav
                className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3"
                aria-label={t('page.navLabel')}
              >
                {navEntries.map((group) => (
                  <div key={group.id} data-settings-group={group.id} className="space-y-1">
                    <div className="px-2 pb-1 text-xs font-medium uppercase tracking-normal text-warm-text-muted">
                      {t(group.labelKey)}
                    </div>
                    <div className="space-y-1">
                      {group.tabs.map((tab) => {
                        const Icon = tab.icon ?? Settings2
                        const selected = !children && activeTab === tab.id
                        return (
                          <Button
                            key={tab.id}
                            type="button"
                            variant="ghost"
                            size="sm"
                            aria-current={selected ? 'page' : undefined}
                            onClick={() => {
                              handleTabClick(tab.id)
                              setMobileNavOpen(false)
                            }}
                            className={cn(
                              'h-10 w-full justify-start gap-2 px-2 text-left text-warm-text-muted',
                              selected && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                            )}
                          >
                            <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                            <span className="truncate">{t(tab.labelKey)}</span>
                          </Button>
                        )
                      })}
                      {group.hasOrgEntry && (
                        <Button
                          asChild
                          variant="ghost"
                          size="sm"
                          className={cn(
                            'h-10 w-full justify-start gap-2 px-2 text-left text-warm-text-muted',
                            orgsActive && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                          )}
                        >
                          <Link to="/settings/orgs" onClick={() => setMobileNavOpen(false)}>
                            <Building2 className="h-4 w-4 shrink-0" aria-hidden="true" />
                            <span className="truncate">{t('page.orgsLink')}</span>
                          </Link>
                        </Button>
                      )}
                    </div>
                  </div>
                ))}
              </nav>
              <div data-settings-about className="shrink-0 border-t border-warm-border p-3">
                {renderAboutEntry(true)}
              </div>
            </SheetContent>
          </Sheet>
        </div>

        <aside className="hidden shrink-0 flex-col border-b border-warm-border bg-warm-surface px-4 py-4 md:flex lg:min-h-0 lg:w-72 lg:border-b-0 lg:border-r lg:overflow-hidden lg:px-5 lg:py-6">
          <nav className="flex flex-1 gap-3 overflow-x-auto lg:min-h-0 lg:flex-col lg:overflow-y-auto lg:overflow-x-hidden" aria-label={t('page.navLabel')}>
            {navEntries.map((group) => (
              <div key={group.id} data-settings-group={group.id} className="min-w-48 space-y-1 lg:min-w-0">
                <div className="px-2 pb-1 text-xs font-medium uppercase tracking-normal text-warm-text-muted">
                  {t(group.labelKey)}
                </div>
                <div className="space-y-1">
                  {group.tabs.map((tab) => {
                    const Icon = tab.icon ?? Settings2
                    const selected = !children && activeTab === tab.id
                    return (
                      <Button
                        key={tab.id}
                        type="button"
                        variant="ghost"
                        size="sm"
                        aria-current={selected ? 'page' : undefined}
                        onClick={() => handleTabClick(tab.id)}
                        className={cn(
                          'h-9 w-full justify-start gap-2 px-2 text-left text-warm-text-muted',
                          selected && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                        )}
                      >
                        <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                        <span className="truncate">{t(tab.labelKey)}</span>
                      </Button>
                    )
                  })}
                  {group.hasOrgEntry && (
                    <Button
                      asChild
                      variant="ghost"
                      size="sm"
                      className={cn(
                        'h-9 w-full justify-start gap-2 px-2 text-left text-warm-text-muted',
                        orgsActive && 'bg-brand-soft text-brand hover:bg-brand-soft hover:text-brand'
                      )}
                    >
                      <Link to="/settings/orgs">
                        <Building2 className="h-4 w-4 shrink-0" aria-hidden="true" />
                        <span className="truncate">{t('page.orgsLink')}</span>
                      </Link>
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </nav>
          <div data-settings-about className="mt-3 shrink-0 border-t border-warm-border pt-3 lg:mt-4 lg:pt-4">
            {renderAboutEntry(false)}
          </div>
        </aside>

        <div className="min-w-0 flex-1 overflow-y-auto px-4 py-4 sm:px-5 sm:py-5 lg:px-8 lg:py-6">
          <div className="max-w-5xl">
            {children ? (
              <div className="mb-5 hidden items-center gap-2 text-sm text-warm-text-muted md:flex">
                <Building2 className="h-4 w-4" aria-hidden="true" />
                <span>{t('page.orgsLink')}</span>
              </div>
            ) : activeTabMeta && (
              <div className="mb-5 hidden items-center gap-2 text-sm text-warm-text-muted md:flex">
                {(() => {
                  const Icon = activeTabMeta.icon ?? Settings2
                  return <Icon className="h-4 w-4" aria-hidden="true" />
                })()}
                <span>{t(activeTabMeta.labelKey)}</span>
              </div>
            )}
            {children ?? (
              <>
                {activeTab === 'general' && <GeneralSettings />}
                {activeTab === 'system-deps' && <SystemDepsSettings />}
                {activeTab === 'skills' && <SkillSettings />}
                {activeTab === 'scenes' && <SceneListPage embedded />}
                {activeTab === 'agents' && <AgentSettings />}
                {activeTab === 'providers' && <EnvSettings />}
                {activeTab === 'models' && <ModelSettings />}
                {activeTab === 'capability' && <CapabilitySettings />}
                {activeTab === 'git-identity' && (
                  <>
                    <GitIdentitySettings />
                    <GitCredentialsSettings />
                  </>
                )}
                {activeTab === 'users' && authEnabled && isAdmin && <UsersSettings />}
                {activeTab === 'security' && authEnabled && <SecurityTab />}
                {activeTab === 'mobile-access' && <MobileAccessSettings />}
                {activeTab === 'integrations' && <IntegrationsPage />}
                {activeTab === 'license' && authEnabled && isAdmin && <LicenseSettings />}
                {activeTab === 'share' && <ShareSettings />}
                {activeTab === 'imbot' && <ImBotSettings />}
                {activeTab === 'workspace-cleanup' && <WorkspaceCleanupSettings />}
                {activeTab === 'about' && <AboutSettings />}
              </>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
