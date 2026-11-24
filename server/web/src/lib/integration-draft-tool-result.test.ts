import { describe, expect, it } from 'vitest';
import { parseIntegrationDraftResult } from './integration-draft-tool-result';

const view = { id: 7, status: 'draft', kind: 'provider', target_name: 'tapd' };

describe('parseIntegrationDraftResult', () => {
  it('extracts the draft view from a draft_integration tool result', () => {
    expect(
      parseIntegrationDraftResult('mcp__niuniu__draft_integration', JSON.stringify({ data: view })),
    ).toMatchObject({ id: 7, status: 'draft' });
    expect(parseIntegrationDraftResult('draft_integration', JSON.stringify(view))).toMatchObject({
      id: 7,
    });
  });

  it('ignores other tools and malformed results', () => {
    expect(parseIntegrationDraftResult('Bash', JSON.stringify({ data: view }))).toBeNull();
    expect(parseIntegrationDraftResult('draft_integration', 'not json')).toBeNull();
    expect(parseIntegrationDraftResult('draft_integration', undefined)).toBeNull();
  });
});
