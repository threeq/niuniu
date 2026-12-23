import type {
  BotActionSpec,
  BotAutomation,
  BotAutomationActionType,
  BotAutomationLimits,
  BotAutomationScheduleType,
  BotScheduleSpec,
  BotTriggerSpec,
} from '@/types/bot';

function truncate(value: string, max = 60): string {
  const trimmed = value.trim();
  if (trimmed.length <= max) return trimmed;
  return `${trimmed.slice(0, max)}…`;
}

export function automationScheduleSummary(
  automation: BotAutomation,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const spec = automation.schedule_spec ?? {};
  switch (spec.type) {
    case 'hourly':
      return t('automation.summary.hourly', { interval: spec.interval ?? 1 });
    case 'daily':
      return t('automation.summary.daily', { time: spec.time || '09:00' });
    case 'weekdays':
      return t('automation.summary.weekdays', { time: spec.time || '09:00' });
    case 'weekly':
      return t('automation.summary.weekly', { time: spec.time || '09:00' });
    case 'cron':
      return t('automation.summary.cron', { cron: spec.cron || '' });
    case 'rrule':
      return t('automation.summary.rrule', { rrule: spec.rrule || '' });
    default:
      return t('automation.summary.noSchedule');
  }
}

export function automationTriggerSummary(
  automation: BotAutomation,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const spec = automation.trigger_spec ?? {};
  const events = spec.events ?? [];
  const categories = spec.categories ?? [];
  if (spec.type === 'webhook') return t('automation.summary.webhook');
  if (spec.type === 'all') return t('automation.summary.all');
  if (events.length > 0 || categories.length > 0) {
    const list = [...events, ...categories];
    return t('automation.summary.event', { events: list.join(', ') });
  }
  if (spec.type === 'event') return t('automation.summary.all');
  return t('automation.summary.noEvent');
}

export function automationActionSummary(
  automation: BotAutomation,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const action = automation.action_spec ?? { type: 'create_task' };
  switch (action.type) {
    case 'create_task':
      return t('automation.summary.task', {
        taskType:
          action.task_type === 'terminal'
            ? t('automation.taskTypeTerminal')
            : t('automation.taskTypeAgent'),
        title: action.title || automation.name,
      });
    case 'send_main_message':
      return t('automation.summary.mainMessage', { message: truncate(action.message || '') });
    case 'send_im_notification':
      return t('automation.summary.imNotification', { message: truncate(action.message || '') });
    case 'send_im_approval':
      return t('automation.summary.imApproval', { message: truncate(action.message || '') });
    case 'call_skill':
      return t('automation.summary.skill', { key: action.skill_key || '' });
    case 'call_connector':
      return t('automation.summary.connector', {
        connector: action.connector || '',
        operation: action.operation || '',
      });
    case 'update_ops_draft':
      return t('automation.summary.opsDraft', {
        kind: action.asset_kind || 'automation_draft',
        key: action.asset_key || 'default',
      });
    default:
      return t(`automation.action.${action.type}`);
  }
}


function splitCsv(value: string): string[] {
  return value
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

function parseOptionalInt(value: string): number | undefined {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n < 0) return undefined;
  return Math.floor(n);
}

function parseOptionalFloat(value: string): number | undefined {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n < 0) return undefined;
  return n;
}

function parseInputJson(value: string): Record<string, unknown> | undefined {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  const parsed: unknown = JSON.parse(trimmed);
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('invalid');
  }
  return parsed as Record<string, unknown>;
}

