import React from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { useAuthStore } from '@/stores/auth-store';
import { useConfigStore } from '@/stores/config-store';
import { useLicenseStore } from '@/stores/license-store';
import { useOrgStore } from '@/stores/org-store';

const routerMock = vi.hoisted(() => ({
  search: {} as { tab?: string },
  navigate: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  useSearch: () => routerMock.search,
  useNavigate: () => routerMock.navigate,
  Link: ({ children, ...rest }: React.AnchorHTMLAttributes<HTMLAnchorElement>) => (
    <a {...rest}>{children}</a>
  ),
}));

const stub = (name: string) => () => <div data-testid={`stub-${name}`} />;

vi.mock('./about-settings', () => ({ AboutSettings: stub('about') }));
vi.mock('./capability-settings', () => ({ CapabilitySettings: stub('capability') }));
vi.mock('./env-settings', () => ({ EnvSettings: stub('env') }));
vi.mock('./model-settings', () => ({ ModelSettings: stub('model') }));
vi.mock('./general-settings', () => ({ GeneralSettings: stub('general') }));
vi.mock('./git-credentials-settings', () => ({ GitCredentialsSettings: stub('git-credentials') }));
vi.mock('./git-identity-settings', () => ({ GitIdentitySettings: stub('git-identity') }));
vi.mock('./license-settings', () => ({ LicenseSettings: stub('license') }));
vi.mock('./mobile-access', () => ({ MobileAccessSettings: stub('mobile-access') }));
vi.mock('./skill-settings', () => ({ SkillSettings: stub('skill') }));
vi.mock('./agent-settings', () => ({ AgentSettings: stub('agent') }));
vi.mock('@/pages/scenes/scene-list-page', () => ({ SceneListPage: stub('scenes') }));
vi.mock('./system-deps-settings', () => ({ SystemDepsSettings: stub('system-deps') }));
vi.mock('./users-settings', () => ({ UsersSettings: stub('users') }));
vi.mock('./integrations', () => ({ IntegrationsPage: stub('integrations') }));
vi.mock('./workspace-cleanup-settings', () => ({ WorkspaceCleanupSettings: stub('workspace-cleanup') }));
vi.mock('./share-settings', () => ({ ShareSettings: stub('share') }));
vi.mock('./imbot-settings', () => ({ ImBotSettings: stub('imbot') }));
vi.mock('./security/security-tab', () => ({ SecurityTab: stub('security') }));

function setAdminSession() {
  useConfigStore.setState({ authEnabled: true });
  useAuthStore.setState({
    user: { id: 1, username: 'admin', display_name: 'Admin', role: 'admin' },
  });
  useOrgStore.setState({
    myOrgs: [{ id: 1, slug: 'acme', name: 'Acme', role: 'owner' } as never],
  });
}

async function renderSettingsPage() {
  const { SettingsPage } = await import('./index');
  return render(
    <I18nextProvider i18n={i18n}>
      <SettingsPage />
    </I18nextProvider>,
  );
}

function getGroupIds(nav: HTMLElement): string[] {
  return Array.from(nav.querySelectorAll<HTMLElement>('[data-settings-group]')).map(
    (el) => el.getAttribute('data-settings-group') ?? '',
  );
}

function getGroup(nav: HTMLElement, id: string): HTMLElement {
  const el = nav.querySelector<HTMLElement>(`[data-settings-group="${id}"]`);
  if (!el) throw new Error(`missing settings group: ${id}`);
  return el;
}

function getGroupTitle(group: HTMLElement): string {
  return group.firstElementChild?.textContent ?? '';
}

function getGroupButtonLabels(group: HTMLElement): string[] {
  return within(group)
    .queryAllByRole('button')
    .map((button) => button.textContent ?? '');
}

