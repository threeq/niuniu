import type { WsStatusStat } from '../api/types';

// Surface the session status counts a user is most likely to act on.
export interface ProjectWsHighlights {
  attention: number;
  needsReview: number;
  running: number;
  hasAny: boolean;
}

export function summarizeWsStats(stats: WsStatusStat[] | undefined): ProjectWsHighlights {
  const arr = stats ?? [];
  const attention = arr.find((s) => s.status === 'attention')?.count ?? 0;
  const needsReview = arr.find((s) => s.status === 'needs_review')?.count ?? 0;
  const running = arr.find((s) => s.status === 'running')?.count ?? 0;
  return {
    attention,
    needsReview,
    running,
    hasAny: attention > 0 || needsReview > 0 || running > 0,
  };
}
