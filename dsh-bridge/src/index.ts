/**
 * niuniu-dsh-bridge — the DSH-side half of niuniu's provider fallback.
 *
 * DSH loads this module as a Cordis plugin. It listens on the `llm/stream`
 * waterfall, which wraps every provider attempt. When the current provider
 * rejects one attempt with AUTH / QUOTA / RATE_LIMIT it re-dispatches the SAME
 * request (same messages array; only `provider` and `model` change) to the next
 * enabled provider in NIUNIU_DSH_FALLBACK_CHAIN. Context is preserved and the
 * user message is never appended twice.
 *
 * The plugin also appends one `provider_switch` line per switch to
 * `<NIUNIU_DSH_STATE>/provider-events.jsonl`; the Go host reads that file after
 * `session/prompt` to mark provider cooldowns and show the switch in the UI.
 */

import { appendFile, mkdir } from 'node:fs/promises'
import { join } from 'node:path'

import {
  AllProvidersUnavailableError,
  classifyFailure,
  failureInfo,
  normalizeStep,
  type FallbackAttempt,
  type FallbackReason,
  type FallbackStep,
  type FallbackTarget,
  type FailureInfo,
  type ProviderSwitchEvent,
} from './fallback.ts'
import { addUsage, extractUsage, UsageLedger, type TokenUsage } from './usage.ts'

/** DSH StreamChunk subset the bridge needs to route on. */
interface StreamChunkLike {
  type: string
  reason?: {
    kind?: string
    failure?: { code?: string; status?: number; providerRetryAfterMs?: number; message?: string }
  }
}

interface GenerateOptionsLike {
  provider: string
  model: string
  sessionId?: string
  [key: string]: unknown
}

interface LlmRuntimeLike {
  stream(options: GenerateOptionsLike): AsyncIterable<StreamChunkLike>
}

interface CordisContextLike {
  llm: LlmRuntimeLike
  on(event: string, listener: (...args: any[]) => unknown): unknown
}

export const name = 'niuniu-dsh-bridge'

/** The bridge only contributes routing; it needs the LLM service. */
export const inject = ['llm']

const ATTEMPT_MARKER = Symbol.for('niuniu.dsh.bridge.attempt')
const DEFAULT_MAX_SWITCHES = 3

export interface BridgeConfig {
  chain: FallbackTarget[]
  maxSwitches: number
  stateDir: string
}

/** Read the connection facts the Go host injected into the child environment. */
export function loadConfig(env: NodeJS.ProcessEnv = process.env): BridgeConfig {
  const stateDir = env.NIUNIU_DSH_STATE ?? (env.DSH_HOME ? join(env.DSH_HOME, 'state') : '')
  const raw = env.NIUNIU_DSH_FALLBACK_CHAIN
  let chain: FallbackTarget[] = []
  let maxSwitches = parsePositiveInt(env.NIUNIU_DSH_MAX_SWITCHES, DEFAULT_MAX_SWITCHES)

  if (raw !== undefined && raw.trim() !== '') {
    try {
      const parsed: unknown = JSON.parse(raw)
      const extracted = extractChain(parsed)
      chain = extracted.chain
      if (extracted.maxSwitches !== undefined) {
        maxSwitches = Math.max(0, Math.trunc(extracted.maxSwitches))
      }
    } catch (err) {
      process.stderr.write(`niuniu-dsh-bridge: invalid NIUNIU_DSH_FALLBACK_CHAIN: ${String(err)}\n`)
    }
  }
  return { chain, maxSwitches, stateDir }
}

function extractChain(value: unknown): { chain: FallbackTarget[]; maxSwitches?: number } {
  if (Array.isArray(value)) {
    return { chain: value.filter(isChainEntry) as FallbackTarget[] }
  }
  if (value !== null && typeof value === 'object') {
    const obj = value as Record<string, unknown>
    const rawChain = obj.chain ?? obj.steps ?? obj.fallback
    if (Array.isArray(rawChain)) {
      return {
        chain: rawChain.filter(isChainEntry) as FallbackTarget[],
        maxSwitches: typeof obj.maxSwitches === 'number' ? obj.maxSwitches : undefined,
      }
    }
  }
  return { chain: [] }
}

