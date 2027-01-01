import { memo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronRight, Wrench } from 'lucide-react';
import { cn } from '@/lib/utils';
import { IntegrationDraftChatCard } from '@/components/integrations/IntegrationDraftChatCard';
import { ConnectionChatCard } from '@/components/integrations/ConnectionChatCard';
import { parseIntegrationDraftResult } from '@/lib/integration-draft-tool-result';
import { parseConnectionResult } from '@/lib/connection-tool-result';
import { ToolCallCard } from './tool-call-card';
import type { TimelineEvent } from './chat-message';

interface ToolGroupProps {
  events: TimelineEvent[];
  toolResults: Map<string, { content: string; isError?: boolean }>;
  /** Session the conversation belongs to; forwarded to tool cards so an
   *  integration draft can publish + bind from the chat. */
  workspaceId?: string;
  /** Suppress embedded approval/connection cards; the turn renders those
   *  outside the collapsible process so they stay visible when collapsed. */
  hideInteractiveCards?: boolean;
  /** Start with tool cards visible (used inside an expanded process block). */
  defaultExpanded?: boolean;
}

function ToolGroupImpl({ events, toolResults, workspaceId, hideInteractiveCards, defaultExpanded }: ToolGroupProps) {
  const { t } = useTranslation('sessions');
  const [expanded, setExpanded] = useState(!!defaultExpanded);

  if (events.length === 1) {
    const e = events[0];
    const result = e.toolUseId ? toolResults.get(e.toolUseId) : undefined;
    return (
      <ToolCallCard
        toolName={e.toolName ?? ''}
        toolInput={e.toolInput}
        toolUseId={e.toolUseId}
        result={result?.content}
        isError={result?.isError ?? e.isError}
        workspaceId={workspaceId}
        hideInteractiveCards={hideInteractiveCards}
      />
    );
  }

  const completedCount = events.filter(e => {
    const r = e.toolUseId ? toolResults.get(e.toolUseId) : undefined;
    return r != null;
  }).length;
  const allDone = completedCount === events.length;
  const hasError = events.some(e => {
    const r = e.toolUseId ? toolResults.get(e.toolUseId) : undefined;
    return (r?.isError ?? e.isError) === true;
  });

  const toolNames = [...new Set(events.map(e => e.toolName).filter(Boolean))];

  return (
    <div className="my-0.5 text-xs font-mono">
      <button
        type="button"
        onClick={() => setExpanded(v => !v)}
        aria-expanded={expanded}
        className="flex w-full items-center gap-1.5 text-left py-0.5 text-muted-foreground hover:text-foreground group"
      >
        <ChevronRight
          className={cn(
            'h-3 w-3 shrink-0 text-muted-foreground/70 transition-transform',
            expanded && 'rotate-90',
          )}
          aria-hidden="true"
        />
        <Wrench className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span className={cn('font-semibold', hasError && 'text-destructive-text')}>
          {t('chatMessage.toolGroup.count', { count: events.length })}
        </span>
        {!expanded && (
          <span className="text-muted-foreground/70 truncate">
            ({toolNames.join(', ')})
          </span>
        )}
      </button>

      {!expanded && !allDone && !hasError && (
        <div className="flex items-center gap-1.5 pl-5 text-muted-foreground/70 py-0.5">
          <span className="text-muted-foreground/50 shrink-0" aria-hidden="true">⎿</span>
          <span className="text-info">
            {t('chatMessage.toolGroup.completed', { completed: completedCount, total: events.length })}
          </span>
        </div>
      )}
      {!expanded && hasError && (
        <div className="flex items-center gap-1.5 pl-5 text-muted-foreground/70 py-0.5">
          <span className="text-muted-foreground/50 shrink-0" aria-hidden="true">⎿</span>
          <span className="text-destructive-text">
            {allDone
              ? t('chatMessage.toolGroup.failed')
              : t('chatMessage.toolGroup.partialError', { completed: completedCount, total: events.length })}
          </span>
        </div>
      )}

      {/* An approval draft must never be hidden inside a collapsed group —
          the whole provider setup is completed from its inline card. */}
      {!expanded && !hideInteractiveCards && events.map((e) => {
        const result = e.toolUseId ? toolResults.get(e.toolUseId) : undefined;
        const view = parseIntegrationDraftResult(e.toolName ?? '', result?.content);
        const connection = parseConnectionResult(e.toolName ?? '', result?.content);
        if (view) {
          return (
            <div key={`draft-${e.id}`} className="pl-5">
              <IntegrationDraftChatCard draft={view} workspaceId={workspaceId} />
            </div>
          );
        }
        if (connection) {
          return (
            <div key={`connection-${e.id}`} className="pl-5">
              <ConnectionChatCard card={connection} />
            </div>
          );
        }
        return null;
      })}

      {expanded && (
        <div className="pl-3 border-l border-border ml-1.5 space-y-0">
          {events.map(e => {
            const result = e.toolUseId ? toolResults.get(e.toolUseId) : undefined;
            return (
              <ToolCallCard
                key={e.id}
                toolName={e.toolName ?? ''}
                toolInput={e.toolInput}
                toolUseId={e.toolUseId}
                result={result?.content}
                isError={result?.isError ?? e.isError}
                workspaceId={workspaceId}
                hideInteractiveCards={hideInteractiveCards}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}

// Memoized: ChatPanel preserves the `events` array identity for groups whose
// members did not change (see the grouping cache), so a streamed text delta
// does not re-render every collapsed tool group in the timeline.
export const ToolGroup = memo(ToolGroupImpl);
