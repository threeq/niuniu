import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { CheckCircle2, History, Pencil, Plus, Wrench, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import { Switch } from '@/components/ui/switch';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { botSkillApi } from '@/lib/bot-api';
import type {
  BotAsset,
  BotAssetVersion,
  BotSkillTestResult,
  BotSkillValidationResult,
} from '@/types/bot';
import { ConnectionErrorAlert, ConnectionStatusBadge } from './bot-connection-shared';
import {
  botConnectionErrorMessage,
  parseOptionalPositiveId,
  type ConnectionTranslate,
} from './bot-connection-utils';

function SkillVersions({ botId, skill }: { botId: number | string; skill: BotAsset }) {
  const { t } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const [rollbackError, setRollbackError] = useState<string | null>(null);

  const versionsQ = useQuery({
    queryKey: ['bot-skill-versions', String(botId), skill.id],
    queryFn: () => botSkillApi.listVersions(botId, skill.id),
  });

  const rollback = useMutation({
    mutationFn: (version: number) => botSkillApi.rollback(botId, skill.id, version),
    onSuccess: async (_res, version) => {
      toast.success(t('connection.rollbackDone', { version }));
      setRollbackError(null);
      await Promise.all([
        qc.invalidateQueries({ queryKey: ['bot-skills', String(botId)] }),
        qc.invalidateQueries({ queryKey: ['bot-skill-versions', String(botId), skill.id] }),
      ]);
    },
    onError: (err) => {
      const message = botConnectionErrorMessage(translate, err);
      setRollbackError(message);
      toast.error(message);
    },
  });

  const versions = versionsQ.data ?? [];

  return (
    <div className="flex flex-col gap-1.5 border-t pt-1.5" data-testid={`skill-versions-${skill.id}`}>
      {rollbackError && <ConnectionErrorAlert message={rollbackError} />}
      {versionsQ.isLoading && (
        <p className="text-[11px] text-muted-foreground">{t('connection.loading')}</p>
      )}
      {versionsQ.isError && (
        <ConnectionErrorAlert message={t('connection.loadFailed')} />
      )}
      {!versionsQ.isLoading && !versionsQ.isError && versions.length === 0 && (
        <p className="text-[11px] text-muted-foreground">{t('connection.noVersions')}</p>
      )}
      {versions.map((v: BotAssetVersion) => (
        <div key={v.id} className="flex flex-col gap-0.5 rounded bg-muted p-1.5 text-[11px]">
          <div className="flex items-center gap-1.5">
            <span className="font-mono font-medium text-foreground">v{v.version}</span>
            {v.status && (
              <span className="text-muted-foreground">{t(`connection.versionStatus.${v.status}`, { defaultValue: v.status })}</span>
            )}
            <span className="min-w-0 flex-1" />
            {v.version !== skill.current_version && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-6 px-2 text-[11px]"
                disabled={rollback.isPending}
                aria-label={t('connection.rollbackVersion', { version: v.version })}
                onClick={() => rollback.mutate(v.version)}
              >
                {t('connection.rollback')}
              </Button>
            )}
          </div>
          {v.summary && <span className="text-muted-foreground">{v.summary}</span>}
          {v.eval_status && v.eval_status !== 'skipped' && (
            <span className="text-muted-foreground">
              {t('connection.evalStatus')}: {v.eval_status}
            </span>
          )}
          {v.content && (
            <pre className="max-h-20 overflow-auto whitespace-pre-wrap rounded bg-background p-1 text-foreground">
              {v.content}
            </pre>
          )}
        </div>
      ))}
    </div>
  );
}

