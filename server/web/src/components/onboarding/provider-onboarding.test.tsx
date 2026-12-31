import React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '@/i18n'
import { useConfigStore } from '@/stores/config-store'
import type { EnvAccount, EnvProvider } from '@/types/api'

const spies = vi.hoisted(() => ({
  listEnvProviders: vi.fn(),
  listEnvAccounts: vi.fn(),
  onboardEnvProvider: vi.fn(),
  getSystemDeps: vi.fn(),
  listModels: vi.fn(),
  upsertModel: vi.fn(),
  navigate: vi.fn(),
  openClaudeLoginTerminal: vi.fn(),
  openCodexLoginTerminal: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: {
    listEnvProviders: spies.listEnvProviders,
    listEnvAccounts: spies.listEnvAccounts,
    onboardEnvProvider: spies.onboardEnvProvider,
    getSystemDeps: spies.getSystemDeps,
  },
}))
vi.mock('@/lib/shell', () => ({
  openClaudeLoginTerminal: spies.openClaudeLoginTerminal,
  openCodexLoginTerminal: spies.openCodexLoginTerminal,
}))
vi.mock('@/components/system-deps/CLILoginTerminalDialog', () => ({
  CLILoginTerminalDialog: ({ tool }: { tool: string | null }) =>
    tool ? <div data-testid="cli-login-terminal">{tool}</div> : null,
}))
vi.mock('@/components/ui/select', () => ({
  Select: ({
    value,
    onValueChange,
    children,
  }: {
    value?: string
    onValueChange?: (value: string) => void
    children?: React.ReactNode
  }) => (
    <select value={value} onChange={(e) => onValueChange?.(e.target.value)}>
      {children}
    </select>
  ),
  SelectTrigger: () => null,
  SelectValue: () => null,
  SelectContent: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectGroup: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectLabel: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectItem: ({ value, children }: { value: string; children?: React.ReactNode }) => (
    <option value={value}>{children}</option>
  ),
}))
vi.mock('@/lib/model-api', () => ({
  listModels: spies.listModels,
  upsertModel: spies.upsertModel,
}))
vi.mock('@/lib/bot-api', () => ({
  botApi: {
    list: vi.fn(async () => [
      { id: 5, name: '牛牛', main_session_id: 99 },
      { id: 6, name: '助手', main_session_id: null },
    ]),
  },
}))
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => spies.navigate,
}))
vi.mock('@/components/models/model-refresh-dialog', () => ({
  ModelRefreshDialog: () => null,
}))

