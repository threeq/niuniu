// Built-in subscription platform templates. Mirrors the backend registry in
// server/internal/service/env_platform_presets.go: the Provider edit dialog,
// the first-use onboarding and the platform-template dropdown all read from
// this list so Base URL / protocol / default model stay consistent.
import type { CreateEnvProviderData, EnvAccount, EnvProvider } from '@/types/api'

export type ProviderProtocol = 'anthropic' | 'openai'

export interface ProviderPresetDefinition {
  /** Platform type value persisted on the provider (env_providers.platform). */
  id: string
  /** Default account / provider name matching the seeded account row. */
  accountName: string
  /** i18n key under the settings namespace. */
  labelKey: string
  baseUrls: Partial<Record<ProviderProtocol, string>>
  /** Default model: latest flagship, Flash preferred. */
  model: string
  /** Flagship/Flash candidates offered in the dropdown (first = default). */
  models: string[]
  haikuModel?: string
  sonnetModel?: string
  opusModel?: string
  subagentModel?: string
  codexModel?: string
  extraEnv?: Record<string, string>
  contextWindow?: number
}

export const CUSTOM_TEMPLATE = 'custom'

export const PROVIDER_PRESETS: ProviderPresetDefinition[] = [
  {
    id: 'deepseek',
    accountName: 'DeepSeek',
    labelKey: 'env.providerPresets.deepseek',
    baseUrls: {
      anthropic: 'https://api.deepseek.com/anthropic',
      openai: 'https://api.deepseek.com/v1',
    },
    model: 'deepseek-v4-flash[1m]',
    models: ['deepseek-v4-flash[1m]', 'deepseek-v4-flash', 'deepseek-v4-pro[1m]', 'deepseek-v4-pro'],
    haikuModel: 'deepseek-v4-flash',
    sonnetModel: 'deepseek-v4-flash[1m]',
    opusModel: 'deepseek-v4-flash[1m]',
    subagentModel: 'deepseek-v4-flash',
    codexModel: 'deepseek-v4-flash[1m]',
    extraEnv: {
      CLAUDE_CODE_AUTO_COMPACT_WINDOW: '786432',
      CLAUDE_CODE_EFFORT_LEVEL: 'max',
    },
    contextWindow: 1_000_000,
  },
  {
    id: 'minimax',
    accountName: 'MiniMax',
    labelKey: 'env.providerPresets.minimax',
    baseUrls: {
      anthropic: 'https://api.minimaxi.com/anthropic',
      openai: 'https://api.minimaxi.com/v1',
    },
    model: 'MiniMax-M2.7',
    models: ['MiniMax-M2.7', 'MiniMax-M2.7-Flash', 'MiniMax-M2.7-Pro'],
    haikuModel: 'MiniMax-M2.7',
    sonnetModel: 'MiniMax-M2.7',
    opusModel: 'MiniMax-M2.7',
    contextWindow: 1_000_000,
  },
  {
    id: 'zhipu',
    accountName: '智谱',
    labelKey: 'env.providerPresets.zhipu',
    baseUrls: {
      anthropic: 'https://open.bigmodel.cn/api/anthropic',
      openai: 'https://open.bigmodel.cn/api/paas/v4',
    },
    model: 'glm-5.1',
    models: ['glm-5.1', 'glm-5-turbo', 'glm-4.5-air'],
    haikuModel: 'glm-4.5-air',
    sonnetModel: 'glm-5-turbo',
    opusModel: 'glm-5.1',
    contextWindow: 1_000_000,
  },
  {
    id: 'openrouter',
    accountName: 'OpenRouter',
    labelKey: 'env.providerPresets.openrouter',
    baseUrls: {
      openai: 'https://openrouter.ai/api/v1',
    },
    model: 'openrouter/auto',
    models: ['openrouter/auto', 'anthropic/claude-sonnet-4.5', 'openai/gpt-5'],
  },
  {
    id: 'qwen',
    accountName: '通义千问',
    labelKey: 'env.providerPresets.qwen',
    baseUrls: {
      anthropic: 'https://coding.dashscope.aliyuncs.com/apps/anthropic',
      openai: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    },
    model: 'qwen3.6-plus',
    models: ['qwen3.6-plus'],
    haikuModel: 'qwen3.6-plus',
    sonnetModel: 'qwen3.6-plus',
    opusModel: 'qwen3.6-plus',
    subagentModel: 'qwen3.6-plus',
    contextWindow: 262_144,
  },
  {
    id: 'moonshot',
    accountName: 'Kimi',
    labelKey: 'env.providerPresets.moonshot',
    baseUrls: {
      anthropic: 'https://api.moonshot.cn/anthropic',
      openai: 'https://api.moonshot.cn/v1',
    },
    model: 'kimi-k2.6',
    models: ['kimi-k2.6'],
    haikuModel: 'kimi-k2.6',
    sonnetModel: 'kimi-k2.6',
    opusModel: 'kimi-k2.6',
    subagentModel: 'kimi-k2.6',
    extraEnv: {
      ENABLE_TOOL_SEARCH: 'false',
    },
    contextWindow: 262_144,
  },
  {
    id: 'volcengine-ark',
    accountName: '火山方舟',
    labelKey: 'env.providerPresets.volcengine-ark',
    baseUrls: {
      anthropic: 'https://ark.cn-beijing.volces.com/api/coding',
      openai: 'https://ark.cn-beijing.volces.com/api/v3',
    },
    model: 'deepseek-v4-pro',
    models: ['deepseek-v4-pro', 'deepseek-v4-flash'],
    haikuModel: 'deepseek-v4-flash',
    sonnetModel: 'deepseek-v4-pro',
    opusModel: 'deepseek-v4-pro',
    subagentModel: 'deepseek-v4-pro',
    contextWindow: 128_000,
  },
]