export function buildBotAutomationPayload(input: {
  name: string;
  projectId: string;
  enabled: boolean;
  scheduleType: string;
  scheduleTime: string;
  scheduleInterval: string;
  scheduleMinute: string;
  scheduleWeekdays: number[];
  scheduleCron: string;
  scheduleRRule: string;
  scheduleTimezone: string;
  eventType: string;
  eventCategories: string[];
  eventEvents: string;
  actionType: BotAutomationActionType;
  taskType: 'agent' | 'terminal';
  title: string;
  description: string;
  prompt: string;
  message: string;
  channelId: string;
  chatId: string;
  skillKey: string;
  connector: string;
  operation: string;
  inputJson: string;
  assetKind: string;
  assetKey: string;
  content: string;
  summary: string;
  maxRunsPerHour: string;
  maxRunsPerDay: string;
  maxConcurrency: string;
  maxCostUsd: string;
  monthlyBudgetUsd: string;
}): {
  name: string;
  project_id: number | null | undefined;
  enabled: boolean;
  schedule_spec: BotScheduleSpec;
  trigger_spec: BotTriggerSpec;
  action_spec: BotActionSpec;
} {
  const schedule: BotScheduleSpec = {};
  if (input.scheduleType && input.scheduleType !== 'none') {
    schedule.type = input.scheduleType as BotAutomationScheduleType;
    if (input.scheduleType === 'hourly') {
      const interval = parseOptionalInt(input.scheduleInterval);
      schedule.interval = interval && interval > 0 ? interval : 1;
      const minute = parseOptionalInt(input.scheduleMinute);
      if (minute !== undefined) schedule.minute = Math.min(minute, 59);
    } else if (input.scheduleType === 'cron') {
      schedule.cron = input.scheduleCron.trim();
    } else if (input.scheduleType === 'rrule') {
      schedule.rrule = input.scheduleRRule.trim();
    } else {
      schedule.time = input.scheduleTime.trim() || '09:00';
      if (input.scheduleType === 'weekly') {
        schedule.weekdays = input.scheduleWeekdays.length > 0 ? input.scheduleWeekdays : [1];
      }
    }
    if (input.scheduleTimezone.trim()) schedule.timezone = input.scheduleTimezone.trim();
  }

  const trigger: BotTriggerSpec = {};
  if (input.eventType && input.eventType !== 'none') {
    trigger.type = input.eventType as BotTriggerSpec['type'];
    if (input.eventCategories.length > 0) trigger.categories = input.eventCategories;
    const events = splitCsv(input.eventEvents);
    if (events.length > 0) trigger.events = events;
  }

  const action: BotActionSpec = { type: input.actionType };
  switch (input.actionType) {
    case 'create_task':
      action.task_type = input.taskType;
      if (input.title.trim()) action.title = input.title.trim();
      if (input.description.trim()) action.description = input.description.trim();
      if (input.prompt.trim()) action.prompt = input.prompt.trim();
      break;
    case 'send_main_message':
      action.message = input.message;
      break;
    case 'send_im_notification': {
      action.message = input.message;
      const ch = parseOptionalInt(input.channelId);
      const chat = parseOptionalInt(input.chatId);
      if (ch) action.channel_id = ch;
      if (chat) action.chat_id = chat;
      break;
    }
    case 'send_im_approval': {
      action.message = input.message;
      if (input.title.trim()) action.title = input.title.trim();
      const ch = parseOptionalInt(input.channelId);
      const chat = parseOptionalInt(input.chatId);
      if (ch) action.channel_id = ch;
      if (chat) action.chat_id = chat;
      break;
    }
    case 'call_skill': {
      action.skill_key = input.skillKey.trim();
      const parsed = parseInputJson(input.inputJson);
      if (parsed) action.input = parsed;
      break;
    }
    case 'call_connector': {
      action.connector = input.connector.trim();
      action.operation = input.operation.trim();
      const parsed = parseInputJson(input.inputJson);
      if (parsed) action.input = parsed;
      break;
    }
    case 'update_ops_draft': {
      action.asset_kind = input.assetKind;
      action.asset_key = input.assetKey.trim() || 'default';
      action.content = input.content;
      if (input.summary.trim()) action.summary = input.summary.trim();
      break;
    }
  }

  const limits: BotAutomationLimits = {};
  const perHour = parseOptionalInt(input.maxRunsPerHour);
  const perDay = parseOptionalInt(input.maxRunsPerDay);
  const concurrency = parseOptionalInt(input.maxConcurrency);
  const maxCost = parseOptionalFloat(input.maxCostUsd);
  const monthly = parseOptionalFloat(input.monthlyBudgetUsd);
  if (perHour && perHour > 0) limits.max_runs_per_hour = perHour;
  if (perDay && perDay > 0) limits.max_runs_per_day = perDay;
  if (concurrency && concurrency > 0) limits.max_concurrency = concurrency;
  if (maxCost !== undefined && maxCost > 0) limits.max_cost_usd = maxCost;
  if (monthly !== undefined && monthly > 0) limits.monthly_budget_usd = monthly;
  if (Object.keys(limits).length > 0) action.limits = limits;

  return {
    name: input.name.trim(),
    project_id: input.projectId === 'auto' ? null : Number(input.projectId),
    enabled: input.enabled,
    schedule_spec: schedule,
    trigger_spec: trigger,
    action_spec: action,
  };
}

