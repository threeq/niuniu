import type { ThemeColors } from '../theme/tokens';
import type { BgTaskAggregateDTO, Session, SessionStatus } from '../api/types';

export type BadgeStatus = SessionStatus | 'idle';

// Unified sessions.status is the single business status source. Fall back to
// the runtime agent_status only for transition windows where status has not
// been refreshed yet.
export function mapSessionStatus(session: Session): BadgeStatus {
  const status = session.status as string | undefined;
  if (status) return status as BadgeStatus;
  if (session.agent_status === 'running') return 'running';
  if (session.agent_status === 'error') return 'failed';
  return 'idle';
}

export interface IdBadgeColors {
  bg: string;
  text: string;
}

export function getIdBadgeColors(
  status: string | undefined,
  colors: ThemeColors,
): IdBadgeColors {
  switch (status) {
    case 'running':
    case 'done':
      return { bg: colors.status.success, text: '#FFFFFF' };
    case 'attention':
    case 'failed':
      return { bg: colors.status.error, text: '#FFFFFF' };
    case 'needs_review':
    case 'waiting_human':
    case 'queued':
      return { bg: colors.status.warning, text: '#FFFFFF' };
    case 'blocked':
      return { bg: colors.brand.accent, text: '#FFFFFF' };
    default:
      return { bg: colors.bg.muted, text: colors.text.secondary };
  }
}

export function hasAnyBgTask(data: BgTaskAggregateDTO | undefined): boolean {
  if (!data) return false;
  return (
    data.agent_busy ||
    data.bash_count > 0 ||
    data.wakeup_count > 0 ||
    data.subagent_count > 0 ||
    data.cron_count > 0
  );
}
