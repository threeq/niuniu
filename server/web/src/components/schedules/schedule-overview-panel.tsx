import { useMemo, useState, type ComponentType } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from '@tanstack/react-router';
import {
  AlarmClock,
  Bot as BotIcon,
  CalendarClock,
  ClipboardList,
  Clock,
  History,
  FolderKanban,
  LocateFixed,
  Lock,
  MessageSquareText,
  Pencil,
  Play,
  RefreshCw,
  ServerCog,
  Sparkles,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Switch } from '@/components/ui/switch';
import { useScheduleOverview } from '@/lib/hooks/use-schedule-overview';
import { useGlobalAutomations } from '@/lib/hooks/use-global-automations';
import { useScheduleMutations } from '@/lib/hooks/use-schedule-mutations';
import {
  useBotAutomationRuns,
  useBotAutomations,
  useDeleteBotAutomation,
  useSetBotAutomationEnabled,
  useTriggerBotAutomation,
} from '@/lib/hooks/use-bots';
import { ScheduleFormDialog } from '@/pages/schedules/schedule-form-dialog';
import { ScheduleHistoryDrawer } from '@/pages/schedules/schedule-history-drawer';
import { BotAutomationDialog } from '@/components/bots/bot-automation-dialog';
import { confirm } from '@/lib/confirm';
import type { GlobalSchedule, WorkspaceSchedule } from '@/types/api';
import type { BotAutomation } from '@/types/bot';
import type {
  ScheduleOverviewItem,
  ScheduleSource,
} from '@/types/schedule-overview';

interface ScheduleOverviewPanelProps {
  scope: 'bot' | 'workspace' | 'global';
  botId?: number | string;
  workspaceId?: number | string;
  /** Owner scope for the global overview (e.g. "user:1" / "org:anacme"). */
  owner?: string;
  /** Optional "locate source" handler (e.g. open the workspace file/session). */
  onLocateItem?: (item: ScheduleOverviewItem) => void;
  /** Optional handler to jump to the matching automation rule when a Bot automation item is located. */
  onOpenAutomation?: (item: ScheduleOverviewItem) => void;
}

const SOURCE_ICON: Record<ScheduleSource, ComponentType<{ className?: string }>> = {
  bot_automation: BotIcon,
  workspace_schedule: CalendarClock,
  managed_task: ClipboardList,
  agent_native: Sparkles,
  project_system: ServerCog,
};

type TranslateFn = (key: string, options?: Record<string, unknown>) => string;

function formatTime(value: string | null | undefined, fallback: string): string {
  if (!value) return fallback;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}

