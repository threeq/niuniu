import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '@/i18n'
import type { EnvAccount, EnvProvider } from '@/types/api'

const spies = vi.hoisted(() => ({
  listEnvAccounts: vi.fn(),
  listEnvProviders: vi.fn(),
  createEnvAccount: vi.fn(),
  updateEnvAccount: vi.fn(),
  deleteEnvAccount: vi.fn(),
  deleteEnvProvider: vi.fn(),
  clearProviderCooldown: vi.fn(),
  setProviderEnabled: vi.fn(),
  reorderProviders: vi.fn(),
  getProviderEnv: vi.fn(),
  listModels: vi.fn(),
  upsertModel: vi.fn(),
}))

vi.mock('@/lib/api', () => ({ api: spies }))
vi.mock('@/lib/model-api', () => ({
  listModels: spies.listModels,
  upsertModel: spies.upsertModel,
}))
vi.mock('./provider-edit-dialog', () => ({
  ProviderEditDialog: () => <div data-testid="provider-edit-dialog-stub" />,
}))

const account: EnvAccount = {
  id: 1,
  name: 'DeepSeek',
  platform: 'legacy-platform-value',
  description: 'Main key',
  api_key: 'sk-1234567890abcdef',
  created_at: '',
  updated_at: '',
}

const provider: EnvProvider = {
  id: 5,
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
}

async function renderSettings(accounts: EnvAccount[] = [account], providers: EnvProvider[] = []) {
  spies.listEnvAccounts.mockResolvedValue(accounts)
  spies.listEnvProviders.mockResolvedValue(providers)
  spies.listModels.mockResolvedValue([])
  const { EnvSettings } = await import('./env-settings')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <EnvSettings />
      </I18nextProvider>
    </QueryClientProvider>,
  )
}

describe('EnvSettings account form', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    spies.createEnvAccount.mockResolvedValue({ ...account, id: 2, name: 'NewAcc', platform: '' })
  })

  it('no longer displays the legacy account platform on cards', async () => {
    await renderSettings()
    expect(await screen.findByText('DeepSeek')).toBeInTheDocument()
    expect(screen.queryByText('legacy-platform-value')).not.toBeInTheDocument()
  })

  it('creates an account without a platform field', async () => {
    await renderSettings()
    fireEvent.click(await screen.findByRole('button', { name: /新建账户/ }))
    expect(screen.getByRole('heading', { name: '新建账户' })).toBeInTheDocument()
    // No platform input/label inside the account dialog.
    expect(screen.queryByText('平台')).not.toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText('例如 DeepSeek'), { target: { value: 'NewAcc' } })
    fireEvent.change(screen.getByPlaceholderText('粘贴真实 API Key'), { target: { value: 'sk-new' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(spies.createEnvAccount).toHaveBeenCalled())
    const payload = spies.createEnvAccount.mock.calls[0][0]
    expect(payload).toEqual({
      name: 'NewAcc',
      description: '',
      api_key: 'sk-new',
      owner: { type: 'user', id: 0 },
    })
    expect(payload).not.toHaveProperty('platform')
  })

  it('keeps the provider list wired to the simplified edit dialog', async () => {
    await renderSettings([account], [provider])
    expect(await screen.findByText(/deepseek-v4-flash\[1m\]/)).toBeInTheDocument()
    expect(screen.getByTestId('provider-edit-dialog-stub')).toBeInTheDocument()
  })

  it('no longer renders the raw env presets management entry', async () => {
    await renderSettings([account], [provider])
    expect(await screen.findByText(/deepseek-v4-flash\[1m\]/)).toBeInTheDocument()
    expect(screen.queryByText(/原始环境变量预设/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /新建预设/ })).not.toBeInTheDocument()
    expect(screen.queryByText(/环境变量预设/)).not.toBeInTheDocument()
  })
})