describe('Settings navigation grouping', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
    useConfigStore.setState({ authEnabled: false });
    useAuthStore.setState({ user: null });
    useLicenseStore.setState({ orgEnabled: true });
    useOrgStore.setState({ myOrgs: [] });
  });

  it('renders the confirmed groups in order in personal edition', async () => {
    await renderSettingsPage();
    const nav = screen.getByRole('navigation', { name: '设置导航' });

    expect(getGroupIds(nav)).toEqual(['personal', 'access', 'resources', 'models', 'system']);
    expect(getGroupTitle(getGroup(nav, 'personal'))).toBe('个人');
    expect(getGroupTitle(getGroup(nav, 'access'))).toBe('接入');
    expect(getGroupTitle(getGroup(nav, 'resources'))).toBe('资源库');
    expect(getGroupTitle(getGroup(nav, 'models'))).toBe('模型与用量');
    expect(getGroupTitle(getGroup(nav, 'system'))).toBe('开发与系统');

    expect(getGroupButtonLabels(getGroup(nav, 'personal'))).toEqual(['通用']);
    expect(getGroupButtonLabels(getGroup(nav, 'access'))).toEqual([
      'IM 通道',
      '集成',
      '能力配置',
    ]);
    expect(getGroupButtonLabels(getGroup(nav, 'resources'))).toEqual([
      '场景模板',
      'Skill 库',
      '子 Agent',
    ]);
    expect(getGroupButtonLabels(getGroup(nav, 'models'))).toEqual(['订阅平台', '模型与用量']);
    expect(getGroupButtonLabels(getGroup(nav, 'system'))).toEqual([
      '系统依赖',
      'Git',
      '会话清理',
    ]);
    // No team group when auth/admin/org entries are not applicable.
    expect(nav.querySelector('[data-settings-group="team"]')).toBeNull();
    // The Bot settings tab is gone in favor of the Bot-first navigation.
    expect(within(nav).queryByRole('button', { name: 'Bot' })).not.toBeInTheDocument();
  });

  it('shows team entries in confirmed order for admins', async () => {
    setAdminSession();
    await renderSettingsPage();
    const nav = screen.getByRole('navigation', { name: '设置导航' });

    expect(getGroupIds(nav)).toEqual([
      'personal',
      'team',
      'access',
      'resources',
      'models',
      'system',
    ]);
    expect(getGroupButtonLabels(getGroup(nav, 'personal'))).toEqual(['通用', '安全']);
    expect(getGroupButtonLabels(getGroup(nav, 'team'))).toEqual(['用户', '分享', '授权管理']);
    expect(within(getGroup(nav, 'team')).getByText('组织').closest('a')).not.toBeNull();
  });

  it('hides admin-only entries for non-admin signed-in users', async () => {
    useConfigStore.setState({ authEnabled: true });
    useAuthStore.setState({
      user: { id: 2, username: 'member', display_name: 'Member', role: 'member' },
    });
    await renderSettingsPage();
    const nav = screen.getByRole('navigation', { name: '设置导航' });

    expect(getGroupIds(nav)).toEqual(['personal', 'access', 'resources', 'models', 'system']);
    expect(getGroupButtonLabels(getGroup(nav, 'personal'))).toEqual(['通用', '安全']);
  });

  it('keeps the hidden mobile-access tab routable but out of the nav', async () => {
    routerMock.search = { tab: 'mobile-access' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-mobile-access')).toBeInTheDocument();
    const nav = screen.getByRole('navigation', { name: '设置导航' });
    expect(within(nav).queryByRole('button', { name: '移动接入' })).not.toBeInTheDocument();
  });
});

describe('Settings About pinned entry', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
    useConfigStore.setState({ authEnabled: false });
    useAuthStore.setState({ user: null });
    useLicenseStore.setState({ orgEnabled: true });
    useOrgStore.setState({ myOrgs: [] });
  });

  it('renders About outside the grouped nav and marks it active after click', async () => {
    await renderSettingsPage();
    const nav = screen.getByRole('navigation', { name: '设置导航' });
    const aboutEntry = document.querySelector<HTMLElement>('[data-settings-about]');

    expect(aboutEntry).not.toBeNull();
    expect(nav.contains(aboutEntry)).toBe(false);
    const aboutButton = within(aboutEntry!).getByRole('button', { name: '关于' });
    expect(aboutButton).not.toHaveAttribute('aria-current');

    fireEvent.click(aboutButton);

    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/settings',
      search: { tab: 'about' },
    });
    expect(screen.getByTestId('stub-about')).toBeInTheDocument();
    expect(aboutButton).toHaveAttribute('aria-current', 'page');
  });

  it('lands on About from a legacy ?tab=about query', async () => {
    routerMock.search = { tab: 'about' };
    await renderSettingsPage();

    expect(screen.getByTestId('stub-about')).toBeInTheDocument();
    const aboutEntry = document.querySelector<HTMLElement>('[data-settings-about]');
    expect(within(aboutEntry!).getByRole('button', { name: '关于' })).toHaveAttribute(
      'aria-current',
      'page',
    );
  });

  it('exposes About and the grouped nav inside the mobile drawer', async () => {
    await renderSettingsPage();
    fireEvent.click(screen.getByTestId('settings-mobile-nav-trigger'));
    const dialog = await screen.findByRole('dialog');

    expect(within(dialog).getByText('个人')).toBeInTheDocument();
    expect(within(dialog).getByText('接入')).toBeInTheDocument();
    expect(within(dialog).getByText('资源库')).toBeInTheDocument();
    expect(within(dialog).getByText('模型与用量', { selector: 'div' })).toBeInTheDocument();
    expect(within(dialog).getByText('开发与系统')).toBeInTheDocument();

    const aboutButton = within(dialog).getByRole('button', { name: '关于' });
    fireEvent.click(aboutButton);

    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/settings',
      search: { tab: 'about' },
    });
    expect(screen.getByTestId('stub-about')).toBeInTheDocument();
  });
});

