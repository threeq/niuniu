import { lazy, type ComponentType } from 'react';
import { createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router';
import { App } from './App';
import { RootLayout } from './components/layout/root-layout';
import { useAuthStore } from './stores/auth-store';
import { isAuthEnabled } from './lib/edition';
import { shouldDivertToSystemDeps } from './lib/system-deps-gate';
import { isLegacyBotGroupsTab } from './lib/settings-tab-redirect';

// --- Eager pages -----------------------------------------------------------
// Kept in the initial bundle because they are the above-the-fold entry points
// (one of these is always the first painted screen): the team-edition login,
// the team and personal landing (/workspaces).
import { LoginPage } from './pages/login/login-page';
import { WorkspaceListPage } from './pages/workspaces/workspace-list-page';

// --- Lazy pages ------------------------------------------------------------
// Everything below is route-split into its own chunk and only fetched when the
// route is first visited. This keeps the first-open bundle small (important on
// iPad / slow links). Heavy editors live here transitively: the workspace IDE
// pulls in xterm, the dashboards/scenes pull in echarts, file-preview pulls in
// xlsx / mammoth / pptx, etc. — none of it is parsed on first paint.
// `lazyNamed` adapts our named page exports to React.lazy's default-export
// contract. Components suspend against the boundary inside <RootLayout>.
function lazyNamed<M, K extends keyof M>(loader: () => Promise<M>, name: K): M[K] {
  // The runtime value is a React.lazy component; we re-assert the original
  // export's type so callers keep full prop type-checking at the JSX site.
  return lazy(() =>
    loader().then((m) => ({ default: m[name] as ComponentType<unknown> })),
  ) as unknown as M[K];
}

const ImBotOnboardingPage = lazyNamed(() => import('./pages/imbot/onboarding'), 'ImBotOnboardingPage');
const WorkspaceSharePage = lazyNamed(() => import('./pages/share/workspace-share-page'), 'WorkspaceSharePage');

const CredentialOnboardingPage = lazyNamed(
  () => import('./pages/credential/onboarding'),
  'CredentialOnboardingPage',
);

const IntakeSecretPage = lazyNamed(() => import('./pages/intake-secret'), 'IntakeSecretPage');

const WorkspacePage = lazyNamed(() => import('./pages/workspaces/workspace-page'), 'WorkspacePage');
const WorkspacesOverview = lazyNamed(() => import('./pages/workspaces/workspaces-overview'), 'WorkspacesOverview');
const WorkspaceSidebar = lazyNamed(() => import('./pages/workspaces/workspace-sidebar'), 'WorkspaceSidebar');
const ProjectKanbanPage = lazyNamed(() => import('./pages/projects/project-kanban-page'), 'ProjectKanbanPage');
const ProjectLayout = lazyNamed(() => import('./pages/projects/project-layout'), 'ProjectLayout');
const RepositoryListPage = lazyNamed(() => import('./pages/repositories/repository-list-page'), 'RepositoryListPage');
const RepositoryDetailPage = lazyNamed(() => import('./pages/repositories'), 'RepositoryDetailPage');
const RepositoryLayout = lazyNamed(() => import('./pages/repositories/repository-layout'), 'RepositoryLayout');
const KnowledgeBasesPage = lazyNamed(() => import('./pages/knowledge-bases/knowledge-bases-page'), 'KnowledgeBasesPage');
const KnowledgeBaseLayout = lazyNamed(() => import('./pages/knowledge-bases/knowledge-base-layout'), 'KnowledgeBaseLayout');
const KnowledgeBaseDetailPage = lazyNamed(() => import('./pages/knowledge-bases/knowledge-base-detail-page'), 'KnowledgeBaseDetailPage');
const SettingsPage = lazyNamed(() => import('./pages/settings'), 'SettingsPage');
const SchedulesPage = lazyNamed(() => import('./pages/schedules'), 'SchedulesPage');
const SceneDetailPage = lazyNamed(() => import('./pages/scenes/scene-detail-page'), 'SceneDetailPage');
const SceneNewPage = lazyNamed(() => import('./pages/scenes/scene-new-page'), 'SceneNewPage');
const SceneEditPage = lazyNamed(() => import('./pages/scenes/scene-edit-page'), 'SceneEditPage');
const OrgsListPage = lazyNamed(() => import('./pages/settings/orgs'), 'OrgsListPage');
const OrgDetailPage = lazyNamed(() => import('./pages/settings/orgs/org-detail-page'), 'OrgDetailPage');
const IntegrationsPage = lazyNamed(() => import('./pages/settings/integrations'), 'IntegrationsPage');
const DashboardsPage = lazyNamed(() => import('./pages/dashboards/dashboards-page'), 'DashboardsPage');
const DashboardDetail = lazyNamed(() => import('./pages/dashboards/dashboard-detail'), 'DashboardDetail');
const IntakeReviewPage = lazyNamed(
  () => import('./pages/intake/intake-review-page'),
  'IntakeReviewPage',
);
const BotMainPage = lazyNamed(() => import('./pages/bots/bot-main-page'), 'BotMainPage');
const BotTaskPage = lazyNamed(() => import('./pages/bots/bot-task-page'), 'BotTaskPage');
const BotGroupChatPage = lazyNamed(
  () => import('./pages/bots/bot-group-chat-page'),
  'BotGroupChatPage',
);

function requireAuth() {
  return async () => {
    const authEnabled = await isAuthEnabled();
    if (!authEnabled) return;
    const { isAuthenticated } = useAuthStore.getState();
    if (!isAuthenticated) {
      throw redirect({ to: '/login' });
    }
  };
}

const rootRoute = createRootRoute({ component: App });

// Public token-authed page — mounted directly on rootRoute so it is accessible
// without a session (no requireAuth beforeLoad).
const imbotOnboardingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/imbot/onboarding/$token',
  component: () => {
    const { token } = imbotOnboardingRoute.useParams();
    return <ImBotOnboardingPage token={token} />;
  },
});

