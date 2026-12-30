import { describe, it, expect, vi, beforeEach } from 'vitest';
import type { Bot } from '@/types/bot';

const apiMock = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  patch: vi.fn(),
  delete: vi.fn(),
  fetch: vi.fn(),
}));

vi.mock('@/lib/api', () => ({
  api: {
    get: apiMock.get,
    post: apiMock.post,
    patch: apiMock.patch,
    delete: apiMock.delete,
  },
  apiFetch: apiMock.fetch,
  ApiError: class ApiError extends Error {
    status: number;
    constructor(status: number, message: string) {
      super(message);
      this.status = status;
    }
  },
}));

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: 5,
    owner_type: 'org',
    owner_id: 10,
    name: 'Team Bot',
    description: '',
    avatar: '',
    default_project_id: null,
    main_session_id: 100,
    status: 'active',
    settings: {},
    created_at: '',
    updated_at: '',
    ...overrides,
  };
}

async function importApi() {
  return import('./bot-api');
}

describe('bot-api owner scoping', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists every accessible owner with scope=all', async () => {
    const { botApi, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    apiMock.get.mockResolvedValue([makeBot()]);

    const bots = await botApi.list(undefined, { scope: 'all' });

    expect(apiMock.get).toHaveBeenCalledWith('/bots', { params: { scope: 'all' } });
    expect(bots).toHaveLength(1);
  });

  it('forwards an explicit owner filter and remembers returned owners', async () => {
    const { botApi, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    apiMock.get.mockResolvedValueOnce([makeBot({ id: 5, owner_type: 'org', owner_id: 10 })]);

    await botApi.list('org:10');
    expect(apiMock.get).toHaveBeenNthCalledWith(1, '/bots', { params: { owner: 'org:10' } });

    vi.clearAllMocks();
    apiMock.get.mockResolvedValueOnce({ id: 7, owner_type: 'user', owner_id: 2 });
    await botApi.get(7);
    expect(apiMock.get).toHaveBeenCalledWith('/bots/7', { params: undefined });

    vi.clearAllMocks();
    apiMock.get.mockResolvedValueOnce([]);
    await botApi.listTasks(7);
    expect(apiMock.get).toHaveBeenCalledWith('/bots/7/sessions', {
      params: { owner: 'user:2' },
    });
  });

  it('remembers bot owners returned by list/get and injects owner on subresource calls', async () => {
    const { botApi, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    apiMock.get.mockResolvedValueOnce([makeBot({ id: 5, owner_type: 'org', owner_id: 10 })]);

    await botApi.list(undefined, { scope: 'all' });
    vi.clearAllMocks();

    apiMock.get.mockResolvedValueOnce([]);
    await botApi.listTasks(5);
    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/sessions', {
      params: { owner: 'org:10' },
    });

    vi.clearAllMocks();
    apiMock.get.mockResolvedValueOnce([]);
    await botApi.listTasks(5, true);
    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/sessions', {
      params: { include_archived: 1, owner: 'org:10' },
    });

    vi.clearAllMocks();
    apiMock.fetch.mockResolvedValueOnce({});
    await botApi.createTask(5, { task_type: 'terminal', title: 't' });
    expect(apiMock.fetch).toHaveBeenCalledWith(
      '/bots/5/sessions',
      expect.objectContaining({ method: 'POST', params: { owner: 'org:10' } }),
    );

    vi.clearAllMocks();
    apiMock.fetch.mockResolvedValueOnce([]);
    await botApi.listRuns(5, 9);
    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/runs', {
      params: { session_id: 9, owner: 'org:10' },
    });
  });

  it('prefers an explicit owner argument over the cached owner', async () => {
    const { botApi, rememberBotOwner, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    rememberBotOwner(makeBot({ id: 5, owner_type: 'org', owner_id: 10 }));
    apiMock.get.mockResolvedValueOnce([]);

    await botApi.listTasks(5, false, 'org:99');

    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/sessions', {
      params: { owner: 'org:99' },
    });
  });

  it('requests the bot task plan with an optional focus task and owner scope', async () => {
    const { botApi, rememberBotOwner, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    rememberBotOwner(makeBot({ id: 5, owner_type: 'org', owner_id: 10 }));
    apiMock.get.mockResolvedValueOnce({ bot_id: 5, tasks: [] });

    await botApi.getTaskPlan(5, 9);

    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/plan', {
      params: { session_id: 9, owner: 'org:10' },
    });

    vi.clearAllMocks();
    apiMock.get.mockResolvedValueOnce({ bot_id: 5, tasks: [] });
    await botApi.getTaskPlan(5, undefined, 'org:99');

    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/plan', {
      params: { owner: 'org:99' },
    });
  });

  it('sends the selected owner on create (body owner or owner argument)', async () => {
    const { botApi, clearBotOwnerCache } = await importApi();
    clearBotOwnerCache();
    apiMock.post.mockImplementation((_path: string, body: unknown) => ({
      id: 12,
      owner_type: (body as { owner?: { type: string } }).owner?.type ?? 'user',
      owner_id: (body as { owner?: { id: number } }).owner?.id ?? 0,
      name: 'new',
    }));

    const created = await botApi.create({
      name: 'new',
      owner: { type: 'org', id: 10 },
    });
    expect(apiMock.post).toHaveBeenCalledWith('/bots', {
      name: 'new',
      owner: { type: 'org', id: 10 },
    });
    expect(created.owner_type).toBe('org');

    vi.clearAllMocks();
    apiMock.post.mockResolvedValueOnce(makeBot({ id: 13 }));
    await botApi.create({ name: 'new2' }, { type: 'org', id: 10 });
    expect(apiMock.post).toHaveBeenCalledWith('/bots', {
      name: 'new2',
      owner: { type: 'org', id: 10 },
    });
  });

  it('injects owner on update, delete, memory and binding calls', async () => {
    const { botApi, botBindingApi, botMemoryApi, rememberBotOwner, clearBotOwnerCache } =
      await importApi();
    clearBotOwnerCache();
    rememberBotOwner(makeBot({ id: 5, owner_type: 'org', owner_id: 10 }));

    apiMock.patch.mockResolvedValueOnce(makeBot());
    await botApi.update(5, { name: 'x' });
    expect(apiMock.patch).toHaveBeenCalledWith('/bots/5?owner=org%3A10', { name: 'x' });

    apiMock.delete.mockResolvedValueOnce(undefined);
    await botMemoryApi.remove(5, 3, true);
    expect(apiMock.delete).toHaveBeenCalledWith('/bots/5/memories/3?confirm=1&owner=org%3A10');

    apiMock.get.mockResolvedValueOnce([]);
    await botMemoryApi.list(5, { scope: 'bot' });
    expect(apiMock.get).toHaveBeenCalledWith('/bots/5/memories', {
      params: { scope: 'bot', owner: 'org:10' },
    });

    apiMock.fetch.mockResolvedValueOnce({ items: [] });
    await botBindingApi.list(5);
    expect(apiMock.fetch).toHaveBeenCalledWith(
      '/bots/5/im/bindings',
      expect.objectContaining({ method: 'GET', params: { owner: 'org:10' } }),
    );
  });

  it('posts bot group delivery retry with optional target and owner', async () => {
    const { botGroupApi } = await importApi();
    apiMock.post.mockResolvedValueOnce({
      message_id: 12,
      group_id: 3,
      deliveries: [],
      retried: [],
    });
    await botGroupApi.retryDelivery(3, 12, 7, 'org:10');
    expect(apiMock.post).toHaveBeenCalledWith(
      '/bot-groups/3/messages/12/retry?owner=org%3A10',
      { target_bot_id: 7 },
    );

    apiMock.post.mockResolvedValueOnce({
      message_id: 12,
      group_id: 3,
      deliveries: [],
      retried: [],
    });
    await botGroupApi.retryDelivery(3, 12);
    expect(apiMock.post).toHaveBeenLastCalledWith('/bot-groups/3/messages/12/retry', {});
  });
});
