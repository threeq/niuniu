import React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from 'react-i18next'
import i18n from '@/i18n'
import type { EnvAccount, EnvProvider } from '@/types/api'

const apiSpies = vi.hoisted(() => ({
  createEnvAccount: vi.fn(),
  updateEnvAccount: vi.fn(),
  createEnvProvider: vi.fn(),
  updateEnvProvider: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: apiSpies,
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

vi.mock('@/components/shared/owner-picker', () => ({
  OwnerPicker: () => <div data-testid="owner-picker" />,
}))

vi.mock('@/components/models/model-refresh-dialog', () => ({
  ModelRefreshDialog: () => null,
}))

async function renderDialog(props: Partial<React.ComponentProps<typeof import('./provider-edit-dialog').ProviderEditDialog>> = {}) {
  const { ProviderEditDialog } = await import('./provider-edit-dialog')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const onOpenChange = vi.fn()
  const onSaved = vi.fn()
  const ui = render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ProviderEditDialog
          open
          onOpenChange={onOpenChange}
          provider={null}
          accounts={[]}
          currentUserId={1}
          modelNames={[]}
          onAddModel={vi.fn()}
          onSaved={onSaved}
          {...props}
        />
      </I18nextProvider>
    </QueryClientProvider>,
  )
  return { ...ui, onOpenChange, onSaved }
}

const existingProvider = (overrides: Partial<EnvProvider> = {}): EnvProvider => ({
  id: 10,
  name: 'DeepSeek',
  platform: 'deepseek',
  description: '',
  base_urls: {
    anthropic: 'https://api.deepseek.com/anthropic',
    openai: 'https://api.deepseek.com/v1',
  },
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
})

const accounts: EnvAccount[] = [
  {
    id: 1,
    name: 'DeepSeek',
    platform: 'deepseek',
    description: 'Personal',
    api_key: 'sk-deepseek-existing',
    created_at: '',
    updated_at: '',
  },
  {
    id: 2,
    name: 'work-key',
    platform: '',
    description: 'Team',
    api_key: '',
    created_at: '',
    updated_at: '',
  },
]

describe('ProviderEditDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiSpies.createEnvAccount.mockResolvedValue({ id: 3, name: 'OpenRouter', api_key: 'sk-or', platform: '' })
    apiSpies.createEnvProvider.mockResolvedValue({ id: 11 })
    apiSpies.updateEnvProvider.mockResolvedValue(undefined)
    apiSpies.updateEnvAccount.mockResolvedValue(undefined)
  })

  it('auto-fills base URL and default model from a platform template and creates/reuses an account from a pasted key', async () => {
    const { onSaved, onOpenChange } = await renderDialog()

    const templateSelect = () =>
      within(screen.getByTestId('platform-template-select')).getByRole('combobox')
    const modelSelect = () =>
      within(screen.getByTestId('platform-model-picker')).getByRole('combobox')

    // Defaults to the first template (DeepSeek) with its latest Flash model.
    expect(screen.getByLabelText('名称')).toHaveValue('DeepSeek')
    expect(modelSelect()).toHaveValue('deepseek-v4-flash[1m]')
    expect(modelSelect()).toHaveDisplayValue(/deepseek-v4-flash\[1m\]/)
    expect(within(modelSelect()).getByRole('option', { name: /deepseek-v4-pro\[1m\]/ })).toBeInTheDocument()

    fireEvent.change(templateSelect(), { target: { value: 'openrouter' } })
    expect(screen.getByLabelText('名称')).toHaveValue('OpenRouter')
    expect(modelSelect()).toHaveValue('openrouter/auto')
    expect(within(modelSelect()).getByRole('option', { name: /anthropic\/claude-sonnet-4\.5/ })).toBeInTheDocument()
    expect(within(modelSelect()).getByRole('option', { name: '手动输入模型名…' })).toBeInTheDocument()

    // Base URL lives in the collapsed advanced section, not the basic section.
    expect(screen.queryByDisplayValue('https://openrouter.ai/api/v1')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /高级设置/ }))
    expect(screen.getByDisplayValue('https://openrouter.ai/api/v1')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-or-secret' } })
    expect(screen.getByText('已配置')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '保存 Provider' }))

    await waitFor(() => expect(apiSpies.createEnvProvider).toHaveBeenCalled())
    expect(apiSpies.createEnvAccount).toHaveBeenCalledWith({
      name: 'OpenRouter',
      description: '',
      api_key: 'sk-or-secret',
      owner: { type: 'user', id: 1 },
    })
    expect(apiSpies.createEnvProvider).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'OpenRouter',
        platform: 'openrouter',
        api_key: '${ACCOUNT:OpenRouter}',
        model: 'openrouter/auto',
        base_urls: { openai: 'https://openrouter.ai/api/v1' },
        context_window: 0,
        owner: { type: 'user', id: 1 },
      }),
    )
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  })

  it('keeps role models and advanced fields collapsed until expanded', async () => {
    await renderDialog({ provider: existingProvider() })

    expect(screen.queryByText('小模型（haiku）')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /按角色设置模型/ }))
    expect(screen.getByText('小模型（haiku）')).toBeInTheDocument()
    expect(screen.getByText('标准模型（sonnet）')).toBeInTheDocument()
    expect(screen.getByText('旗舰模型（opus）')).toBeInTheDocument()
    expect(screen.getByText('子 Agent 模型（subagent）')).toBeInTheDocument()
    expect(screen.getByText(/Codex 模型/)).toBeInTheDocument()

    expect(screen.queryByLabelText('描述')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /高级设置/ }))
    expect(screen.getByLabelText('描述')).toBeInTheDocument()
    expect(screen.getByLabelText('备援分组')).toBeInTheDocument()
    expect(screen.getByText('额外环境变量')).toBeInTheDocument()
  })

  it('lets the user pick an existing account instead of pasting a key', async () => {
    const { onSaved } = await renderDialog({
      provider: existingProvider(),
      accounts,
    })

    fireEvent.click(screen.getByRole('button', { name: '更换已有账户' }))
    expect(screen.getAllByText(/DeepSeek/).length).toBeGreaterThan(0)
    fireEvent.click(screen.getByRole('button', { name: /work-key/ }))

    expect(apiSpies.createEnvAccount).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: '保存 Provider' }))

    await waitFor(() => expect(apiSpies.updateEnvProvider).toHaveBeenCalled())
    const [id, data] = apiSpies.updateEnvProvider.mock.calls[0]
    expect(id).toBe(10)
    expect(data.api_key).toBe('${ACCOUNT:work-key}')
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(apiSpies.updateEnvAccount).not.toHaveBeenCalled()
  })

  it('shows the fallback-group hint via a help tooltip instead of a standalone line', async () => {
    await renderDialog()
    fireEvent.click(screen.getByRole('button', { name: /高级设置/ }))

    const dialog = screen.getByRole('dialog')
    const helpButton = screen.getByRole('button', { name: /同分组的 Provider 互为备援/ })
    // No standalone hint line in the form before the tooltip opens.
    expect(within(dialog).queryByText(/同分组的 Provider 互为备援/)).not.toBeInTheDocument()

    fireEvent.focus(helpButton)
    const tooltip = await screen.findByRole('tooltip')
    expect(tooltip).toHaveTextContent('同分组的 Provider 互为备援')
    expect(screen.getAllByText(/同分组的 Provider 互为备援/).length).toBeGreaterThan(0)
    // Still no standalone hint line in the form while the tooltip is shown.
    expect(within(dialog).queryByText(/同分组的 Provider 互为备援/)).not.toBeInTheDocument()

    fireEvent.blur(helpButton)
    await waitFor(() => expect(screen.queryByRole('tooltip')).not.toBeInTheDocument())

    // Hovering the help icon also opens the tooltip.
    fireEvent.pointerMove(helpButton, { pointerType: 'mouse' })
    expect(await screen.findByRole('tooltip')).toHaveTextContent('同分组的 Provider 互为备援')
  })

  it('renders the extra-env hint only once for an empty or populated list', async () => {
    await renderDialog()
    const templateSelect = within(screen.getByTestId('platform-template-select')).getByRole('combobox')
    // Switch to OpenRouter (no preset extra env) so the list starts empty.
    fireEvent.change(templateSelect, { target: { value: 'openrouter' } })
    fireEvent.click(screen.getByRole('button', { name: /高级设置/ }))

    const hint = '只有平台有特殊环境变量要求时才需要填写。'
    expect(screen.queryAllByPlaceholderText('KEY')).toHaveLength(0)
    expect(screen.getAllByText(hint)).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: '添加' }))
    expect(screen.getAllByPlaceholderText('KEY')).toHaveLength(1)
    expect(screen.getAllByText(hint)).toHaveLength(1)
  })

  it('allows entering any custom model name via the manual option', async () => {
    await renderDialog()
    const templateSelect = within(screen.getByTestId('platform-template-select')).getByRole('combobox')
    fireEvent.change(templateSelect, { target: { value: 'openrouter' } })
    const modelSelect = within(screen.getByTestId('platform-model-picker')).getByRole('combobox')
    fireEvent.change(modelSelect, { target: { value: '__manual__' } })
    const manualInput = screen.getByLabelText('手动输入模型名')
    expect(manualInput).toBeInTheDocument()
    fireEvent.change(manualInput, { target: { value: 'my-custom-model-x' } })
    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-or' } })
    fireEvent.click(screen.getByRole('button', { name: '保存 Provider' }))
    await waitFor(() => expect(apiSpies.createEnvProvider).toHaveBeenCalled())
    expect(apiSpies.createEnvProvider.mock.calls[0][0].model).toBe('my-custom-model-x')
  })

  it('keeps provider extra env editable and does not expose import-as-preset', async () => {
    await renderDialog({
      provider: existingProvider({ extra_env: { EXISTING_FLAG: '1' } }),
      accounts,
    })
    fireEvent.click(screen.getByRole('button', { name: /高级设置/ }))

    expect(screen.queryByText(/导入为预设/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /导入为预设/ })).not.toBeInTheDocument()
    expect(screen.getByDisplayValue('EXISTING_FLAG')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '添加' }))
    const keyInputs = screen.getAllByPlaceholderText('KEY')
    const valueInputs = screen.getAllByPlaceholderText('value')
    fireEvent.change(keyInputs[keyInputs.length - 1], { target: { value: 'CUSTOM_FLAG' } })
    fireEvent.change(valueInputs[valueInputs.length - 1], { target: { value: 'on' } })

    fireEvent.click(screen.getByRole('button', { name: '保存 Provider' }))
    await waitFor(() => expect(apiSpies.updateEnvProvider).toHaveBeenCalled())
    expect(apiSpies.updateEnvProvider.mock.calls[0][1].extra_env).toEqual({
      EXISTING_FLAG: '1',
      CUSTOM_FLAG: 'on',
    })
  })

  it('pasting a new key while editing updates the referenced account key in place', async () => {
    await renderDialog({ provider: existingProvider(), accounts })

    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'sk-new-key' } })
    fireEvent.click(screen.getByRole('button', { name: '保存 Provider' }))

    await waitFor(() =>
      expect(apiSpies.updateEnvAccount).toHaveBeenCalledWith(1, {
        name: 'DeepSeek',
        description: 'Personal',
        api_key: 'sk-new-key',
      }),
    )
    await waitFor(() => expect(apiSpies.updateEnvProvider).toHaveBeenCalled())
    expect(apiSpies.updateEnvProvider.mock.calls[0][1].api_key).toBe('${ACCOUNT:DeepSeek}')
  })
})