function isChainEntry(value: unknown): boolean {
  return typeof value === 'string' || (value !== null && typeof value === 'object')
}

function parsePositiveInt(raw: string | undefined, fallback: number): number {
  if (raw === undefined || raw.trim() === '') return fallback
  const parsed = Number(raw)
  if (!Number.isFinite(parsed)) return fallback
  return Math.max(0, Math.trunc(parsed))
}

/**
 * Order this turn's attempts. The provider the turn already started on comes
 * first; the remaining chain keeps group order. `modelId` defaults to the
 * request's model so a name-only host chain still routes correctly.
 */
export function buildSteps(
  chain: readonly FallbackTarget[],
  provider: string,
  model: string,
): FallbackStep[] {
  const steps: FallbackStep[] = []
  const seen = new Set<string>()
  for (const target of chain) {
    let step: FallbackStep
    try {
      step = normalizeStep(target, model)
    } catch {
      continue
    }
    if (step.providerId === '' || seen.has(step.providerId)) continue
    seen.add(step.providerId)
    steps.push({ providerId: step.providerId, modelId: step.modelId || model })
  }

  const current = provider.trim()
  if (current === '') return steps
  const index = steps.findIndex(step => step.providerId === current)
  if (index < 0) {
    return [{ providerId: current, modelId: model }, ...steps]
  }
  if (index === 0) return steps
  return [...steps.slice(index), ...steps.slice(0, index)]
}

/** True once an attempt has emitted something the user can see. */
function isContentChunk(chunk: StreamChunkLike): boolean {
  switch (chunk.type) {
    case 'text-delta':
    case 'reasoning-delta':
    case 'tool-call-delta':
    case 'block-end':
      return true
    default:
      return false
  }
}

function markAttempt(options: GenerateOptionsLike): GenerateOptionsLike {
  const next = { ...options }
  Object.defineProperty(next, ATTEMPT_MARKER, {
    value: true,
    enumerable: false,
    configurable: true,
  })
  return next
}

function isMarked(options: GenerateOptionsLike): boolean {
  return (options as unknown as Record<PropertyKey, unknown>)[ATTEMPT_MARKER] === true
}

/** Append one provider switch event without ever failing the model call. */
export async function appendProviderEvent(stateDir: string, event: ProviderSwitchEvent): Promise<void> {
  if (stateDir === '') return
  try {
    await mkdir(stateDir, { recursive: true })
    await appendFile(join(stateDir, 'provider-events.jsonl'), `${JSON.stringify(event)}\n`, 'utf8')
  } catch (err) {
    process.stderr.write(`niuniu-dsh-bridge: write provider-events.jsonl failed: ${String(err)}\n`)
  }
}

/**
 * Register the fallback waterfall. Returns a disposer (Cordis' `ctx.on` return
 * value) so HMR / unload removes the listener cleanly.
 */
export function apply(ctx: CordisContextLike, config: BridgeConfig = loadConfig()): unknown {
  if (config.chain.length === 0) return () => {}

  // Shared across turns so Retry-After cooldowns survive between requests.
  const cooldowns = new Map<string, number>()
  const turns = new Map<string, number>()
  // One ledger per DSH process; the Go host persists the durable totals.
  const usage = new UsageLedger(config.stateDir)

  const handler = async function* (
    options: GenerateOptionsLike,
    next: () => AsyncIterable<StreamChunkLike>,
  ): AsyncIterable<StreamChunkLike> {
    // Our own re-dispatch re-enters this waterfall; pass it straight through.
    if (isMarked(options)) {
      yield* next()
      return
    }

    const steps = buildSteps(config.chain, options.provider, options.model)
    const sessionId = options.sessionId === undefined ? undefined : String(options.sessionId)
    if (steps.length <= 1) {
      // A single-provider workspace still needs usage accounting; observe the
      // pass-through stream without changing fallback semantics.
      const turn = turnFromOptions(options, turns, sessionId)
      const step = steps[0]
      if (step === undefined) {
        yield* next()
        return
      }
      yield* runPassthrough(next, step, { cooldowns, turn, sessionId, usage }, options)
      return
    }

    const turn = turnFromOptions(options, turns, sessionId)
    yield* runTurn(ctx.llm, options, config, steps, { cooldowns, turn, sessionId, usage })
  }

  return ctx.on('llm/stream', handler)
}

