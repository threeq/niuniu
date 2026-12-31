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

    fireEvent.click(screen.getByRole('button', { name: 'OpenRouter' }))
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

    fireEvent.click(screen.getByRole('button', { name: '智谱' }))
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

  it('can be skipped and remembers the dismissal', async () => {
    await renderOnboarding()
    await screen.findByText('欢迎使用牛牛')
    fireEvent.click(screen.getByRole('button', { name: '稍后配置' }))
    await waitFor(() => expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument())
    expect(window.localStorage.getItem('niuniu.providerOnboarding.dismissed.v1')).toBe('1')
    expect(spies.onboardEnvProvider).not.toHaveBeenCalled()
  })

  it('does not show again after a previous skip', async () => {
    window.localStorage.setItem('niuniu.providerOnboarding.dismissed.v1', '1')
    await renderOnboarding()
    await waitFor(() => expect(spies.listEnvProviders).not.toHaveBeenCalled())
    expect(screen.queryByText('欢迎使用牛牛')).not.toBeInTheDocument()
  })
})
