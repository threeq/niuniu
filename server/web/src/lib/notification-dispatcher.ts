/**
 * Extension contract — workspace-targeted toast events:
 *
 *   When adding a new workspace event that pops a toast or plays a sound,
 *   the emitter MUST attach `should_alert_user_ids: number[]` to `extra`
 *   (the deduped union of creator + linked-issue assignees, computed
 *   server-side via WorkspaceService.AlertableUserIDs). The single gate
 *   in handleToast() below uses that array to honor the user's
 *   alertScope setting. Events lacking the field default to NO alert
 *   under alertScope='mine' — this is the safe default and steers
 *   future contributors toward following this contract.
 */
import { createElement, type ReactNode } from 'react';
import type { QueryClient } from '@tanstack/react-query';
import type { NavigateOptions } from '@tanstack/react-router';
import { toast } from 'sonner';
import i18n from '@/i18n';
import { router } from '@/router';
import { playNotificationSound } from '@/lib/notification-sound';
import { useNotificationSettings } from '@/stores/notification-settings-store';
import { useAuthStore } from '@/stores/auth-store';

export interface Notification {
  topic: string;
  action: string;
  id?: number;
  extra?: Record<string, unknown>;
}

type QueryKeyMapper = (n: Notification) => (string | number | undefined)[][];

const INVALIDATION_MAP: Record<string, QueryKeyMapper> = {
  workspace: (n) => {
    const base = [['workspaces'], ['workspace', String(n.id)], ['schedule-overview']];
    if (n.action === 'created' || n.action === 'deleted') {
      base.push(['workspace-tree-groups']);
      // A new/removed workspace changes the set the lazy git badges cover, so
      // refresh sidebar-git too (it is not under the ['workspaces'] prefix).
      base.push(['sidebar-git']);
    }
    if (n.action === 'archived' || n.action === 'deleted') {
      base.push(['workspaces', 'archived']);
      base.push(['workspace', 'by-issue']);
    }
    return base;
  },
  diff: (n) => [['workspace', String(n.id), 'diff']],
  git_status: (n) => [
    ['workspace-changes-summary', String(n.id)],
    ['workspace-worktree-status', String(n.id)],
    // Refresh the sidebar's lazy git badges (方案 B). Separate key prefix so the
    // whole workspace list is not refetched, and so bg_task events (which touch
    // ['workspaces']) don't trigger this O(N) recompute.
    ['sidebar-git'],
  ],
  project: (n) => {
    if (n.action === 'learnings_updated' && n.id) {
      return [['project-learnings', n.id]]
    }
    return [['projects']]
  },
  kanban: () => [['issues'], ['all-issues']],
  schedule: (n) => [['schedules'], ['workspace-schedules', String(n.id)], ['schedule-overview']],
  queue: (n) => [['workspace', String(n.id), 'queue']],
  pinned: (n) => [['pinned-messages', String(n.id)]],
  workspace_bg_task: () => [['workspaces'], ['schedule-overview']],
  // Integration-source health (#744): refresh both source lists so the health
  // light reflects the auto-disable / drift / recovery.
  integration_health: () => [['external-providers'], ['data-sources']],
  // Intake binding delivery health (design §12): refresh the binding list and
  // the mission-control panel so a new failure streak is visible immediately.
  intake_health: () => [['mission-control'], ['intake-sources']],
  // Egress data-governance alert (#747): refresh the activity feed so the
  // flagged row (and its oversize marker) appears.
  egress_alert: () => [['integration-activity']],
  // Sandbox operation-function anomaly (#739): refresh the function list (the
  // observation counter moved) and the call audit, so the owner lands on the
  // request trail the alert is telling them to read.
  function_anomaly: () => [['operation-functions']],
  // Team-edition integration approvals (issue #741): a request raised/decided/
  // escalated/invalidated refreshes both the org queue and the "mine" view.
  integration_approval: () => [['org-integration-approvals'], ['me-integration-approvals']],
  // Model token budget crossed a threshold: refresh the budget snapshot and
  // every usage view so the numbers the toast is talking about are current.
  model_budget: () => [['model-budget'], ['model-usage']],
};

export type ToastTarget =
  | { type: 'workspace'; id: number }
  | { type: 'project'; id: number };

export function targetRoute(t: ToastTarget): NavigateOptions {
  switch (t.type) {
    case 'workspace':
      return { to: '/workspaces/$id', params: { id: String(t.id) } };
    case 'project':
      return { to: '/projects/$id', params: { id: String(t.id) } };
    default: {
      const _exhaustive: never = t;
      return _exhaustive;
    }
  }
}

function navigateToTarget(t: ToastTarget) {
  router.navigate(targetRoute(t));
}

function workspaceTarget(id: number | undefined): ToastTarget | undefined {
  return id != null ? { type: 'workspace', id } : undefined;
}

type GroupKey = string;
const groupKey = (t: ToastTarget): GroupKey => `${t.type}:${t.id}`;

const groupToToastIds = new Map<GroupKey, Set<string>>();
let toastSeq = 0;

function dismissGroup(key: GroupKey) {
  const set = groupToToastIds.get(key);
  if (!set) return;
  for (const id of set) toast.dismiss(id);
  groupToToastIds.delete(key);
}

