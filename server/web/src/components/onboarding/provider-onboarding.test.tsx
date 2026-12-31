import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '@/i18n'
import { useConfigStore } from '@/stores/config-store'
import type { EnvAccount, EnvProvider } from '@/types/api'

const spies = vi.hoisted(() => ({
  listEnvProviders: vi.fn(),
  listEnvAccounts: vi.fn(),
  onboardEnvProvider: vi.fn(),
  listModels: vi.fn(),
  upsertModel: vi.fn(),
  navigate: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: {
    listEnvProviders: spies.listEnvProviders,
    listEnvAccounts: spies.listEnvAccounts,
    onboardEnvProvider: spies.onboardEnvProvider,
  },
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
    expect(await screen.findByText('配置你的模型平台')).toBeInTheDocument()
  })

  it('stays hidden when a usable provider already exists', async () => {
    spies.listEnvAccounts.mockResolvedValue([account({ api_key: 'sk-existing' })])
    await renderOnboarding()
    await waitFor(() => expect(spies.listEnvProviders).toHaveBeenCalled())
    expect(screen.queryByText('配置你的模型平台')).not.toBeInTheDocument()
  })

  it('stays hidden in non-personal (team) edition', async () => {
    useConfigStore.setState({ loaded: true, personalMode: false })
    await renderOnboarding()
    expect(spies.listEnvProviders).not.toHaveBeenCalled()
    expect(screen.queryByText('配置你的模型平台')).not.toBeInTheDocument()
  })

  it('saves the selected platform, key and model, then navigates to the bot main chat', async () => {
    await renderOnboarding()
    await screen.findByText('配置你的模型平台')

    fireEvent.click(screen.getByRole('button', { name: 'OpenRouter' }))
    expect(screen.getByLabelText('默认模型')).toHaveValue('openrouter/auto')
    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-or-secret' } })
    fireEvent.click(screen.getByRole('button', { name: '保存并开始使用' }))

    await waitFor(() =>
      expect(spies.onboardEnvProvider).toHaveBeenCalledWith({
        platform: 'openrouter',
        api_key: 'sk-or-secret',
        model: 'openrouter/auto',
      }),
    )
    await waitFor(() =>
      expect(spies.navigate).toHaveBeenCalledWith({ to: '/bots/$id', params: { id: '5' } }),
    )
    expect(window.localStorage.getItem('niuniu.providerOnboarding.dismissed.v1')).toBe('1')
  })

  it('can be skipped and remembers the dismissal', async () => {
    await renderOnboarding()
    await screen.findByText('配置你的模型平台')
    fireEvent.click(screen.getByRole('button', { name: '稍后配置' }))
    await waitFor(() => expect(screen.queryByText('配置你的模型平台')).not.toBeInTheDocument())
    expect(window.localStorage.getItem('niuniu.providerOnboarding.dismissed.v1')).toBe('1')
    expect(spies.onboardEnvProvider).not.toHaveBeenCalled()
  })

  it('does not show again after a previous skip', async () => {
    window.localStorage.setItem('niuniu.providerOnboarding.dismissed.v1', '1')
    await renderOnboarding()
    await waitFor(() => expect(spies.listEnvProviders).not.toHaveBeenCalled())
    expect(screen.queryByText('配置你的模型平台')).not.toBeInTheDocument()
  })
})
