import i18n from '@/i18n'
import type { SessionStatus } from '@/types/api'

const STATUS_KEYS: SessionStatus[] = [
  'queued',
  'running',
  'needs_review',
  'waiting_human',
  'attention',
  'blocked',
  'done',
  'failed',
  'cancelled',
  'archived',
]

// Returns the localized label for a session status.
export function getSessionStatusLabel(status: SessionStatus): string {
  return i18n.t(`sessions:status.${status}`)
}

export const SESSION_STATUS_LABELS = new Proxy({} as Record<SessionStatus, string>, {
  get(_target, prop: string) {
    if (STATUS_KEYS.includes(prop as SessionStatus)) {
      return i18n.t(`sessions:status.${prop}`)
    }
    return undefined
  },
}) as Record<SessionStatus, string>
