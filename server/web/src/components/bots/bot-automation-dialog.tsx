import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { useBotProjects, useCreateBotAutomation, useUpdateBotAutomation } from '@/lib/hooks/use-bots';
import type { BotAutomation, BotAutomationActionType, BotAutomationScheduleType } from '@/types/bot';
import { buildBotAutomationPayload } from '@/lib/bot-automation-utils';

const EVENT_CATEGORIES = ['issue', 'workspace', 'git', 'schedule', 'webhook', 'im', 'integration'] as const;
const WEEKDAYS = [1, 2, 3, 4, 5, 6, 7] as const;
const OPS_ASSET_KINDS = [
  'automation_draft',
  'ops_config',
  'working_policy',
  'sop',
  'prompt_template',
  'skill',
] as const;
const ACTION_TYPES: BotAutomationActionType[] = [
  'create_task',
  'send_main_message',
  'send_im_notification',
  'send_im_approval',
  'call_skill',
  'call_connector',
  'update_ops_draft',
];
const SCHEDULE_TYPES: Array<Exclude<BotAutomationScheduleType, ''>> = [
  'hourly',
  'daily',
  'weekdays',
  'weekly',
  'cron',
  'rrule',
];

interface BotAutomationDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  botId: number | string;
  automation?: BotAutomation | null;
}

