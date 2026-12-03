/**
 * Token usage bridge for niuniu-dsh-bridge.
 *
 * ACP's `usage_update` only reports context pressure (`used` / `size`), not
 * billable tokens (design §10.1). The DSH LLM layer does emit a `usage` chunk
 * per model call, so the bridge reads that projection and appends one event per
 * turn/provider/model to `<NIUNIU_DSH_STATE>/usage.jsonl`.
 *
 * The event carries the CUMULATIVE totals for that turn/provider/model. The Go
 * host persists the last totals it applied and attributes only the delta, so a
 * re-read of the file (or a second model call inside one turn) never
 * double-counts (design §6.3 / §10.2).
 */

import { appendFile, mkdir } from 'node:fs/promises'
import { join } from 'node:path'

/** One model call's token usage, normalized to niuniu's column names. */
export interface TokenUsage {
  inputTokens: number
  outputTokens: number
  cacheReadTokens: number
  cacheWriteTokens: number
}

/** A line of `<NIUNIU_DSH_STATE>/usage.jsonl`. */
export interface UsageEvent extends TokenUsage {
  type: 'usage'
  sessionId?: string
  turn: number
  provider: string
  model: string
  at: string
}

export const EMPTY_USAGE: TokenUsage = Object.freeze({
  inputTokens: 0,
  outputTokens: 0,
  cacheReadTokens: 0,
  cacheWriteTokens: 0,
})

/** True when at least one token counter is positive. */
export function hasUsage(usage: TokenUsage): boolean {
  return (
    usage.inputTokens > 0 ||
    usage.outputTokens > 0 ||
    usage.cacheReadTokens > 0 ||
    usage.cacheWriteTokens > 0
  )
}

/** Sum two usage records. */
export function addUsage(a: TokenUsage, b: TokenUsage): TokenUsage {
  return {
    inputTokens: a.inputTokens + b.inputTokens,
    outputTokens: a.outputTokens + b.outputTokens,
    cacheReadTokens: a.cacheReadTokens + b.cacheReadTokens,
    cacheWriteTokens: a.cacheWriteTokens + b.cacheWriteTokens,
  }
}

/**
 * Extract token usage from a DSH stream chunk.
 *
 * DSH emits `{ type: 'usage', usage: { inputTokens, outputTokens, ... } }`.
 * Provider adapters differ slightly in field naming, so accept the common
 * camelCase / snake_case aliases and the flat or nested `tokenUsage` shapes.
 * Returns `undefined` when the chunk carries no recognizable token counters.
 */
export function extractUsage(value: unknown): TokenUsage | undefined {
  if (value === null || typeof value !== 'object') return undefined
  const chunk = value as Record<string, unknown>
  const nested = [
    chunk.usage,
    chunk.tokenUsage,
    chunk.token_usage,
    (chunk.usage as Record<string, unknown> | undefined)?.tokenUsage,
    (chunk.tokenUsage as Record<string, unknown> | undefined)?.usage,
  ]
  for (const candidate of [chunk, ...nested]) {
    if (candidate === null || typeof candidate !== 'object') continue
    const obj = candidate as Record<string, unknown>
    const input = pickNumber(obj, 'inputTokens', 'input_tokens', 'promptTokens', 'prompt_tokens', 'input')
    const output = pickNumber(obj, 'outputTokens', 'output_tokens', 'completionTokens', 'completion_tokens', 'output')
    const cacheRead = pickNumber(
      obj,
      'cacheReadTokens',
      'cache_read_tokens',
      'cacheReadInputTokens',
      'cache_read_input_tokens',
      'cachedTokens',
      'cached_tokens',
      'cacheRead',
    )
    const cacheWrite = pickNumber(
      obj,
      'cacheWriteTokens',
      'cache_write_tokens',
      'cacheCreationTokens',
      'cache_creation_tokens',
      'cacheCreationInputTokens',
      'cache_creation_input_tokens',
      'cacheWrite',
    )
    if (input === undefined && output === undefined && cacheRead === undefined && cacheWrite === undefined) {
      continue
    }
    return {
      inputTokens: Math.max(0, Math.trunc(input ?? 0)),
      outputTokens: Math.max(0, Math.trunc(output ?? 0)),
      cacheReadTokens: Math.max(0, Math.trunc(cacheRead ?? 0)),
      cacheWriteTokens: Math.max(0, Math.trunc(cacheWrite ?? 0)),
    }
  }
  return undefined
}

/** Append one usage event without ever failing the model call. */
export async function appendUsageEvent(stateDir: string, event: UsageEvent): Promise<void> {
  if (stateDir === '') return
  try {
    await mkdir(stateDir, { recursive: true })
    await appendFile(join(stateDir, 'usage.jsonl'), `${JSON.stringify(event)}\n`, 'utf8')
  } catch (err) {
    process.stderr.write(`niuniu-dsh-bridge: write usage.jsonl failed: ${String(err)}\n`)
  }
}

/** Stable ledger key: one cumulative series per turn/provider/model. */
export function usageKey(sessionId: string | undefined, turn: number, provider: string, model: string): string {
  return [sessionId ?? '', String(turn), provider, model].join('|')
}

export interface UsageRecordInput {
  sessionId?: string
  turn: number
  provider: string
  model: string
  usage: TokenUsage
}

/**
 * Accumulates per-turn usage and writes cumulative events.
 *
 * A DSH turn can make several model calls (the tool loop). Each call reports
 * its own delta, so the ledger sums them and re-emits the running total; the
 * Go host subtracts the last total it saw. State is intentionally in-memory:
 * the host's copy is the durable one, and a bridge restart starts a fresh
 * series that the host applies as a fresh delta.
 */
export class UsageLedger {
  private readonly totals = new Map<string, TokenUsage>()
  private readonly now: () => number

  constructor(
    private readonly stateDir: string,
    now: () => number = Date.now,
  ) {
    this.now = now
  }

  /** Record one model call. Returns the written event, or undefined when empty. */
  async record(input: UsageRecordInput): Promise<UsageEvent | undefined> {
    if (!hasUsage(input.usage)) return undefined
    const key = usageKey(input.sessionId, input.turn, input.provider, input.model)
    const total = addUsage(this.totals.get(key) ?? EMPTY_USAGE, input.usage)
    this.totals.set(key, total)
    this.prune()

    const event: UsageEvent = {
      type: 'usage',
      turn: input.turn,
      provider: input.provider,
      model: input.model,
      inputTokens: total.inputTokens,
      outputTokens: total.outputTokens,
      cacheReadTokens: total.cacheReadTokens,
      cacheWriteTokens: total.cacheWriteTokens,
      at: new Date(this.now()).toISOString(),
      ...(input.sessionId === undefined ? {} : { sessionId: input.sessionId }),
    }
    await appendUsageEvent(this.stateDir, event)
    return event
  }

  /** Bound memory in a long-lived DSH process; old turns are never re-read. */
  private prune(): void {
    const maxEntries = 512
    if (this.totals.size <= maxEntries) return
    const drop = this.totals.size - maxEntries
    let removed = 0
    for (const key of this.totals.keys()) {
      if (removed >= drop) break
      this.totals.delete(key)
      removed += 1
    }
  }
}

function pickNumber(obj: Record<string, unknown>, ...names: string[]): number | undefined {
  for (const name of names) {
    const value = obj[name]
    if (typeof value === 'number' && Number.isFinite(value)) return value
  }
  return undefined
}
