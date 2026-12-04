/**
 * Same-turn provider fallback for the niuniu DSH bridge.
 *
 * The host builds an ordered chain (provider group order, enabled members only,
 * protocol-compatible, initial cooldown members removed) and passes it through
 * NIUNIU_DSH_FALLBACK_CHAIN. This module owns the policy that must live inside
 * the DSH process: when one model attempt fails with AUTH / QUOTA / RATE_LIMIT,
 * try the next provider for the same turn without rebuilding context.
 *
 * The caller supplies the attempt function. The function receives the same
 * logical request each time; only `provider` / `model` change, so conversation
 * history (including the user message) is never duplicated.
 */

/** One provider/model slot in the fallback chain. */
export interface FallbackStep {
  providerId: string
  modelId: string
}

/** A chain entry may be a provider name or an explicit provider/model pair. */
export type FallbackTarget =
  | string
  | {
      providerId?: string
      provider?: string
      modelId?: string
      model?: string
    }

/** Stable failure classification used by the host to set provider cooldowns. */
export type FallbackReason = 'AUTH' | 'QUOTA' | 'RATE_LIMIT'

/** Facts extracted from a thrown error or a DSH terminal `finish` failure. */
export interface FailureInfo {
  code?: string
  status?: number
  retryAfterMs?: number
  message: string
}

/** One provider attempt, retained for diagnostics and the terminal error. */
export interface FallbackAttempt {
  provider: string
  model: string
  reason: FallbackReason
  message: string
  status?: number
  retryAfterMs?: number
  at: string
}

/** Event appended to `<DSH_STATE>/provider-events.jsonl`. */
export interface ProviderSwitchEvent {
  type: 'provider_switch'
  sessionId?: string
  turn: number
  from: string
  to: string
  fromModel?: string
  toModel?: string
  reason: FallbackReason
  retryAfterMs?: number
  at: string
}

export interface FallbackResult<T> {
  provider: string
  model: string
  value: T
  attempts: FallbackAttempt[]
}

export interface WithFallbackOptions {
  /** Maximum provider switches in one turn. Default 3. */
  maxSwitches?: number
  /** Session identity copied into switch events. */
  sessionId?: string
  /** Turn/step number copied into switch events. */
  turn?: number
  /** Clock override for tests and deterministic cooldown math. */
  now?: () => number
  /**
   * Provider cooldowns shared by every turn in one bridge process. A failed
   * provider is skipped until `now() >= until`, so Retry-After is honored
   * across turns instead of being retried immediately.
   */
  cooldowns?: Map<string, number>
  /** Called once per switch, before the next provider is attempted. */
  onSwitch?: (event: ProviderSwitchEvent) => void | Promise<void>
  /** Called when a chain member is skipped because it is cooling down. */
  onSkip?: (step: FallbackStep, until: number) => void
}

/**
 * Raised when every usable provider in the chain is exhausted (or when the
 * per-turn switch budget is spent). `terminal` tells the host not to re-send
 * the same user message: the failure is surfaced as `attention` instead.
 */
export class AllProvidersUnavailableError extends Error {
  readonly code = 'ALL_PROVIDERS_UNAVAILABLE'
  readonly terminal = true
  readonly attempts: readonly FallbackAttempt[]

  constructor(attempts: readonly FallbackAttempt[], cause?: unknown) {
    const summary =
      attempts.length === 0
        ? 'no provider was available for this turn'
        : `all providers unavailable after ${attempts.length} attempt(s): ` +
          attempts.map(a => `${a.provider} (${a.reason})`).join(', ')
    super(summary, cause === undefined ? undefined : { cause })
    this.name = 'AllProvidersUnavailableError'
    this.attempts = attempts
  }
}

const SWITCHABLE_CODES = new Set([
  'AUTH',
  'QUOTA',
  'ACCOUNT_QUOTA',
  'RATE_LIMIT',
  'ACCOUNT_SIGN_IN_REQUIRED',
  'ACCOUNT_TOKEN_INVALID',
  'INVALID_CREDENTIAL',
])