// Vite dev：HMR 重载时 module 被重新执行，groupToToastIds 重置为空 Map，
// 但已弹出的 sonner toast 仍存活在 DOM/sonner internal state 里。
// dispose 钩子在旧 module 卸载前主动 dismiss 残留 toast，避免开发期出现
// "点击 toast 不能批量关闭，因为 group set 已经丢"的诡异现象。
//
// Best-effort：本钩子只关掉 HMR 边界**之前**已弹出的 toast；如果用户在
// HMR 后才点击某条旧 toast，该 toast 的 group 映射已不在新 module 的 Map 里，
// 此时点击只会关掉单条（退化为现状），不会批量关闭。生产环境无 HMR，无影响。
//
// vitest 测试环境下 import.meta.hot 为 undefined，整段被跳过。
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    for (const set of groupToToastIds.values()) {
      for (const id of set) toast.dismiss(id);
    }
    groupToToastIds.clear();
  });
}

const TOAST_STATUS_SET = new Set(['needs_review', 'attention', 'failed']);

function notifySound() {
  const { soundEnabled, soundName, volume } = useNotificationSettings.getState();
  if (soundEnabled) {
    playNotificationSound(soundName, volume);
  }
}

function notifyToast(
  level: 'info' | 'success' | 'error',
  message: string,
  duration: number,
  target?: ToastTarget,
) {
  const { toastEnabled } = useNotificationSettings.getState();
  if (!toastEnabled) return;

  if (!target) {
    toast[level](message, { duration });
    return;
  }

  const key = groupKey(target);
  const toastId = `toast-${++toastSeq}`;
  let set = groupToToastIds.get(key);
  if (!set) {
    set = new Set();
    groupToToastIds.set(key, set);
  }
  set.add(toastId);

  const handleClick = () => {
    navigateToTarget(target);
    dismissGroup(key);
  };

  const cleanup = () => {
    const s = groupToToastIds.get(key);
    if (!s) return;
    s.delete(toastId);
    if (s.size === 0) groupToToastIds.delete(key);
  };

  const node: ReactNode = createElement(
    'span',
    { onClick: handleClick, className: 'block w-full cursor-pointer' },
    message,
  );

  toast[level](node, {
    id: toastId,
    duration,
    onDismiss: cleanup,
    onAutoClose: cleanup,
  });
}

function shouldAlert(n: Notification): boolean {
  const { alertScope } = useNotificationSettings.getState();
  if (alertScope === 'none') return false;
  if (alertScope === 'all')  return true;

  // 'mine': trust the event-embedded ID list.
  const me = useAuthStore.getState().user?.id;
  const ids = (n.extra as Record<string, unknown> | undefined)?.should_alert_user_ids;
  if (!Array.isArray(ids)) {
    if (import.meta.env.DEV) {
      console.warn(
        `[notify] ${n.topic}.${n.action} (id=${n.id ?? '?'}) missing extra.should_alert_user_ids; ` +
        `silently muted under alertScope='mine'. Server-side emitter must enrich via WorkspaceService.AlertableUserIDs.`,
      );
    }
    return false;
  }
  if (me == null) return false;
  return (ids as number[]).includes(me);
}

// Budget events are deduped per period (and per project for soft caps). The
// server also dedupes within its process, but a reconnect or a server restart
// can redeliver the same event — repeating the toast would train the user to
// ignore it, so the client keeps its own set for the session.
const seenModelBudgetKeys = new Set<string>();

function budgetKey(n: Notification): string {
  const extra = (n.extra as Record<string, unknown>) ?? {};
  const period = typeof extra.period === 'string' ? extra.period : '';
  const projectId =
    n.action === 'project_warning' && extra.project_id != null
      ? String(extra.project_id)
      : '';
  return `${n.action}:${period}:${projectId}`;
}