interface TurnSettings {
  cooldowns: Map<string, number>
  turn: number
  sessionId?: string
  usage: UsageLedger
}

/**
 * Observe a pass-through stream for usage. Used when only one provider is
 * configured: there is nothing to fall back to, so semantics stay identical to
 * `yield* next()`, but the turn is still attributed.
 */
async function* runPassthrough(
  next: () => AsyncIterable<StreamChunkLike>,
  step: FallbackStep,
  settings: TurnSettings,
  options: GenerateOptionsLike,
): AsyncIterable<StreamChunkLike> {
  let attemptUsage: TokenUsage | undefined
  let recorded = false
  const stepModel = step.modelId === '' ? options.model : step.modelId
  try {
    for await (const chunk of next()) {
      if (chunk.type === 'usage') {
        const reported = extractUsage(chunk)
        if (reported !== undefined) {
          attemptUsage = attemptUsage === undefined ? reported : addUsage(attemptUsage, reported)
        }
      }
      yield chunk
    }
  } finally {
    if (!recorded && attemptUsage !== undefined) {
      recorded = true
      await settings.usage.record({
        sessionId: settings.sessionId,
        turn: settings.turn,
        provider: step.providerId,
        model: stepModel,
        usage: attemptUsage,
      })
    }
  }
}

