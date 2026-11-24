// Parse the result of the agent's `draft_integration` MCP tool into the
// persisted draft view it returned. Only that tool's JSON is accepted;
// everything else yields null so tool cards render exactly as before.

import type { IntegrationDraftView } from '@/types/integration-draft';

export function parseIntegrationDraftResult(
  toolName: string,
  result?: string,
): IntegrationDraftView | null {
  if (!result || !/(^|__)draft_integration$/.test(toolName)) return null;
  try {
    const parsed = JSON.parse(result) as
      | { data?: IntegrationDraftView }
      | IntegrationDraftView;
    const view =
      parsed && typeof parsed === 'object' && 'data' in parsed && parsed.data
        ? parsed.data
        : (parsed as IntegrationDraftView);
    if (view && typeof view.id === 'number' && typeof view.status === 'string') {
      return view;
    }
  } catch {
    /* not the draft JSON */
  }
  return null;
}