function statusClass(status: string): string {
  switch (status) {
    case 'active':
      return 'bg-success/10 text-success';
    case 'running':
      return 'bg-info/10 text-info';
    case 'failed':
      return 'bg-destructive/10 text-destructive-text';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

function runStatusClass(status: string): string {
  switch (status) {
    case 'success':
      return 'bg-success/10 text-success';
    case 'failed':
    case 'blocked':
    case 'rate_limited':
    case 'concurrency_limited':
    case 'budget_exceeded':
      return 'bg-destructive/10 text-destructive-text';
    case 'running':
    case 'queued':
      return 'bg-info/10 text-info';
    default:
      return 'bg-muted text-muted-foreground';
  }
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function itemDisplayName(item: ScheduleOverviewItem, t: TranslateFn): string {
  if (item.source === 'project_system' && item.kind) {
    return t(`overview.systemKinds.${item.kind}`, { defaultValue: item.name });
  }
  const name = item.name?.trim();
  if (name) return name;
  if (item.schedule_kind === 'once') return t('list.onceLabel');
  return item.expression || `#${item.source_id}`;
}

function itemExpression(item: ScheduleOverviewItem, t: TranslateFn): string {
  if (item.schedule_kind === 'once' && item.expression) {
    const d = new Date(item.expression);
    if (!Number.isNaN(d.getTime())) return d.toLocaleString();
  }
  if (item.expression) return item.expression;
  return t(`overview.triggers.${item.trigger_kind}`, { defaultValue: item.trigger_kind });
}

function toWorkspaceSchedule(item: ScheduleOverviewItem): WorkspaceSchedule {
  const isOnce = item.schedule_kind === 'once';
  return {
    id: Number(item.source_id),
    session_id: item.session_id ?? 0,
    name: item.name,
    default_message: item.description ?? '',
    schedule_type: isOnce ? 'once' : 'cron',
    action_kind: item.action_kind === 'autonomous_discovery' ? 'autonomous_discovery' : 'agent_message',
    cron_expr: isOnce ? '' : (item.expression ?? ''),
    run_at: isOnce ? (item.expression ?? null) : null,
    enabled: item.enabled,
    fired_at: null,
    last_run_at: item.last_run_at,
    created_at: item.created_at ?? '',
    updated_at: item.updated_at ?? '',
  };
}

function toGlobalSchedule(item: ScheduleOverviewItem): GlobalSchedule {
  return {
    ...toWorkspaceSchedule(item),
    next_run_at: item.next_run_at,
    workspace_name: item.workspace_name ?? '',
    workspace_status: '',
  };
}

function StatCard({
  label,
  value,
  tone,
  testId,
}: {
  label: string;
  value: number;
  tone?: string;
  testId: string;
}) {
  return (
    <div
      className="rounded-md border border-warm-border bg-warm-surface p-2"
      data-testid={testId}
    >
      <div className="text-[11px] text-warm-text-muted">{label}</div>
      <div className={cn('text-base font-semibold tabular-nums text-warm-text', tone)}>
        {value}
      </div>
    </div>
  );
}

function WorkspaceScheduleActions({
  item,
  onEdit,
  onHistory,
}: {
  item: ScheduleOverviewItem;
  onEdit: () => void;
  onHistory: () => void;
}) {
  const { t } = useTranslation('schedules');
  const workspaceId = item.session_id ?? 0;
  const { toggle, trigger, remove } = useScheduleMutations(workspaceId);
  const scheduleId = Number(item.source_id);
  if (workspaceId <= 0 || !Number.isFinite(scheduleId)) return null;

  const handleToggle = (enabled: boolean) => {
    toggle.mutate(
      { scheduleId, enabled },
      {
        onSuccess: () =>
          toast.success(enabled ? t('overview.toasts.enabled') : t('overview.toasts.disabled')),
        onError: (err) => toast.error(`${t('overview.toasts.toggleFailed')}: ${errorText(err)}`),
      },
    );
  };

  const handleTrigger = () => {
    trigger.mutate(scheduleId, {
      onSuccess: () => toast.success(t('overview.toasts.triggered')),
      onError: (err) => toast.error(`${t('overview.toasts.triggerFailed')}: ${errorText(err)}`),
    });
  };

  const handleDelete = async () => {
    const ok = await confirm({
      title: t('overview.confirmDeleteTitle'),
      description: t('overview.confirmDeleteDesc'),
      confirmText: t('overview.actions.delete'),
      destructive: true,
    });
    if (!ok) return;
    remove.mutate(scheduleId, {
      onSuccess: () => toast.success(t('overview.toasts.deleted')),
      onError: (err) => toast.error(`${t('overview.toasts.deleteFailed')}: ${errorText(err)}`),
    });
  };

  return (
    <>
      {item.capabilities.can_toggle && (
        <Switch
          checked={item.enabled}
          onCheckedChange={handleToggle}
          disabled={toggle.isPending}
          aria-label={t(item.enabled ? 'overview.actions.disable' : 'overview.actions.enable')}
        />
      )}
      {item.capabilities.can_trigger && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.trigger')}
          title={t('overview.actions.trigger')}
          disabled={trigger.isPending}
          onClick={handleTrigger}
        >
          <Play className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_view_history && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.history')}
          title={t('overview.actions.history')}
          onClick={onHistory}
        >
          <History className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_edit && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.edit')}
          title={t('overview.actions.edit')}
          onClick={onEdit}
        >
          <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_delete && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
          aria-label={t('overview.actions.delete')}
          title={t('overview.actions.delete')}
          disabled={remove.isPending}
          onClick={() => void handleDelete()}
        >
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
    </>
  );
}

function BotAutomationActions({
  item,
  botId,
  canEdit,
  historyOpen,
  onEdit,
  onHistory,
}: {
  item: ScheduleOverviewItem;
  botId: number | string;
  canEdit: boolean;
  historyOpen: boolean;
  onEdit: () => void;
  onHistory: () => void;
}) {
  const { t } = useTranslation('schedules');
  const automationId = Number(item.source_id);
  const enableMutation = useSetBotAutomationEnabled(botId);
  const triggerMutation = useTriggerBotAutomation(botId);
  const deleteMutation = useDeleteBotAutomation(botId);

  const handleToggle = (enabled: boolean) => {
    enableMutation.mutate(
      { automationId, enabled },
      {
        onSuccess: () =>
          toast.success(enabled ? t('overview.toasts.enabled') : t('overview.toasts.disabled')),
        onError: (err) => toast.error(`${t('overview.toasts.toggleFailed')}: ${errorText(err)}`),
      },
    );
  };

  const handleTrigger = () => {
    triggerMutation.mutate(
      { automationId },
      {
        onSuccess: () => toast.success(t('overview.toasts.triggered')),
        onError: (err) => toast.error(`${t('overview.toasts.triggerFailed')}: ${errorText(err)}`),
      },
    );
  };

  const handleDelete = async () => {
    const ok = await confirm({
      title: t('overview.confirmDeleteTitle'),
      description: t('overview.confirmDeleteDesc'),
      confirmText: t('overview.actions.delete'),
      destructive: true,
    });
    if (!ok) return;
    deleteMutation.mutate(automationId, {
      onSuccess: () => toast.success(t('overview.toasts.deleted')),
      onError: (err) => toast.error(`${t('overview.toasts.deleteFailed')}: ${errorText(err)}`),
    });
  };

  return (
    <>
      {item.capabilities.can_toggle && (
        <Switch
          checked={item.enabled}
          onCheckedChange={handleToggle}
          disabled={enableMutation.isPending}
          aria-label={t(item.enabled ? 'overview.actions.disable' : 'overview.actions.enable')}
        />
      )}
      {item.capabilities.can_trigger && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.trigger')}
          title={t('overview.actions.trigger')}
          disabled={triggerMutation.isPending}
          onClick={handleTrigger}
        >
          <Play className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_view_history && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.history')}
          title={t('overview.actions.history')}
          aria-expanded={historyOpen}
          onClick={onHistory}
        >
          <History className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_edit && canEdit && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground"
          aria-label={t('overview.actions.edit')}
          title={t('overview.actions.edit')}
          onClick={onEdit}
        >
          <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
      {item.capabilities.can_delete && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground hover:text-destructive-text"
          aria-label={t('overview.actions.delete')}
          title={t('overview.actions.delete')}
          disabled={deleteMutation.isPending}
          onClick={() => void handleDelete()}
        >
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      )}
    </>
  );
}

function BotAutomationRunsList({
  botId,
  automationId,
}: {
  botId: number | string;
  automationId: number;
}) {
  const { t } = useTranslation('schedules');
  const { data, isLoading } = useBotAutomationRuns(botId, automationId, { enabled: true });
  const runs = useMemo(
    () => [...(data ?? [])].sort((a, b) => b.id - a.id).slice(0, 10),
    [data],
  );
  return (
    <div
      className="flex flex-col gap-1 rounded-md bg-muted p-2 text-[11px]"
      data-testid="bot-automation-runs"
    >
      {isLoading ? (
        <span className="text-muted-foreground">{t('overview.loading')}</span>
      ) : runs.length === 0 ? (
        <span className="text-muted-foreground">{t('history.empty')}</span>
      ) : (
        runs.map((run) => (
          <div key={run.id} className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono tabular-nums text-muted-foreground">#{run.id}</span>
            <span className={cn('rounded px-1 py-px', runStatusClass(run.status))}>
              {t(`bots:automation.runStatus.${run.status}`, { defaultValue: run.status })}
            </span>
            <span className="text-muted-foreground">
              {t(`bots:automation.triggerType.${run.trigger_type}`, { defaultValue: run.trigger_type })}
            </span>
            <span className="ml-auto text-muted-foreground">
              {formatTime(run.created_at, '')}
            </span>
            {run.error && (
              <span className="w-full text-destructive-text">{run.error}</span>
            )}
          </div>
        ))
      )}
    </div>
  );
}

function isSystemScopeItem(item: ScheduleOverviewItem): boolean {
  if (item.scope === 'system') return true;
  return (
    item.source === 'project_system' &&
    item.bot_id == null &&
    item.project_id == null &&
    item.session_id == null
  );
}

function ItemOwnership({ item }: { item: ScheduleOverviewItem }) {
  const { t } = useTranslation('schedules');
  const systemScope = isSystemScopeItem(item);
  const hasBot = item.bot_id != null;
  const hasProject = item.project_id != null;
  const hasWorkspace = item.session_id != null;
  if (!systemScope && !hasBot && !hasProject && !hasWorkspace) return null;

  return (
    <div
      className="flex flex-wrap items-center gap-1.5 text-[11px]"
      data-testid={`schedule-item-ownership-${item.key}`}
    >
      {systemScope ? (
        <>
          <span
            className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 font-medium text-foreground"
            data-testid={`schedule-item-system-scope-${item.key}`}
          >
            <ServerCog className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
            {t('overview.fields.systemScope')}
          </span>
          <span className="text-muted-foreground">{t('overview.systemScopeHint')}</span>
        </>
      ) : null}
      {hasBot ? (
        <span className="inline-flex min-w-0 items-center gap-1 rounded bg-brand-soft px-1.5 py-0.5 text-brand">
          <BotIcon className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span className="shrink-0">{t('overview.fields.ownedBot')}</span>
          <Link
            to="/bots/$id"
            params={{ id: String(item.bot_id) }}
            className="min-w-0 truncate font-medium hover:underline"
            data-testid={`schedule-item-bot-link-${item.key}`}
          >
            {item.bot_name || `#${item.bot_id}`}
          </Link>
        </span>
      ) : null}
      {hasProject ? (
        <span className="inline-flex min-w-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-muted-foreground">
          <FolderKanban className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span className="shrink-0">{t('overview.fields.ownedProject')}</span>
          <Link
            to="/projects/$id"
            params={{ id: String(item.project_id) }}
            className="min-w-0 truncate font-medium text-foreground hover:underline"
            data-testid={`schedule-item-project-link-${item.key}`}
          >
            {item.project_name || `#${item.project_id}`}
          </Link>
        </span>
      ) : null}
      {hasWorkspace ? (
        <span className="inline-flex min-w-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-muted-foreground">
          <MessageSquareText className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span className="shrink-0">{t('overview.fields.ownedWorkspace')}</span>
          <Link
            to="/sessions/$sessionId"
            params={{ sessionId: String(item.session_id) }}
            className="min-w-0 truncate font-medium text-foreground hover:underline"
            data-testid={`schedule-item-session-link-${item.key}`}
          >
            {item.workspace_name || `#${item.session_id}`}
          </Link>
        </span>
      ) : null}
    </div>
  );
}

function ScheduleItemCard({
  item,
  botId,
  automation,
  onLocateItem,
  onOpenAutomation,
}: {
  item: ScheduleOverviewItem;
  botId?: number | string;
  automation: BotAutomation | null;
  onLocateItem?: (item: ScheduleOverviewItem) => void;
  onOpenAutomation?: (item: ScheduleOverviewItem) => void;
}) {
  const { t } = useTranslation('schedules');
  const [editOpen, setEditOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [runsOpen, setRunsOpen] = useState(false);

  const name = itemDisplayName(item, t);
  const kindLabel = t(`overview.kinds.${item.schedule_kind}`, {
    defaultValue: item.schedule_kind,
  });
  const triggerLabel = t(`overview.triggers.${item.trigger_kind}`, {
    defaultValue: item.trigger_kind,
  });
  const expression = itemExpression(item, t);

  const isWorkspaceManaged =
    !item.capabilities.read_only &&
    item.capabilities.manageable_by === 'workspace' &&
    item.session_id != null;
  const isBotManaged =
    !item.capabilities.read_only &&
    item.capabilities.manageable_by === 'bot' &&
    botId != null;
  const reason = item.capabilities.read_only_reason;
  const canLocate =
    item.source === 'bot_automation'
      ? !!onOpenAutomation
      : !!onLocateItem &&
        ((item.source === 'agent_native' && !!item.storage_path) ||
          (item.source === 'project_system' && item.project_id != null));

  const handleLocate = () => {
    if (item.source === 'bot_automation') {
      onOpenAutomation?.(item);
      return;
    }
    onLocateItem?.(item);
  };

  return (
    <article
      className="flex flex-col gap-1.5 rounded-md border border-warm-border bg-warm-surface p-2 text-xs"
      data-testid={`schedule-item-${item.key}`}
    >
      <div className="flex items-start gap-1.5">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="truncate font-medium text-foreground">{name}</span>
            <span className={cn('rounded px-1 py-px text-[11px]', statusClass(item.status))}>
              {t(`overview.status.${item.status}`, { defaultValue: item.status })}
            </span>
            {item.capabilities.read_only && (
              <span className="inline-flex items-center gap-1 rounded bg-muted px-1 py-px text-[11px] text-muted-foreground">
                <Lock className="h-3 w-3" aria-hidden="true" />
                {t('overview.readOnly')}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
            <span className="rounded bg-brand-soft px-1 py-px text-brand">{kindLabel}</span>
            <span className="break-all font-mono text-foreground">{expression}</span>
            <span>· {triggerLabel}</span>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          {isWorkspaceManaged && (
            <WorkspaceScheduleActions
              item={item}
              onEdit={() => setEditOpen(true)}
              onHistory={() => setHistoryOpen(true)}
            />
          )}
          {isBotManaged && botId != null && (
            <BotAutomationActions
              item={item}
              botId={botId}
              canEdit={!!automation}
              historyOpen={runsOpen}
              onEdit={() => setEditOpen(true)}
              onHistory={() => setRunsOpen((v) => !v)}
            />
          )}
          {canLocate && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="h-7 w-7 text-muted-foreground"
              aria-label={t('overview.actions.locate')}
              title={t('overview.actions.locate')}
              onClick={handleLocate}
            >
              <LocateFixed className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          )}
        </div>
      </div>

      <ItemOwnership item={item} />

      {item.description && (
        <p className="whitespace-pre-wrap text-[11px] text-muted-foreground">
          {item.description}
        </p>
      )}
      {item.action_summary && (
        <p className="text-[11px] text-muted-foreground">
          <span className="text-foreground">{t('overview.fields.action')}:</span>{' '}
          {item.action_summary}
        </p>
      )}

      <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
        <span>
          {t('overview.fields.nextRun')}: {formatTime(item.next_run_at, t('overview.never'))}
        </span>
        <span>
          {t('overview.fields.lastRun')}: {formatTime(item.last_run_at, t('overview.never'))}
        </span>
        {item.last_run_status && (
          <span>
            {t('overview.fields.lastStatus')}:{' '}
            {t(`bots:automation.runStatus.${item.last_run_status}`, {
              defaultValue: item.last_run_status,
            })}
          </span>
        )}
      </div>

      {(item.engine || item.agent_session_id || item.storage_path) && (
        <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
          {item.engine && (
            <span>
              {t('overview.fields.engine')}: {item.engine}
            </span>
          )}
          {item.agent_session_id && (
            <span>
              {t('overview.fields.session')}:{' '}
              <span className="font-mono">{item.agent_session_id}</span>
            </span>
          )}
          {item.storage_path && (
            <span>
              {t('overview.fields.storagePath')}:{' '}
              <span className="break-all font-mono">{item.storage_path}</span>
            </span>
          )}
        </div>
      )}

      {item.capabilities.read_only && reason && (
        <p className="text-[11px] text-muted-foreground">
          {t(`overview.readOnlyReason.${reason}`, { defaultValue: reason })}
        </p>
      )}
      {item.last_error && (
        <p className="text-[11px] text-destructive-text">{item.last_error}</p>
      )}

      {isBotManaged && runsOpen && botId != null && (
        <BotAutomationRunsList botId={botId} automationId={Number(item.source_id)} />
      )}

      {editOpen && isWorkspaceManaged && item.session_id != null && (
        <ScheduleFormDialog
          open
          onOpenChange={setEditOpen}
          workspaceId={item.session_id}
          schedule={toWorkspaceSchedule(item)}
        />
      )}
      {historyOpen && isWorkspaceManaged && (
        <ScheduleHistoryDrawer
          open
          onOpenChange={setHistoryOpen}
          schedule={toGlobalSchedule(item)}
        />
      )}
      {editOpen && isBotManaged && botId != null && automation && (
        <BotAutomationDialog
          open
          onOpenChange={setEditOpen}
          botId={botId}
          automation={automation}
        />
      )}
    </article>
  );
}

export function ScheduleOverviewPanel({
  scope,
  botId,
  workspaceId,
  owner,
  onLocateItem,
  onOpenAutomation,
}: ScheduleOverviewPanelProps) {
  const { t } = useTranslation('schedules');
  const id = scope === 'bot' ? botId : scope === 'workspace' ? workspaceId : 'global';
  const { data, isLoading, isError, error, refetch, isFetching } = useScheduleOverview(
    scope,
    id,
    scope === 'global' ? owner : undefined,
  );
  const { data: automations } = useBotAutomations(scope === 'bot' ? botId : undefined);
  const { data: globalAutomations } = useGlobalAutomations(
    scope === 'global' ? owner : undefined,
    { enabled: scope === 'global' },
  );

  const automationById = useMemo(() => {
    const map = new Map<number, BotAutomation>();
    for (const auto of automations ?? []) map.set(auto.id, auto);
    for (const auto of globalAutomations ?? []) map.set(auto.id, auto);
    return map;
  }, [automations, globalAutomations]);

  const stats = data?.stats ?? { total: 0, enabled: 0, upcoming: 0, failed: 0 };
  const groups = data?.groups ?? [];

  return (
    <div className="flex flex-col gap-4" data-testid="schedule-overview-panel">
      <div className="flex items-start gap-2">
        <div className="grid min-w-0 flex-1 grid-cols-2 gap-2">
          <StatCard
            label={t('overview.stats.total')}
            value={stats.total}
            testId="schedule-stat-total"
          />
          <StatCard
            label={t('overview.stats.enabled')}
            value={stats.enabled}
            tone="text-success"
            testId="schedule-stat-enabled"
          />
          <StatCard
            label={t('overview.stats.upcoming')}
            value={stats.upcoming}
            tone="text-info"
            testId="schedule-stat-upcoming"
          />
          <StatCard
            label={t('overview.stats.failed')}
            value={stats.failed}
            tone={stats.failed > 0 ? 'text-destructive-text' : undefined}
            testId="schedule-stat-failed"
          />
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-8 w-8 shrink-0 text-muted-foreground"
          aria-label={t('overview.refresh')}
          title={t('overview.refresh')}
          disabled={isFetching}
          onClick={() => void refetch()}
        >
          <RefreshCw
            className={cn('h-3.5 w-3.5', isFetching && 'animate-spin')}
            aria-hidden="true"
          />
        </Button>
      </div>

      {isLoading && (
        <p className="text-xs text-muted-foreground" data-testid="schedule-overview-loading">
          {t('overview.loading')}
        </p>
      )}

      {isError && (
        <div
          className="flex flex-col items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-3 text-xs"
          data-testid="schedule-overview-error"
        >
          <p className="text-destructive-text">
            {t('overview.loadFailed')}: {errorText(error)}
          </p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 text-xs"
            onClick={() => void refetch()}
          >
            {t('overview.retry')}
          </Button>
        </div>
      )}

      {!isLoading && !isError && groups.length === 0 && (
        <div
          className="rounded-md border border-dashed p-4 text-center text-xs text-muted-foreground"
          data-testid="schedule-overview-empty"
        >
          <AlarmClock className="mx-auto mb-1 h-4 w-4" aria-hidden="true" />
          <p className="font-medium text-foreground">{t('overview.empty')}</p>
          <p className="mt-0.5">{t('overview.emptyHint')}</p>
        </div>
      )}

      {!isLoading &&
        !isError &&
        groups.map((group) => {
          const Icon = SOURCE_ICON[group.source] ?? Clock;
          return (
            <section
              key={group.source}
              className="flex flex-col gap-1.5"
              data-testid={`schedule-group-${group.source}`}
            >
              <h3 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <Icon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                {t(`overview.sources.${group.source}`, { defaultValue: group.source })}
                <span className="rounded bg-muted px-1 py-px font-mono text-[11px] font-normal tabular-nums text-muted-foreground">
                  {group.count}
                </span>
              </h3>
              <div className="flex flex-col gap-1.5">
                {group.items.map((item) => (
                  <ScheduleItemCard
                    key={item.key}
                    item={item}
                    botId={scope === 'bot' ? botId : item.bot_id}
                    automation={automationById.get(Number(item.source_id)) ?? null}
                    onLocateItem={onLocateItem}
                    onOpenAutomation={onOpenAutomation}
                  />
                ))}
              </div>
            </section>
          );
        })}
    </div>
  );
}
