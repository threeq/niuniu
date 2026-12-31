import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Bot } from 'lucide-react';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog';
import { api } from '@/lib/api';

interface DshSettingsDialogProps {
  workspaceId: string;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hideTrigger?: boolean;
}

// Session env keys read by server/internal/agentproxy/dsh_settings.go.
const KEYS = {
  reasoningEffort: 'NIUNIU_DSH_REASONING_EFFORT',
  thinking: 'NIUNIU_DSH_THINKING',
  thinkingFormat: 'NIUNIU_DSH_THINKING_FORMAT',
  maxOutputTokens: 'NIUNIU_DSH_MAX_OUTPUT_TOKENS',
  maxSwitches: 'NIUNIU_DSH_MAX_SWITCHES',
  capVision: 'NIUNIU_DSH_CAP_VISION',
  capReasoning: 'NIUNIU_DSH_CAP_REASONING',
  compactPercent: 'NIUNIU_DSH_COMPACT_THRESHOLD',
} as const;

const REASONING_EFFORTS = ['auto', 'off', 'low', 'high', 'max'] as const;
const THINKING_STATES = ['auto', 'enabled', 'disabled'] as const;
const THINKING_FORMATS = [
  'auto', 'deepseek', 'qwen', 'zai', 'openai', 'openrouter', 'string-thinking',
] as const;
const TRISTATE = ['auto', 'on', 'off'] as const;

interface FormState {
  reasoningEffort: string;
  thinking: string;
  thinkingFormat: string;
  maxOutputTokens: string;
  maxSwitches: string;
  capVision: string;
  capReasoning: string;
  compactPercent: string;
}

const EMPTY_FORM: FormState = {
  reasoningEffort: 'auto',
  thinking: 'auto',
  thinkingFormat: 'auto',
  maxOutputTokens: '',
  maxSwitches: '',
  capVision: 'auto',
  capReasoning: 'auto',
  compactPercent: '',
};

function formFromEnv(env: Record<string, string>): FormState {
  return {
    reasoningEffort: env[KEYS.reasoningEffort] || 'auto',
    thinking: env[KEYS.thinking] || 'auto',
    thinkingFormat: env[KEYS.thinkingFormat] || 'auto',
    maxOutputTokens: env[KEYS.maxOutputTokens] || '',
    maxSwitches: env[KEYS.maxSwitches] || '',
    capVision: env[KEYS.capVision] || 'auto',
    capReasoning: env[KEYS.capReasoning] || 'auto',
    compactPercent: env[KEYS.compactPercent] || '',
  };
}