function SkillCard({ botId, skill }: { botId: number | string; skill: BotAsset }) {
  const { t } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const queryKey = ['bot-skills', String(botId)];

  const enabled = skill.status === 'active';
  const [editing, setEditing] = useState(false);
  const [editContent, setEditContent] = useState(skill.content);
  const [editSummary, setEditSummary] = useState('');
  const [showVersions, setShowVersions] = useState(false);
  const [validation, setValidation] = useState<BotSkillValidationResult | null>(null);
  const [testResult, setTestResult] = useState<BotSkillTestResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  const fail = (err: unknown, setter: (message: string) => void = setError) => {
    const message = botConnectionErrorMessage(translate, err);
    setter(message);
    toast.error(message);
  };

  const toggleSkill = useMutation({
    mutationFn: () =>
      enabled ? botSkillApi.disable(botId, skill.id) : botSkillApi.enable(botId, skill.id),
    onSuccess: async () => {
      setError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => fail(err),
  });

  const validateSkill = useMutation({
    mutationFn: () => botSkillApi.validate(botId, skill.id),
    onSuccess: (res) => {
      setValidation(res);
      setError(null);
    },
    onError: (err) => fail(err),
  });

  const testSkill = useMutation({
    mutationFn: () => botSkillApi.test(botId, skill.id, {}),
    onSuccess: (res) => {
      setTestResult(res);
      setError(null);
    },
    onError: (err) => fail(err),
  });

  const updateSkill = useMutation({
    mutationFn: () =>
      botSkillApi.update(botId, skill.id, {
        content: editContent,
        summary: editSummary.trim() || undefined,
        base_version: skill.current_version,
      }),
    onSuccess: async () => {
      toast.success(t('connection.skillUpdated'));
      setEditing(false);
      setEditSummary('');
      setError(null);
      await Promise.all([
        qc.invalidateQueries({ queryKey }),
        qc.invalidateQueries({ queryKey: ['bot-skill-versions', String(botId), skill.id] }),
      ]);
    },
    onError: (err) => fail(err),
  });

  const submitEdit = () => {
    if (!editContent.trim()) {
      const message = t('connection.error.skillContentRequired');
      setError(message);
      toast.error(message);
      return;
    }
    setError(null);
    updateSkill.mutate();
  };

  const startEdit = () => {
    setEditContent(skill.content);
    setEditSummary('');
    setEditing(true);
    setError(null);
  };

  return (
    <div
      className="flex flex-col gap-1.5 rounded-md border p-2 text-xs"
      data-testid={`skill-${skill.id}`}
    >
      <div className="flex items-center gap-2">
        <span className="min-w-0 truncate font-medium text-foreground">
          {skill.name || skill.key}
        </span>
        <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
          {t(`connection.scope.${skill.scope}`)}
        </span>
        <span className="font-mono text-[11px] text-muted-foreground">
          v{skill.current_version}
        </span>
        <ConnectionStatusBadge enabled={enabled} />
        <span className="min-w-0 flex-1" />
        <Switch
          checked={enabled}
          onCheckedChange={() => toggleSkill.mutate()}
          aria-label={t('connection.toggle')}
        />
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7"
          aria-label={t('connection.editSkill')}
          onClick={startEdit}
        >
          <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-7 w-7"
          aria-label={t('connection.versions')}
          onClick={() => setShowVersions((prev) => !prev)}
        >
          <History className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </div>

      {!editing && skill.content && (
        <pre className="max-h-20 overflow-auto whitespace-pre-wrap rounded bg-muted p-1 text-[11px] text-muted-foreground">
          {skill.content}
        </pre>
      )}

      {editing ? (
        <div className="flex flex-col gap-1.5">
          <Textarea
            rows={4}
            className="text-xs"
            value={editContent}
            onChange={(e) => setEditContent(e.target.value)}
            aria-label={t('connection.editSkillContent')}
          />
          <Input
            className="h-8 text-xs"
            placeholder={t('connection.skillSummaryPlaceholder')}
            value={editSummary}
            onChange={(e) => setEditSummary(e.target.value)}
            aria-label={t('connection.skillSummary')}
          />
          <div className="flex gap-1.5">
            <Button
              type="button"
              size="sm"
              className="h-7 text-xs"
              disabled={updateSkill.isPending}
              onClick={submitEdit}
            >
              {t('connection.save')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              className="h-7 text-xs"
              onClick={() => setEditing(false)}
            >
              {t('connection.cancel')}
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 text-xs"
            disabled={validateSkill.isPending}
            onClick={() => validateSkill.mutate()}
          >
            {t('connection.validate')}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 text-xs"
            disabled={testSkill.isPending}
            onClick={() => testSkill.mutate()}
          >
            {t('connection.test')}
          </Button>
        </div>
      )}

      {error && <ConnectionErrorAlert message={error} />}
      {validation && (
        <div className="flex flex-col gap-0.5 text-[11px]" role="status">
          <div className="flex items-center gap-1">
            {validation.valid ? (
              <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-hidden="true" />
            ) : (
              <XCircle className="h-3.5 w-3.5 text-destructive-text" aria-hidden="true" />
            )}
            <span className="text-muted-foreground">
              {validation.valid ? t('connection.valid') : validation.errors.join('; ')}
            </span>
          </div>
          {validation.warnings.map((warning) => (
            <span key={warning} className="text-destructive-text">
              {warning}
            </span>
          ))}
        </div>
      )}
      {testResult && (
        <div className="flex items-center gap-1 text-[11px]" role="status">
          {testResult.passed ? (
            <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-hidden="true" />
          ) : (
            <XCircle className="h-3.5 w-3.5 text-destructive-text" aria-hidden="true" />
          )}
          <span className="text-muted-foreground">
            {testResult.passed ? t('connection.testPassed') : t('connection.testFailed')}
            {testResult.rendered ? `: ${testResult.rendered}` : ''}
          </span>
        </div>
      )}

      {showVersions && <SkillVersions botId={botId} skill={skill} />}
    </div>
  );
}

export function BotSkillsSection({ botId }: { botId: number | string }) {
  const { t } = useTranslation('bots');
  const translate = t as unknown as ConnectionTranslate;
  const qc = useQueryClient();
  const queryKey = ['bot-skills', String(botId)];

  const skillsQ = useQuery({
    queryKey,
    queryFn: () => botSkillApi.list(botId),
  });

  const [skillKey, setSkillKey] = useState('');
  const [skillScope, setSkillScope] = useState('bot');
  const [skillProjectId, setSkillProjectId] = useState('');
  const [skillContent, setSkillContent] = useState('');
  const [formError, setFormError] = useState<string | null>(null);

  const createSkill = useMutation({
    mutationFn: (input: Parameters<typeof botSkillApi.create>[1]) => botSkillApi.create(botId, input),
    onSuccess: async () => {
      toast.success(t('connection.skillCreated'));
      setSkillKey('');
      setSkillProjectId('');
      setSkillContent('');
      setFormError(null);
      await qc.invalidateQueries({ queryKey });
    },
    onError: (err) => {
      const message = botConnectionErrorMessage(translate, err);
      setFormError(message);
      toast.error(message);
    },
  });

  const submitCreate = () => {
    if (!skillContent.trim()) {
      setFormError(t('connection.error.skillContentRequired'));
      return;
    }
    const project = parseOptionalPositiveId(skillProjectId);
    if (skillScope === 'project' && (project.value == null || !project.ok)) {
      setFormError(t('connection.error.projectRequired'));
      return;
    }
    if (!project.ok) {
      setFormError(t('connection.error.invalidProject'));
      return;
    }
    setFormError(null);
    createSkill.mutate({
      key: skillKey.trim() || undefined,
      content: skillContent,
      scope: skillScope,
      project_id: skillScope === 'project' ? project.value : undefined,
    });
  };

  const skills = skillsQ.data ?? [];

  return (
    <section className="flex flex-col gap-2 border-t pt-4" data-testid="bot-skills">
      <h4 className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
        <Wrench className="h-3.5 w-3.5" aria-hidden="true" />
        {t('connection.skillTitle')}
      </h4>
      <p className="text-xs text-muted-foreground">{t('connection.skillDescription')}</p>
      {skillsQ.isError && (
        <ConnectionErrorAlert message={botConnectionErrorMessage(translate, skillsQ.error)} />
      )}
      {skills.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t('connection.noSkills')}</p>
      ) : (
        skills.map((s) => <SkillCard key={s.id} botId={botId} skill={s} />)
      )}

      <div className="flex flex-col gap-1.5 rounded-md border border-dashed p-2">
        <div className="flex flex-wrap gap-1.5">
          <Input
            className="h-8 w-24 text-xs"
            placeholder={t('connection.skillKey')}
            value={skillKey}
            onChange={(e) => setSkillKey(e.target.value)}
            aria-label={t('connection.skillKey')}
          />
          <Select value={skillScope} onValueChange={setSkillScope}>
            <SelectTrigger className="h-8 w-28 text-xs" aria-label={t('connection.scopeLabel')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="bot">{t('connection.scope.bot')}</SelectItem>
              <SelectItem value="project">{t('connection.scope.project')}</SelectItem>
            </SelectContent>
          </Select>
          {skillScope === 'project' && (
            <Input
              className="h-8 w-24 text-xs"
              placeholder={t('connection.projectId')}
              value={skillProjectId}
              onChange={(e) => setSkillProjectId(e.target.value)}
              aria-label={t('connection.projectId')}
            />
          )}
        </div>
        <Textarea
          rows={3}
          className="text-xs"
          placeholder={t('connection.skillContent')}
          value={skillContent}
          onChange={(e) => setSkillContent(e.target.value)}
          aria-label={t('connection.skillContent')}
        />
        <Button
          type="button"
          size="sm"
          variant="secondary"
          className="h-8 w-fit gap-1 text-xs"
          disabled={!skillContent || createSkill.isPending}
          onClick={submitCreate}
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connection.createSkill')}
        </Button>
        {formError && <ConnectionErrorAlert message={formError} />}
      </div>
    </section>
  );
}
