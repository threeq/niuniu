import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { it, expect, vi, beforeEach } from 'vitest';
import { ConnectionChatCard } from './ConnectionChatCard';
import * as connectionsApiModule from '@/lib/connections-api';
import i18n from '@/i18n';
import type { ConnectionStartResult } from '@/types/connection';

vi.mock('@/lib/connections-api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/connections-api')>();
  return {
    ...actual,
    connectionsApi: {
      catalog: vi.fn(),
      list: vi.fn(),
      start: vi.fn(),
      state: vi.fn(),
      approve: vi.fn(),
      rotate: vi.fn(),
      bind: vi.fn(),
      unbind: vi.fn(),
      delete: vi.fn(),
    },
  };
});

const mocked = vi.mocked(connectionsApiModule.connectionsApi);
const t = (key: string, opts?: Record<string, unknown>) =>
  i18n.t(key, { ns: 'integrationConfirm', ...opts });

function card(overrides: Partial<ConnectionStartResult> = {}): ConnectionStartResult {
  return {
    service: 'tapd',
    service_label: 'TAPD',
    provider: 'tapd_personal',
    auth_mode: 'bearer',
    credential_alias: 'tapd-ab12cd',
    credential_fields: ['token'],
    credential_url: '/credential/raw-token',
    expires_in_seconds: 900,
    draft_id: 12,
    owner_type: 'user',
    owner_id: 2,
    project_id: 10,
    operations: [{ name: 'testAuth', method: 'GET', path: '/quickstart/testauth' }],
    ...overrides,
  };
}

beforeEach(() => vi.clearAllMocks());

it('unlocks approve only after the token arrives, then connects', async () => {
  mocked.state.mockResolvedValue({
    credential_present: true,
    provider_enabled: false,
    bound: false,
    connected: false,
  });
  mocked.approve.mockResolvedValue({
    connected: true,
    provider: 'tapd_personal',
    source_key: 'tapd-ab12cd',
    project_id: 10,
  });
  const onConnected = vi.fn();

  render(<ConnectionChatCard card={card()} onConnected={onConnected} />);

  // The token link is offered immediately.
  expect(screen.getByText(t('connectionChat.fillToken'))).toBeInTheDocument();

  await waitFor(() =>
    expect(screen.getByText(t('connectionChat.approve'))).not.toBeDisabled(),
  );
  fireEvent.click(screen.getByText(t('connectionChat.approve')));

  await waitFor(() => expect(mocked.approve).toHaveBeenCalledTimes(1));
  expect(mocked.approve.mock.calls[0][0]).toMatchObject({
    provider: 'tapd_personal',
    alias: 'tapd-ab12cd',
    draft_id: 12,
    project_id: 10,
    source_key: 'tapd-ab12cd',
  });
  expect(
    await screen.findByText(t('connectionChat.connected', { service: 'TAPD' })),
  ).toBeInTheDocument();
  expect(onConnected).toHaveBeenCalled();
});

it('keeps approve disabled until the credential is submitted', async () => {
  mocked.state.mockResolvedValue({
    credential_present: false,
    provider_enabled: false,
    bound: false,
    connected: false,
  });

  render(<ConnectionChatCard card={card()} />);
  await waitFor(() => expect(mocked.state).toHaveBeenCalled());
  expect(screen.getByText(t('connectionChat.approve'))).toBeDisabled();
});

it('renders the admin-required state without a link or approve button', () => {
  render(
    <ConnectionChatCard
      card={card({ needs_admin: true, credential_url: '', draft_id: undefined, owner_type: 'org' })}
    />,
  );
  expect(screen.getByText(t('connectionChat.adminRequired'))).toBeInTheDocument();
  expect(screen.queryByText(t('connectionChat.approve'))).not.toBeInTheDocument();
  expect(mocked.state).not.toHaveBeenCalled();
});
