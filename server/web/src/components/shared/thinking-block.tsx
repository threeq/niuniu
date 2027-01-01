import { useState } from 'react';
import { useTranslation } from 'react-i18next';

interface ThinkingBlockProps {
  content: string;
  streaming?: boolean;
}

/** Renders a collapsible thinking block similar to Claude CLI's thinking display */
export function ThinkingBlock({ content, streaming }: ThinkingBlockProps) {
  const { t } = useTranslation('sessions');
  const [expanded, setExpanded] = useState(false);
  const label = streaming
    ? t('chatMessage.thinking.streaming')
    : t('chatMessage.thinking.label');

  return (
    <div className="my-1">
      <button
        type="button"
        onClick={() => setExpanded(!expanded)}
        aria-expanded={expanded}
        className="flex items-center gap-1.5 text-xs text-purple-500 hover:text-purple-700 dark:hover:text-purple-400 font-mono"
      >
        <span aria-hidden="true" className={`transition-transform ${expanded ? 'rotate-90' : ''}`}>▸</span>
        <span className="font-semibold">{label}</span>
        {!expanded && content && (
          <span className="text-purple-300 truncate max-w-[300px]">
            {content.slice(0, 60)}{content.length > 60 ? '...' : ''}
          </span>
        )}
      </button>
      {expanded && (
        <pre className="mt-1 ml-4 p-2 bg-purple-50 dark:bg-purple-950/30 rounded text-xs text-purple-800 dark:text-purple-300 overflow-x-auto max-h-40 whitespace-pre-wrap">
          {content || '...'}
        </pre>
      )}
    </div>
  );
}
