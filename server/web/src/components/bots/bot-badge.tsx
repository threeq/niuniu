import { Bot as BotIcon, FileEdit } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { botInitials, botStatusBadgeClass, botTaskStatusBadgeClass, botTaskTypeBadgeClass } from '@/lib/bot-utils';
import type { Bot } from '@/types/bot';

export function BotAvatar({ bot, className }: { bot: Pick<Bot, 'name' | 'avatar'>; className?: string }) {
  if (bot.avatar) {
    return (
      <span
        className={cn(
          'inline-flex h-5 w-5 shrink-0 items-center justify-center overflow-hidden rounded-md bg-brand-soft text-[10px] font-semibold text-brand',
          className,
        )}
        aria-hidden="true"
      >
        {bot.avatar}
      </span>
    );
  }
  return (
    <span
      className={cn(
        'inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-brand-soft text-[10px] font-semibold text-brand',
        className,
      )}
      aria-hidden="true"
    >
      {botInitials(bot.name)}
    </span>
  );
}

export function BotIdentityBadge({
  bot,
  className,
  compact = false,
}: {
  bot: Pick<Bot, 'name' | 'avatar'>;
  className?: string;
  compact?: boolean;
}) {
  return (
    <span
      className={cn(
        'inline-flex min-w-0 items-center gap-1 rounded-md bg-brand-soft px-1.5 py-0.5 text-[11px] font-medium text-brand',
        className,
      )}
      title={bot.name}
    >
      <BotIcon className="h-3 w-3 shrink-0" aria-hidden="true" />
      {!compact && <span className="truncate max-w-32">{bot.name}</span>}
    </span>
  );
}

export function BotStatusBadge({ status, className }: { status: string; className?: string }) {
  const { t } = useTranslation('bots');
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium',
        botStatusBadgeClass(status),
        className,
      )}
    >
      {t(`status.bot.${status}`, { defaultValue: status })}
    </span>
  );
}

export function BotTaskStatusBadge({ status, className }: { status: string; className?: string }) {
  const { t } = useTranslation('bots');
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium',
        botTaskStatusBadgeClass(status),
        className,
      )}
    >
      {t(`status.task.${status}`, { defaultValue: status })}
    </span>
  );
}

export function BotTaskTypeBadge({ type, className }: { type: string; className?: string }) {
  const { t } = useTranslation('bots');
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center rounded px-1.5 py-px text-[10px] font-medium',
        botTaskTypeBadgeClass(type),
        className,
      )}
    >
      {t(`status.type.${type}`, { defaultValue: type })}
    </span>
  );
}

export function BotTaskChangesBadge({ count, className }: { count?: number; className?: string }) {
  const { t } = useTranslation('bots');
  if (!count || count <= 0) return null;
  const label = t('task.changes', { count });
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-0.5 rounded bg-warning/15 px-1 py-px text-[10px] font-medium text-warning',
        className,
      )}
      title={label}
      aria-label={label}
      data-testid="bot-task-changes"
    >
      <FileEdit className="h-2.5 w-2.5" aria-hidden="true" />
      <span className="tabular-nums leading-none">{t('task.changesShort', { count })}</span>
    </span>
  );
}