function handleToast(n: Notification) {
  // Integration-source health (#744) is owner-scoped by the hub, not gated by
  // the workspace alertScope contract, so it toasts independently.
  if (n.topic === 'integration_health') {
    const extra = (n.extra as Record<string, unknown>) ?? {};
    const name = typeof extra.name === 'string' ? extra.name : '';
    if (n.action === 'recovered') {
      toast.success(i18n.t('settings:integrations.health.toastRecovered', { name }));
    } else if (n.action === 'drift') {
      toast.warning(i18n.t('settings:integrations.health.toastDrift', { name }));
    } else {
      toast.error(i18n.t('settings:integrations.health.toastAutoDisabled', { name }));
    }
    return;
  }

  // Intake delivery health (design §12): three consecutive 401/400 or an IMAP
  // login rejection. The reason is localized from the alert's reason_code, so
  // the toast never carries server prose (and never any secret/body).
  if (n.topic === 'intake_health') {
    const extra = (n.extra as Record<string, unknown>) ?? {};
    const name = typeof extra.name === 'string' ? extra.name : '';
    const reasonCode = typeof extra.reason_code === 'string' ? extra.reason_code : '';
    toast.warning(
      i18n.t('intake:missionControl.sourceAlertToast', {
        name,
        reason: i18n.t(`intake:missionControl.sourceAlert.${reasonCode}`, {
          defaultValue: reasonCode,
        }),
      }),
    );
    return;
  }

  // Egress alert (#747): an outbound integration write was flagged (oversize
  // body or a sensitive-pattern hit). Owner-scoped by the hub, warn-only in the
  // personal edition — always a warning toast, never a refusal.
  if (n.topic === 'egress_alert') {
    const extra = (n.extra as Record<string, unknown>) ?? {};
    const provider = typeof extra.provider === 'string' ? extra.provider : '';
    toast.warning(
      i18n.t('settings:integrations.activity.oversizeToast', { provider }),
    );
    return;
  }

  // Sandbox function anomaly (#739): an AI-authored function misbehaved while
  // still inside its first-run observation window. Warning, not refusal — the
  // call was already recorded and the window is what makes it reviewable.
  if (n.topic === 'function_anomaly') {
    const extra = (n.extra as Record<string, unknown>) ?? {};
    const name = typeof extra.function === 'string' ? extra.function : '';
    const provider = typeof extra.provider === 'string' ? extra.provider : '';
    toast.warning(
      i18n.t('settings:integrations.functions.anomalyToast', { function: name, provider }),
    );
    return;
  }

  // Model token budget (design §9.3/§10.3): the owner hard cap was hit, or a
  // project soft cap was crossed. Owner-scoped by the hub, so the workspace
  // alertScope contract does not apply. Deduped per period.
  if (n.topic === 'model_budget') {
    const extra = (n.extra as Record<string, unknown>) ?? {};
    const key = budgetKey(n);
    if (seenModelBudgetKeys.has(key)) return;
    seenModelBudgetKeys.add(key);
    const period = typeof extra.period === 'string' ? extra.period : '';
    const used = Number(extra.used ?? 0);
    const limit = Number(extra.limit ?? 0);
    if (n.action === 'project_warning') {
      toast.warning(
        i18n.t('settings:models.budget.projectWarningToast', {
          project: extra.project_id != null ? String(extra.project_id) : '',
          used,
          limit,
        }),
      );
    } else {
      toast.error(
        i18n.t('settings:models.budget.exceededToast', {
          period,
          used,
          limit,
        }),
      );
    }
    return;
  }

  if (n.topic !== 'workspace') return;
  if (!shouldAlert(n)) return;     // ← single gate; covers all workspace events

  const status = (n.extra as Record<string, unknown>)?.status as string | undefined;
  const target = workspaceTarget(n.id);
  if (!target) return;

  if (n.action === 'status_changed' && status && TOAST_STATUS_SET.has(status)) {
    notifyToast('info', `Workspace !${n.id}: ${status}`, 5000, target);
    notifySound();
    return;
  }
  if (n.action === 'agent_done') {
    if (status === 'attention') {
      notifyToast('error', i18n.t('common:notifications.agentAttention', { id: n.id }), 5000, target);
    } else {
      notifyToast('success', i18n.t('common:notifications.agentDone', { id: n.id }), 5000, target);
    }
    notifySound();
  }
}

/** Internal: reset module state for tests. Do not call from app code. */
export function __resetForTests() {
  if (import.meta.env.MODE !== 'test') {
    throw new Error('__resetForTests is for vitest only');
  }
  groupToToastIds.clear();
  seenModelBudgetKeys.clear();
  toastSeq = 0;
}

export function dispatchNotification(queryClient: QueryClient, n: Notification) {
  if (n.topic === 'ping') return;

  // When a workspace is deleted, remove its queries from cache instead of
  // invalidating (which would trigger a refetch of a resource that no longer
  // exists, causing 404 errors).
  if (n.topic === 'workspace' && (n.action === 'deleted' || n.action === 'archived') && n.id != null) {
    const id = String(n.id);
    queryClient.cancelQueries({ queryKey: ['workspace', id] });
    queryClient.cancelQueries({ queryKey: ['workspace-tree-groups', id] });
    queryClient.removeQueries({ queryKey: ['workspace', id] });
    queryClient.removeQueries({ queryKey: ['workspace-tree-groups', id] });
    queryClient.invalidateQueries({ queryKey: ['workspaces'] });
    queryClient.invalidateQueries({ queryKey: ['workspaces', 'archived'] });
    queryClient.invalidateQueries({ queryKey: ['workspace', 'by-issue'] });
    queryClient.invalidateQueries({ queryKey: ['workspace-tree-groups'] });
    handleToast(n);
    return;
  }

  if (n.topic === 'workspace') {
    // Bot task lists embed workspace-derived status/activity, so keep them in
    // sync whenever any workspace event lands.
    queryClient.invalidateQueries({ queryKey: ['bots'] });
    queryClient.invalidateQueries({ queryKey: ['bot-tasks'] });
    queryClient.invalidateQueries({ queryKey: ['bot-task'] });
  }

  const mapper = INVALIDATION_MAP[n.topic];
  if (mapper) {
    const keys = mapper(n);
    for (const key of keys) {
      queryClient.invalidateQueries({ queryKey: key });
    }
  }

  handleToast(n);
}
