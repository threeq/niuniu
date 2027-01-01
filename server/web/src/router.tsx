import { lazy, type ComponentType } from 'react';
import { createRoute, createRootRoute, createRouter, redirect } from '@tanstack/react-router';
import { App } from './App';
import { RootLayout } from './components/layout/root-layout';
import { useAuthStore } from './stores/auth-store';
import { isAuthEnabled } from './lib/edition';
import { shouldDivertToSystemDeps } from './lib/system-deps-gate';
import { isLegacyBotGroupsTab } from './lib/settings-tab-redirect';

// --- Eager pages -----------------------------------------------------------
// The landing page (unified Session list) is always the first painted screen.
import { LoginPage } from './pages/login/login-page';
import { SessionListPage } from './pages/sessions/session-list-page';

// --- Lazy pages ------------------------------------------------------------
function lazyNamed<M, K extends keyof M>(loader: () => Promise<M>, name: K): M[K] {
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

const SessionPage = lazyNamed(() => import('./pages/sessions/session-page'), 'SessionPage');
const SessionsOverview = lazyNamed(() => import('./pages/sessions/sessions-overview'), 'SessionsOverview');
const SessionSidebar = lazyNamed(() => import('./pages/sessions/session-sidebar'), 'SessionSidebar');
const ProjectLayout = lazyNamed(() => import('./pages/projects/project-layout'), 'ProjectLayout');
const RepositoryListPage = lazyNamed(() => import('./pages/repositories/repository-list-page'), 'RepositoryListPage');
const RepositoryDetailPage = lazyNamed(() => import('./pages/repositories'), 'RepositoryDetailPage');
const RepositoryLayout = lazyNamed(() => import('./pages/repositories/repository-layout'), 'RepositoryLayout');
const KnowledgeBasesPage = lazyNamed(() => import('./pages/knowledge-bases/knowledge-bases-page'), 'KnowledgeBasesPage');
const KnowledgeBaseLayout = lazyNamed(() => import('./pages/knowledge-bases/knowledge-base-layout'), 'KnowledgeBaseLayout');
const KnowledgeBaseDetailPage = lazyNamed(() => import('./pages/knowledge-bases/knowledge-base-detail-page'), 'KnowledgeBaseDetailPage');
const SettingsPage = lazyNamed(() => import('./pages/settings'), 'SettingsPage');
const SchedulesPage = lazyNamed(() => import('./pages/schedules'), 'SchedulesPage');
const NodesPage = lazyNamed(() => import('./pages/nodes'), 'NodesPage');
const SceneDetailPage = lazyNamed(() => import('./pages/scenes/scene-detail-page'), 'SceneDetailPage');
const SceneNewPage = lazyNamed(() => import('./pages/scenes/scene-new-page'), 'SceneNewPage');
const SceneEditPage = lazyNamed(() => import('./pages/scenes/scene-edit-page'), 'SceneEditPage');
const OrgsListPage = lazyNamed(() => import('./pages/settings/orgs'), 'OrgsListPage');
const OrgDetailPage = lazyNamed(() => import('./pages/settings/orgs/org-detail-page'), 'OrgDetailPage');
const IntegrationsPage = lazyNamed(() => import('./pages/settings/integrations'), 'IntegrationsPage');
const DashboardsPage = lazyNamed(() => import('./pages/dashboards/dashboards-page'), 'DashboardsPage');
const DashboardDetail = lazyNamed(() => import('./pages/dashboards/dashboard-detail'), 'DashboardDetail');
const BotMainPage = lazyNamed(() => import('./pages/bots/bot-main-page'), 'BotMainPage');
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

const imbotOnboardingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/imbot/onboarding/$token',
  component: () => {
    const { token } = imbotOnboardingRoute.useParams();
    return <ImBotOnboardingPage token={token} />;
  },
});

const credentialOnboardingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/credential/$token',
  component: () => {
    const { token } = credentialOnboardingRoute.useParams();
    return <CredentialOnboardingPage token={token} />;
  },
});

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
      throw redirect({ to: '/sessions' });
    }
    const { isAuthenticated } = useAuthStore.getState();
    if (isAuthenticated) {
      throw redirect({ to: '/sessions' });
    }
  },
});

const layoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'layout',
  component: RootLayout,
  beforeLoad: requireAuth(),
});

const indexRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/',
  beforeLoad: async () => {
    if (await shouldDivertToSystemDeps()) {
      throw redirect({ to: '/settings', search: { tab: 'system-deps' } });
    }
    throw redirect({ to: '/sessions' });
  },
});

// Unified Session routes.
const sessionsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/sessions',
  component: SessionListPage,
});

// Cross-session overview. Declared before the dynamic /$sessionId route so
// the literal "overview" segment wins path matching.
const sessionsOverviewRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/sessions/overview',
  component: () => (
    <div className="flex h-full">
      <div className="hidden h-full md:flex">
        <SessionSidebar />
      </div>
      <SessionsOverview />
    </div>
  ),
});

const sessionDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/sessions/$sessionId',
  component: () => {
    const { sessionId } = sessionDetailRoute.useParams();
    return <SessionPage sessionId={sessionId} />;
  },
});

// Legacy URL redirects (frontend-only, canonical Session routes).
const legacyWorkspacesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/workspaces',
  beforeLoad: () => {
    throw redirect({ to: '/sessions' });
  },
});

const legacyWorkspaceDetailRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/workspaces/$id',
  beforeLoad: ({ params }) => {
    throw redirect({ to: '/sessions/$sessionId', params: { sessionId: params.id } });
  },
});

const legacyBotTaskRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bots/$id/tasks/$taskId',
  beforeLoad: ({ params }) => {
    throw redirect({ to: '/sessions/$sessionId', params: { sessionId: params.taskId } });
  },
});

const legacyIntakeRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/intake',
  beforeLoad: () => {
    throw redirect({ to: '/sessions' });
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
  validateSearch: (search: Record<string, unknown>): { tab?: string; section?: string } => {
    const out: { tab?: string; section?: string } = {};
    if (typeof search.tab === 'string') out.tab = search.tab;
    if (typeof search.section === 'string') out.section = search.section;
    return out;
  },
  component: () => null,
});

// Bot main conversation (kind=main session) lives at /bots/$id.
const botMainRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bots/$id',
  component: () => {
    const { id } = botMainRoute.useParams();
    return <BotMainPage botId={id} />;
  },
});

const botGroupsIndexRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/bot-groups',
  beforeLoad: () => {
    throw redirect({ to: '/sessions' });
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
  component: () => null,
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
    if (isLegacyBotGroupsTab(search.tab)) throw redirect({ to: '/sessions' });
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

const nodesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/nodes',
  validateSearch: (search: Record<string, unknown>): { node?: string } => {
    const node = typeof search.node === 'string' && search.node ? search.node : undefined;
    return node ? { node } : {};
  },
  component: () => {
    const search = nodesRoute.useSearch();
    return <NodesPage initialNodeId={search.node} />;
  },
});

const scenesRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes',
  beforeLoad: () => {
    throw redirect({ to: '/settings', search: { tab: 'scenes' } });
  },
});

const sceneNewRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/scenes/new',
  component: SceneNewPage,
});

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

const agentsRoute = createRoute({
  getParentRoute: () => layoutRoute,
  path: '/settings/agents',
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

const routeTree = rootRoute.addChildren([
  loginRoute,
  imbotOnboardingRoute,
  credentialOnboardingRoute,
  workspaceShareRoute,
  layoutRoute.addChildren([
    indexRoute,
    sessionsRoute,
    sessionsOverviewRoute,
    sessionDetailRoute,
    legacyWorkspacesRoute,
    legacyWorkspaceDetailRoute,
    legacyBotTaskRoute,
    legacyIntakeRoute,
    botMainRoute,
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
    nodesRoute,
    scenesRoute,
    sceneNewRoute,
    sceneEditRoute,
    sceneDetailRoute,
    orgsListRoute,
    orgDetailRoute,
    integrationsRoute,
    agentsRoute,
    dashboardsRoute,
    dashboardDetailRoute,
  ]),
]);

export const router = createRouter({ routeTree });

declare module '@tanstack/react-router' {
  interface Register { router: typeof router; }
}
