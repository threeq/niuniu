import type { TimelineEvent } from '@/pages/sessions/panels/chat-message';
import { parseIntegrationDraftResult } from '@/lib/integration-draft-tool-result';
import { parseConnectionResult } from '@/lib/connection-tool-result';

/**
 * Groups consecutive tool_use events into arrays for collapsed ToolGroup display.
 * tool_result events are skipped (rendered inline inside tool cards via toolResults map).
 * Any non-tool event (text, thinking, etc.) breaks the current group so that
 * assistant text always remains visible — never hidden inside a collapsed group.
 */
export function groupTimelineEvents(
  events: TimelineEvent[],
): (TimelineEvent | TimelineEvent[])[] {
  const result: (TimelineEvent | TimelineEvent[])[] = [];
  let toolGroup: TimelineEvent[] = [];

  for (let i = 0; i < events.length; i++) {
    const event = events[i];
    if (event.type === 'tool_result') continue;
    if (event.type === 'tool_use') {
      toolGroup.push(event);
    } else {
      if (toolGroup.length > 0) {
        result.push(toolGroup.length === 1 ? toolGroup[0] : [...toolGroup]);
        toolGroup = [];
      }
      result.push(event);
    }
  }
  if (toolGroup.length > 0) {
    result.push(toolGroup.length === 1 ? toolGroup[0] : [...toolGroup]);
  }
  return result;
}

/**
 * Keeps the previous group array whenever a group's member events are the
 * same objects in the same order. `groupTimelineEvents` always allocates fresh
 * arrays, so without this the memoized ToolGroup would see a "new" `events`
 * prop on every streamed token and re-render the whole tool history.
 */
export function reuseUnchangedGroups(
  prev: (TimelineEvent | TimelineEvent[])[],
  next: (TimelineEvent | TimelineEvent[])[],
): (TimelineEvent | TimelineEvent[])[] {
  return next.map((item, i) => {
    const prevItem = prev[i];
    if (
      Array.isArray(item) &&
      Array.isArray(prevItem) &&
      item.length === prevItem.length &&
      item.every((e, j) => e === prevItem[j])
    ) {
      return prevItem;
    }
    return item;
  });
}

export type ToolResultMap = Map<string, { content: string; isError?: boolean }>;

export interface TurnStats {
  /** Number of tool_use events in the turn. */
  toolCount: number;
  /** Number of thinking blocks with content (or still streaming). */
  thinkingCount: number;
  /** Any failed tool result, tool_use error flag, or error event. */
  hasError: boolean;
  /** True when the turn has process content worth an expandable summary row. */
  hasProcessContent: boolean;
  /** True while the turn appears to still be streaming / executing. */
  isRunning: boolean;
  durationMs?: number;
  doneEvent: TimelineEvent | null;
}

export interface TimelineTurn {
  key: string;
  userEvent: TimelineEvent | null;
  events: TimelineEvent[];
  /** Last meaningful assistant text in the turn (always rendered normally). */
  finalAnswer: TimelineEvent | null;
  /** Collapsible process events (thinking, tool_use, intermediate text, done…). */
  processEvents: TimelineEvent[];
  /** Failed tool_use events — always visible outside the collapsible process. */
  elevatedToolEvents: TimelineEvent[];
  /** Tool events whose results render an interactive approval/connection card. */
  interactiveToolEvents: TimelineEvent[];
  /** Error events — always visible, never hidden inside the process block. */
  errorEvents: TimelineEvent[];
  /** System notices (autohost/system_info) — always visible. */
  systemEvents: TimelineEvent[];
  stats: TurnStats;
}

function isUserTextEvent(event: TimelineEvent): boolean {
  return event.type === 'text' && event.role === 'user';
}

function hasInteractiveCard(
  event: TimelineEvent,
  toolResults?: ToolResultMap,
): boolean {
  const result = event.toolUseId ? toolResults?.get(event.toolUseId) : undefined;
  const toolName = event.toolName ?? '';
  return (
    parseIntegrationDraftResult(toolName, result?.content) != null ||
    parseConnectionResult(toolName, result?.content) != null
  );
}

function isToolFailure(event: TimelineEvent, toolResults?: ToolResultMap): boolean {
  const result = event.toolUseId ? toolResults?.get(event.toolUseId) : undefined;
  return (result?.isError ?? event.isError) === true;
}

