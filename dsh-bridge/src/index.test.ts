import { mkdtemp, readFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { describe, expect, it } from 'vitest'

import { apply, buildSteps, loadConfig, type BridgeConfig } from './index.ts'

type Chunk = Record<string, unknown> & { type: string }

function finishError(code: string, extra: Record<string, unknown> = {}): Chunk {
  return {
    type: 'finish',
    reason: { kind: 'error', failure: { code, message: code, ...extra } },
  }
}

function finishStop(): Chunk {
  return { type: 'finish', reason: { kind: 'stop' } }
}

function collect(iterable: AsyncIterable<Chunk>): Promise<Chunk[]> {
  return (async () => {
    const out: Chunk[] = []
    for await (const chunk of iterable) out.push(chunk)
    return out
  })()
}

function install(config: BridgeConfig, streams: Record<string, Chunk[]>) {
  const calls: string[] = []
  let handler:
    | ((options: any, next: () => AsyncIterable<Chunk>) => AsyncIterable<Chunk>)
    | undefined
  const ctx = {
    llm: {
      stream(options: { provider: string }) {
        calls.push(options.provider)
        const chunks = streams[options.provider] ?? [finishError('NO_ADAPTER')]
        return (async function* () {
          for (const chunk of chunks) yield chunk
        })()
      },
    },
    on(_event: string, listener: typeof handler) {
      handler = listener
      return () => {}
    },
  }
  apply(ctx as any, config)
  return { calls, handler: handler! }
}

describe('niuniu-dsh-bridge plugin', () => {
  it('re-dispatches the same request to the next provider and logs the switch', async () => {
    const stateDir = await mkdtemp(join(tmpdir(), 'dsh-bridge-test-'))
    const { calls, handler } = install(
      {
        chain: ['niuniu-p12', 'niuniu-p13'],
        maxSwitches: 2,
        stateDir,
      },
      {
        'niuniu-p12': [
          { type: 'usage', usage: { inputTokens: 1, outputTokens: 0 } },
          finishError('RATE_LIMIT', { status: 429, providerRetryAfterMs: 5_000 }),
        ],
        'niuniu-p13': [
          { type: 'block-start', index: 0, blockType: 'text' },
          { type: 'text-delta', index: 0, text: 'hi' },
          { type: 'usage', usage: { inputTokens: 2, outputTokens: 1 } },
          finishStop(),
        ],
      },
    )

    const options = { provider: 'niuniu-p12', model: 'glm-5.1', sessionId: 's1' }
    const chunks = await collect(handler(options, () => {
      throw new Error('next() must not be used when a chain is configured')
    }))

    expect(calls).toEqual(['niuniu-p12', 'niuniu-p13'])
    expect(chunks.map(c => c.type)).toEqual(['block-start', 'text-delta', 'usage', 'finish'])
    expect(chunks.at(-1)).toMatchObject({ reason: { kind: 'stop' } })
    // The failed attempt's usage was buffered and discarded.
    expect(chunks.find(c => c.type === 'usage')).toMatchObject({
      usage: { inputTokens: 2, outputTokens: 1 },
    })
    // The same request object shape (messages included) is reused; the bridge
    // only changes routing fields.
    expect(options).toMatchObject({ provider: 'niuniu-p12', model: 'glm-5.1' })

    const events = (await readFile(join(stateDir, 'provider-events.jsonl'), 'utf8'))
      .trim()
      .split('\n')
      .map(line => JSON.parse(line))
    expect(events).toHaveLength(1)
    expect(events[0]).toMatchObject({
      type: 'provider_switch',
      sessionId: 's1',
      turn: 1,
      from: 'niuniu-p12',
      to: 'niuniu-p13',
      reason: 'RATE_LIMIT',
      retryAfterMs: 5_000,
    })
  })

  it('passes through a non-rate-limit failure without switching', async () => {
    const stateDir = await mkdtemp(join(tmpdir(), 'dsh-bridge-test-'))
    const { calls, handler } = install(
      { chain: ['p1', 'p2'], maxSwitches: 3, stateDir },
      {
        p1: [finishError('CONTEXT_WINDOW_EXCEEDED')],
        p2: [finishStop()],
      },
    )

    const chunks = await collect(
      handler({ provider: 'p1', model: 'm' }, () => {
        throw new Error('unused')
      }),
    )

    expect(calls).toEqual(['p1'])
    expect(chunks).toEqual([finishError('CONTEXT_WINDOW_EXCEEDED')])
  })

  it('reports the prompt turn by counting user messages, not tool-loop calls', async () => {
    const stateDir = await mkdtemp(join(tmpdir(), 'dsh-bridge-test-'))
    const { handler } = install(
      { chain: ['p1', 'p2'], maxSwitches: 3, stateDir },
      {
        p1: [finishError('RATE_LIMIT')],
        p2: [finishStop()],
      },
    )

    await collect(
      handler(
        {
          provider: 'p1',
          model: 'm',
          sessionId: 's1',
          messages: [
            { role: 'system', content: [] },
            { role: 'user', content: [] },
            { role: 'assistant', content: [] },
            { role: 'user', content: [] },
          ],
        },
        () => {
          throw new Error('unused')
        },
      ),
    )

    const [event] = (await readFile(join(stateDir, 'provider-events.jsonl'), 'utf8'))
      .trim()
      .split('\n')
      .map(line => JSON.parse(line))
    expect(event.turn).toBe(2)
  })

  it('does not replay a provider that already emitted visible output', async () => {
    const stateDir = await mkdtemp(join(tmpdir(), 'dsh-bridge-test-'))
    const { calls, handler } = install(
      { chain: ['p1', 'p2'], maxSwitches: 3, stateDir },
      {
        p1: [{ type: 'text-delta', index: 0, text: 'partial' }, finishError('RATE_LIMIT')],
        p2: [finishStop()],
      },
    )

    const chunks = await collect(
      handler({ provider: 'p1', model: 'm' }, () => {
        throw new Error('unused')
      }),
    )

    expect(calls).toEqual(['p1'])
    expect(chunks.map(c => c.type)).toEqual(['text-delta', 'finish'])
  })

  it('raises a terminal error when every provider fails', async () => {
    const stateDir = await mkdtemp(join(tmpdir(), 'dsh-bridge-test-'))
    const { calls, handler } = install(
      { chain: ['p1', 'p2'], maxSwitches: 3, stateDir },
      {
        p1: [finishError('AUTH')],
        p2: [finishError('QUOTA')],
      },
    )

    await expect(
      collect(
        handler({ provider: 'p1', model: 'm' }, () => {
          throw new Error('unused')
        }),
      ),
    ).rejects.toMatchObject({
      code: 'ALL_PROVIDERS_UNAVAILABLE',
      terminal: true,
    })
    expect(calls).toEqual(['p1', 'p2'])
  })
})

describe('bridge configuration', () => {
  it('reads the host chain and maxSwitches from the child environment', () => {
    const config = loadConfig({
      NIUNIU_DSH_STATE: '/state',
      NIUNIU_DSH_FALLBACK_CHAIN: '["niuniu-p12","niuniu-p13"]',
      NIUNIU_DSH_MAX_SWITCHES: '1',
    })
    expect(config).toEqual({
      chain: ['niuniu-p12', 'niuniu-p13'],
      maxSwitches: 1,
      stateDir: '/state',
    })
  })

  it('starts the turn on the provider already in use and keeps group order after it', () => {
    expect(buildSteps(['p1', 'p2', 'p3'], 'p2', 'm')).toEqual([
      { providerId: 'p2', modelId: 'm' },
      { providerId: 'p3', modelId: 'm' },
      { providerId: 'p1', modelId: 'm' },
    ])
  })
})
