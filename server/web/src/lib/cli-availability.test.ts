import { describe, expect, it } from 'vitest'
import { availableCliTypes } from './cli-availability'
import { SELECTABLE_CLI_TYPES } from './cli-types'

const tool = (name: string, found: boolean) => ({ name, found })

describe('availableCliTypes', () => {
  it('offers every selectable engine while the probe is unavailable', () => {
    expect(availableCliTypes(undefined)).toEqual(SELECTABLE_CLI_TYPES)
    expect(availableCliTypes([])).toEqual(SELECTABLE_CLI_TYPES)
  })

  it('hides engines the probe reports as missing', () => {
    const got = availableCliTypes([
      tool('claude', true),
      tool('codex', false),
      tool('qwen', false),
      tool('omp', false),
      tool('goose', false),
      tool('cursor-agent', false),
      tool('dsh', false),
    ])
    // niuniu ships with the server: no probe row, always available.
    expect(got).toEqual(['niuniu', 'claude'])
  })

  it('maps cursor to its cursor-agent probe row', () => {
    const got = availableCliTypes([
      tool('claude', true),
      tool('codex', false),
      tool('cursor-agent', true),
    ])
    expect(got).toContain('cursor')
    expect(got).not.toContain('codex')
    expect(got).toContain('niuniu')
  })

  it('keeps engines whose probe row is absent (older backend / partial probe)', () => {
    const got = availableCliTypes([tool('claude', false)])
    expect(got).not.toContain('claude')
    expect(got).toContain('codex')
    expect(got).toContain('qwen')
  })
})
