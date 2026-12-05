import { render, screen, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, expect, it, vi } from 'vitest';
import { DataSourcesPanel } from './data-sources-panel';
import * as dsApi from '@/lib/data-sources-api';
import type { DataSource } from '@/lib/data-sources-api';

vi.mock('@/lib/data-sources-api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/data-sources-api')>();
  return {
    ...actual,
    listDataSources: vi.fn(),
    createDataSource: vi.fn(),
    updateDataSource: vi.fn(),
    removeDataSource: vi.fn(),
    verifyDataSource: vi.fn(),
    probeDataSource: vi.fn(),
    reenableDataSource: vi.fn(),
  };
});

const mocked = vi.mocked(dsApi);

function source(overrides: Partial<DataSource> = {}): DataSource {
  return {
    id: 1,
    name: 'analytics',
    kind: 'postgres',
    owner_type: 'user',
    owner_id: 1,
    config: { host: 'db.local', port: 5432 },
    scope_config: {},
    default_access_mode: 'read',
    require_confirm: 'writes_only',
    enabled: true,
    bindings: [],
    ...overrides,
  };
}

function wrap(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => vi.clearAllMocks());

it('filters data sources by name, type, or host', async () => {
  mocked.listDataSources.mockResolvedValue([
    source(),
    source({
      id: 2,
      name: 'events',
      kind: 'elasticsearch',
      config: { host: 'es.local' },
    }),
  ]);
  wrap(<DataSourcesPanel />);

  expect(await screen.findByText('analytics')).toBeInTheDocument();
  const input = screen.getByPlaceholderText('按名称、类型或主机过滤…');

  fireEvent.change(input, { target: { value: 'analytics' } });
  expect(screen.getByText('analytics')).toBeInTheDocument();
  expect(screen.queryByText('events')).not.toBeInTheDocument();

  fireEvent.change(input, { target: { value: 'postgres' } });
  expect(screen.getByText('analytics')).toBeInTheDocument();
  expect(screen.queryByText('events')).not.toBeInTheDocument();

  fireEvent.change(input, { target: { value: 'es.local' } });
  expect(screen.getByText('events')).toBeInTheDocument();
  expect(screen.queryByText('analytics')).not.toBeInTheDocument();

  fireEvent.change(input, { target: { value: 'missing' } });
  expect(screen.getByText('没有匹配的数据源')).toBeInTheDocument();
});
