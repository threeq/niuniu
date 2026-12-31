import { describe, expect, it } from 'vitest'
import {
  CUSTOM_TEMPLATE,
  PROVIDER_PRESETS,
  accountRef,
  findProviderPreset,
  hasUsableProvider,
  maskSecret,
  parseAccountRef,
  providerHasKey,
  providerIsUsable,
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
    }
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
})