function provider(overrides: Partial<EnvProvider> = {}): EnvProvider {
  return {
    id: 1,
    name: 'DeepSeek',
    platform: 'deepseek',
    description: '',
    base_urls: { anthropic: 'https://api.deepseek.com/anthropic' },
    api_key: '${ACCOUNT:DeepSeek}',
    model: 'deepseek-v4-flash[1m]',
    haiku_model: '',
    sonnet_model: '',
    opus_model: '',
    subagent_model: '',
    extra_env: {},
    group_name: '',
    group_position: 0,
    enabled: true,
    cooldown_until: '',
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

function account(overrides: Partial<EnvAccount> = {}): EnvAccount {
  return {
    id: 1,
    name: 'DeepSeek',
    platform: 'deepseek',
    description: '',
    api_key: '',
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

type ToolOverride = { found?: boolean; logged_in?: boolean }
function systemDeps(
  overrides: { claude?: ToolOverride; codex?: ToolOverride; dsh?: ToolOverride } = {},
) {
  const tool = (name: string, found: boolean, loggedIn = false) => ({
    name,
    found,
    version: found ? '1.0.0' : '',
    path: found ? `/usr/bin/${name}` : '',
    installable: true,
    logged_in: found ? loggedIn : undefined,
  })
  return {
    platform: 'darwin',
    package_manager: 'brew',
    can_install: true,
    personal_mode: true,
    browser_cli_login: false,
    tools: [
      tool('claude', overrides.claude?.found ?? true, overrides.claude?.logged_in ?? false),
      tool('codex', overrides.codex?.found ?? true, overrides.codex?.logged_in ?? false),
      tool('dsh', overrides.dsh?.found ?? false),
    ],
  }
}

async function renderOnboarding() {
  const { ProviderOnboardingDialog } = await import('./provider-onboarding')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ProviderOnboardingDialog />
      </I18nextProvider>
    </QueryClientProvider>,
  )
}

describe('ProviderOnboardingDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    window.localStorage.clear()
    useConfigStore.setState({ loaded: true, personalMode: true })
    spies.listEnvProviders.mockResolvedValue([provider()])
    spies.listEnvAccounts.mockResolvedValue([account()])
    spies.listModels.mockResolvedValue([])
    spies.getSystemDeps.mockResolvedValue(systemDeps())
    spies.openClaudeLoginTerminal.mockResolvedValue(undefined)
    spies.openCodexLoginTerminal.mockResolvedValue(undefined)
    spies.onboardEnvProvider.mockResolvedValue({
      provider: provider({ model: 'openrouter/auto', platform: 'openrouter' }),
      account: account({ name: 'OpenRouter', api_key: 'sk-or' }),
      bound_bots: 1,
      bound_projects: 0,
      bound_sessions: 1,
    })
  })

  it('shows the guide when no provider has a usable API key', async () => {
    await renderOnboarding()
    expect(await screen.findByText('欢迎使用牛牛')).toBeInTheDocument()
  })

  it('stays hidden when a usable provider already exists', async () => {
    spies.listEnvAccounts.mockResolvedValue([account({ api_key: 'sk-existing' })])
    await renderOnboarding()
    await waitFor(() => expect(spies.listEnvProviders).toHaveBeenCalled())
    expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument()
  })

  it('stays hidden in non-personal (team) edition', async () => {
    useConfigStore.setState({ loaded: true, personalMode: false })
    await renderOnboarding()
    expect(spies.listEnvProviders).not.toHaveBeenCalled()
    expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument()
  })

  it('saves the selected platform, key and model, then navigates to the bot main chat', async () => {
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-openrouter'))
    const modelSelect = within(screen.getByTestId('platform-model-picker')).getByRole('combobox')
    expect(modelSelect).toHaveValue('openrouter/auto')
    expect(within(modelSelect).getByRole('option', { name: /anthropic\/claude-sonnet-4\.5/ })).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-or-secret' } })
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))

    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({
          platform: 'openrouter',
          api_key: 'sk-or-secret',
          model: 'openrouter/auto',
        }),
      ),
    )
    await waitFor(() =>
      expect(spies.navigate).toHaveBeenCalledWith({ to: '/bots/$id', params: { id: '5' } }),
    )
    expect(window.localStorage.getItem('niuniu.providerOnboarding.dismissed.v1')).toBe('1')
  })

  it('updates the model candidates when switching platforms and allows a manual model name', async () => {
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    const modelSelect = () => within(screen.getByTestId('platform-model-picker')).getByRole('combobox')
    expect(modelSelect()).toHaveValue('deepseek-v4-flash[1m]')
    expect(within(modelSelect()).getByRole('option', { name: /deepseek-v4-pro\[1m\]/ })).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('platform-option-zhipu'))
    expect(modelSelect()).toHaveValue('glm-5.1')
    expect(within(modelSelect()).getByRole('option', { name: /glm-5-turbo/ })).toBeInTheDocument()

    fireEvent.change(modelSelect(), { target: { value: '__manual__' } })
    fireEvent.change(screen.getByLabelText('手动输入模型名'), {
      target: { value: 'glm-5.2-custom' },
    })
    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-zhipu' } })
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))

    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({
          platform: 'zhipu',
          api_key: 'sk-zhipu',
          model: 'glm-5.2-custom',
        }),
      ),
    )
  })

  it('can reuse an existing account without re-pasting its key', async () => {
    // The account is not referenced by any provider yet, so the onboarding
    // still shows; selecting it reuses its stored key.
    spies.listEnvAccounts.mockResolvedValue([
      account(),
      account({ id: 2, name: 'work-key', platform: '', api_key: 'sk-existing' }),
    ])
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByRole('button', { name: '使用已有账户' }))
    fireEvent.click(screen.getByRole('button', { name: /work-key.*••••••/ }))
    expect(screen.getByText('已选择 work-key')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))

    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({
          platform: 'deepseek',
          api_key: '',
          account_name: 'work-key',
          model: 'deepseek-v4-flash[1m]',
        }),
      ),
    )
  })

  it('detects runtimes, disables missing ones, defaults to niuniu and binds the selected runtime', async () => {
    spies.getSystemDeps.mockResolvedValue(
      systemDeps({ claude: { found: true, logged_in: true }, codex: { found: true, logged_in: true } }),
    )
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    await waitFor(() =>
      expect(screen.getByTestId('runtime-option-niuniu')).toHaveAttribute('aria-pressed', 'true'),
    )
    expect(screen.getByTestId('runtime-option-dsh')).toBeDisabled()
    expect(screen.getByTestId('runtime-option-codex')).not.toBeDisabled()
    expect(screen.getByText(/已自动检测本机 Agent/)).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('runtime-option-codex'))
    expect(screen.getByTestId('runtime-option-codex')).toHaveAttribute('aria-pressed', 'true')

    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-ds' } })
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({ platform: 'deepseek', cli_type: 'codex' }),
      ),
    )
  })

  it('auto-selects the matching runtime for an installed subscription CLI', async () => {
    spies.getSystemDeps.mockResolvedValue(
      systemDeps({ claude: { found: true, logged_in: true } }),
    )
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-claude'))
    await waitFor(() =>
      expect(screen.getByTestId('runtime-option-claude')).toHaveAttribute('aria-pressed', 'true'),
    )
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({ platform: 'claude', cli_type: 'claude' }),
      ),
    )
  })

  it('falls back to niuniu when the subscription CLI is not installed', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ claude: { found: false } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-claude'))
    expect(
      await screen.findByText('未检测到 Claude Code，已回退为牛牛运行环境。'),
    ).toBeInTheDocument()
    expect(screen.getByTestId('runtime-option-niuniu')).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByTestId('runtime-option-claude')).toBeDisabled()
  })

  it('lets the user manually override a subscription runtime back to niuniu', async () => {
    spies.getSystemDeps.mockResolvedValue(
      systemDeps({ claude: { found: true, logged_in: true } }),
    )
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-claude'))
    await waitFor(() =>
      expect(screen.getByTestId('runtime-option-claude')).toHaveAttribute('aria-pressed', 'true'),
    )
    fireEvent.click(screen.getByTestId('runtime-option-niuniu'))
    expect(screen.getByTestId('runtime-option-niuniu')).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({ platform: 'claude', cli_type: 'niuniu' }),
      ),
    )
  })

  it('shows a recoverable error state when Agent detection fails', async () => {
    spies.getSystemDeps.mockRejectedValue(new Error('probe failed'))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    expect(
      await screen.findByText('检测本机 Agent 失败，已默认选择牛牛，可点击「重新检测」重试。'),
    ).toBeInTheDocument()
    expect(screen.getByTestId('runtime-option-niuniu')).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByTestId('runtime-recheck')).not.toBeDisabled()
  })

  it('re-detects runtimes on demand', async () => {
    spies.getSystemDeps
      .mockResolvedValueOnce(systemDeps({ dsh: { found: false } }))
      .mockResolvedValueOnce(systemDeps({ dsh: { found: true } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')
    await waitFor(() => expect(screen.getByTestId('runtime-option-dsh')).toBeDisabled())

    fireEvent.click(screen.getByTestId('runtime-recheck'))
    await waitFor(() => expect(spies.getSystemDeps).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.getByTestId('runtime-option-dsh')).not.toBeDisabled())
  })

  it('can be skipped and remembers the dismissal', async () => {
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')
    fireEvent.click(screen.getByRole('button', { name: '稍后配置' }))
    await waitFor(() => expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument())
    expect(window.localStorage.getItem('niuniu.providerOnboarding.dismissed.v1')).toBe('1')
    expect(spies.onboardEnvProvider).not.toHaveBeenCalled()
  })

  it('shows Claude Code / Codex subscription cards and uses local login without an API key', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ claude: { found: true, logged_in: true } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    expect(screen.getAllByText('订阅账号').length).toBeGreaterThanOrEqual(2)
    fireEvent.click(screen.getByTestId('platform-option-claude'))

    // API key input is hidden for subscription accounts.
    expect(screen.queryByLabelText('API Key')).not.toBeInTheDocument()
    expect(await screen.findByText('已检测到登录')).toBeInTheDocument()
    const modelSelect = within(screen.getByTestId('platform-model-picker')).getByRole('combobox')
    expect(modelSelect).toHaveValue('opus')
    expect(within(modelSelect).getByRole('option', { name: /sonnet/ })).toBeInTheDocument()
    expect(within(modelSelect).getByRole('option', { name: /haiku/ })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({ platform: 'claude', model: 'opus' }),
      ),
    )
    await waitFor(() =>
      expect(spies.navigate).toHaveBeenCalledWith({ to: '/bots/$id', params: { id: '5' } }),
    )
  })

  it('offers login and re-check when the subscription CLI is not logged in', async () => {
    spies.getSystemDeps
      .mockResolvedValueOnce(systemDeps({ claude: { found: true, logged_in: false } }))
      .mockResolvedValueOnce(systemDeps({ claude: { found: true, logged_in: true } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-claude'))
    expect(await screen.findByText('未检测到登录')).toBeInTheDocument()
    const start = screen.getByRole('button', { name: '开始使用牛牛' })
    expect(start).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: '去登录 Claude Code' }))
    await waitFor(() => expect(spies.openClaudeLoginTerminal).toHaveBeenCalled())
    expect(screen.getByText(/已打开登录终端/)).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('subscription-recheck'))
    await waitFor(() => expect(spies.getSystemDeps).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('已检测到登录')).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: '开始使用牛牛' })).not.toBeDisabled(),
    )
  })

  it('provides the in-app CLI login terminal and blocks saving until logged in', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ claude: { found: true, logged_in: false } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-claude'))
    expect(await screen.findByText('未检测到登录')).toBeInTheDocument()
    expect(screen.getByText('请先登录 Claude Code 后再继续保存。')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '开始使用牛牛' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    expect(spies.onboardEnvProvider).not.toHaveBeenCalled()

    fireEvent.click(screen.getByTestId('subscription-login-in-app'))
    expect(screen.getByTestId('cli-login-terminal')).toHaveTextContent('claude')
  })

  it('falls back to the in-app login terminal when native login launch fails', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ codex: { found: true, logged_in: false } }))
    spies.openCodexLoginTerminal.mockRejectedValueOnce(new Error('403'))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-codex'))
    expect(await screen.findByText('未检测到登录')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '去登录 Codex' }))
    await waitFor(() => expect(screen.getByTestId('cli-login-terminal')).toHaveTextContent('codex'))
  })

  it('updates subscription model candidates for Codex and supports manual input', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ codex: { found: true, logged_in: true } }))
    spies.onboardEnvProvider.mockResolvedValue({
      kind: 'subscription',
      cli_type: 'codex',
      model: 'gpt-5.2-codex',
      bound_bots: 1,
      bound_projects: 0,
      bound_sessions: 1,
    })
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')

    fireEvent.click(screen.getByTestId('platform-option-codex'))
    expect(await screen.findByText('已检测到登录')).toBeInTheDocument()
    const modelSelect = within(screen.getByTestId('platform-model-picker')).getByRole('combobox')
    expect(modelSelect).toHaveValue('gpt-5-codex')
    expect(within(modelSelect).getByRole('option', { name: /o4-mini/ })).toBeInTheDocument()
    fireEvent.change(modelSelect, { target: { value: '__manual__' } })
    fireEvent.change(screen.getByLabelText('手动输入模型名'), {
      target: { value: 'gpt-5.2-codex' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始使用牛牛' }))
    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith(
        expect.objectContaining({ platform: 'codex', model: 'gpt-5.2-codex' }),
      ),
    )
  })

  it('shows a missing-CLI hint and blocks start when the subscription CLI is not installed', async () => {
    spies.getSystemDeps.mockResolvedValue(systemDeps({ codex: { found: false, logged_in: false } }))
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')
    fireEvent.click(screen.getByTestId('platform-option-codex'))
    expect(await screen.findByText('未检测到 Codex CLI')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '去登录 Codex' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '开始使用牛牛' })).toBeDisabled()
  })

  it('does not show again after a previous skip', async () => {
    window.localStorage.setItem('niuniu.providerOnboarding.dismissed.v1', '1')
    await renderOnboarding()
    await waitFor(() => expect(spies.listEnvProviders).not.toHaveBeenCalled())
    expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument()
  })
})
