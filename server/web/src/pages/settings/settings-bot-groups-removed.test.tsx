import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';
import { isLegacyBotGroupsTab } from '@/lib/settings-tab-redirect';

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

async function renderSettingsPage() {
  const { SettingsPage } = await import('./index');
  return render(
    <I18nextProvider i18n={i18n}>
      <SettingsPage />
    </I18nextProvider>,
  );
}

describe('Settings page Bot discussion groups migration', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
  });

  it('no longer exposes a Bot discussion groups tab in the settings nav', async () => {
    await renderSettingsPage();
    expect(screen.queryByRole('button', { name: /Bot 讨论组/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Bot discussion groups/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Bot' })).not.toBeInTheDocument();
  });

  it('no longer exposes the Bot tab in the settings nav', async () => {
    await renderSettingsPage();
    expect(screen.queryByRole('button', { name: 'Bot' })).not.toBeInTheDocument();
    expect(screen.queryByTestId('stub-bots')).not.toBeInTheDocument();
  });

  it('falls back to general for the retired ?tab=bots query', async () => {
    routerMock.search = { tab: 'bots' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-general')).toBeInTheDocument();
    expect(screen.queryByTestId('stub-bots')).not.toBeInTheDocument();
  });

  it('does not land on a removed tab for the legacy ?tab=bot-groups query', async () => {
    routerMock.search = { tab: 'bot-groups' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-general')).toBeInTheDocument();
  });

  it('no longer exposes the project templates tab in the settings nav', async () => {
    await renderSettingsPage();
    expect(screen.queryByRole('button', { name: /项目模板/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Project templates/i })).not.toBeInTheDocument();
  });

  it('does not land on a removed tab for the legacy ?tab=blueprints query', async () => {
    routerMock.search = { tab: 'blueprints' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-general')).toBeInTheDocument();
  });

  it('flags the legacy ?tab=bot-groups value for redirect to the conversation page', () => {
    expect(isLegacyBotGroupsTab('bot-groups')).toBe(true);
    expect(isLegacyBotGroupsTab('bots')).toBe(false);
    expect(isLegacyBotGroupsTab(undefined)).toBe(false);
  });
});

describe('Settings page env tab removal', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
  });

  it('no longer exposes a top-level Environment Variables tab', async () => {
    await renderSettingsPage();
    expect(screen.queryByRole('button', { name: '环境变量' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '订阅平台' })).toBeInTheDocument();
  });

  it('renders the providers page for the legacy ?tab=env query', async () => {
    routerMock.search = { tab: 'env' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-env')).toBeInTheDocument();
    expect(screen.queryByTestId('stub-general')).not.toBeInTheDocument();
    const providerButtons = screen.getAllByRole('button', { name: '订阅平台' });
    expect(providerButtons.some((button) => button.getAttribute('aria-current') === 'page')).toBe(true);
  });

  it('renders the providers page for ?tab=providers', async () => {
    routerMock.search = { tab: 'providers' };
    await renderSettingsPage();
    expect(screen.getByTestId('stub-env')).toBeInTheDocument();
    expect(screen.queryByTestId('stub-general')).not.toBeInTheDocument();
  });
});