export function findProviderPreset(id: string | undefined | null): ProviderPresetDefinition | undefined {
  if (!id) return undefined
  return PROVIDER_PRESETS.find((p) => p.id === id)
}

/** Template id matching an existing provider: preset id, or 'custom'. */
export function resolveProviderTemplate(platform: string | undefined | null): string {
  return findProviderPreset(platform) ? (platform as string) : CUSTOM_TEMPLATE
}

const ACCOUNT_REF_RE = /^\$\{ACCOUNT:([^}]+)\}$/

/** Extract the account name from a `${ACCOUNT:<name>}` reference, or null. */
export function parseAccountRef(apiKey: string | undefined | null): string | null {
  const m = ACCOUNT_REF_RE.exec((apiKey ?? '').trim())
  return m ? m[1] : null
}

export function accountRef(name: string): string {
  return `\${ACCOUNT:${name}}`
}

/** Mask a stored secret for display: keep 4 leading/trailing chars. */
export function maskSecret(value: string): string {
  if (!value) return ''
  if (value.length <= 12) return '••••••'
  return `${value.slice(0, 4)}…${value.slice(-4)}`
}

/** Whether a provider's API key reference resolves to a non-empty account key. */
export function providerHasKey(
  provider: Pick<EnvProvider, 'api_key'>,
  accounts: Pick<EnvAccount, 'name' | 'api_key'>[],
): boolean {
  const ref = parseAccountRef(provider.api_key)
  if (ref) {
    const account = accounts.find((a) => a.name === ref)
    return !!account && account.api_key.trim() !== ''
  }
  const raw = (provider.api_key ?? '').trim()
  return raw !== '' && !raw.startsWith('${ACCOUNT:')
}

/** A provider is usable when enabled and its API key resolves to a real key. */
export function providerIsUsable(
  provider: Pick<EnvProvider, 'api_key' | 'enabled'>,
  accounts: Pick<EnvAccount, 'name' | 'api_key'>[],
): boolean {
  return provider.enabled !== false && providerHasKey(provider, accounts)
}

export function hasUsableProvider(
  providers: Pick<EnvProvider, 'api_key' | 'enabled'>[],
  accounts: Pick<EnvAccount, 'name' | 'api_key'>[],
): boolean {
  return providers.some((p) => providerIsUsable(p, accounts))
}

/** Platform type value for a template selection (custom falls back to raw). */
export function platformForTemplate(templateId: string, customPlatform: string): string {
  const preset = findProviderPreset(templateId)
  if (preset) return preset.id
  return customPlatform.trim()
}

