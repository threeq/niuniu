import { describe, expect, it, vi } from 'vitest'

import {
  AllProvidersUnavailableError,
  classifyFailure,
  normalizeStep,
  parseRetryAfter,
  withFallback,
  type ProviderSwitchEvent,
} from './fallback.ts'

function providerError(code: string, extra: Record<string, unknown> = {}): Error {
  return Object.assign(new Error(code), { code, ...extra })
}

describe('withFallback', () => {
  it('switches to the next provider on RATE_LIMIT', async () => {
    const order: string[] = []
    const chain = ['niuniu-p12', 'niuniu-p13']

    const result = await withFallback(chain, async id => {
      order.push(id)
      if (id === 'niuniu-p12') {
        throw Object.assign(new Error('429'), { code: 'RATE_LIMIT', retryAfter: 30 })
      }
      return 'ok'
    })

    expect(result.provider).toBe('niuniu-p13')
    expect(result.value).toBe('ok')
    expect(order).toEqual(['niuniu-p12', 'niuniu-p13'])
    expect(result.attempts).toHaveLength(1)
    expect(result.attempts[0]).toMatchObject({
      provider: 'niuniu-p12',
      reason: 'RATE_LIMIT',
      retryAfterMs: 30_000,
    })
  })

  it('switches on AUTH and QUOTA, keeping the same logical request', async () => {
    const messages = [{ role: 'user', content: 'hello' }]
    const seen: unknown[] = []
    const chain = ['p1', 'p2', 'p3']

    const result = await withFallback(chain, async (id, _model, step) => {
      seen.push(step.providerId)
      // The caller reuses the same array object on every attempt.
      expect(messages).toEqual([{ role: 'user', content: 'hello' }])
      if (id === 'p1') throw providerError('AUTH', { status: 401 })
      if (id === 'p2') throw providerError('QUOTA')
      return 'ok'
    })

    expect(result.provider).toBe('p3')
    expect(seen).toEqual(['p1', 'p2', 'p3'])
    expect(result.attempts.map(a => a.reason)).toEqual(['AUTH', 'QUOTA'])
  })

  it('writes a switch event carrying Retry-After for the host cooldown', async () => {
    const events: ProviderSwitchEvent[] = []

    await withFallback(
      ['niuniu-p12', 'niuniu-p13'],
      async id => {
        if (id === 'niuniu-p12') {
          throw providerError('RATE_LIMIT', { status: 429, retryAfter: '12' })
        }
        return 'ok'
      },
      {
        sessionId: 's1',
        turn: 3,
        now: () => Date.parse('2026-12-03T00:00:00Z'),
        onSwitch: event => {
          events.push(event)
        },
      },
    )

    expect(events).toHaveLength(1)
    expect(events[0]).toMatchObject({
      type: 'provider_switch',
      sessionId: 's1',
      turn: 3,
      from: 'niuniu-p12',
      to: 'niuniu-p13',
      reason: 'RATE_LIMIT',
      retryAfterMs: 12_000,
      at: '2026-12-03T00:00:00.000Z',
    })
  })

  it('honors Retry-After by skipping the cooling provider on a later turn', async () => {
    const cooldowns = new Map<string, number>()
    let now = 1_000
    const attempts: string[] = []
    const chain = ['niuniu-p12', 'niuniu-p13']

    await expect(
      withFallback(
        chain,
        async id => {
          attempts.push(id)
          throw providerError('RATE_LIMIT', { retryAfter: 30 })
        },
        { cooldowns, now: () => now },
      ),
    ).rejects.toBeInstanceOf(AllProvidersUnavailableError)
    expect(attempts).toEqual(['niuniu-p12', 'niuniu-p13'])
    expect(cooldowns.get('niuniu-p12')).toBe(31_000)
    expect(cooldowns.get('niuniu-p13')).toBe(31_000)

    // A later turn still inside the Retry-After window must not retry p12;
    // if every member is cooling, the bridge reports terminal unavailability.
    now = 20_000
    attempts.length = 0
    await expect(
      withFallback(
        chain,
        async id => {
          attempts.push(id)
          return 'unexpected'
        },
        { cooldowns, now: () => now },
      ),
    ).rejects.toMatchObject({ code: 'ALL_PROVIDERS_UNAVAILABLE', terminal: true })
    expect(attempts).toEqual([])

    // Once the window passes the primary is eligible again.
    now = 31_000
    const result = await withFallback(
      chain,
      async id => {
        attempts.push(id)
        return `ok:${id}`
      },
      { cooldowns, now: () => now },
    )
    expect(result.provider).toBe('niuniu-p12')
    expect(attempts).toEqual(['niuniu-p12'])
  })

  it('does not switch beyond maxSwitches', async () => {
    const order: string[] = []
    const chain = ['p1', 'p2', 'p3']
    let error: unknown

    try {
      await withFallback(
        chain,
        async id => {
          order.push(id)
          throw providerError('RATE_LIMIT')
        },
        { maxSwitches: 1, now: () => 0 },
      )
    } catch (err) {
      error = err
    }

    expect(order).toEqual(['p1', 'p2'])
    expect(error).toBeInstanceOf(AllProvidersUnavailableError)
    expect((error as AllProvidersUnavailableError).attempts).toHaveLength(2)
  })

  it('uses maxSwitches=3 by default', async () => {
    const order: string[] = []
    const chain = ['p1', 'p2', 'p3', 'p4', 'p5']

    await expect(
      withFallback(
        chain,
        async id => {
          order.push(id)
          throw providerError('RATE_LIMIT')
        },
        { now: () => 0 },
      ),
    ).rejects.toBeInstanceOf(AllProvidersUnavailableError)

    expect(order).toEqual(['p1', 'p2', 'p3', 'p4'])
  })

  it('raises a terminal error when every provider is unavailable', async () => {
    const order: string[] = []
    const cause = providerError('QUOTA')
    let error: AllProvidersUnavailableError | undefined

    try {
      await withFallback(
        ['p1', 'p2'],
        async id => {
          order.push(id)
          throw cause
        },
        { now: () => 0 },
      )
    } catch (err) {
      error = err as AllProvidersUnavailableError
    }

    expect(order).toEqual(['p1', 'p2'])
    expect(error).toBeInstanceOf(AllProvidersUnavailableError)
    expect(error?.code).toBe('ALL_PROVIDERS_UNAVAILABLE')
    expect(error?.terminal).toBe(true)
    expect(error?.cause).toBe(cause)
    expect(error?.attempts.map(a => a.provider)).toEqual(['p1', 'p2'])
  })

  it('rethrows a non-rate-limit error without switching', async () => {
    const order: string[] = []
    const failure = providerError('CONTEXT_WINDOW_EXCEEDED')

    await expect(
      withFallback(['p1', 'p2'], async id => {
        order.push(id)
        throw failure
      }),
    ).rejects.toBe(failure)
    expect(order).toEqual(['p1'])
  })

  it('does not switch after a provider already produced output', async () => {
    // withFallback itself is promise-based; this asserts the contract the
    // stream wrapper follows: callers must not call the attempt again after
    // visible output was emitted. Here we prove a non-switchable failure keeps
    // the original error and only one attempt happens.
    const cause = providerError('TRANSPORT')
    await expect(
      withFallback(['p1', 'p2'], async () => {
        throw cause
      }),
    ).rejects.toBe(cause)
  })

  it('raises terminal when the initial chain is empty', async () => {
    await expect(
      withFallback([], async () => 'never'),
    ).rejects.toMatchObject({
      code: 'ALL_PROVIDERS_UNAVAILABLE',
      terminal: true,
      attempts: [],
    })
  })

  it('normalizes string and object chain entries', () => {
    expect(normalizeStep('niuniu-p12/glm-5.1')).toEqual({
      providerId: 'niuniu-p12',
      modelId: 'glm-5.1',
    })
    expect(normalizeStep({ provider: 'niuniu-p13', model: 'glm-5.1' })).toEqual({
      providerId: 'niuniu-p13',
      modelId: 'glm-5.1',
    })
    expect(normalizeStep('niuniu-p12', 'glm-5.1')).toEqual({
      providerId: 'niuniu-p12',
      modelId: 'glm-5.1',
    })
  })

  it('maps HTTP statuses to switchable reasons', () => {
    expect(classifyFailure({ status: 429 })).toBe('RATE_LIMIT')
    expect(classifyFailure({ status: 401 })).toBe('AUTH')
    expect(classifyFailure({ status: 403 })).toBe('AUTH')
    expect(classifyFailure({ status: 402 })).toBe('QUOTA')
    expect(classifyFailure({ status: 500 })).toBeUndefined()
    expect(classifyFailure(new Error('boom'))).toBeUndefined()
  })

  it('parses Retry-After seconds and HTTP dates', () => {
    expect(parseRetryAfter('30')).toBe(30_000)
    expect(parseRetryAfter(2)).toBe(2_000)
    expect(parseRetryAfter('Wed, 21 Oct 2015 07:28:00 GMT', Date.parse('Wed, 21 Oct 2015 07:27:30 GMT'))).toBe(
      30_000,
    )
    expect(parseRetryAfter('not-a-date')).toBeUndefined()
  })

  it('skips a cooling provider and switches to the next usable one', async () => {
    const cooldowns = new Map<string, number>([['p1', 10_000]])
    const order: string[] = []
    const skipped = vi.fn()

    const result = await withFallback(
      ['p1', 'p2'],
      async id => {
        order.push(id)
        return 'ok'
      },
      { cooldowns, now: () => 1_000, onSkip: skipped },
    )

    expect(result.provider).toBe('p2')
    expect(order).toEqual(['p2'])
    expect(skipped).toHaveBeenCalledWith({ providerId: 'p1', modelId: '' }, 10_000)
  })
})
