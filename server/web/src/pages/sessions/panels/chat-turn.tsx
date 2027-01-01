import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, CheckCircle2, ChevronRight, Loader2 } from 'lucide-react';
import { cn } from '@/lib/utils';
import {
  buildTimelineTurns,
  formatDuration,
  groupTimelineEvents,
  type TimelineTurn,
  type ToolResultMap,
} from '@/lib/group-timeline-events';
import { parseIntegrationDraftResult } from '@/lib/integration-draft-tool-result';
import { parseConnectionResult } from '@/lib/connection-tool-result';
import { IntegrationDraftChatCard } from '@/components/integrations/IntegrationDraftChatCard';
import { ConnectionChatCard } from '@/components/integrations/ConnectionChatCard';
import { ChatMessage, type TimelineEvent } from './chat-message';
import { ToolGroup } from './tool-group';

interface ChatTurnProps {
  turn: TimelineTurn;
  cliType: string;
  toolResults: ToolResultMap;
  workspaceId: string;
  blockKeyByEventId: Map<string, string>;
  pinnedKeys: Set<string>;
  onTogglePin?: (event: TimelineEvent) => void;
  /** True when this is the last turn and the session loop is still running. */
  isActiveTurn?: boolean;
}

function ChatTurnImpl({
  turn,
  cliType,
  toolResults,
  workspaceId,
  blockKeyByEventId,
  pinnedKeys,
  onTogglePin,
  isActiveTurn,
}: ChatTurnProps) {
  const { t } = useTranslation('sessions');
  const [expanded, setExpanded] = useState(false);

  const blockKeyOf = (event: TimelineEvent) =>
    blockKeyByEventId.get(event.id) ?? event.messageId;

  const renderEvent = (event: TimelineEvent, hideInteractiveCards = false) => (
    <ChatMessage
      key={event.id}
      event={event}
      cliType={cliType}
      toolResults={toolResults}
      workspaceId={workspaceId}
      blockKey={blockKeyOf(event)}
      isPinned={pinnedKeys.has(blockKeyOf(event))}
      onTogglePin={onTogglePin}
      hideInteractiveCards={hideInteractiveCards}
    />
  );

  const processGroups = useMemo(
    () => groupTimelineEvents(turn.processEvents),
    [turn.processEvents],
  );

  const { stats, finalAnswer } = turn;
  const running =
    stats.isRunning || (!!isActiveTurn && stats.doneEvent == null && !stats.hasError);
  const failed = stats.hasError;
  const detailsId = `turn-process-${turn.key}`;

  const summaryParts: string[] = [t('chatMessage.process.title')];
  if (running) {
    summaryParts.push(t('chatMessage.process.running'));
  } else if (failed) {
    summaryParts.push(t('chatMessage.process.failed'));
  }
  if (stats.toolCount > 0) {
    summaryParts.push(t('chatMessage.process.operations', { count: stats.toolCount }));
  }
  if (stats.thinkingCount > 0) {
    summaryParts.push(
      t('chatMessage.process.thinkingCount', { count: stats.thinkingCount }),
    );
  }
  const duration = formatDuration(stats.durationMs);
  if (duration) summaryParts.push(duration);
  const summaryText = summaryParts.join(' · ');

  const hasAssistantContent =
    !!finalAnswer ||
    stats.hasProcessContent ||
    turn.elevatedToolEvents.length > 0 ||
    turn.interactiveToolEvents.length > 0 ||
    turn.errorEvents.length > 0;

  return (
    <div
      className="space-y-1.5"
      data-testid="chat-turn"
      data-turn-key={turn.key}
    >
      {turn.userEvent && renderEvent(turn.userEvent)}
      {turn.systemEvents.map((event) => renderEvent(event))}

      {hasAssistantContent && (
        <div
          data-testid="turn-agent-label"
          className="flex items-center gap-2 text-xs mb-1"
        >
          <span className="text-success font-semibold">🐂Niuniu({cliType})</span>
        </div>
      )}

      {stats.hasProcessContent && (
        <div className="min-w-0">
          {/* Hidden anchor targets keep locate/pin jumps working for process
              events while the block is collapsed. */}
          {!expanded &&
            turn.processEvents.map((event) => (
              <span
                key={`anchor-${event.id}`}
                id={`msg-${blockKeyOf(event)}`}
                aria-hidden="true"
              />
            ))}
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            aria-expanded={expanded}
            aria-controls={detailsId}
            data-testid="turn-process-toggle"
            className={cn(
              'group flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs transition-colors',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
              failed
                ? 'text-destructive-text hover:bg-destructive/10'
                : 'text-warm-text-muted hover:bg-warm-muted hover:text-warm-text',
            )}
          >
            <ChevronRight
              className={cn(
                'size-3.5 shrink-0 transition-transform',
                expanded && 'rotate-90',
              )}
              aria-hidden="true"
            />
            {running ? (
              <Loader2
                data-testid="turn-process-spinner"
                className="size-3.5 shrink-0 animate-spin text-brand"
                aria-hidden="true"
              />
            ) : failed ? (
              <AlertTriangle
                className="size-3.5 shrink-0 text-destructive-text"
                aria-hidden="true"
              />
            ) : (
              <CheckCircle2
                className="size-3.5 shrink-0 text-success"
                aria-hidden="true"
              />
            )}
            <span className="font-medium">{summaryText}</span>
          </button>

          {expanded && (
            <div
              id={detailsId}
              data-testid="turn-process-details"
              className="mt-1 ml-1 border-l border-border pl-3 space-y-1"
            >
              {processGroups.map((item, idx) => {
                if (Array.isArray(item)) {
                  return (
                    <ToolGroup
                      key={`tg-${item[0].id}-${idx}`}
                      events={item}
                      toolResults={toolResults}
                      workspaceId={workspaceId}
                      hideInteractiveCards
                      defaultExpanded
                    />
                  );
                }
                return renderEvent(item, true);
              })}
            </div>
          )}
        </div>
      )}

      {turn.interactiveToolEvents.length > 0 && (
        <div data-testid="turn-interactive-cards" className="space-y-1">
          {turn.interactiveToolEvents.map((event) => {
            const result = event.toolUseId
              ? toolResults.get(event.toolUseId)
              : undefined;
            const draft = parseIntegrationDraftResult(
              event.toolName ?? '',
              result?.content,
            );
            if (draft) {
              return (
                <IntegrationDraftChatCard
                  key={`draft-${event.id}`}
                  draft={draft}
                  workspaceId={workspaceId}
                />
              );
            }
            const connection = parseConnectionResult(
              event.toolName ?? '',
              result?.content,
            );
            if (connection) {
              return (
                <ConnectionChatCard
                  key={`connection-${event.id}`}
                  card={connection}
                />
              );
            }
            return null;
          })}
        </div>
      )}

      {turn.elevatedToolEvents.length > 0 && (
        <div data-testid="turn-failed-tools" className="space-y-1">
          {turn.elevatedToolEvents.map((event) => renderEvent(event))}
        </div>
      )}

      {finalAnswer && renderEvent(finalAnswer)}

      {turn.errorEvents.length > 0 && (
        <div data-testid="turn-errors" className="space-y-1">
          {turn.errorEvents.map((event) => renderEvent(event))}
        </div>
      )}
    </div>
  );
}

export interface ChatTimelineProps {
  events: TimelineEvent[];
  cliType: string;
  toolResults: ToolResultMap;
  workspaceId: string;
  blockKeyByEventId: Map<string, string>;
  pinnedKeys: Set<string>;
  onTogglePin?: (event: TimelineEvent) => void;
  sessionState?: 'idle' | 'running' | 'waiting_confirm';
}

export function ChatTimeline({
  events,
  cliType,
  toolResults,
  workspaceId,
  blockKeyByEventId,
  pinnedKeys,
  onTogglePin,
  sessionState,
}: ChatTimelineProps) {
  const turns = useMemo(
    () => buildTimelineTurns(events, toolResults),
    [events, toolResults],
  );

  return (
    <>
      {turns.map((turn, idx) => (
        <ChatTurnImpl
          key={turn.key}
          turn={turn}
          cliType={cliType}
          toolResults={toolResults}
          workspaceId={workspaceId}
          blockKeyByEventId={blockKeyByEventId}
          pinnedKeys={pinnedKeys}
          onTogglePin={onTogglePin}
          isActiveTurn={idx === turns.length - 1 && sessionState === 'running'}
        />
      ))}
    </>
  );
}
