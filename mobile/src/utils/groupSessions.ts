import type { ProjectSessionGroup, Session } from '../api/types';
import { mapSessionStatus } from './sessionCardHelpers';

export const UNASSIGNED_KEY = '__unassigned__';
export const UNASSIGNED_TITLE = '未关联项目';
export const NO_BOT_KEY = '__no_bot__';
export const NO_BOT_TITLE = '普通会话';

export interface ProjectSectionStats {
  running: number;
  needs_review: number;
  attention: number;
}

export interface ProjectSection {
  key: string;
  title: string;
  sessions: Session[];
  stats: ProjectSectionStats;
  latestUpdatedAt: string;
}

export interface GroupSessionsOptions {
  statsSource?: Session[];
}

function zeroStats(): ProjectSectionStats {
  return { running: 0, needs_review: 0, attention: 0 };
}

function addStatusStats(stats: ProjectSectionStats, session: Session): void {
  const s = mapSessionStatus(session);
  if (s === 'running' || s === 'needs_review' || s === 'attention') {
    stats[s] += 1;
  }
}

function sortByUpdatedDesc(a: Session, b: Session): number {
  const at = a.updated_at ?? '';
  const bt = b.updated_at ?? '';
  return at < bt ? 1 : at > bt ? -1 : 0;
}

function computeStatsByKey(items: Session[]): Map<string, ProjectSectionStats> {
  const map = new Map<string, ProjectSectionStats>();
  for (const session of items) {
    const name = session.project_name?.trim() ?? '';
    const key = name === '' ? UNASSIGNED_KEY : name;
    const stats = map.get(key) ?? zeroStats();
    addStatusStats(stats, session);
    map.set(key, stats);
  }
  return map;
}

export function groupSessions(
  items: Session[],
  options: GroupSessionsOptions = {},
): ProjectSection[] {
  if (items.length === 0) return [];

  const buckets = new Map<string, Session[]>();
  for (const session of items) {
    const name = session.project_name?.trim() ?? '';
    const key = name === '' ? UNASSIGNED_KEY : name;
    const arr = buckets.get(key) ?? [];
    arr.push(session);
    buckets.set(key, arr);
  }

  const statsSource = options.statsSource ?? items;
  const statsByKey = computeStatsByKey(statsSource);

  const sections: ProjectSection[] = [];
  for (const [key, list] of buckets) {
    const sorted = [...list].sort(sortByUpdatedDesc);
    sections.push({
      key,
      title: key === UNASSIGNED_KEY ? UNASSIGNED_TITLE : key,
      sessions: sorted,
      stats: statsByKey.get(key) ?? zeroStats(),
      latestUpdatedAt: sorted[0]?.updated_at ?? '',
    });
  }

  sections.sort((a, b) => {
    if (a.key === UNASSIGNED_KEY) return 1;
    if (b.key === UNASSIGNED_KEY) return -1;
    return a.latestUpdatedAt < b.latestUpdatedAt
      ? 1
      : a.latestUpdatedAt > b.latestUpdatedAt
        ? -1
        : 0;
  });

  return sections;
}

// Turns the canonical GET /projects/:id/sessions response groups into
// collapsible sections: one per Bot name plus a no-Bot "普通会话" group.
export function groupProjectSessions(groups: ProjectSessionGroup[]): ProjectSection[] {
  return groups
    .filter((g) => g.sessions.length > 0)
    .map((g) => {
      const sorted = [...g.sessions].sort(sortByUpdatedDesc);
      const stats = zeroStats();
      for (const s of sorted) addStatusStats(stats, s);
      const key = g.bot_id != null ? `bot:${g.bot_id}` : NO_BOT_KEY;
      const title =
        g.bot_id != null
          ? g.bot_name || `Bot #${g.bot_id}`
          : NO_BOT_TITLE;
      return {
        key,
        title,
        sessions: sorted,
        stats,
        latestUpdatedAt: sorted[0]?.updated_at ?? '',
      };
    });
}
