import { render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { MarkdownMessage } from './markdown-message';

const initialize = vi.fn();
const renderMermaid = vi.fn();

vi.mock('mermaid', () => ({
  default: {
    initialize: (...args: unknown[]) => initialize(...args),
    render: (...args: unknown[]) => renderMermaid(...args),
  },
}));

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
});