/** Flagship/Flash model candidates for a platform, or [] when unknown. */
export function getPresetModelCandidates(platform: string | undefined | null): string[] {
  return findProviderPreset(platform)?.models ?? []
}

/** Build a full update payload from an existing provider (preserving all fields). */
export function providerUpdatePayload(
  provider: EnvProvider,
  overrides: Partial<CreateEnvProviderData> = {},
): CreateEnvProviderData {
  return {
    name: provider.name,
    platform: provider.platform,
    description: provider.description,
    base_urls: provider.base_urls,
    api_key: provider.api_key,
    model: provider.model,
    haiku_model: provider.haiku_model,
    sonnet_model: provider.sonnet_model,
    opus_model: provider.opus_model,
    subagent_model: provider.subagent_model,
    codex_model: provider.codex_model,
    extra_env: provider.extra_env,
    context_window: provider.context_window ?? 0,
    group_name: provider.group_name,
    group_position: provider.group_position,
    enabled: provider.enabled,
    ...overrides,
  }
}

// ---------------------------------------------------------------------------
// Subscription CLI platforms (Claude Code / Codex): local CLI login instead of
// a provider API key. Mirrors server/internal/service/env_subscription_presets.go.
// ---------------------------------------------------------------------------

export interface SubscriptionPlatformDefinition {
  /** Platform id — also the session cli_type ("claude" | "codex"). */
  id: 'claude' | 'codex'
  cliType: 'claude' | 'codex'
  labelKey: string
  model: string
  models: string[]
}

export const SUBSCRIPTION_PLATFORMS: SubscriptionPlatformDefinition[] = [
  {
    id: 'claude',
    cliType: 'claude',
    labelKey: 'env.providerPresets.claude',
    model: 'opus',
    models: ['opus', 'sonnet', 'haiku'],
  },
  {
    id: 'codex',
    cliType: 'codex',
    labelKey: 'env.providerPresets.codex',
    model: 'gpt-5-codex',
    models: ['gpt-5-codex', 'gpt-5.2-codex', 'o4-mini'],
  },
]

export function findSubscriptionPlatform(
  id: string | undefined | null,
): SubscriptionPlatformDefinition | undefined {
  if (!id) return undefined
  return SUBSCRIPTION_PLATFORMS.find((p) => p.id === id)
}

export function isSubscriptionPlatform(id: string | undefined | null): boolean {
  return !!findSubscriptionPlatform(id)
}

export function subscriptionPlatformsForCli(cliType: string | undefined | null): string[] {
  return findSubscriptionPlatform(cliType)?.models ?? []
}

// ---------------------------------------------------------------------------
// Agent runtimes offered in the first-use guide (cli_type). niuniu is always
// available; claude/codex/dsh are shown (disabled when missing) so the user
// sees detection state; other installed CLIs are appended when detected.
// ---------------------------------------------------------------------------

export interface OnboardingRuntimeDefinition {
  id: 'niuniu' | 'claude' | 'codex' | 'dsh' | 'qwen' | 'cursor' | 'goose' | 'omp'
  /** system-deps probe tool name; undefined for the built-in niuniu runtime. */
  toolName?: string
  labelKey: string
  alwaysShow: boolean
}

export const ONBOARDING_RUNTIMES: OnboardingRuntimeDefinition[] = [
  { id: 'niuniu', labelKey: 'env.onboarding.runtimeNiuniu', alwaysShow: true },
  { id: 'claude', toolName: 'claude', labelKey: 'env.onboarding.runtimeClaude', alwaysShow: true },
  { id: 'codex', toolName: 'codex', labelKey: 'env.onboarding.runtimeCodex', alwaysShow: true },
  { id: 'dsh', toolName: 'dsh', labelKey: 'env.onboarding.runtimeDsh', alwaysShow: true },
  { id: 'qwen', toolName: 'qwen', labelKey: 'env.onboarding.runtimeQwen', alwaysShow: false },
  { id: 'cursor', toolName: 'cursor-agent', labelKey: 'env.onboarding.runtimeCursor', alwaysShow: false },
  { id: 'goose', toolName: 'goose', labelKey: 'env.onboarding.runtimeGoose', alwaysShow: false },
  { id: 'omp', toolName: 'omp', labelKey: 'env.onboarding.runtimeOmp', alwaysShow: false },
]
