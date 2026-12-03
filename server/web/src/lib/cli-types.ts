// Single source of truth for the agent engine (`cli_type`) enum.
//
// Every engine the backend accepts must be listed here exactly once. The
// `CliType` union is *derived* from the array rather than written alongside
// it, so a new engine can never be added to the type but forgotten in the
// pickers (that drift is how `goose` shipped missing from the project
// settings dropdown).
//
// This module intentionally imports nothing — `@/types/api` re-exports
// `CliType` from here, so any import in the other direction would cycle.

// Display order for every engine picker. Not alphabetical and not the
// backend's order: niuniu (our own engine) leads, then the engines most users
// reach for, with the protocol-backed ones trailing. Append new engines at the
// end.
export const CLI_TYPES = ['niuniu', 'claude', 'codex', 'qwen', 'cursor', 'goose', 'omp', 'dsh'] as const

export type CliType = (typeof CLI_TYPES)[number]

// Engines offered in the creation/settings pickers. niuniu ships with the
// server (the niuniu-agent sidecar), so it is always selectable and is the
// fallback default when no external agent CLI is installed. Picker components
// further filter this by the system-deps probe (see cli-availability).
export const SELECTABLE_CLI_TYPES: readonly CliType[] = CLI_TYPES

// Options for a picker that may be EDITING an existing value: a hidden engine
// (currently `niuniu`) stays visible as the current selection so an existing
// project/workspace can still display — and keep — its engine.
export function cliTypeOptionsFor(
  current: CliType,
  available: readonly CliType[] = SELECTABLE_CLI_TYPES,
): readonly CliType[] {
  return available.includes(current) ? available : [current, ...available]
}

export const DEFAULT_CLI_TYPE: CliType = 'claude'

// Narrows an arbitrary string (API payload, <select> value, persisted draft)
// to a known engine.
export function isCliType(value: string): value is CliType {
  return (CLI_TYPES as readonly string[]).includes(value)
}

// Arrow-key handling for the engine radio groups. Returns the engine to move
// to, or `null` when the key is not a navigation key so the caller can leave
// the event alone.
//
// Wraps around at both ends, matching the native radio group behaviour the
// `role="radiogroup"` markup promises. Both axes are accepted because the
// pickers wrap onto multiple rows — Up/Down there is as natural as Left/Right,
// and treating them as one linear sequence keeps every option reachable
// regardless of how many columns the current breakpoint renders.
export function cliTypeForArrowKey(
  current: CliType,
  key: string,
  options: readonly CliType[] = SELECTABLE_CLI_TYPES,
): CliType | null {
  const i = options.indexOf(current)
  if (i < 0) return null
  if (key === 'ArrowRight' || key === 'ArrowDown') {
    return options[(i + 1) % options.length]
  }
  if (key === 'ArrowLeft' || key === 'ArrowUp') {
    return options[(i - 1 + options.length) % options.length]
  }
  return null
}
