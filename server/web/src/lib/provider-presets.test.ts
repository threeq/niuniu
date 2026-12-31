import { describe, expect, it } from 'vitest'
import {
  CUSTOM_TEMPLATE,
  PROVIDER_PRESETS,
  accountRef,
  SUBSCRIPTION_PLATFORMS,
  findProviderPreset,
  findSubscriptionPlatform,
  getPresetModelCandidates,
  isSubscriptionPlatform,
  hasUsableProvider,
  maskSecret,
  parseAccountRef,
  providerHasKey,
  providerIsUsable,
  providerUpdatePayload,
  resolveProviderTemplate,
} from './provider-presets'

describe('provider-presets', () => {
  it('includes the required official platform templates with accurate base URLs and models', () => {
    const ids = PROVIDER_PRESETS.map((p) => p.id)
    expect(ids).toEqual(
      expect.arrayContaining([
        'deepseek',
        'minimax',
        'zhipu',
        'openrouter',
        'qwen',
        'moonshot',
        'volcengine-ark',
      ]),
    )

    expect(findProviderPreset('deepseek')?.baseUrls).toEqual({
      anthropic: 'https://api.deepseek.com/anthropic',
      openai: 'https://api.deepseek.com/v1',
    })
    expect(findProviderPreset('minimax')?.baseUrls).toEqual({
      anthropic: 'https://api.minimaxi.com/anthropic',
      openai: 'https://api.minimaxi.com/v1',
    })
    expect(findProviderPreset('zhipu')?.baseUrls).toEqual({
      anthropic: 'https://open.bigmodel.cn/api/anthropic',
      openai: 'https://open.bigmodel.cn/api/paas/v4',
    })
    expect(findProviderPreset('openrouter')?.baseUrls).toEqual({
      openai: 'https://openrouter.ai/api/v1',
    })
    expect(findProviderPreset('openrouter')?.model).toBe('openrouter/auto')
    expect(findProviderPreset('deepseek')?.model).toBe('deepseek-v4-flash[1m]')
    for (const preset of PROVIDER_PRESETS) {
      expect(preset.model.trim()).not.toBe('')
      expect(Object.keys(preset.baseUrls).length).toBeGreaterThan(0)
      // The dropdown candidates are ordered with the default (latest
      // flagship / Flash) first, and the default is always a valid candidate.
      expect(preset.models.length).toBeGreaterThan(0)
      expect(preset.models[0]).toBe(preset.model)
      expect(getPresetModelCandidates(preset.id)).toEqual(preset.models)
    }
    expect(getPresetModelCandidates('deepseek')).toEqual(
      expect.arrayContaining(['deepseek-v4-flash[1m]', 'deepseek-v4-flash', 'deepseek-v4-pro[1m]']),
    )
    expect(getPresetModelCandidates('unknown')).toEqual([])
  })

  it('parses and formats ${ACCOUNT:<name>} references', () => {
    expect(parseAccountRef(accountRef('DeepSeek'))).toBe('DeepSeek')
    expect(parseAccountRef('sk-raw-key')).toBeNull()
    expect(parseAccountRef('')).toBeNull()
    expect(accountRef('智谱')).toBe('${ACCOUNT:智谱}')
  })

  it('resolves provider templates and masks secrets', () => {
    expect(resolveProviderTemplate('openrouter')).toBe('openrouter')
    expect(resolveProviderTemplate('my-gateway')).toBe(CUSTOM_TEMPLATE)
    expect(resolveProviderTemplate('')).toBe(CUSTOM_TEMPLATE)
    expect(maskSecret('sk-1234567890abcdef')).toBe('sk-1…cdef')
    expect(maskSecret('short')).toBe('••••••')
  })

  it('detects a usable provider (enabled + resolvable non-empty account key)', () => {
    const provider = { api_key: '${ACCOUNT:DeepSeek}', enabled: true }
    expect(providerHasKey(provider, [{ name: 'DeepSeek', api_key: '' }])).toBe(false)
    expect(providerIsUsable(provider, [{ name: 'DeepSeek', api_key: '' }])).toBe(false)
    expect(providerIsUsable(provider, [{ name: 'DeepSeek', api_key: 'sk-real' }])).toBe(true)
    expect(
      providerIsUsable(
        { api_key: '${ACCOUNT:DeepSeek}', enabled: false },
        [{ name: 'DeepSeek', api_key: 'sk-real' }],
      ),
    ).toBe(false)
    expect(hasUsableProvider([provider], [{ name: 'DeepSeek', api_key: '' }])).toBe(false)
    expect(hasUsableProvider([provider], [{ name: 'DeepSeek', api_key: 'sk-real' }])).toBe(true)
  })

  it('builds provider update payloads preserving existing config while overriding the model', () => {
    const payload = providerUpdatePayload(
      {
        id: 1,
        name: 'DeepSeek',
        platform: 'deepseek',
        description: 'd',
        base_urls: { anthropic: 'https://api.deepseek.com/anthropic' },
        api_key: '${ACCOUNT:DeepSeek}',
        model: 'deepseek-v4-flash[1m]',
        haiku_model: 'h',
        sonnet_model: 's',
        opus_model: 'o',
        subagent_model: 'sa',
        codex_model: 'c',
        extra_env: { A: '1' },
        context_window: 1000000,
        group_name: '',
        group_position: 2,
        enabled: true,
        cooldown_until: '',
        created_at: '',
        updated_at: '',
      } as any,
      { model: 'deepseek-v4-pro[1m]' },
    )
    expect(payload.model).toBe('deepseek-v4-pro[1m]')
    expect(payload.api_key).toBe('${ACCOUNT:DeepSeek}')
    expect(payload.base_urls).toEqual({ anthropic: 'https://api.deepseek.com/anthropic' })
    expect(payload.context_window).toBe(1000000)
    expect(payload.group_position).toBe(2)
    expect(payload.enabled).toBe(true)
  })
})

describe('subscription platform presets', () => {
  it('lists Claude Code and Codex with flagship candidates and defaults', () => {
    expect(SUBSCRIPTION_PLATFORMS.map((p) => p.id)).toEqual(['claude', 'codex'])
    expect(isSubscriptionPlatform('claude')).toBe(true)
    expect(isSubscriptionPlatform('codex')).toBe(true)
    expect(isSubscriptionPlatform('deepseek')).toBe(false)

    const claude = findSubscriptionPlatform('claude')!
    expect(claude.cliType).toBe('claude')
    expect(claude.model).toBe('opus')
    expect(claude.models[0]).toBe('opus')
    expect(claude.models).toEqual(expect.arrayContaining(['opus', 'sonnet', 'haiku']))

    const codex = findSubscriptionPlatform('codex')!
    expect(codex.cliType).toBe('codex')
    expect(codex.model).toBe('gpt-5-codex')
    expect(codex.models[0]).toBe('gpt-5-codex')
    expect(codex.models).toEqual(expect.arrayContaining(['gpt-5-codex', 'o4-mini']))
  })
})