// Generic one-time credential submission page (issue #727) — likewise public:
// the token in the path is the authorization.
const credentialOnboardingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/credential/$token',
  component: () => {
    const { token } = credentialOnboardingRoute.useParams();
    return <CredentialOnboardingPage token={token} />;
  },
});

// 一次性任务来源密钥页（design §10.1）——同样公开：URL 里的令牌即授权，
// 首次读取即被消费，刷新或转发链接都会显示已过期。
const intakeSecretRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/intake/sources/secret/$token',
  component: () => {
    const { token } = intakeSecretRoute.useParams();
    return <IntakeSecretPage token={token} />;
  },
});

// 工作空间分享公开页（团队版）——与 imbot onboarding 同类：挂在 rootRoute 上、
// 无 requireAuth，凭 token+密码+解锁 cookie 访问。
const workspaceShareRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/share/ws/$token',
  component: () => {
    const { token } = workspaceShareRoute.useParams();
    return <WorkspaceSharePage token={token} />;
  },
});

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  component: LoginPage,
  beforeLoad: async () => {
    const authEnabled = await isAuthEnabled();
    if (!authEnabled) {
      throw redirect({ to: '/workspaces' });
    }
    const { isAuthenticated } = useAuthStore.getState();
    if (isAuthenticated) {
      throw redirect({ to: '/workspaces' });
    }
  },
});

const layoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'layout',
  component: RootLayout,
  beforeLoad: requireAuth(),
});

// Initial landing decision. In personal mode, if the minimum system deps to
// run an agent (node+git+claude) aren't installed, divert to the System
// Dependencies settings tab to guide installation; otherwise (deps satisfied,
// team edition, or probe failure) land on /workspaces as before. Guidance
// only — global nav stays available so the user isn't hard-blocked.
const indexRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/',
  beforeLoad: async () => {
    if (await shouldDivertToSystemDeps()) {
      throw redirect({ to: '/settings', search: { tab: 'system-deps' } });
    }
    throw redirect({ to: '/workspaces' });
  },
});

const workspacesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/workspaces',
  component: WorkspaceListPage,
});

// Cross-workspace overview. Declared before the dynamic /$id route so
// the literal "overview" segment wins path matching.
const workspacesOverviewRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/workspaces/overview',
  component: () => (
    <div className="flex h-full">
      <div className="hidden h-full md:flex">
        <WorkspaceSidebar />
      </div>
      <WorkspacesOverview />
    </div>
  ),
});

const workspaceDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/workspaces/$id',
  component: () => {
    const { id } = workspaceDetailRoute.useParams();
    return <WorkspacePage workspaceId={id} />;
  },
});

const projectsLayoutRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/projects',
  component: ProjectLayout,
});

