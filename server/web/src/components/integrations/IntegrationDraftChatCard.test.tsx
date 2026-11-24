import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { it, expect, vi, beforeEach } from 'vitest';
import { IntegrationDraftChatCard } from './IntegrationDraftChatCard';
import * as draftApi from '@/lib/integration-draft-api';
import i18n from '@/i18n';
import type { IntegrationDraftView } from '@/types/integration-draft';

vi.mock('@/lib/integration-draft-api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/integration-draft-api')>();
  return {
    ...actual,
    integrationDraftApi: {
      list: vi.fn(),
      get: vi.fn(),
      confirm: vi.fn(),
      publish: vi.fn(),
      remove: vi.fn(),
      versions: vi.fn(),
      rollback: vi.fn(),
    },
  };
});

const mocked = vi.mocked(draftApi.integrationDraftApi);
const t = (key: string) => i18n.t(key, { ns: 'integrationConfirm' });

function draft(overrides: Partial<IntegrationDraftView> = {}): IntegrationDraftView {
  return {
    id: 7,
    kind: 'provider',
    owner_type: 'org',
    owner_id: 4,
    target_name: 'tapd',
    target_id: 0,
    status: 'draft',
    agent_authored: true,
    issues: [],
    created_at: '2026-11-24T00:00:00Z',
    card: {
      kind: 'provider',
      title: 'tapd',
      origin: { kind: 'model' },
      operations: [
        { name: 'listStories', method: 'GET', path: '/open_api/v1/stories', read_only: true, high_risk: false },
      ],
      verify_probe: {
        name: 'listStories',
        method: 'GET',
        path: '/open_api/v1/stories',
        read_only: true,
        high_risk: false,
      },
      scopes: [],
      diff: [],
      risks: [],
    },
    ...overrides,
  };
}

beforeEach(() => vi.clearAllMocks());

it('confirms and publishes from the chat with the draft owner + workspace', async () => {
  mocked.get.mockResolvedValue(draft({ status: 'published', published_at: '2026-11-24T00:01:00Z' }));
  mocked.confirm.mockResolvedValue(draft({ status: 'confirmed' }));
  mocked.publish.mockResolvedValue({
    published: true,
    rolled_back: false,
    enabled: true,
    binding: { project_id: 10, source_key: 'tapd' },
  });

  render(<IntegrationDraftChatCard draft={draft()} workspaceId="146" />);

  fireEvent.click(screen.getByText(t('draft.confirmImpact')));
  await waitFor(() => expect(mocked.confirm).toHaveBeenCalledTimes(1));
  const confirmArgs = mocked.confirm.mock.calls[0];
  expect(confirmArgs[1].decision).toBe('approve');
  // The org-owned draft must be acted on under its own owner scope, not the
  // caller's personal one (the settings panel's default).
  expect(confirmArgs[2]).toEqual({ owner_type: 'org', owner_id: 4 });

  fireEvent.click(await screen.findByText(t('draft.publish')));
  await waitFor(() => expect(mocked.publish).toHaveBeenCalledTimes(1));
  expect(mocked.publish.mock.calls[0][1]).toMatchObject({
    owner: { owner_type: 'org', owner_id: 4 },
    workspace_id: 146,
  });

  expect(await screen.findByText(/source key: tapd/i)).toBeInTheDocument();
  expect(screen.getByText(t('draft.status.published'))).toBeInTheDocument();
});

it('surfaces a binding error without hiding the successful publish', async () => {
  mocked.get.mockResolvedValue(draft({ status: 'published', published_at: '2026-11-24T00:01:00Z' }));
  mocked.publish.mockResolvedValue({
    published: true,
    rolled_back: false,
    enabled: true,
    binding: { error: 'no credential configured for tapd yet' },
  });

  render(<IntegrationDraftChatCard draft={draft({ status: 'confirmed' })} workspaceId="146" />);

  fireEvent.click(screen.getByText(t('draft.publish')));
  expect(
    await screen.findByText(/no credential configured for tapd yet/),
  ).toBeInTheDocument();
});
