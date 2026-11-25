// Parse the result of the agent's `propose_connection` MCP tool into the card
// payload it returned. Only that tool's JSON is accepted; other tools render as
// they did before.

import type { ConnectionStartResult } from '@/types/connection';

export function parseConnectionResult(
  toolName: string,
  result?: string,
): ConnectionStartResult | null {
  if (!result || !/(^|__)propose_connection$/.test(toolName)) return null;
  try {
    const parsed = JSON.parse(result) as
      | { data?: ConnectionStartResult }
      | ConnectionStartResult;
    const view =
      parsed && typeof parsed === 'object' && 'data' in parsed && parsed.data
        ? parsed.data
        : (parsed as ConnectionStartResult);
    if (
      view &&
      typeof view.provider === 'string' &&
      typeof view.credential_alias === 'string' &&
      Array.isArray(view.credential_fields)
    ) {
      return view;
    }
  } catch {
    /* not the connection JSON */
  }
  return null;
}
