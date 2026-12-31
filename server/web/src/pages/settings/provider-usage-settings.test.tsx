import React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ProviderUsageSettings } from './provider-usage-settings'

const apiState = vi.hoisted(() => ({
  get: vi.fn(),
}))

vi.mock('@/lib/api', () => ({ api: apiState }))

vi.mock('@/components/data/echarts-renderer', () => ({
  default: () => <div data-testid="echarts" />,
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

const providerUsage = {
  buckets: [
    {
      hour: '2026-11-01T10:00:00Z',
      provider_id: 1,
      provider_name: 'claude-sub',
      provider_platform: 'anthropic',
      input_tokens: 100,
      output_tokens: 50,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      interaction_count: 2,
    },
  ],
  totals: [
    {
      provider_id: 1,
      provider_name: 'claude-sub',
      provider_platform: 'anthropic',
      input_tokens: 1000,
      output_tokens: 500,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 1500,
      interaction_count: 3,
      rate_limit_count: 1,
      blocked_seconds: 120,
      open_count: 0,
    },
  ],
  from: '2026-11-01T00:00:00Z',
  to: '2026-11-08T00:00:00Z',
}

const rateLimits = {
  events: [
    {
      id: 1,
      provider_id: 1,
      provider_name: 'claude-sub',
      provider_platform: 'anthropic',
      session_id: null,
      triggered_at: '2026-11-01T10:00:00Z',
      reset_at: '2026-11-01T10:05:00Z',
      resumed_at: '2026-11-01T10:03:00Z',
      cleared_manually: false,
      detail: '',
      blocked_seconds: 180,
    },
  ],
}

const ownerUsage = {
  buckets: [
    {
      hour: '2026-11-01T10:00:00Z',
      input_tokens: 300,
      output_tokens: 100,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      interaction_count: 4,
    },
  ],
}

function renderPanel() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={qc}>
      <ProviderUsageSettings />
    </QueryClientProvider>
  )
}

describe('ProviderUsageSettings', () => {
  beforeEach(() => {
    apiState.get.mockImplementation(async (url: string) => {
      if (url === '/provider-usage/owners') return { items: [] }
      if (url === '/provider-usage') return providerUsage
      if (url === '/provider-usage/rate-limits') return rateLimits
      if (url === '/token-usage') return ownerUsage
      throw new Error(`unexpected url: ${url}`)
    })
  })

  it('renders provider totals, the chart and the rate-limit log', async () => {
    renderPanel()

    await screen.findByText('Token 用量统计')
    await screen.findAllByText('claude-sub')

    expect(screen.getByText('各平台汇总')).toBeInTheDocument()
    expect(screen.getByText('限流日志流水')).toBeInTheDocument()
    expect(screen.getByText('1.5K')).toBeInTheDocument()
    expect(await screen.findByTestId('echarts')).toBeInTheDocument()
  })

  it('switches to the owner dimension', async () => {
    renderPanel()
    await screen.findAllByText('claude-sub')

    const [dimensionSelect] = screen.getAllByRole('combobox')
    fireEvent.change(dimensionSelect, { target: { value: 'owner' } })

    await waitFor(() =>
      expect(apiState.get).toHaveBeenCalledWith(
        '/token-usage',
        expect.objectContaining({ params: expect.any(Object) })
      )
    )
    expect(await screen.findByText('用量汇总')).toBeInTheDocument()
    expect(screen.getAllByText('全部消耗').length).toBeGreaterThan(0)
    expect(screen.queryByText('限流日志流水')).not.toBeInTheDocument()
  })

  it('renders the empty state when there is no usage or rate-limit history', async () => {
    apiState.get.mockImplementation(async (url: string) => {
      if (url === '/provider-usage/owners') return { items: [] }
      if (url === '/provider-usage') return { ...providerUsage, buckets: [], totals: [] }
      if (url === '/provider-usage/rate-limits') return { events: [] }
      if (url === '/token-usage') return { buckets: [] }
      throw new Error(`unexpected url: ${url}`)
    })

    renderPanel()

    expect(await screen.findByText('暂无用量数据')).toBeInTheDocument()
  })
})
