import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { MarkdownMessage } from './markdown-message';
import { copyTextToClipboard } from '@/lib/copy-to-clipboard';

const initialize = vi.fn();
const renderMermaid = vi.fn();

vi.mock('mermaid', () => ({
  default: {
    initialize: (...args: unknown[]) => initialize(...args),
    render: (...args: unknown[]) => renderMermaid(...args),
  },
}));

vi.mock('@/lib/copy-to-clipboard', () => ({
  copyTextToClipboard: vi.fn(),
}));

const copyMock = vi.mocked(copyTextToClipboard);

const ER_DIAGRAM = [
  '```mermaid',
  'erDiagram',
  '    APP_USER ||--o{ PROJECT_MEMBER : joins',
  '```',
].join('\n');

beforeEach(() => {
  vi.clearAllMocks();
  renderMermaid.mockResolvedValue({
    svg: '<svg data-testid="rendered-mermaid"><g /></svg>',
  });
  copyMock.mockResolvedValue(true);
});

describe('MarkdownMessage mermaid blocks', () => {
  it('renders a ```mermaid fence as a diagram instead of code', async () => {
    const { container } = render(
      <MarkdownMessage role="assistant" content={ER_DIAGRAM} />,
    );

    await waitFor(() =>
      expect(
        container.querySelector('[data-testid="mermaid-diagram"] svg'),
      ).toBeTruthy(),
    );
    expect(initialize).toHaveBeenCalled();
    expect(renderMermaid).toHaveBeenCalledWith(
      expect.stringContaining('mermaid-'),
      expect.stringContaining('erDiagram'),
    );
  });

  it('leaves ordinary fenced code as a code block', () => {
    const { container } = render(
      <MarkdownMessage role="assistant" content={'```ts\nconst a = 1;\n```'} />,
    );
    expect(container.querySelector('pre')?.textContent).toContain('const a = 1;');
    expect(renderMermaid).not.toHaveBeenCalled();
  });

  it('falls back to the raw source when rendering fails', async () => {
    renderMermaid.mockRejectedValueOnce(new Error('bad diagram'));
    render(<MarkdownMessage role="assistant" content={ER_DIAGRAM} />);
    expect(await screen.findByText(/erDiagram/)).toBeInTheDocument();
  });
});

describe('MarkdownMessage common render blocks', () => {
  it('renders inline and block math with KaTeX', () => {
    const content = [
      'Euler: $e^{i\\pi}+1=0$',
      '',
      '$$',
      '\\int_0^1 x\\,dx = \\frac12',
      '$$',
    ].join('\n');
    const { container } = render(<MarkdownMessage role="assistant" content={content} />);
    expect(container.querySelectorAll('.katex').length).toBeGreaterThanOrEqual(2);
  });

  it('syntax-highlights a fenced code block', async () => {
    const { container } = render(
      <MarkdownMessage
        role="assistant"
        content={'```ts\nconst answer: number = 42;\n```'}
      />,
    );
    // Text is readable immediately, before the async tokenizer answers.
    expect(container.querySelector('pre')?.textContent).toContain('const answer');
    await waitFor(() => expect(container.querySelector('pre span')).toBeTruthy(), {
      timeout: 8000,
    });
  });

  it('keeps a URL inside a highlighted fenced code block intact instead of "[object Object]"', async () => {
    const url = 'https://sensai.kao.com.cn/api/v1/widgets?id=42';
    const { container } = render(
      <MarkdownMessage
        role="assistant"
        content={'```bash\ncurl -s -X PUT \'' + url + '\'\n```'}
      />,
    );
    await waitFor(() => expect(container.querySelector('pre div')).toBeTruthy(), {
      timeout: 8000,
    });
    const text = container.querySelector('pre')?.textContent ?? '';
    expect(text).toContain(url);
    expect(text).not.toContain('[object Object]');

    fireEvent.click(screen.getByRole('button', { name: '复制消息' }));
    expect(copyMock.mock.calls[0][0]).toContain(url);
  });

  it('keeps a URL inside a highlighted SQL block intact', async () => {
    const url = 'https://sensai.kao.com.cn/api/v1/widgets?id=42';
    const sql = `INSERT INTO widgets (url) VALUES ('${url}');`;
    const { container } = render(
      <MarkdownMessage role="assistant" content={'```sql\n' + sql + '\n```'} />,
    );
    await waitFor(() => expect(container.querySelector('pre div')).toBeTruthy(), {
      timeout: 8000,
    });
    const text = container.querySelector('pre')?.textContent ?? '';
    expect(text).toContain(url);
    expect(text).not.toContain('[object Object]');

    fireEvent.click(screen.getByRole('button', { name: '复制消息' }));
    expect(copyMock.mock.calls[0][0]).toContain(url);
  });
});

describe('MarkdownMessage code block copy', () => {
  it('copies the fenced source verbatim, keeping newlines and no placeholder characters', async () => {
    const source = 'SELECT 1;\n\nSELECT 2;';
    const { container } = render(
      <MarkdownMessage role="assistant" content={'```sql\n' + source + '\n```'} />,
    );
    // Wait for the highlighted path: per-line divs are what used to lose the
    // newlines and inject U+200B on blank lines.
    await waitFor(() => expect(container.querySelector('pre div')).toBeTruthy(), {
      timeout: 8000,
    });
    expect(container.querySelector('pre')?.textContent).not.toContain('\u200b');

    fireEvent.click(screen.getByRole('button', { name: '复制消息' }));
    const copied = copyMock.mock.calls[0][0] as string;
    expect(copied).toContain('SELECT 1;\n\nSELECT 2;');
    expect(copied).not.toContain('\u200b');
  });
});
