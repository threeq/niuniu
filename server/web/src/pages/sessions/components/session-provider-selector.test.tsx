import React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '@/i18n'
import type { EnvAccount, EnvProvider, Session } from '@/types/api'

const spies = vi.hoisted(() => ({
  listEnvProviders: vi.fn(),
  listEnvAccounts: vi.fn(),
  setSessionEnvProvider: vi.fn(),
  updateEnvProvider: vi.fn(),
  get: vi.fn(),
  put: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: {
    listEnvProviders: spies.listEnvProviders,
    listEnvAccounts: spies.listEnvAccounts,
    setSessionEnvProvider: spies.setSessionEnvProvider,
    updateEnvProvider: spies.updateEnvProvider,
    get: spies.get,
    put: spies.put,
  },
}))
vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))
vi.mock('@/components/ui/dropdown-menu', () => ({
  DropdownMenu: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
  DropdownMenuTrigger: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  DropdownMenuContent: ({ children }: { children?: React.ReactNode }) => <div role="menu">{children}</div>,
  DropdownMenuItem: ({
    children,
    onSelect,
    disabled,
  }: {
    children?: React.ReactNode
    onSelect?: () => void
    disabled?: boolean
  }) => (
    <button type="button" role="menuitem" disabled={disabled} onClick={() => onSelect?.()}>
      {children}
    </button>
  ),
  DropdownMenuLabel: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
  DropdownMenuSeparator: () => <hr />,
}))

