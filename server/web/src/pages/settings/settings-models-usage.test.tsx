import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { I18nextProvider } from 'react-i18next';
import i18n from '@/i18n';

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
vi.mock('./harness-settings', () => ({ HarnessSettings: stub('harness') }));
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
vi.mock('./project-blueprints-settings', () => ({ ProjectBlueprintsSettings: stub('blueprints') }));
vi.mock('./imbot-settings', () => ({ ImBotSettings: stub('imbot') }));
vi.mock('./bots-settings', () => ({ BotsSettings: stub('bots') }));
vi.mock('./security/security-tab', () => ({ SecurityTab: stub('security') }));

async function renderSettingsPage() {
  const { SettingsPage } = await import('./index');
  return render(
    <I18nextProvider i18n={i18n}>
      <SettingsPage />
    </I18nextProvider>,
  );
}

describe('Settings page models & usage merge', () => {
  beforeEach(() => {
    routerMock.search = {};
    vi.clearAllMocks();
  });

  it('shows a single models & usage entry and no standalone usage stats entry', async () => {
    await renderSettingsPage();

    expect(screen.getByRole('button', { name: '模型与用量' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '用量统计' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '模型库' })).not.toBeInTheDocument();
  });

  it('opens the unified page from the sidebar entry', async () => {
    await renderSettingsPage();

    fireEvent.click(screen.getByRole('button', { name: '模型与用量' }));

    expect(routerMock.navigate).toHaveBeenCalledWith({
      to: '/settings',
      search: { tab: 'models' },
    });
    expect(screen.getByTestId('stub-model')).toBeInTheDocument();
  });

  it('maps the legacy ?tab=provider-usage link onto the unified models page', async () => {
    routerMock.search = { tab: 'provider-usage' };
    await renderSettingsPage();

    expect(screen.getByTestId('stub-model')).toBeInTheDocument();
  });
});