export function DshSettingsDialog({ workspaceId, open: controlledOpen, onOpenChange: controlledOnOpenChange, hideTrigger = false }: DshSettingsDialogProps) {
  const { t } = useTranslation('sessions');
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const [form, setForm] = useState<FormState>(EMPTY_FORM);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    api
      .get<{ env: Record<string, string>; explicit_env?: Record<string, string> }>(`/sessions/${workspaceId}/env`)
      .then((res) => setForm(formFromEnv(res.explicit_env ?? res.env)))
      .catch(() => setForm(EMPTY_FORM));
  }, [open, workspaceId]);

  const update = (key: keyof FormState, value: string) => {
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const existing = await api
        .get<{ env: Record<string, string>; explicit_env?: Record<string, string> }>(`/sessions/${workspaceId}/env`)
        .then((r) => r.explicit_env ?? r.env)
        .catch(() => ({}) as Record<string, string>);
      const env: Record<string, string> = { ...existing };

      const putOrDelete = (key: string, value: string, auto: string) => {
        if (value.trim() === '' || value === auto) {
          delete env[key];
        } else {
          env[key] = value.trim();
        }
      };

      putOrDelete(KEYS.reasoningEffort, form.reasoningEffort, 'auto');
      putOrDelete(KEYS.thinking, form.thinking, 'auto');
      putOrDelete(KEYS.thinkingFormat, form.thinkingFormat, 'auto');
      putOrDelete(KEYS.capVision, form.capVision, 'auto');
      putOrDelete(KEYS.capReasoning, form.capReasoning, 'auto');
      putOrDelete(KEYS.maxOutputTokens, form.maxOutputTokens, '');
      putOrDelete(KEYS.maxSwitches, form.maxSwitches, '');
      putOrDelete(KEYS.compactPercent, form.compactPercent, '');

      await api.put(`/sessions/${workspaceId}/env`, { env });
      setOpen(false);
    } finally {
      setSaving(false);
    }
  };

  const selectClass =
    'w-full h-9 rounded-md border border-border bg-background px-3 text-sm focus:outline-none focus:ring-2 focus:ring-info';
  const inputClass =
    'w-full rounded-md border border-border px-3 py-1.5 text-sm text-right focus:outline-none focus:ring-2 focus:ring-ring focus:border-transparent bg-background';

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {!hideTrigger && (
        <DialogTrigger asChild>
          <button
            className="flex items-center gap-1 rounded px-2 py-1 text-xs text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
            title={t('panels.dshSettings.triggerTitle')}
          >
            <Bot className="h-3.5 w-3.5" />
            <span>{t('panels.dshSettings.trigger')}</span>
          </button>
        </DialogTrigger>

      )}
      <DialogContent className="max-w-lg max-h-[80vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t('panels.dshSettings.title')}</DialogTitle>
          <DialogDescription>{t('panels.dshSettings.description')}</DialogDescription>
        </DialogHeader>

        <div className="space-y-5">
          <section>
            <h4 className="text-xs font-semibold text-muted-foreground uppercase tracking-wide mb-2">
              {t('panels.dshSettings.sections.reasoning')}
            </h4>
            <div className="space-y-3">
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.reasoningEffort.label')}
                </label>
                <select
                  value={form.reasoningEffort}
                  onChange={(e) => update('reasoningEffort', e.target.value)}
                  className={selectClass}
                >
                  {REASONING_EFFORTS.map((v) => (
                    <option key={v} value={v}>{t(`panels.dshSettings.reasoningEffort.options.${v}`)}</option>
                  ))}
                </select>
                <p className="text-xs text-muted-foreground mt-0.5">
                  {t('panels.dshSettings.reasoningEffort.desc')}
                </p>
              </div>

              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.thinking.label')}
                </label>
                <select
                  value={form.thinking}
                  onChange={(e) => update('thinking', e.target.value)}
                  className={selectClass}
                >
                  {THINKING_STATES.map((v) => (
                    <option key={v} value={v}>{t(`panels.dshSettings.thinking.options.${v}`)}</option>
                  ))}
                </select>
              </div>

              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.thinkingFormat.label')}
                </label>
                <select
                  value={form.thinkingFormat}
                  onChange={(e) => update('thinkingFormat', e.target.value)}
                  className={selectClass}
                >
                  {THINKING_FORMATS.map((v) => (
                    <option key={v} value={v}>{t(`panels.dshSettings.thinkingFormat.options.${v}`)}</option>
                  ))}
                </select>
                <p className="text-xs text-muted-foreground mt-0.5">
                  {t('panels.dshSettings.thinkingFormat.desc')}
                </p>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">
                    {t('panels.dshSettings.capReasoning.label')}
                  </label>
                  <select
                    value={form.capReasoning}
                    onChange={(e) => update('capReasoning', e.target.value)}
                    className={selectClass}
                  >
                    {TRISTATE.map((v) => (
                      <option key={v} value={v}>{t(`panels.dshSettings.tristate.${v}`)}</option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">
                    {t('panels.dshSettings.capVision.label')}
                  </label>
                  <select
                    value={form.capVision}
                    onChange={(e) => update('capVision', e.target.value)}
                    className={selectClass}
                  >
                    {TRISTATE.map((v) => (
                      <option key={v} value={v}>{t(`panels.dshSettings.tristate.${v}`)}</option>
                    ))}
                  </select>
                </div>
              </div>
              <p className="text-xs text-muted-foreground">
                {t('panels.dshSettings.capabilityNote')}
              </p>
            </div>
          </section>

          <hr className="border-border" />

          <section>
            <h4 className="text-xs font-semibold text-muted-foreground uppercase tracking-wide mb-2">
              {t('panels.dshSettings.sections.output')}
            </h4>
            <div className="space-y-3">
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.maxOutputTokens.label')}
                </label>
                <input
                  type="number"
                  min={1}
                  value={form.maxOutputTokens}
                  onChange={(e) => update('maxOutputTokens', e.target.value)}
                  placeholder={t('panels.dshSettings.maxOutputTokens.placeholder')}
                  className={inputClass}
                />
                <p className="text-xs text-muted-foreground mt-0.5">
                  {t('panels.dshSettings.maxOutputTokens.desc')}
                </p>
              </div>
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.maxSwitches.label')}
                </label>
                <input
                  type="number"
                  min={0}
                  value={form.maxSwitches}
                  onChange={(e) => update('maxSwitches', e.target.value)}
                  placeholder={t('panels.dshSettings.maxSwitches.placeholder')}
                  className={inputClass}
                />
                <p className="text-xs text-muted-foreground mt-0.5">
                  {t('panels.dshSettings.maxSwitches.desc')}
                </p>
              </div>
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  {t('panels.dshSettings.compactPercent.label')}
                </label>
                <input
                  type="number"
                  min={1}
                  max={99}
                  value={form.compactPercent}
                  onChange={(e) => update('compactPercent', e.target.value)}
                  placeholder={t('panels.dshSettings.compactPercent.placeholder')}
                  className={inputClass}
                />
                <p className="text-xs text-muted-foreground mt-0.5">
                  {t('panels.dshSettings.compactPercent.desc')}
                </p>
              </div>
            </div>
          </section>

          <p className="text-xs text-muted-foreground">
            {t('panels.dshSettings.restartNote')}
          </p>
        </div>

        <DialogFooter>
          <button
            onClick={() => setOpen(false)}
            className="rounded-md px-3 py-1.5 text-sm text-foreground hover:bg-accent"
          >
            {t('common:actions.cancel')}
          </button>
          <button
            onClick={handleSave}
            disabled={saving}
            className="rounded-md bg-info px-3 py-1.5 text-sm text-white hover:bg-info/90 disabled:opacity-50"
          >
            {saving ? t('panels.dshSettings.saving') : t('common:actions.save')}
          </button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
