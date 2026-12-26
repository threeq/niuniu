import { ApiError } from '@/lib/api';

export type ConnectionTranslate = (key: string, options?: Record<string, unknown>) => string;

const CREDENTIAL_REF_PATTERN =
  /^(?:credential|external_credential|credential_ref|credential_proxy|provider_credential|vault|secret_ref|alias|env):[A-Za-z0-9._:/@-]{1,200}$/;

export function isCredentialReference(value: string): boolean {
  return CREDENTIAL_REF_PATTERN.test(value.trim());
}

/**
 * Only credential references may be shown as-is. Anything else (for example a
 * pasted plaintext key returned by a misbehaving backend) is masked.
 */
export function displayCredentialReference(value: string): { text: string; masked: boolean } {
  const trimmed = value.trim();
  if (!trimmed) return { text: '', masked: false };
  if (isCredentialReference(trimmed)) return { text: trimmed, masked: false };
  return { text: '', masked: true };
}

export function parseListInput(value: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of value.split(/[,\n]/)) {
    const entry = part.trim();
    if (!entry || seen.has(entry)) continue;
    seen.add(entry);
    out.push(entry);
  }
  return out;
}

export function parseOptionalPositiveId(raw: string): { ok: boolean; value: number | null } {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: true, value: null };
  if (!/^\d+$/.test(trimmed)) return { ok: false, value: null };
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) return { ok: false, value: null };
  return { ok: true, value: parsed };
}

export function botConnectionErrorMessage(t: ConnectionTranslate, err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'FORBIDDEN':
      case 'BOT_POLICY_DENIED':
      case 'BOT_ASSET_LOCKED':
      case 'BOT_ASSET_PRIVILEGE_ESCALATION':
      case 'BOT_ASSET_INTERNAL_CONTEXT_REQUIRED':
      case 'BOT_APPROVAL_INVALID':
        return t('connection.error.forbidden');
      case 'BOT_CONNECTOR_SENSITIVE':
        return t('connection.error.sensitive');
      case 'BOT_CONNECTOR_CREDENTIAL_DENIED':
        return t('connection.error.credentialDenied');
      case 'BOT_CONNECTOR_CREDENTIAL_NOT_FOUND':
        return t('connection.error.credentialNotFound');
      case 'BOT_CONNECTOR_CREDENTIAL_MISMATCH':
        return t('connection.error.credentialMismatch');
      case 'BOT_CONNECTOR_TARGET_NOT_FOUND':
        return t('connection.error.targetNotFound');
      case 'BOT_CONNECTOR_TARGET_DISABLED':
        return t('connection.error.targetDisabled');
      case 'BOT_CHAT_BINDING_CHANNEL_NOT_FOUND':
        return t('connection.error.channelNotFound');
      case 'BOT_CHAT_BINDING_DUPLICATE':
      case 'BOT_CONNECTOR_DUPLICATE':
        return t('connection.error.duplicate');
      case 'BOT_CHAT_BINDING_TRIGGER_MODE_INVALID':
      case 'BOT_CHAT_BINDING_TRIGGER_MODE_CONFLICT':
      case 'BOT_CHAT_BINDING_MULTI_BOT_TRIGGER_MODE':
        return t('connection.error.multiBotTrigger');
      case 'BOT_CHAT_BINDING_PURPOSE_INVALID':
        return t('connection.error.purposeInvalid');
      case 'BOT_APPROVAL_REQUIRED':
        return t('connection.error.approvalRequired');
      case 'BOT_SKILL_INVALID':
        return t('connection.error.skillInvalid');
      case 'BOT_SKILL_INVALID_STATE':
        return t('connection.error.invalidState');
      case 'BOT_POLICY_UNAVAILABLE':
        return t('connection.error.unavailable');
    }
    if (err.status === 403) return t('connection.error.forbidden');
    if (err.status === 404) return t('connection.error.notFound');
    if (isMultiBotTriggerErrorText(err.message)) {
      return t('connection.error.multiBotTrigger');
    }
    return err.message || t('connection.error.generic');
  }
  if (err instanceof Error && err.message) {
    if (isMultiBotTriggerErrorText(err.message)) return t('connection.error.multiBotTrigger');
    return err.message;
  }
  return t('connection.error.generic');
}

// Server-side multi-Bot group guard: at most one Bot in a group may use the
// `always` trigger, so a second Bot using it must be rejected (mention/observe
// remain valid). Surface a clear localized prompt instead of raw server text.
function isMultiBotTriggerErrorText(message: string): boolean {
  const lower = message.toLowerCase();
  if (!lower) return false;
  if (lower.includes('trigger_mode') || lower.includes('trigger mode')) {
    if (lower.includes('always') && (lower.includes('multiple') || lower.includes('multi') || lower.includes('another bot') || lower.includes('already'))) {
      return true;
    }
  }
  return (
    lower.includes('multiple bot') && lower.includes('always')
  ) || (lower.includes('multi-bot') && lower.includes('always'));
}

export function isForbiddenError(err: unknown): boolean {
  if (err instanceof ApiError) {
    return (
      err.status === 403 ||
      err.status === 401 ||
      err.code === 'FORBIDDEN' ||
      err.code === 'UNAUTHORIZED' ||
      err.code === 'BOT_OWNER_MISMATCH'
    );
  }
  return false;
}

export function formatRelativeTime(value: string | null | undefined, locale: string): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  try {
    return date.toLocaleString(locale, { dateStyle: 'medium', timeStyle: 'short' });
  } catch {
    return date.toLocaleString();
  }
}
