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
}))

vi.mock('@/lib/api', () => ({
  api: {
    listEnvProviders: spies.listEnvProviders,
    listEnvAccounts: spies.listEnvAccounts,
    setSessionEnvProvider: spies.setSessionEnvProvider,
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

const accounts: EnvAccount[] = [
  { id: 1, name: 'DeepSeek', platform: 'deepseek', description: '', api_key: 'sk-1', created_at: '', updated_at: '' },
  { id: 2, name: 'OpenRouter', platform: 'openrouter', description: '', api_key: 'sk-2', created_at: '', updated_at: '' },
]

const session = {
  id: '42',
  env_provider_id: 1,
  env_provider_group: '',
  active_env_provider_name: 'DeepSeek',
} as unknown as Session

async function renderSelector() {
  const { SessionProviderSelector } = await import('./session-provider-selector')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <SessionProviderSelector workspace={session} />
      </I18nextProvider>
    </QueryClientProvider>,
  )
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
  })

  it('shows the current platform/model/account and lists configured providers', async () => {
    await renderSelector()
    await waitFor(() => expect(screen.getByRole('button', { name: '切换模型平台' })).toBeInTheDocument())
    expect(screen.getByRole('button', { name: '切换模型平台' })).toHaveTextContent('DeepSeek')
    expect(screen.getByText('平台：DeepSeek')).toBeInTheDocument()
    expect(screen.getByText('模型：deepseek-v4-flash[1m]')).toBeInTheDocument()
    expect(screen.getByText('账户：DeepSeek')).toBeInTheDocument()
    expect(screen.getByText('平台：OpenRouter')).toBeInTheDocument()
    expect(screen.getByText('模型：openrouter/auto')).toBeInTheDocument()
    expect(screen.getByText('账户：OpenRouter')).toBeInTheDocument()
  })

  it('switches the session provider from the chat area', async () => {
    await renderSelector()
    await screen.findByText('平台：OpenRouter')
    const items = screen.getAllByRole('menuitem')
    fireEvent.click(items[1])
    await waitFor(() => expect(spies.setSessionEnvProvider).toHaveBeenCalledWith('42', 2))
  })
})