describe('Settings legacy tab aliases', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
    useConfigStore.setState({ authEnabled: false });
    useAuthStore.setState({ user: null });
    useLicenseStore.setState({ orgEnabled: true });
    useOrgStore.setState({ myOrgs: [] });
  });

  it('maps ?tab=env onto providers', async () => {
    routerMock.search = { tab: 'env' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-env')).toBeInTheDocument();
  });

  it('maps ?tab=provider-usage onto the unified models page', async () => {
    routerMock.search = { tab: 'provider-usage' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-model')).toBeInTheDocument();
  });

  it('maps ?tab=git-credentials onto the merged Git page', async () => {
    routerMock.search = { tab: 'git-credentials' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-git-identity')).toBeInTheDocument();
  });

  it('maps retired account tabs onto system dependencies', async () => {
    routerMock.search = { tab: 'claude-accounts' };
    const first = await renderSettingsPage();
    expect(screen.getByTestId('stub-system-deps')).toBeInTheDocument();
    first.unmount();

    routerMock.search = { tab: 'codex-accounts' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-system-deps')).toBeInTheDocument();
  });
});

describe('Settings nav i18n', () => {
  it('keeps groups/tabs keys in sync across zh-CN, en and zh-TW', () => {
    const bundles = (['zh-CN', 'en', 'zh-TW'] as const).map((lng) => {
      const bundle = i18n.getResourceBundle(lng, 'settings') as {
        groups: Record<string, unknown>;
        tabs: Record<string, unknown>;
      };
      return {
        groups: Object.keys(bundle.groups),
        tabs: Object.keys(bundle.tabs),
      };
    });
    for (const bundle of bundles.slice(1)) {
      expect(bundle.groups).toEqual(bundles[0].groups);
      expect(bundle.tabs).toEqual(bundles[0].tabs);
    }
    expect(bundles[0].groups).toEqual([
      'personal',
      'team',
      'access',
      'resources',
      'models',
      'system',
    ]);
    expect(bundles[0].tabs).not.toContain('claudeAccounts');
    expect(bundles[0].tabs).not.toContain('claudeSettings');
    expect(bundles[0].tabs).not.toContain('codexAccounts');
    expect(bundles[0].tabs).not.toContain('orchestration');
    expect(bundles[0].tabs).not.toContain('bots');
  });

  it('localizes the regrouped nav labels in all three languages', () => {
    const expected = {
      'zh-CN': {
        access: '接入',
        resources: '资源库',
        imbot: 'IM 通道',
        scenes: '场景模板',
        skills: 'Skill 库',
        agents: '子 Agent',
      },
      en: {
        access: 'Access',
        resources: 'Resources',
        imbot: 'IM Channels',
        scenes: 'Scene templates',
        skills: 'Skill library',
        agents: 'Sub-agents',
      },
      'zh-TW': {
        access: '接入',
        resources: '資源庫',
        imbot: 'IM 通道',
        scenes: '場景模板',
        skills: 'Skill 庫',
        agents: '子 Agent',
      },
    } as const;
    for (const lng of ['zh-CN', 'en', 'zh-TW'] as const) {
      const bundle = i18n.getResourceBundle(lng, 'settings') as {
        groups: Record<string, string>;
        tabs: Record<string, string>;
        page: Record<string, string>;
      };
      expect(bundle.groups.access).toBe(expected[lng].access);
      expect(bundle.groups.resources).toBe(expected[lng].resources);
      expect(bundle.tabs.imbot).toBe(expected[lng].imbot);
      expect(bundle.tabs.scenes).toBe(expected[lng].scenes);
      expect(bundle.tabs.skills).toBe(expected[lng].skills);
      expect(bundle.tabs.agents).toBe(expected[lng].agents);
      expect(bundle.page.description).not.toContain('助手与接入');
      expect(bundle.page.description).not.toContain('Assistants & access');
      expect(bundle.page.description).not.toContain('助手與接入');
    }
  });
});
