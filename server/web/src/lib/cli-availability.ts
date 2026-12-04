// Filter the engine pickers by what is actually installed on the machine
// running the agent CLIs (the server host). The probe comes from
// /api/system-deps, whose tool rows use different names for two engines
// (`cursor` → `cursor-agent`; niuniu ships with the server and is never
// probed). Pure so it is unit-testable without a query client.

import { SELECTABLE_CLI_TYPES, type CliType } from './cli-types'

/** Engine → system-deps probe row name (absent = no probe needed). */
export const CLI_TOOL_NAME: Partial<Record<CliType, string>> = {
  claude: 'claude',
  codex: 'codex',
  qwen: 'qwen',
  omp: 'omp',
  goose: 'goose',
  cursor: 'cursor-agent',
  dsh: 'dsh',
}

/**
 * Engines to offer given the probe rows. Only a row that is PRESENT and
 * found=false hides an engine: a missing row (older backend, failed probe) or
 * an undefined probe keeps the engine visible, so a probe problem never leaves
 * the user with an empty picker.
 */
export function availableCliTypes(
  tools?: ReadonlyArray<{ name: string; found: boolean }>,
): readonly CliType[] {
  if (!tools || tools.length === 0) return SELECTABLE_CLI_TYPES
  const found = new Map(tools.map((t) => [t.name, t.found]))
  return SELECTABLE_CLI_TYPES.filter((type) => {
    const tool = CLI_TOOL_NAME[type]
    return !tool || found.get(tool) !== false
  })
}