const projectDetailRoute = createRoute({
  getParentRoute: () => projectsLayoutRoute,
  path: '/$id',
  // Deep-link support: ?tab=settings&section=board opens a project straight at a
  // settings sub-section. Used by the 工程规范 page to link at the 底线 editor.
  // Both keys stay optional so existing links to /projects/$id need no search prop.
  validateSearch: (search: Record<string, unknown>): { tab?: string; section?: string } => {
    const out: { tab?: string; section?: string } = {};
    if (typeof search.tab === 'string') out.tab = search.tab;
    if (typeof search.section === 'string') out.section = search.section;
    return out;
  },
  component: () => {
    const { id } = projectDetailRoute.useParams();
    return <ProjectKanbanPage projectId={id} />;
  },
});

const botMainRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bots/$id',
  component: () => {
    const { id } = botMainRoute.useParams();
    return <BotMainPage botId={id} />;
  },
});

const botTaskRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bots/$id/tasks/$taskId',
  component: () => {
    const { id, taskId } = botTaskRoute.useParams();
    return <BotTaskPage botId={id} taskId={taskId} />;
  },
});

// Bot discussion groups live on the conversation pages now (sidebar entry +
// standalone group chat page). Bare /bot-groups falls back to conversations.
const botGroupsIndexRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bot-groups',
  beforeLoad: () => {
    throw redirect({ to: '/workspaces' });
  },
});

const botGroupChatRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bot-groups/$groupId',
  component: () => {
    const { groupId } = botGroupChatRoute.useParams();
    return <BotGroupChatPage groupId={groupId} />;
  },
});

const projectIndexRoute = createRoute({
  getParentRoute: () => projectsLayoutRoute,
  path: '/',
  component: () => {
    // Empty - the layout itself shows "select a project" message
    return null;
  },
});

const repositoriesLayoutRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/repositories',
  component: RepositoryLayout,
});

const repositoriesIndexRoute = createRoute({
  getParentRoute: () => repositoriesLayoutRoute,
  path: '/',
  component: RepositoryListPage,
});

const repositoryDetailRoute = createRoute({
  getParentRoute: () => repositoriesLayoutRoute,
  path: '/$id',
  component: RepositoryDetailPage,
});

// Knowledge bases are a first-class resource like repositories: a top-level
// entry (mirroring /repositories) instead of being buried under
// /settings/integrations. Same master-detail shape — a persistent sidebar list
// with a resizable detail pane, so a KB is a place you navigate to and stay in.
const knowledgeBasesLayoutRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/knowledge-bases',
  component: KnowledgeBaseLayout,
});

const knowledgeBasesIndexRoute = createRoute({
  getParentRoute: () => knowledgeBasesLayoutRoute,
  path: '/',
  component: KnowledgeBasesPage,
});

const knowledgeBaseDetailRoute = createRoute({
  getParentRoute: () => knowledgeBasesLayoutRoute,
  path: '/$id',
  component: KnowledgeBaseDetailPage,
});

// Legacy ?tab= aliases that used to live at their own routes. Agent management
// is a Settings tab again, so these now canonicalize to the tab id instead of
// bouncing through the old /settings/agents route.
const promotedSettingsTabs: Record<string, string> = {
  agent: 'agents',
  'agent-registry': 'agents',
};

const settingsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings',
  validateSearch: (search: Record<string, unknown>): { tab?: string } => ({
    tab: typeof search.tab === 'string' ? search.tab : undefined,
  }),
  beforeLoad: ({ search }) => {
    // Bot discussion groups moved out of Settings onto the conversation page.
    if (isLegacyBotGroupsTab(search.tab)) throw redirect({ to: '/workspaces' });
    const target = search.tab ? promotedSettingsTabs[search.tab] : undefined;
    if (target) throw redirect({ to: '/settings', search: { tab: target } });
  },
  component: SettingsPage,
});

const schedulesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/schedules',
  component: SchedulesPage,
});

// /scenes/new declared BEFORE /scenes/$id so the literal "new" wins
// over the dynamic $id segment in TanStack Router path matching.
const scenesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes',
  // The scene list is a Settings screen now (left nav + content); keep the old
  // URL working by redirecting to the tab. Detail/new/edit stay standalone.
  beforeLoad: () => {
    throw redirect({ to: '/settings', search: { tab: 'scenes' } });
  },
});

const sceneNewRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes/new',
  component: SceneNewPage,
});

// /scenes/$id/edit declared BEFORE /scenes/$id so the more specific child
// route is registered ahead of the bare detail route.
const sceneEditRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes/$id/edit',
  component: () => {
    const { id } = sceneEditRoute.useParams();
    return <SceneEditPage sceneId={id} />;
  },
});

const sceneDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes/$id',
  component: () => {
    const { id } = sceneDetailRoute.useParams();
    return <SceneDetailPage sceneId={id} />;
  },
});

const orgsListRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/orgs',
  beforeLoad: async () => {
    if (!(await isAuthEnabled())) {
      throw redirect({ to: '/settings' });
    }
  },
  component: () => (
    <SettingsPage orgsActive>
      <OrgsListPage />
    </SettingsPage>
  ),
});

const orgDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/orgs/$slug',
  beforeLoad: async () => {
    if (!(await isAuthEnabled())) {
      throw redirect({ to: '/settings' });
    }
  },
  component: () => {
    const { slug } = orgDetailRoute.useParams();
    return (
      <SettingsPage orgsActive>
        <OrgDetailPage slug={slug} />
      </SettingsPage>
    );
  },
});

const integrationsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/integrations',
  component: IntegrationsPage,
});

// 工程规范 now lives inside /settings as a tab. The old top-level path is kept
// as a redirect so existing bookmarks and the desktop tray still land on it
// instead of 404-ing.
const harnessRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/harness',
  beforeLoad: () => {
    throw redirect({ to: '/settings', search: { tab: 'harness' } });
  },
});

const agentsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/agents',
  // Agent management lives inside the Settings shell now.
  beforeLoad: () => {
    throw redirect({ to: '/settings', search: { tab: 'agents' } });
  },
});

const dashboardsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/dashboards',
  component: DashboardsPage,
});

const dashboardDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/dashboards/$id',
  component: () => {
    const { id } = dashboardDetailRoute.useParams();
    return <DashboardDetail dashboardId={id} />;
  },
});

// Global dry-run calibration queue (design §6.7.5). Project scope is chosen on
// the page; the route is top-level so Mission control and project settings can
// both link to it.
const intakeRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/intake',
  // Deep-link support: an IM chat row links here filtered to that conversation
  // (?project=<id>&chat=<chat_ext_id>, design §6.7.7) and a Mission control
  // per-source row drills here filtered to that source (?source=<kind>). Every
  // key stays optional so the global queue keeps its existing bare URL.
  validateSearch: (
    search: Record<string, unknown>,
  ): { project?: number; chat?: string; source?: string } => {
    const out: { project?: number; chat?: string; source?: string } = {};
    const project = Number(search.project);
    if (Number.isFinite(project) && project > 0) out.project = project;
    if (typeof search.chat === 'string' && search.chat) out.chat = search.chat;
    if (typeof search.source === 'string' && search.source) out.source = search.source;
    return out;
  },
  component: IntakeReviewPage,
});

const routeTree = rootRoute.addChildren([
  loginRoute,
  imbotOnboardingRoute,
  credentialOnboardingRoute,
  intakeSecretRoute,
  workspaceShareRoute,
  layoutRoute.addChildren([
    indexRoute,
    workspacesRoute,
    workspacesOverviewRoute,
    workspaceDetailRoute,
    botMainRoute,
    botTaskRoute,
    botGroupsIndexRoute,
    botGroupChatRoute,
    projectsLayoutRoute.addChildren([
      projectIndexRoute,
      projectDetailRoute,
    ]),
    repositoriesLayoutRoute.addChildren([
      repositoriesIndexRoute,
      repositoryDetailRoute,
    ]),
    knowledgeBasesLayoutRoute.addChildren([
      knowledgeBasesIndexRoute,
      knowledgeBaseDetailRoute,
    ]),
    settingsRoute,
    schedulesRoute,
    scenesRoute,
    sceneNewRoute,
    sceneEditRoute,
    sceneDetailRoute,
    orgsListRoute,
    orgDetailRoute,
    integrationsRoute,
    harnessRoute,
    agentsRoute,
    dashboardsRoute,
    dashboardDetailRoute,
    intakeRoute,
  ]),
]);

export const router = createRouter({ routeTree });

declare module '@tanstack/react-router' {
  interface Register { router: typeof router; }
}