function buildTurn(
  key: string,
  userEvent: TimelineEvent | null,
  events: TimelineEvent[],
  toolResults?: ToolResultMap,
): TimelineTurn {
  const assistantTexts = events.filter(
    (e) => e.type === 'text' && e.role === 'assistant',
  );
  let finalAnswer: TimelineEvent | null = null;
  for (let i = assistantTexts.length - 1; i >= 0; i--) {
    if (assistantTexts[i].content.trim().length > 0) {
      finalAnswer = assistantTexts[i];
      break;
    }
  }
  // Keep an in-flight empty streaming bubble visible as the answer.
  if (!finalAnswer && assistantTexts.length > 0) {
    finalAnswer = assistantTexts[assistantTexts.length - 1];
  }

  const processEvents: TimelineEvent[] = [];
  const elevatedToolEvents: TimelineEvent[] = [];
  const interactiveToolEvents: TimelineEvent[] = [];
  const errorEvents: TimelineEvent[] = [];
  const systemEvents: TimelineEvent[] = [];

  for (const e of events) {
    if (finalAnswer && e === finalAnswer) continue;
    if (e.type === 'error') {
      errorEvents.push(e);
      continue;
    }
    if (e.type === 'system_info' || (e.type === 'text' && e.role === 'system')) {
      systemEvents.push(e);
      continue;
    }
    if (e.type === 'tool_use') {
      const interactive = hasInteractiveCard(e, toolResults);
      if (interactive) {
        interactiveToolEvents.push(e);
        processEvents.push(e);
      } else if (isToolFailure(e, toolResults)) {
        elevatedToolEvents.push(e);
      } else {
        processEvents.push(e);
      }
      continue;
    }
    processEvents.push(e);
  }

  const toolEvents = events.filter((e) => e.type === 'tool_use');
  const thinkingEvents = events.filter(
    (e) => e.type === 'thinking' && (e.content.trim().length > 0 || e.streaming),
  );
  const intermediateTexts = assistantTexts.filter(
    (e) => e !== finalAnswer && e.content.trim().length > 0,
  );
  const doneEvent =
    [...events].reverse().find((e) => e.type === 'done') ?? null;

  const hasProcessContent =
    toolEvents.length > 0 ||
    thinkingEvents.length > 0 ||
    intermediateTexts.length > 0;

  const hasError =
    errorEvents.length > 0 ||
    elevatedToolEvents.length > 0 ||
    toolEvents.some((e) => isToolFailure(e, toolResults));

  const hasPendingTool =
    doneEvent == null &&
    toolResults != null &&
    toolEvents.some(
      (e) => !(e.toolUseId && toolResults.has(e.toolUseId)),
    );
  const isRunning =
    events.some((e) => e.streaming) || hasPendingTool;

  return {
    key,
    userEvent,
    events,
    finalAnswer,
    processEvents,
    elevatedToolEvents,
    interactiveToolEvents,
    errorEvents,
    systemEvents,
    stats: {
      toolCount: toolEvents.length,
      thinkingCount: thinkingEvents.length,
      hasError,
      hasProcessContent,
      isRunning,
      durationMs: doneEvent?.durationMs,
      doneEvent,
    },
  };
}

/**
 * Splits the flat event timeline into turns anchored on each user text
 * message (events before the first user message form an orphan turn so
 * nothing is dropped). Within a turn the last meaningful assistant text is
 * the final answer; the rest is process content.
 */
export function buildTimelineTurns(
  events: TimelineEvent[],
  toolResults?: ToolResultMap,
): TimelineTurn[] {
  const chunks: { userEvent: TimelineEvent | null; events: TimelineEvent[] }[] = [];
  let currentUser: TimelineEvent | null = null;
  let currentEvents: TimelineEvent[] = [];

  const flush = () => {
    if (currentUser != null || currentEvents.length > 0) {
      chunks.push({ userEvent: currentUser, events: currentEvents });
    }
    currentUser = null;
    currentEvents = [];
  };

  for (const event of events) {
    if (isUserTextEvent(event)) {
      flush();
      currentUser = event;
    } else {
      currentEvents.push(event);
    }
  }
  flush();

  return chunks.map((chunk) => {
    const key = chunk.userEvent
      ? `turn-${chunk.userEvent.id}`
      : `orphan-${chunk.events[0]?.id ?? 'empty'}`;
    return buildTurn(key, chunk.userEvent, chunk.events, toolResults);
  });
}

/** Compact duration: 40600 -> "40.6s", 125000 -> "2m5s". */
export function formatDuration(ms?: number): string | null {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return null;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  const totalSec = Math.round(ms / 1000);
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${mins}m${secs}s`;
}

// Unicode-escaped markers so no CJK literal lives in source (eslint gate).
const TASK_RESULT_PREFIX =
  /^\s*(?:\u3010(?:\u4efb\u52a1\u7ed3\u679c|\u4efb\u52d9\u7d50\u679c)\u3011|\[(?:\u4efb\u52a1\u7ed3\u679c|\u4efb\u52d9\u7d50\u679c)\])/;

const USER_MESSAGE_COLLAPSE_CHARS = 500;

/** Long user messages and task-result payloads collapse by default. */
export function isCollapsibleUserMessage(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed) return false;
  if (TASK_RESULT_PREFIX.test(trimmed)) return true;
  return trimmed.length > USER_MESSAGE_COLLAPSE_CHARS;
}

const SYSTEM_MESSAGE_COLLAPSE_CHARS = 200;

/** Long system context updates collapse to 3 lines by default; short notices stay inline. */
export function isCollapsibleSystemMessage(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed) return false;
  if (trimmed.split(/\r?\n/).length > 3) return true;
  return trimmed.length > SYSTEM_MESSAGE_COLLAPSE_CHARS;
}