async function* runTurn(
  llm: LlmRuntimeLike,
  options: GenerateOptionsLike,
  config: BridgeConfig,
  steps: FallbackStep[],
  settings: TurnSettings,
): AsyncIterable<StreamChunkLike> {
  const attempts: FallbackAttempt[] = []
  let switches = 0
  let index = 0
  let lastError: unknown

  while (index < steps.length) {
    const step = steps[index]!
    const coolingUntil = settings.cooldowns.get(step.providerId)
    if (coolingUntil !== undefined && coolingUntil > Date.now()) {
      index += 1
      continue
    }

    const nextOptions = markAttempt({
      ...options,
      provider: step.providerId,
      model: step.modelId === '' ? options.model : step.modelId,
    })
    const iterator = llm.stream(nextOptions)[Symbol.asyncIterator]()
    const buffered: StreamChunkLike[] = []
    let committed = false
    let switchFailure: { reason: FallbackReason; info: FailureInfo } | undefined
    let attemptUsage: TokenUsage | undefined
    let usageRecorded = false
    const stepModel = step.modelId === '' ? options.model : step.modelId
    const recordUsage = async (): Promise<void> => {
      if (usageRecorded || attemptUsage === undefined) return
      usageRecorded = true
      await settings.usage.record({
        sessionId: settings.sessionId,
        turn: settings.turn,
        provider: step.providerId,
        model: stepModel,
        usage: attemptUsage,
      })
    }

    try {
      while (true) {
        const result = await iterator.next()
        if (result.done === true) break
        const chunk = result.value

        if (chunk.type === 'usage') {
          const reported = extractUsage(chunk)
          if (reported !== undefined) {
            attemptUsage = attemptUsage === undefined ? reported : addUsage(attemptUsage, reported)
          }
        }

        if (chunk.type === 'finish') {
          const kind = chunk.reason?.kind
          if (kind === 'error' || kind === 'aborted') {
            const failure = chunk.reason?.failure ?? { message: `provider ${kind}` }
            const reason = classifyFailure(failure)
            if (reason !== undefined && !committed) {
              switchFailure = { reason, info: failureInfo(failure) }
              break
            }
            await recordUsage()
            for (const pending of buffered) yield pending
            yield chunk
            return
          }
          await recordUsage()
          for (const pending of buffered) yield pending
          yield chunk
          return
        }

        if (isContentChunk(chunk)) {
          // Commit to this provider: later failures must not replay the turn
          // (that would duplicate user-visible output and side effects).
          committed = true
          for (const pending of buffered) yield pending
          buffered.length = 0
          yield chunk
          continue
        }

        if (committed) {
          yield chunk
        } else {
          // block-start / usage / other metadata: hold until the attempt is
          // known-good so a switched-away attempt contributes nothing.
          buffered.push(chunk)
        }
      }
    } catch (err) {
      const reason = classifyFailure(err)
      if (reason !== undefined && !committed) {
        switchFailure = { reason, info: failureInfo(err) }
      } else {
        await recordUsage()
        throw err
      }
    } finally {
      // Release the failed attempt's provider connection before switching.
      if (switchFailure !== undefined) {
        try {
          await iterator.return?.()
        } catch {
          // The attempt already failed; cleanup errors must not mask it.
        }
      }
    }

    if (switchFailure === undefined) {
      // A provider ended its stream without a terminal chunk. Treat it as a
      // protocol failure, not a successful empty answer.
      await recordUsage()
      for (const pending of buffered) yield pending
      throw new AllProvidersUnavailableError(attempts, new Error('provider stream ended without finish'))
    }

    // The attempt consumed tokens even though it was abandoned for the next
    // provider; attribute them to the provider that actually billed them.
    await recordUsage()

    const info = switchFailure.info
    const at = new Date().toISOString()
    const cooldownMs = info.retryAfterMs ?? defaultCooldownForKey(switchFailure.reason)
    settings.cooldowns.set(step.providerId, Date.now() + cooldownMs)
    attempts.push({
      provider: step.providerId,
      model: step.modelId,
      reason: switchFailure.reason,
      message: info.message,
      at,
      ...(info.status === undefined ? {} : { status: info.status }),
      ...(info.retryAfterMs === undefined ? {} : { retryAfterMs: info.retryAfterMs }),
    })
    lastError = switchFailure

    let nextIndex = index + 1
    while (nextIndex < steps.length) {
      const until = settings.cooldowns.get(steps[nextIndex]!.providerId)
      if (until === undefined || until <= Date.now()) break
      nextIndex += 1
    }
    if (nextIndex >= steps.length) break
    if (switches >= config.maxSwitches) break

    switches += 1
    const target = steps[nextIndex]!
    const event: ProviderSwitchEvent = {
      type: 'provider_switch',
      turn: settings.turn,
      from: step.providerId,
      to: target.providerId,
      reason: switchFailure.reason,
      at,
      ...(settings.sessionId === undefined ? {} : { sessionId: settings.sessionId }),
      ...(step.modelId === '' ? {} : { fromModel: step.modelId }),
      ...(target.modelId === '' ? {} : { toModel: target.modelId }),
      ...(info.retryAfterMs === undefined ? {} : { retryAfterMs: info.retryAfterMs }),
    }
    await appendProviderEvent(config.stateDir, event)
    index = nextIndex
  }

  throw new AllProvidersUnavailableError(attempts, lastError)
}

function defaultCooldownForKey(reason: FallbackReason): number {
  switch (reason) {
    case 'RATE_LIMIT':
      return 60_000
    case 'AUTH':
      return 10 * 60_000
    case 'QUOTA':
      return 30 * 60_000
  }
}

/**
 * DSH does not put a turn number on GenerateOptions, but the request carries
 * the durable conversation. Counting user-role messages gives the same 1-based
 * prompt turn the host uses, and stays constant across the tool loop inside one
 * turn. Requests without messages fall back to a per-session counter.
 */
function turnFromOptions(
  options: GenerateOptionsLike,
  turns: Map<string, number>,
  sessionId: string | undefined,
): number {
  const messages = options.messages
  if (Array.isArray(messages)) {
    let users = 0
    for (const message of messages) {
      if (message !== null && typeof message === 'object' && (message as { role?: unknown }).role === 'user') {
        users += 1
      }
    }
    if (users > 0) return users
  }
  const key = sessionId ?? ''
  const next = (turns.get(key) ?? 0) + 1
  turns.set(key, next)
  return next
}
