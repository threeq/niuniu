import { describe, expect, it } from 'vitest';
import { parseConnectionResult } from './connection-tool-result';

const card = {
  service: 'tapd',
  service_label: 'TAPD',
  provider: 'tapd_personal',
  auth_mode: 'bearer',
  credential_alias: 'tapd-ab12cd',
  credential_fields: ['token'],
  credential_url: '/credential/abc',
  expires_in_seconds: 900,
  owner_type: 'user',
  owner_id: 2,
  project_id: 10,
  operations: [],
};

describe('parseConnectionResult', () => {
  it('extracts the card from a propose_connection tool result', () => {
    expect(
      parseConnectionResult('mcp__niuniu__propose_connection', JSON.stringify({ data: card })),
    ).toMatchObject({ provider: 'tapd_personal', credential_alias: 'tapd-ab12cd' });
    expect(parseConnectionResult('propose_connection', JSON.stringify(card))).toMatchObject({
      provider: 'tapd_personal',
    });
  });

  it('ignores other tools and malformed results', () => {
    expect(parseConnectionResult('Bash', JSON.stringify({ data: card }))).toBeNull();
    expect(parseConnectionResult('propose_connection', 'not json')).toBeNull();
    expect(parseConnectionResult('propose_connection', undefined)).toBeNull();
    expect(parseConnectionResult('propose_connection', JSON.stringify({ data: { provider: 'x' } }))).toBeNull();
  });
});
