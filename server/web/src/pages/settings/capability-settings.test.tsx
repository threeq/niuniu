import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { CapabilitySettings } from './capability-settings'
import { api } from '@/lib/api'
import type { CapabilityModule, CapabilityModuleListResponse } from '@/types/api'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listCapabilityModules: vi.fn(),
      listCapabilityBackends: vi.fn(),
      createCapabilityBackend: vi.fn(),
      updateCapabilityBackend: vi.fn(),
      deleteCapabilityBackend: vi.fn(),
    },
  }
})

function videoGenModule(over: Partial<CapabilityModule> = {}): CapabilityModule {
  return {
    name: 'video-gen',
    display_name: '视频创作',
    config_schema: {
      capabilities: [
        {
          key: 'tts',
          label: '配音',
          backends: [
            {
              value: 'openai-compat',
              label: 'OpenAI 兼容',
              fields: [
                { key: 'base_url', label: 'Base URL', type: 'string' },
                { key: 'api_key', label: 'API Key', type: 'secret' },
                { key: 'model', label: '模型', type: 'string' },
              ],
            },
          ],
        },
      ],
    },
    scenes: ['media-studio'],
    installed: true,
    available: true,
    binary_found: true,
    ...over,
  }
}

function uninstalledModule(): CapabilityModule {
  return videoGenModule({
    installed: false,
    available: false,
    binary_found: false,
    missing_reason: 'binary_not_found',
  })
}

// Legacy server response: availability fields absent — must be treated as
// installed so the existing account configuration UI keeps working.
function legacyInstalledModule(): CapabilityModule {
  const m = videoGenModule()
  delete m.installed
  delete m.available
  delete m.binary_found
  delete m.missing_reason
  return m
}

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <CapabilitySettings />
    </QueryClientProvider>,
  )
}

describe('CapabilitySettings', () => {
  beforeEach(() => {
    vi.mocked(api.listCapabilityBackends).mockResolvedValue({ backends: [] })
  })

  it('shows install guidance with desktop and self-hosted steps when the module binary is missing', async () => {
    vi.mocked(api.listCapabilityModules).mockResolvedValue({
      modules: [uninstalledModule()],
    })
    renderPage()

    expect(await screen.findByText('视频创作 模块未安装')).toBeTruthy()
    expect(screen.getByText('未安装')).toBeTruthy()
    expect(screen.getByText(/缺少能力模块：视频创作（需要 niuniu-video-mcp 可执行文件）/)).toBeTruthy()
    expect(screen.getByText('个人版桌面端')).toBeTruthy()
    expect(screen.getByText(/请安装或升级到包含 niuniu-video-mcp 能力模块的完整版本/)).toBeTruthy()
    expect(screen.getByText('自部署服务端')).toBeTruthy()
    expect(screen.getByText(/放到服务端可执行文件同目录，或服务端工作目录下的 bin\/ 目录，或加入系统 PATH/)).toBeTruthy()
    expect(screen.getByText(/完成安装或放置后需要重启应用或服务/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '重新检测' })).toBeTruthy()
    // No fabricated one-click install action.
    expect(screen.queryByText('一键安装')).toBeNull()
    expect(screen.queryByText('添加账号')).toBeNull()
  })

  it('recheck button refetches and switches to account config once the module is detected', async () => {
    vi.mocked(api.listCapabilityModules)
      .mockResolvedValueOnce({ modules: [uninstalledModule()] })
      .mockResolvedValueOnce({ modules: [videoGenModule()] })
    renderPage()

    const recheck = await screen.findByRole('button', { name: '重新检测' })
    fireEvent.click(recheck)

    await waitFor(() => {
      expect(api.listCapabilityModules).toHaveBeenCalledTimes(2)
    })
    expect(await screen.findByText('已安装')).toBeTruthy()
    expect(screen.queryByText('视频创作 模块未安装')).toBeNull()
    expect(await screen.findByRole('button', { name: '添加账号' })).toBeTruthy()
    expect(screen.getByText(/配置后，视频创作会话即可调用对应生成服务/)).toBeTruthy()
  })

  it('shows the account configuration form for an installed module with no accounts', async () => {
    vi.mocked(api.listCapabilityModules).mockResolvedValue({
      modules: [videoGenModule()],
    })
    renderPage()

    expect(await screen.findByText('视频创作')).toBeTruthy()
    expect(screen.getByText('已安装')).toBeTruthy()
    expect(await screen.findByText(/配置后，视频创作会话即可调用对应生成服务/)).toBeTruthy()
    expect(screen.queryByText('重新检测')).toBeNull()

    fireEvent.click(await screen.findByRole('button', { name: '添加账号' }))
    expect(await screen.findByLabelText('名称')).toBeTruthy()
    expect(screen.getByLabelText('后端实现')).toBeTruthy()
    expect(screen.getByLabelText('Base URL')).toBeTruthy()
    expect(screen.getByLabelText('API Key')).toBeTruthy()
  })

  it('treats legacy responses without availability fields as installed', async () => {
    vi.mocked(api.listCapabilityModules).mockResolvedValue({
      modules: [legacyInstalledModule()],
    })
    renderPage()

    expect(await screen.findByText('已安装')).toBeTruthy()
    expect(screen.queryByText('视频创作 模块未安装')).toBeNull()
    expect(await screen.findByRole('button', { name: '添加账号' })).toBeTruthy()
  })

  it('shows install guidance when the module list is empty', async () => {
    const empty: CapabilityModuleListResponse = { modules: [] }
    vi.mocked(api.listCapabilityModules).mockResolvedValue(empty)
    renderPage()

    expect(await screen.findByText('未检测到能力模块')).toBeTruthy()
    expect(screen.getByText('未安装')).toBeTruthy()
    expect(screen.getByText('个人版桌面端')).toBeTruthy()
    expect(screen.getByText('自部署服务端')).toBeTruthy()
    expect(screen.getByRole('button', { name: '重新检测' })).toBeTruthy()
  })
})
