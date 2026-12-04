import { mkdtemp, readFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import {
  addUsage,
  EMPTY_USAGE,
  extractUsage,
  hasUsage,
  UsageLedger,
  usageKey,
} from './usage.ts'
import { apply, type BridgeConfig } from './index.ts'

async function stateDir(): Promise<string> {
  return mkdtemp(join(tmpdir(), 'dsh-bridge-usage-'))
}

async function readUsageEvents(dir: string): Promise<Record<string, unknown>[]> {
  const raw = await readFile(join(dir, 'usage.jsonl'), 'utf8')
  return raw
    .trim()
    .split('\n')
    .filter(line => line !== '')
    .map(line => JSON.parse(line))
}

describe('extractUsage', () => {
  it('reads the DSH usage chunk shape', () => {
    expect(
      extractUsage({
        type: 'usage',
        usage: { inputTokens: 1200, outputTokens: 300, cacheReadTokens: 800, cacheWriteTokens: 0 },
      }),
    ).toEqual({ inputTokens: 1200, outputTokens: 300, cacheReadTokens: 800, cacheWriteTokens: 0 })
  })

  it('accepts a flat tokenUsage projection and snake_case aliases', () => {
    expect(
      extractUsage({
        type: 'usage',
        tokenUsage: { input_tokens: 10, output_tokens: 2, cache_read_input_tokens: 4, cache_creation_input_tokens: 1 },
      }),
    ).toEqual({ inputTokens: 10, outputTokens: 2, cacheReadTokens: 4, cacheWriteTokens: 1 })
  })

  it('ignores chunks with no token counters', () => {
    expect(extractUsage({ type: 'text-delta', text: 'hi' })).toBeUndefined()
    expect(extractUsage({ type: 'usage', usage: {} })).toBeUndefined()
    expect(extractUsage(null)).toBeUndefined()
  })

  it('treats an all-zero report as empty', () => {
    expect(hasUsage(EMPTY_USAGE)).toBe(false)
    expect(addUsage(EMPTY_USAGE, EMPTY_USAGE)).toEqual(EMPTY_USAGE)
  })
})

describe('UsageLedger', () => {
  it('writes one cumulative event per turn/provider/model', async () => {
    const dir = await stateDir()
    const ledger = new UsageLedger(dir, () => Date.parse('2026-12-03T10:00:00Z'))

    const first = await ledger.record({
      sessionId: 's1',
      turn: 3,
      provider: 'niuniu-p13',
      model: 'glm-5.1',
      usage: { inputTokens: 1000, outputTokens: 200, cacheReadTokens: 0, cacheWriteTokens: 0 },
    })
    expect(first).toMatchObject({ type: 'usage', turn: 3, provider: 'niuniu-p13', inputTokens: 1000 })

    // A second model call inside the SAME turn reports a delta; the ledger
    // re-emits the running total so the host can apply only the difference.
    const second = await ledger.record({
      sessionId: 's1',
      turn: 3,
      provider: 'niuniu-p13',
      model: 'glm-5.1',
      usage: { inputTokens: 200, outputTokens: 100, cacheReadTokens: 800, cacheWriteTokens: 0 },
    })
    expect(second).toMatchObject({
      inputTokens: 1200,
      outputTokens: 300,
      cacheReadTokens: 800,
      cacheWriteTokens: 0,
    })

    const events = await readUsageEvents(dir)
    expect(events).toHaveLength(2)
    expect(events[1]).toMatchObject({
      type: 'usage',
      sessionId: 's1',
      turn: 3,
      provider: 'niuniu-p13',
      model: 'glm-5.1',
      inputTokens: 1200,
      outputTokens: 300,
      cacheReadTokens: 800,
      at: '2026-12-03T10:00:00.000Z',
    })
  })

  it('does not write an event for an empty usage report', async () => {
    const dir = await stateDir()
    const ledger = new UsageLedger(dir)
    const event = await ledger.record({
      turn: 1,
      provider: 'niuniu-p12',
      model: 'glm-5.1',
      usage: EMPTY_USAGE,
    })
    expect(event).toBeUndefined()
    await expect(readFile(join(dir, 'usage.jsonl'), 'utf8')).rejects.toThrow()
  })

  it('keys series by session, turn, provider and model', () => {
    expect(usageKey('s1', 3, 'p12', 'm')).not.toEqual(usageKey('s1', 4, 'p12', 'm'))
    expect(usageKey('s1', 3, 'p12', 'm')).not.toEqual(usageKey('s1', 3, 'p13', 'm'))
  })
})

describe('bridge integration', () => {
  it('records usage even when only one provider is configured', async () => {
    const dir = await stateDir()
    let handler: ((options: any, next: () => AsyncIterable<any>) => AsyncIterable<any>) | undefined
    const ctx = {
      llm: { stream: () => (async function* () {})() },
      on(_event: string, listener: typeof handler) {
        handler = listener
        return () => {}
      },
    }
    const config: BridgeConfig = { chain: ['niuniu-p12'], maxSwitches: 0, stateDir: dir }
    apply(ctx as any, config)

    const upstream = (async function* () {
      yield { type: 'text-delta', index: 0, text: 'hi' }
      yield { type: 'usage', usage: { inputTokens: 10, outputTokens: 2, cacheReadTokens: 3 } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    })()
    const seen: string[] = []
    for await (const chunk of handler!({ provider: 'niuniu-p12', model: 'glm-5.1', sessionId: 's1' }, () => upstream)) {
      seen.push(chunk.type)
    }

    expect(seen).toEqual(['text-delta', 'usage', 'finish'])
    const events = await readUsageEvents(dir)
    expect(events).toHaveLength(1)
    expect(events[0]).toMatchObject({
      type: 'usage',
      sessionId: 's1',
      turn: 1,
      provider: 'niuniu-p12',
      model: 'glm-5.1',
      inputTokens: 10,
      outputTokens: 2,
      cacheReadTokens: 3,
    })
  })
})