/** Canonical reason for a switchable provider failure, or `undefined`. */
export function classifyFailure(err: unknown): FallbackReason | undefined {
  const info = failureInfo(err)
  const code = (info.code ?? '').toUpperCase()
  if (code === 'RATE_LIMIT' || code === 'HTTP_429') return 'RATE_LIMIT'
  if (code === 'QUOTA' || code === 'ACCOUNT_QUOTA' || code === 'HTTP_402') return 'QUOTA'
  if (
    code === 'AUTH' ||
    code === 'INVALID_CREDENTIAL' ||
    code === 'ACCOUNT_SIGN_IN_REQUIRED' ||
    code === 'ACCOUNT_TOKEN_INVALID' ||
    code === 'HTTP_401' ||
    code === 'HTTP_403'
  ) {
    return 'AUTH'
  }
  switch (info.status) {
    case 401:
    case 403:
      return 'AUTH'
    case 402:
      return 'QUOTA'
    case 429:
      return 'RATE_LIMIT'
    default:
      return undefined
  }
}

/**
 * True only for the provider-unavailable classes that justify switching.
 * Transport errors, malformed requests and context overflows deliberately do
 * not match: another provider would fail the same way.
 */
export function isSwitchableFailure(err: unknown): boolean {
  return classifyFailure(err) !== undefined
}

/**
 * Extract the stable facts from a DSH `LlmError`, a terminal `finish.failure`,
 * an HTTP-ish error, or a plain Error.
 */
export function failureInfo(err: unknown, now: () => number = Date.now): FailureInfo {
  if (err === null || err === undefined) return { message: 'unknown failure' }
  const obj = err as Record<string, unknown>
  const failure =
    (obj.failure as Record<string, unknown> | undefined) ??
    ((obj.cause as Record<string, unknown> | undefined)?.failure as Record<string, unknown> | undefined)

  const code = firstString(obj.code, failure?.code)
  const status = firstNumber(obj.status, failure?.status)
  const retryAfterMs = firstNumber(
    obj.retryAfterMs,
    obj.providerRetryAfterMs,
    failure?.providerRetryAfterMs,
  )
  const retryAfter = firstNumberOrString(obj.retryAfter, obj.retry_after)
  const header =
    (obj.headers as Record<string, unknown> | undefined) ??
    ((obj.response as Record<string, unknown> | undefined)?.headers as Record<string, unknown> | undefined)
  const retryAfterHeader = header?.['retry-after']

  let waitMs = retryAfterMs
  if (waitMs === undefined) {
    waitMs = parseRetryAfter(retryAfter ?? retryAfterHeader, now())
  }

  const message =
    typeof obj.message === 'string'
      ? obj.message
      : typeof failure?.message === 'string'
        ? failure.message
        : String(err)
  return {
    ...(code === undefined ? {} : { code }),
    ...(status === undefined ? {} : { status }),
    ...(waitMs === undefined ? {} : { retryAfterMs: waitMs }),
    message,
  }
}

/** Parse Retry-After seconds or an HTTP-date into milliseconds. */
export function parseRetryAfter(value: unknown, now: number = Date.now()): number | undefined {
  if (typeof value === 'number' && Number.isFinite(value) && value >= 0) {
    return Math.round(value * 1000)
  }
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  if (trimmed === '') return undefined
  const seconds = Number(trimmed)
  if (Number.isFinite(seconds) && seconds >= 0) return Math.round(seconds * 1000)
  const date = Date.parse(trimmed)
  if (Number.isNaN(date)) return undefined
  return Math.max(0, date - now)
}

function firstString(...values: unknown[]): string | undefined {
  for (const value of values) {
    if (typeof value === 'string' && value !== '') return value
  }
  return undefined
}

function firstNumber(...values: unknown[]): number | undefined {
  for (const value of values) {
    if (typeof value === 'number' && Number.isFinite(value)) return value
  }
  return undefined
}

function firstNumberOrString(...values: unknown[]): number | string | undefined {
  for (const value of values) {
    if (typeof value === 'number' && Number.isFinite(value)) return value
    if (typeof value === 'string' && value !== '') return value
  }
  return undefined
}