function provider(overrides: Partial<EnvProvider>): EnvProvider {
  return {
    id: 1,
    name: 'DeepSeek',
    platform: 'deepseek',
    description: '',
    base_urls: {},
    api_key: '${ACCOUNT:DeepSeek}',
    model: 'deepseek-v4-flash[1m]',
    haiku_model: 'deepseek-v4-flash',
    sonnet_model: 'deepseek-v4-flash[1m]',
    opus_model: 'deepseek-v4-flash[1m]',
    subagent_model: 'deepseek-v4-flash',
    codex_model: 'deepseek-v4-flash[1m]',
    extra_env: {},
    context_window: 1000000,
    group_name: '',
    group_position: 0,
    enabled: true,
    cooldown_until: '',
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

const accounts: EnvAccount[] = [
  { id: 1, name: 'DeepSeek', platform: 'deepseek', description: '', api_key: 'sk-1', created_at: '', updated_at: '' },
  { id: 2, name: 'OpenRouter', platform: 'openrouter', description: '', api_key: 'sk-2', created_at: '', updated_at: '' },
]

const deepseekSession = {
  id: '42',
  env_provider_id: 1,
  env_provider_group: '',
  active_env_provider_name: 'DeepSeek',
} as unknown as Session

const openrouterSession = {
  id: '42',
  env_provider_id: 2,
  env_provider_group: '',
  active_env_provider_name: 'OpenRouter',
} as unknown as Session

const claudeSubscriptionSession = {
  id: '42',
  cli_type: 'claude',
  env_provider_id: null,
  env_provider_group: '',
  active_env_provider_name: '',
} as unknown as Session

async function renderSelector(workspace: Session = deepseekSession) {
  const { SessionProviderSelector } = await import('./session-provider-selector')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <SessionProviderSelector workspace={workspace} />
      </I18nextProvider>
    </QueryClientProvider>,
  )
}

function menuItemContaining(text: string): HTMLButtonElement {
  const item = screen
    .getAllByRole('menuitem')
    .find((el) => el.textContent?.includes(text))
  if (!item) throw new Error(`menu item containing ${text} not found`)
  return item as HTMLButtonElement
}

describe('SessionProviderSelector', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    spies.listEnvProviders.mockResolvedValue([
      provider({}),
      provider({
        id: 2,
        name: 'OpenRouter',
        platform: 'openrouter',
        model: 'openrouter/auto',
        api_key: '${ACCOUNT:OpenRouter}',
      }),
    ])
    spies.listEnvAccounts.mockResolvedValue(accounts)
    spies.setSessionEnvProvider.mockResolvedValue({ env_provider_id: 2, env_provider_group: '' })
    spies.updateEnvProvider.mockResolvedValue(undefined)
    spies.get.mockResolvedValue({
      env: { NIUNIU_MODEL: 'sonnet', EXTRA: 'x' },
      explicit_env: { EXTRA: 'x', NIUNIU_MODEL: 'sonnet' },
    })
    spies.put.mockResolvedValue({ env: {} })
  })

  it('displays the current model and lists configured platforms plus flagship model candidates', async () => {
    await renderSelector()
    const trigger = await screen.findByRole('button', { name: '切换模型平台' })
    await waitFor(() => expect(trigger).toHaveTextContent('deepseek-v4-flash[1m]'))
    expect(screen.getByText('已配置的平台')).toBeInTheDocument()
    expect(screen.getByText('当前平台模型')).toBeInTheDocument()
    expect(screen.getByText('平台：DeepSeek')).toBeInTheDocument()
    expect(screen.getByText('平台：OpenRouter')).toBeInTheDocument()
    expect(screen.getByText('账户：DeepSeek')).toBeInTheDocument()
    // DeepSeek flagship candidates from the preset.
    expect(menuItemContaining('deepseek-v4-pro[1m]')).toBeInTheDocument()
    expect(menuItemContaining('deepseek-v4-pro')).toBeInTheDocument()
  })

  it('switches the session provider/platform from the chat area', async () => {
    await renderSelector()
    await screen.findByText('平台：OpenRouter')
    fireEvent.click(menuItemContaining('平台：OpenRouter'))
    await waitFor(() => expect(spies.setSessionEnvProvider).toHaveBeenCalledWith('42', 2))
  })

  it('updates the platform model list when the session is bound to another platform', async () => {
    await renderSelector(openrouterSession)
    const trigger = await screen.findByRole('button', { name: '切换模型平台' })
    await waitFor(() => expect(trigger).toHaveTextContent('openrouter/auto'))
    expect(menuItemContaining('anthropic/claude-sonnet-4.5')).toBeInTheDocument()
    expect(screen.queryByText(/glm-5-turbo/)).not.toBeInTheDocument()
  })

  it('switches to a flagship candidate model for the current platform', async () => {
    await renderSelector()
    await screen.findByText('平台：DeepSeek')
    fireEvent.click(menuItemContaining('deepseek-v4-pro[1m]'))
    await waitFor(() => expect(spies.updateEnvProvider).toHaveBeenCalled())
    const [id, payload] = spies.updateEnvProvider.mock.calls[0]
    expect(id).toBe(1)
    expect(payload).toEqual(
      expect.objectContaining({
        name: 'DeepSeek',
        platform: 'deepseek',
        model: 'deepseek-v4-pro[1m]',
        api_key: '${ACCOUNT:DeepSeek}',
        context_window: 1000000,
      }),
    )
  })

  it('shows and switches models for a CLI subscription session via workspace env', async () => {
    spies.listEnvProviders.mockResolvedValue([])
    await renderSelector(claudeSubscriptionSession)
    const trigger = await screen.findByRole('button', { name: '切换模型平台' })
    await waitFor(() => expect(trigger).toHaveTextContent('sonnet'))
    expect(menuItemContaining('opus')).toBeInTheDocument()
    expect(menuItemContaining('haiku')).toBeInTheDocument()

    fireEvent.click(menuItemContaining('opus'))
    await waitFor(() => expect(spies.put).toHaveBeenCalled())
    expect(spies.put).toHaveBeenCalledWith('/sessions/42/env', {
      env: { EXTRA: 'x', NIUNIU_MODEL: 'opus' },
    })
  })

  it('allows a manual model for a CLI subscription session', async () => {
    spies.listEnvProviders.mockResolvedValue([])
    await renderSelector(claudeSubscriptionSession)
    await screen.findByText('当前平台模型')
    const input = screen.getByLabelText('手动输入')
    fireEvent.change(input, { target: { value: 'cf-custom-model' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() =>
      expect(spies.put).toHaveBeenCalledWith('/sessions/42/env', {
        env: { EXTRA: 'x', NIUNIU_MODEL: 'cf-custom-model' },
      }),
    )
  })

  it('allows typing a custom model name and applying it with Enter', async () => {
    await renderSelector()
    await screen.findByText('平台：DeepSeek')
    const input = screen.getByLabelText('手动输入')
    fireEvent.change(input, { target: { value: 'my-custom-model-v9' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(spies.updateEnvProvider).toHaveBeenCalled())
    expect(spies.updateEnvProvider.mock.calls[0][1].model).toBe('my-custom-model-v9')
  })
})
