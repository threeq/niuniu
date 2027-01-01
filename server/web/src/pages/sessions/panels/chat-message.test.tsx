import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { toast } from 'sonner';
import { ChatMessage, type TimelineEvent } from './chat-message';
import { MarkdownMessage } from '@/components/shared/markdown-message';
import { useWorkspacePanelStore } from '@/stores/workspace-panel-store';
import { server } from '@/mocks/server-node';

const copyMock = vi.fn().mockResolvedValue(true);
vi.mock('@/lib/copy-to-clipboard', () => ({
  copyTextToClipboard: (text: string) => copyMock(text),
}));

const pinQueryMock = vi.fn().mockResolvedValue({ dashboard_id: 1, panel_id: 1 });
vi.mock('@/lib/dashboards-api', () => ({
  pinQuery: (body: unknown) => pinQueryMock(body),
}));
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const baseEvent = (content: string): TimelineEvent => ({
  id: 'e1',
  messageId: 'm1',
  type: 'text',
  role: 'assistant',
  content,
});

function renderMessage(content: string) {
  render(
    withQuery(
      <ChatMessage
        event={baseEvent(content)}
        cliType="claude"
        toolResults={new Map()}
        workspaceId="42"
      />,
    ),
  );
}

describe('ChatMessage niuniu-data rendering', () => {
  it('renders a DataResultBlock table header for a niuniu-data fence', () => {
    const block = {
      title: 'Top orders',
      result: {
        columns: [{ name: 'order_id', type: 'number' }],
        rows: [[1]],
        truncated: false,
        duration_ms: 3,
        engine: 'mysql',
      },
      chart: { type: 'table' },
      source: 'analytics',
      statement: 'SELECT order_id FROM orders',
    };
    const content = 'Here are the results:\n\n```niuniu-data\n' + JSON.stringify(block) + '\n```';
    renderMessage(content);
    // Table header column name from the parsed block.
    expect(screen.getByText('order_id')).toBeInTheDocument();
    // Surrounding prose still renders.
    expect(screen.getByText(/Here are the results/)).toBeInTheDocument();
  });

  it('treats a chart fence as an alias of niuniu-data', () => {
    const block = {
      result: {
        columns: [{ name: 'region', type: 'string' }],
        rows: [['east']],
        truncated: false,
        duration_ms: 1,
        engine: 'postgres',
      },
      chart: { type: 'table' },
    };
    const content = '```chart\n' + JSON.stringify(block) + '\n```';
    renderMessage(content);
    expect(screen.getByText('region')).toBeInTheDocument();
  });

  it('wraps a bare ECharts option from an echarts fence into a chart block', () => {
    const option = {
      xAxis: { type: 'category', data: ['a'] },
      yAxis: { type: 'value' },
      series: [{ type: 'bar', data: [1] }],
    };
    const content = 'chart below:\n\n```echarts\n' + JSON.stringify(option) + '\n```';
    renderMessage(content);
    // The bare option is wrapped into a DataBlock, so the fence no longer
    // renders as a raw code block (its JSON body is not visible as text).
    expect(screen.queryByText(/"xAxis"/)).not.toBeInTheDocument();
    expect(screen.getByText(/chart below/)).toBeInTheDocument();
  });

  // Regression (workspace chat): agents emit a HYBRID shape — a data-driven
  // type ('bar') carrying a full native `option` and NO result, exactly the
  // natural reading of the run_data_query chart docs. The shape guard only
  // accepted result-carrying blocks or type==='echarts', so these blocks fell
  // back to a raw JSON code block and no chart rendered at all.
  it('renders a hybrid block (data-driven type + native option, no result)', () => {
    const block = {
      title: '上周每日缺陷 新建 vs 解决（9/8–9/14）',
      chart: {
        type: 'bar',
        x: 'day',
        y: ['新建', '解决'],
        option: {
          legend: { bottom: 0 },
          xAxis: { type: 'category', data: ['9/8一', '9/9二'] },
          yAxis: { type: 'value' },
          series: [
            { name: '新建', type: 'bar', data: [13, 21] },
            { name: '解决', type: 'bar', data: [14, 16] },
          ],
        },
      },
    };
    const content = '```niuniu-data\n' + JSON.stringify(block) + '\n```';
    renderMessage(content);
    // Parsed into a chart block: the title renders as the block heading and
    // the raw JSON body is gone.
    expect(screen.getByText(/上周每日缺陷/)).toBeInTheDocument();
    expect(screen.queryByText(/"xAxis"/)).not.toBeInTheDocument();
  });

  it('falls back to a plain code block when the fence body is invalid JSON', () => {
    const content = 'broken:\n\n```niuniu-data\n{ not valid json }\n```';
    renderMessage(content);
    // The raw body survives as code text; no table header is produced.
    expect(screen.getByText(/not valid json/)).toBeInTheDocument();
  });

  it('renders plain assistant markdown unchanged', () => {
    renderMessage('just some **text**');
    expect(screen.getByText(/just some/)).toBeInTheDocument();
  });

  it('pins a static snapshot carrying the message creation time as queried_at', () => {
    // Regression for S1: a block WITH source+statement (the common case) must
    // still record the message time as the snapshot's data time, not fall back
    // to the pin time. The frontend pin lands as a static panel regardless.
    pinQueryMock.mockClear();
    const createdAt = 1718900000000;
    const block = {
      title: 'T',
      result: {
        columns: [{ name: 'id', type: 'number' }],
        rows: [[1]],
        truncated: false,
        duration_ms: 1,
        engine: 'mysql',
      },
      chart: { type: 'table' },
      source: 'analytics',
      statement: 'SELECT id FROM t',
    };
    const content = '```niuniu-data\n' + JSON.stringify(block) + '\n```';
    render(
      withQuery(
        <ChatMessage
          event={{ ...baseEvent(content), createdAt }}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(
      screen.getByRole('button', { name: /Pin 到数据看板|Pin to dashboard/ }),
    );
    expect(pinQueryMock).toHaveBeenCalledTimes(1);
    const body = pinQueryMock.mock.calls[0][0] as {
      snapshot?: { queried_at?: string };
    };
    expect(body.snapshot?.queried_at).toBe(new Date(createdAt).toISOString());
  });

  it('copies the block markdown to the clipboard when the copy button is clicked', () => {
    copyMock.mockClear();
    renderMessage('copy me **please**');
    fireEvent.click(screen.getByRole('button', { name: '复制消息' }));
    expect(copyMock).toHaveBeenCalledWith('copy me **please**');
  });
});

describe('ChatMessage workspace file links', () => {
  const viewerState = () => useWorkspacePanelStore.getState().contentViewer['42'];
  const RESOLVE = '/api/sessions/42/resolve-file';

  beforeEach(() => {
    useWorkspacePanelStore.setState({ contentViewer: {} });
    vi.mocked(toast.error).mockClear();
  });

  /** Mock the resolver; the handler sees the raw ref the client sends. */
  function resolveWith(
    impl: (ref: string) => number | { path: string; strategy?: string; candidates?: string[] },
  ): void {
    server.use(
      http.get(RESOLVE, ({ request }) => {
        const ref = new URL(request.url).searchParams.get('ref') ?? '';
        const out = impl(ref);
        if (typeof out === 'number') {
          return new HttpResponse(null, { status: out });
        }
        return HttpResponse.json({
          path: out.path,
          strategy: out.strategy ?? 'suffix',
          candidates: out.candidates ?? [],
        });
      }),
    );
  }

  it('renders a plain-text file path as an open-file link', () => {
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('请查看 src/app.ts 的实现')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    const link = screen.getByText('src/app.ts');
    expect(link.tagName).toBe('A');
    expect(link.getAttribute('href')).toMatch(/^niu-file:/);
  });

  it('renders a CJK filename inside【新增 `…` 】as an open-file link', async () => {
    resolveWith(() => ({ path: '.worktrees/niuniu-main/docs/架构设计决策.md' }));
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('【新增 `docs/架构设计决策.md` 】')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('docs/架构设计决策.md'));
    await waitFor(() =>
      expect(viewerState()).toMatchObject({
        kind: 'file',
        path: '.worktrees/niuniu-main/docs/架构设计决策.md',
      }),
    );
  });

  it('sends the raw ref (line stripped) and opens the server-resolved path', async () => {
    const seen: string[] = [];
    resolveWith((ref) => {
      seen.push(ref);
      return { path: '.worktrees/niuniu-main/server/web/src/lib/api.ts' };
    });
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('改的是 `src/lib/api.ts` 这个文件')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('src/lib/api.ts'));
    await waitFor(() =>
      expect(viewerState()).toMatchObject({
        kind: 'file',
        path: '.worktrees/niuniu-main/server/web/src/lib/api.ts',
      }),
    );
    // The fuzzy match is the point: the ref as written would 404, the
    // server-resolved worktree path opens.
    expect(seen).toEqual(['src/lib/api.ts']);
  });

  it('keeps the :line suffix and applies it to the resolved path', async () => {
    resolveWith(() => ({ path: '.worktrees/niuniu-main/README.md', strategy: 'worktree' }));
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('见 README.md:42')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('README.md:42'));
    await waitFor(() =>
      expect(viewerState()).toMatchObject({
        kind: 'file',
        path: '.worktrees/niuniu-main/README.md',
        line: 42,
      }),
    );
  });

  it('shows an error instead of opening an unverified literal path when the resolver has no match', async () => {
    resolveWith(() => 404);
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('见 /host/.niuniu/ws/942/.worktrees/niuniu-main/README.md')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('/host/.niuniu/ws/942/.worktrees/niuniu-main/README.md'));
    await waitFor(() => expect(vi.mocked(toast.error)).toHaveBeenCalled());
    expect(vi.mocked(toast.error).mock.calls[0][0]).toContain('README.md');
    // Never open a path the server said does not exist — its preview/download
    // would 404.
    expect(viewerState()).toBeUndefined();
  });

  it('shows an error instead of opening the raw ref when the resolver request fails', async () => {
    server.use(http.get(RESOLVE, () => HttpResponse.error()));
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('完成于 C:\\Users\\u\\ws942\\src\\main.go')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('C:\\Users\\u\\ws942\\src\\main.go'));
    await waitFor(() => expect(vi.mocked(toast.error)).toHaveBeenCalled());
    expect(viewerState()).toBeUndefined();
  });

  it('offers every verified candidate and opens the chosen exact path', async () => {
    resolveWith(() => ({
      path: 'shuyun_gap_report/crm_insert_sql/all_in_one.sql',
      strategy: 'suffix',
      candidates: [
        'shuyun_gap_report/crm_insert_sql/all_in_one.sql',
        '.worktrees/alpha/crm_insert_sql/all_in_one.sql',
      ],
    }));
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('产出在 all_in_one.sql')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('all_in_one.sql'));

    // Multiple matches → chooser, not a silent pick of the first candidate.
    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).getByText('shuyun_gap_report/crm_insert_sql/all_in_one.sql'),
    ).toBeInTheDocument();
    expect(viewerState()).toBeUndefined();

    fireEvent.click(
      within(dialog).getByText('.worktrees/alpha/crm_insert_sql/all_in_one.sql'),
    );
    await waitFor(() =>
      expect(viewerState()).toMatchObject({
        kind: 'file',
        path: '.worktrees/alpha/crm_insert_sql/all_in_one.sql',
      }),
    );
  });

  it('leaves fenced code block content unlinked', () => {
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('```\nsrc/raw-block.ts\n```')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    const text = screen.getByText('src/raw-block.ts');
    expect(text.closest('a')).toBeNull();
  });

  it('opens relative markdown links in the viewer as files', async () => {
    resolveWith(() => ({ path: 'docs/design.md', strategy: 'exact' }));
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('[设计文档](docs/design.md) 已更新')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    fireEvent.click(screen.getByText('设计文档'));
    await waitFor(() =>
      expect(viewerState()).toMatchObject({ kind: 'file', path: 'docs/design.md' }),
    );
  });

  it('keeps external http links opening in the browser, not the viewer', () => {
    render(
      withQuery(
        <ChatMessage
          event={baseEvent('[官网](https://example.com) 在这里')}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    const link = screen.getByText('官网');
    expect(link.getAttribute('href')).toBe('https://example.com');
    // Click is intercepted (openExternalUrl) — no viewer target is set.
    fireEvent.click(link);
    expect(viewerState()).toBeUndefined();
  });
});