/** Default cooldown when the provider did not send Retry-After. */
export function defaultCooldownMs(reason: FallbackReason): number {
  switch (reason) {
    case 'RATE_LIMIT':
      return 60_000
    case 'AUTH':
      return 10 * 60_000
    case 'QUOTA':
      return 30 * 60_000
  }
}

/** Normalize one chain entry to a provider/model pair. */
export function normalizeStep(target: FallbackTarget, defaultModel = ''): FallbackStep {
  if (typeof target === 'string') {
    const parts = target.split('/')
    const providerId = (parts[0] ?? '').trim()
    const modelId = parts.slice(1).join('/').trim() || defaultModel
    return { providerId, modelId }
  }
  const providerId = (target.providerId ?? target.provider ?? '').trim()
  const modelId = (target.modelId ?? target.model ?? '').trim() || defaultModel
  if (providerId === '') throw new TypeError('fallback chain entry has no provider id')
  return { providerId, modelId }
}

/**
 * Run `attempt` over the chain until one attempt succeeds or the switch budget
 * is exhausted. Only AUTH / QUOTA / RATE_LIMIT cause a switch; every other
 * failure is re-thrown unchanged.
 *
 * `attempt` receives the SAME logical request every time and only the routing
 * identity changes. It must therefore reuse the conversation history instead of
 * appending the user message again.
 */
export async function withFallback<T>(
  chain: readonly FallbackTarget[],
  attempt: (providerId: string, modelId: string, step: FallbackStep) => Promise<T>,
  options: WithFallbackOptions = {},
): Promise<FallbackResult<T>> {
  const maxSwitches = Math.max(0, options.maxSwitches ?? 3)
  const now = options.now ?? Date.now
  const cooldowns = options.cooldowns ?? new Map<string, number>()
  const steps = chain
    .map(target => normalizeStep(target))
    .filter(step => step.providerId !== '')

  const attempts: FallbackAttempt[] = []
  let switches = 0
  let index = 0
  let lastError: unknown

  if (steps.length === 0) {
    throw new AllProvidersUnavailableError(attempts, new Error('empty fallback chain'))
  }

  while (index < steps.length) {
    const step = steps[index]!
    const until = cooldowns.get(step.providerId)
    if (until !== undefined && until > now()) {
      options.onSkip?.(step, until)
      index += 1
      continue
    }
    try {
      const value = await attempt(step.providerId, step.modelId, step)
      return {
        provider: step.providerId,
        model: step.modelId,
        value,
        attempts,
      }
    } catch (err) {
      const reason = classifyFailure(err)
      if (reason === undefined) throw err

      const info = failureInfo(err, now)
      const at = new Date(now()).toISOString()
      const cooldownMs = info.retryAfterMs ?? defaultCooldownMs(reason)
      const attemptRecord: FallbackAttempt = {
        provider: step.providerId,
        model: step.modelId,
        reason,
        message: info.message,
        at,
        ...(info.status === undefined ? {} : { status: info.status }),
        ...(info.retryAfterMs === undefined ? {} : { retryAfterMs: info.retryAfterMs }),
      }
      attempts.push(attemptRecord)
      lastError = err
      cooldowns.set(step.providerId, now() + cooldownMs)

      let next = index + 1
      while (next < steps.length) {
        const nextUntil = cooldowns.get(steps[next]!.providerId)
        if (nextUntil === undefined || nextUntil <= now()) break
        options.onSkip?.(steps[next]!, nextUntil)
        next += 1
      }
      if (next >= steps.length) break
      if (switches >= maxSwitches) break

      switches += 1
      const target = steps[next]!
      const event: ProviderSwitchEvent = {
        type: 'provider_switch',
        turn: options.turn ?? 0,
        from: step.providerId,
        to: target.providerId,
        reason,
        at,
        ...(options.sessionId === undefined ? {} : { sessionId: options.sessionId }),
        ...(step.modelId === '' ? {} : { fromModel: step.modelId }),
        ...(target.modelId === '' ? {} : { toModel: target.modelId }),
        ...(info.retryAfterMs === undefined ? {} : { retryAfterMs: info.retryAfterMs }),
      }
      await options.onSwitch?.(event)
      index = next
    }
  }

  throw new AllProvidersUnavailableError(attempts, lastError)
}