export function BotAutomationDialog({
  open,
  onOpenChange,
  botId,
  automation,
}: BotAutomationDialogProps) {
  const { t } = useTranslation('bots');
  const isEdit = !!automation;
  const { data: projects } = useBotProjects(botId);
  const createAutomation = useCreateBotAutomation(botId);
  const updateAutomation = useUpdateBotAutomation(botId);

  const [name, setName] = useState('');
  const [projectId, setProjectId] = useState('auto');
  const [enabled, setEnabled] = useState(true);
  const [scheduleType, setScheduleType] = useState('none');
  const [scheduleTime, setScheduleTime] = useState('09:00');
  const [scheduleInterval, setScheduleInterval] = useState('1');
  const [scheduleMinute, setScheduleMinute] = useState('');
  const [scheduleWeekdays, setScheduleWeekdays] = useState<number[]>([1]);
  const [scheduleCron, setScheduleCron] = useState('');
  const [scheduleRRule, setScheduleRRule] = useState('');
  const [scheduleTimezone, setScheduleTimezone] = useState('');
  const [eventType, setEventType] = useState('none');
  const [eventCategories, setEventCategories] = useState<string[]>([]);
  const [eventEvents, setEventEvents] = useState('');
  const [actionType, setActionType] = useState<BotAutomationActionType>('create_task');
  const [taskType, setTaskType] = useState<'agent' | 'terminal'>('agent');
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [prompt, setPrompt] = useState('');
  const [message, setMessage] = useState('');
  const [channelId, setChannelId] = useState('');
  const [chatId, setChatId] = useState('');
  const [skillKey, setSkillKey] = useState('');
  const [connector, setConnector] = useState('');
  const [operation, setOperation] = useState('');
  const [inputJson, setInputJson] = useState('');
  const [assetKind, setAssetKind] = useState('automation_draft');
  const [assetKey, setAssetKey] = useState('default');
  const [content, setContent] = useState('');
  const [summary, setSummary] = useState('');
  const [maxRunsPerHour, setMaxRunsPerHour] = useState('');
  const [maxRunsPerDay, setMaxRunsPerDay] = useState('');
  const [maxConcurrency, setMaxConcurrency] = useState('');
  const [maxCostUsd, setMaxCostUsd] = useState('');
  const [monthlyBudgetUsd, setMonthlyBudgetUsd] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    if (automation) {
      setName(automation.name);
      setProjectId(automation.project_id != null ? String(automation.project_id) : 'auto');
      setEnabled(automation.enabled);
      const sched = automation.schedule_spec ?? {};
      setScheduleType(sched.type || 'none');
      setScheduleTime(sched.time || '09:00');
      setScheduleInterval(String(sched.interval ?? 1));
      setScheduleMinute(sched.minute != null ? String(sched.minute) : '');
      setScheduleWeekdays(sched.weekdays?.length ? sched.weekdays : [1]);
      setScheduleCron(sched.cron || '');
      setScheduleRRule(sched.rrule || '');
      setScheduleTimezone(sched.timezone || '');
      const trig = automation.trigger_spec ?? {};
      setEventType(trig.type || 'none');
      setEventCategories(trig.categories ?? []);
      setEventEvents((trig.events ?? []).join(', '));
      const action = automation.action_spec ?? { type: 'create_task' };
      setActionType(action.type || 'create_task');
      setTaskType(action.task_type === 'terminal' ? 'terminal' : 'agent');
      setTitle(action.title || '');
      setDescription(action.description || '');
      setPrompt(action.prompt || '');
      setMessage(action.message || '');
      setChannelId(action.channel_id ? String(action.channel_id) : '');
      setChatId(action.chat_id ? String(action.chat_id) : '');
      setSkillKey(action.skill_key || '');
      setConnector(action.connector || '');
      setOperation(action.operation || '');
      setInputJson(action.input ? JSON.stringify(action.input, null, 2) : '');
      setAssetKind(action.asset_kind || 'automation_draft');
      setAssetKey(action.asset_key || 'default');
      setContent(action.content || '');
      setSummary(action.summary || '');
      const limits = action.limits ?? {};
      setMaxRunsPerHour(limits.max_runs_per_hour ? String(limits.max_runs_per_hour) : '');
      setMaxRunsPerDay(limits.max_runs_per_day ? String(limits.max_runs_per_day) : '');
      setMaxConcurrency(limits.max_concurrency ? String(limits.max_concurrency) : '');
      setMaxCostUsd(limits.max_cost_usd ? String(limits.max_cost_usd) : '');
      setMonthlyBudgetUsd(limits.monthly_budget_usd ? String(limits.monthly_budget_usd) : '');
    } else {
      setName('');
      setProjectId('auto');
      setEnabled(true);
      setScheduleType('none');
      setScheduleTime('09:00');
      setScheduleInterval('1');
      setScheduleMinute('');
      setScheduleWeekdays([1]);
      setScheduleCron('');
      setScheduleRRule('');
      setScheduleTimezone('');
      setEventType('none');
      setEventCategories([]);
      setEventEvents('');
      setActionType('create_task');
      setTaskType('agent');
      setTitle('');
      setDescription('');
      setPrompt('');
      setMessage('');
      setChannelId('');
      setChatId('');
      setSkillKey('');
      setConnector('');
      setOperation('');
      setInputJson('');
      setAssetKind('automation_draft');
      setAssetKey('default');
      setContent('');
      setSummary('');
      setMaxRunsPerHour('');
      setMaxRunsPerDay('');
      setMaxConcurrency('');
      setMaxCostUsd('');
      setMonthlyBudgetUsd('');
    }
  }, [open, automation]);

  const projectOptions = useMemo(() => projects ?? [], [projects]);

  const toggleCategory = (cat: string, checked: boolean) => {
    setEventCategories((prev) => (checked ? [...new Set([...prev, cat])] : prev.filter((c) => c !== cat)));
  };

  const toggleWeekday = (day: number, checked: boolean) => {
    setScheduleWeekdays((prev) => (checked ? [...new Set([...prev, day])].sort() : prev.filter((d) => d !== day)));
  };

  const validate = (): string | null => {
    if (!name.trim()) return t('automation.validation.nameRequired');
    if (actionType === 'send_main_message' || actionType === 'send_im_notification' || actionType === 'send_im_approval') {
      if (!message.trim()) return t('automation.validation.messageRequired');
    }
    if (actionType === 'call_skill' && !skillKey.trim()) return t('automation.validation.skillKeyRequired');
    if (actionType === 'call_connector' && (!connector.trim() || !operation.trim())) {
      return t('automation.validation.connectorRequired');
    }
    if (actionType === 'update_ops_draft' && !content.trim()) return t('automation.validation.contentRequired');
    return null;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (saving) return;
    const validationError = validate();
    if (validationError) {
      toast.error(validationError);
      return;
    }
    let payload;
    try {
      payload = buildBotAutomationPayload({
        name,
        projectId,
        enabled,
        scheduleType,
        scheduleTime,
        scheduleInterval,
        scheduleMinute,
        scheduleWeekdays,
        scheduleCron,
        scheduleRRule,
        scheduleTimezone,
        eventType,
        eventCategories,
        eventEvents,
        actionType,
        taskType,
        title,
        description,
        prompt,
        message,
        channelId,
        chatId,
        skillKey,
        connector,
        operation,
        inputJson,
        assetKind,
        assetKey,
        content,
        summary,
        maxRunsPerHour,
        maxRunsPerDay,
        maxConcurrency,
        maxCostUsd,
        monthlyBudgetUsd,
      });
    } catch {
      toast.error(t('automation.validation.inputInvalid'));
      return;
    }
    setSaving(true);
    try {
      if (automation) {
        await updateAutomation.mutateAsync({
          automationId: automation.id,
          input: {
            name: payload.name,
            project_id: payload.project_id,
            enabled: payload.enabled,
            schedule_spec: payload.schedule_spec,
            trigger_spec: payload.trigger_spec,
            action_spec: payload.action_spec,
          },
        });
        toast.success(t('automation.updated'));
      } else {
        await createAutomation.mutateAsync({
          name: payload.name,
          project_id: payload.project_id ?? undefined,
          enabled: payload.enabled,
          schedule_spec: payload.schedule_spec,
          trigger_spec: payload.trigger_spec,
          action_spec: payload.action_spec,
        });
        toast.success(t('automation.created'));
      }
      onOpenChange(false);
    } catch (err) {
      toast.error(
        `${isEdit ? t('automation.saveFailed') : t('automation.saveFailed')}: ${
          err instanceof Error ? err.message : String(err)
        }`,
      );
    } finally {
      setSaving(false);
    }
  };

  const busy = saving || createAutomation.isPending || updateAutomation.isPending;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-screen overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{isEdit ? t('automation.editTitle') : t('automation.createTitle')}</DialogTitle>
          <DialogDescription>{t('automation.description')}</DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-4" onSubmit={(e) => void handleSubmit(e)}>
          <div className="grid gap-1.5">
            <Label htmlFor="bot-automation-name">{t('automation.name')}</Label>
            <Input
              id="bot-automation-name"
              value={name}
              placeholder={t('automation.namePlaceholder')}
              onChange={(e) => setName(e.target.value)}
            />
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="bot-automation-project">{t('automation.project')}</Label>
              <Select value={projectId} onValueChange={setProjectId}>
                <SelectTrigger id="bot-automation-project" aria-label={t('automation.project')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="auto">{t('automation.projectAuto')}</SelectItem>
                  {projectOptions.map((p) => (
                    <SelectItem key={p.project_id} value={String(p.project_id)}>
                      {p.project_name || `#${p.project_id}`}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-center gap-2 self-end pb-1">
              <Switch
                id="bot-automation-enabled"
                checked={enabled}
                onCheckedChange={setEnabled}
                aria-label={t('automation.enabledLabel')}
              />
              <Label htmlFor="bot-automation-enabled">{t('automation.enabledLabel')}</Label>
            </div>
          </div>

          <section className="flex flex-col gap-3 rounded-md border p-3">
            <h4 className="text-sm font-medium">{t('automation.scheduleSection')}</h4>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="bot-automation-schedule-type">{t('automation.scheduleType')}</Label>
                <Select value={scheduleType} onValueChange={setScheduleType}>
                  <SelectTrigger id="bot-automation-schedule-type" aria-label={t('automation.scheduleType')}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="none">{t('automation.scheduleNone')}</SelectItem>
                    {SCHEDULE_TYPES.map((st) => (
                      <SelectItem key={st} value={st}>
                        {t(`automation.schedule${st.charAt(0).toUpperCase()}${st.slice(1)}`)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              {scheduleType === 'hourly' && (
                <>
                  <div className="grid gap-1.5">
                    <Label htmlFor="bot-automation-interval">{t('automation.scheduleInterval')}</Label>
                    <Input
                      id="bot-automation-interval"
                      type="number"
                      min={1}
                      max={24}
                      value={scheduleInterval}
                      onChange={(e) => setScheduleInterval(e.target.value)}
                    />
                  </div>
                  <div className="grid gap-1.5">
                    <Label htmlFor="bot-automation-minute">{t('automation.scheduleMinute')}</Label>
                    <Input
                      id="bot-automation-minute"
                      type="number"
                      min={0}
                      max={59}
                      value={scheduleMinute}
                      onChange={(e) => setScheduleMinute(e.target.value)}
                    />
                  </div>
                </>
              )}
              {(scheduleType === 'daily' || scheduleType === 'weekdays' || scheduleType === 'weekly') && (
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-time">{t('automation.scheduleTime')}</Label>
                  <Input
                    id="bot-automation-time"
                    value={scheduleTime}
                    placeholder={t('automation.scheduleTimePlaceholder')}
                    onChange={(e) => setScheduleTime(e.target.value)}
                  />
                </div>
              )}
              {scheduleType === 'cron' && (
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-cron">{t('automation.scheduleCronLabel')}</Label>
                  <Input
                    id="bot-automation-cron"
                    value={scheduleCron}
                    placeholder={t('automation.scheduleCronPlaceholder')}
                    onChange={(e) => setScheduleCron(e.target.value)}
                  />
                </div>
              )}
              {scheduleType === 'rrule' && (
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-rrule">{t('automation.scheduleRRuleLabel')}</Label>
                  <Input
                    id="bot-automation-rrule"
                    value={scheduleRRule}
                    placeholder={t('automation.scheduleRRulePlaceholder')}
                    onChange={(e) => setScheduleRRule(e.target.value)}
                  />
                </div>
              )}
              {scheduleType !== 'none' && (
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-timezone">{t('automation.scheduleTimezone')}</Label>
                  <Input
                    id="bot-automation-timezone"
                    value={scheduleTimezone}
                    placeholder={t('automation.scheduleTimezonePlaceholder')}
                    onChange={(e) => setScheduleTimezone(e.target.value)}
                  />
                </div>
              )}
            </div>
            {scheduleType === 'weekly' && (
              <div className="flex flex-wrap gap-3">
                {WEEKDAYS.map((day) => (
                  <label key={day} className="flex items-center gap-1.5 text-xs">
                    <Checkbox
                      checked={scheduleWeekdays.includes(day)}
                      onCheckedChange={(checked) => toggleWeekday(day, checked === true)}
                      aria-label={t(`automation.weekday.${day}`)}
                    />
                    <span>{t(`automation.weekday.${day}`)}</span>
                  </label>
                ))}
              </div>
            )}
          </section>

          <section className="flex flex-col gap-3 rounded-md border p-3">
            <h4 className="text-sm font-medium">{t('automation.eventSection')}</h4>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="bot-automation-event-type">{t('automation.eventType')}</Label>
                <Select value={eventType} onValueChange={setEventType}>
                  <SelectTrigger id="bot-automation-event-type" aria-label={t('automation.eventType')}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="none">{t('automation.eventNone')}</SelectItem>
                    <SelectItem value="event">{t('automation.eventEvent')}</SelectItem>
                    <SelectItem value="webhook">{t('automation.eventWebhook')}</SelectItem>
                    <SelectItem value="all">{t('automation.eventAll')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              {eventType !== 'none' && (
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-event-kinds">{t('automation.eventKinds')}</Label>
                  <Input
                    id="bot-automation-event-kinds"
                    value={eventEvents}
                    placeholder={t('automation.eventKindsPlaceholder')}
                    onChange={(e) => setEventEvents(e.target.value)}
                  />
                </div>
              )}
            </div>
            {eventType !== 'none' && (
              <div className="flex flex-col gap-1.5">
                <span className="text-xs text-muted-foreground">{t('automation.eventCategories')}</span>
                <div className="flex flex-wrap gap-3">
                  {EVENT_CATEGORIES.map((cat) => (
                    <label key={cat} className="flex items-center gap-1.5 text-xs">
                      <Checkbox
                        checked={eventCategories.includes(cat)}
                        onCheckedChange={(checked) => toggleCategory(cat, checked === true)}
                        aria-label={t(`automation.eventCategory.${cat}`)}
                      />
                      <span>{t(`automation.eventCategory.${cat}`)}</span>
                    </label>
                  ))}
                </div>
              </div>
            )}
          </section>

          <section className="flex flex-col gap-3 rounded-md border p-3">
            <h4 className="text-sm font-medium">{t('automation.actionSection')}</h4>
            <div className="grid gap-1.5">
              <Label htmlFor="bot-automation-action-type">{t('automation.actionType')}</Label>
              <Select value={actionType} onValueChange={(v) => setActionType(v as BotAutomationActionType)}>
                <SelectTrigger id="bot-automation-action-type" aria-label={t('automation.actionType')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {ACTION_TYPES.map((at) => (
                    <SelectItem key={at} value={at}>
                      {t(`automation.action.${at}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            {actionType === 'create_task' && (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-task-type">{t('automation.taskType')}</Label>
                  <Select value={taskType} onValueChange={(v) => setTaskType(v as 'agent' | 'terminal')}>
                    <SelectTrigger id="bot-automation-task-type" aria-label={t('automation.taskType')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="agent">{t('automation.taskTypeAgent')}</SelectItem>
                      <SelectItem value="terminal">{t('automation.taskTypeTerminal')}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-title">{t('automation.titleLabel')}</Label>
                  <Input
                    id="bot-automation-title"
                    value={title}
                    placeholder={t('automation.titlePlaceholder')}
                    onChange={(e) => setTitle(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5 sm:col-span-2">
                  <Label htmlFor="bot-automation-description">{t('automation.descriptionLabel')}</Label>
                  <Textarea
                    id="bot-automation-description"
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5 sm:col-span-2">
                  <Label htmlFor="bot-automation-prompt">{t('automation.promptLabel')}</Label>
                  <Textarea id="bot-automation-prompt" value={prompt} onChange={(e) => setPrompt(e.target.value)} />
                </div>
              </div>
            )}

            {(actionType === 'send_main_message' ||
              actionType === 'send_im_notification' ||
              actionType === 'send_im_approval') && (
              <div className="flex flex-col gap-3">
                {actionType === 'send_im_approval' && (
                  <div className="grid gap-1.5">
                    <Label htmlFor="bot-automation-approval-title">{t('automation.titleLabel')}</Label>
                    <Input
                      id="bot-automation-approval-title"
                      value={title}
                      placeholder={t('automation.titlePlaceholder')}
                      onChange={(e) => setTitle(e.target.value)}
                    />
                  </div>
                )}
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-message">{t('automation.messageLabel')}</Label>
                  <Textarea
                    id="bot-automation-message"
                    value={message}
                    placeholder={t('automation.messagePlaceholder')}
                    onChange={(e) => setMessage(e.target.value)}
                  />
                </div>
                {(actionType === 'send_im_notification' || actionType === 'send_im_approval') && (
                  <div className="grid gap-3 sm:grid-cols-2">
                    <div className="grid gap-1.5">
                      <Label htmlFor="bot-automation-channel-id">{t('automation.channelId')}</Label>
                      <Input
                        id="bot-automation-channel-id"
                        type="number"
                        min={0}
                        value={channelId}
                        onChange={(e) => setChannelId(e.target.value)}
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="bot-automation-chat-id">{t('automation.chatId')}</Label>
                      <Input
                        id="bot-automation-chat-id"
                        type="number"
                        min={0}
                        value={chatId}
                        onChange={(e) => setChatId(e.target.value)}
                      />
                    </div>
                  </div>
                )}
              </div>
            )}

            {actionType === 'call_skill' && (
              <div className="flex flex-col gap-3">
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-skill-key">{t('automation.skillKey')}</Label>
                  <Input
                    id="bot-automation-skill-key"
                    value={skillKey}
                    placeholder={t('automation.skillKeyPlaceholder')}
                    onChange={(e) => setSkillKey(e.target.value)}
                  />
                  <p className="text-xs text-muted-foreground">{t('automation.skillKeyHint')}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-input-json">{t('automation.inputJson')}</Label>
                  <Textarea
                    id="bot-automation-input-json"
                    value={inputJson}
                    placeholder={t('automation.inputJsonPlaceholder')}
                    onChange={(e) => setInputJson(e.target.value)}
                  />
                </div>
              </div>
            )}

            {actionType === 'call_connector' && (
              <div className="flex flex-col gap-3">
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="grid gap-1.5">
                    <Label htmlFor="bot-automation-connector">{t('automation.connector')}</Label>
                    <Input
                      id="bot-automation-connector"
                      value={connector}
                      placeholder={t('automation.connectorPlaceholder')}
                      onChange={(e) => setConnector(e.target.value)}
                    />
                  </div>
                  <div className="grid gap-1.5">
                    <Label htmlFor="bot-automation-operation">{t('automation.operation')}</Label>
                    <Input
                      id="bot-automation-operation"
                      value={operation}
                      placeholder={t('automation.operationPlaceholder')}
                      onChange={(e) => setOperation(e.target.value)}
                    />
                  </div>
                </div>
                <p className="text-xs text-muted-foreground">{t('automation.connectorHint')}</p>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-connector-input-json">{t('automation.inputJson')}</Label>
                  <Textarea
                    id="bot-automation-connector-input-json"
                    value={inputJson}
                    placeholder={t('automation.inputJsonPlaceholder')}
                    onChange={(e) => setInputJson(e.target.value)}
                  />
                </div>
              </div>
            )}

            {actionType === 'update_ops_draft' && (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-asset-kind">{t('automation.assetKind')}</Label>
                  <Select value={assetKind} onValueChange={setAssetKind}>
                    <SelectTrigger id="bot-automation-asset-kind" aria-label={t('automation.assetKind')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {OPS_ASSET_KINDS.map((kind) => (
                        <SelectItem key={kind} value={kind}>
                          {t(`asset.kindLabel.${kind}`)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-asset-key">{t('automation.assetKey')}</Label>
                  <Input
                    id="bot-automation-asset-key"
                    value={assetKey}
                    placeholder={t('automation.assetKeyPlaceholder')}
                    onChange={(e) => setAssetKey(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5 sm:col-span-2">
                  <Label htmlFor="bot-automation-content">{t('automation.draftContent')}</Label>
                  <Textarea
                    id="bot-automation-content"
                    value={content}
                    onChange={(e) => setContent(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5 sm:col-span-2">
                  <Label htmlFor="bot-automation-summary">{t('automation.draftSummary')}</Label>
                  <Input
                    id="bot-automation-summary"
                    value={summary}
                    onChange={(e) => setSummary(e.target.value)}
                  />
                </div>
              </div>
            )}

            <p className="text-xs text-muted-foreground">{t('automation.templateHint')}</p>

            <details className="rounded-md border p-2">
              <summary className="cursor-pointer text-xs font-medium">{t('automation.limitsSection')}</summary>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-max-hour">{t('automation.maxRunsPerHour')}</Label>
                  <Input
                    id="bot-automation-max-hour"
                    type="number"
                    min={0}
                    value={maxRunsPerHour}
                    onChange={(e) => setMaxRunsPerHour(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-max-day">{t('automation.maxRunsPerDay')}</Label>
                  <Input
                    id="bot-automation-max-day"
                    type="number"
                    min={0}
                    value={maxRunsPerDay}
                    onChange={(e) => setMaxRunsPerDay(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-concurrency">{t('automation.maxConcurrency')}</Label>
                  <Input
                    id="bot-automation-concurrency"
                    type="number"
                    min={0}
                    value={maxConcurrency}
                    onChange={(e) => setMaxConcurrency(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-max-cost">{t('automation.maxCostUsd')}</Label>
                  <Input
                    id="bot-automation-max-cost"
                    type="number"
                    min={0}
                    step="0.01"
                    value={maxCostUsd}
                    onChange={(e) => setMaxCostUsd(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bot-automation-monthly-budget">{t('automation.monthlyBudgetUsd')}</Label>
                  <Input
                    id="bot-automation-monthly-budget"
                    type="number"
                    min={0}
                    step="0.01"
                    value={monthlyBudgetUsd}
                    onChange={(e) => setMonthlyBudgetUsd(e.target.value)}
                  />
                </div>
              </div>
            </details>
          </section>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={busy}>
              {t('automation.cancel')}
            </Button>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2 className="mr-1.5 h-4 w-4 animate-spin" aria-hidden="true" />}
              {busy ? t('automation.saving') : isEdit ? t('automation.save') : t('automation.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