describe('MarkdownMessage without onOpenFile', () => {
  it('renders file paths as plain text (other consumers unaffected)', () => {
    render(<MarkdownMessage content="check src/app.ts here" role="assistant" />);
    const text = screen.getByText(/src\/app\.ts/);
    expect(text.closest('a')).toBeNull();
  });
});

describe('ChatMessage system text collapse', () => {
  const renderSystem = (content: string) =>
    render(
      withQuery(
        <ChatMessage
          event={{ ...baseEvent(content), role: 'system', createdAt: 1718900000000 }}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );

  it('collapses a long autohost/bot-context-update block to 3 lines and toggles', () => {
    const longContext = 'niuniu:bot-context-update\n' + '上下文更新内容'.repeat(80);
    renderSystem(longContext);

    expect(screen.getByText('autohost')).toBeInTheDocument();
    const text = screen.getByTestId('chat-system-text');
    expect(text).toHaveAttribute('data-collapsed', 'true');
    expect(text.className).toMatch(/line-clamp-3/);

    const toggle = screen.getByTestId('chat-system-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent(/展开全部|Show all/);

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(toggle).toHaveTextContent(/收起|Collapse/);
    expect(text).toHaveAttribute('data-collapsed', 'false');
    expect(text.className).not.toMatch(/line-clamp-3/);

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(text).toHaveAttribute('data-collapsed', 'true');
  });

  it('collapses a multi-line short-ish context update (>3 lines)', () => {
    const multiLine = 'line1\nline2\nline3\nline4';
    renderSystem(multiLine);
    expect(screen.getByTestId('chat-system-text')).toHaveAttribute('data-collapsed', 'true');
    expect(screen.getByTestId('chat-system-toggle')).toBeInTheDocument();
  });

  it('leaves short system messages unchanged without a toggle', () => {
    renderSystem('已切换模型');
    expect(screen.queryByTestId('chat-system-toggle')).not.toBeInTheDocument();
    const text = screen.getByTestId('chat-system-text');
    expect(text).toHaveAttribute('data-collapsed', 'false');
    expect(text.className).not.toMatch(/line-clamp-3/);
  });

  it('keeps system_info and error blocks always visible', () => {
    render(
      withQuery(
        <ChatMessage
          event={{ ...baseEvent('看门狗通知'), type: 'system_info', role: 'system' }}
          cliType="claude"
          toolResults={new Map()}
          workspaceId="42"
        />,
      ),
    );
    expect(screen.getByText('看门狗通知')).toBeInTheDocument();
    expect(screen.queryByTestId('chat-system-toggle')).not.toBeInTheDocument();
  });
});
