import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Building2, HelpCircle, Loader2, Trash2, User } from 'lucide-react';
import { toast } from 'sonner';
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
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { useProjectsWithStats } from '@/lib/hooks/use-projects';
import {
  useAddBotProject,
  useBotProjects,
  useCreateBot,
  useDeleteBot,
  useRemoveBotProject,
  useSetBotDefaultProject,
  useUpdateBot,
} from '@/lib/hooks/use-bots';
import {
  BOT_TEMPLATES,
  botOwnerRef,
  botTemplateById,
  projectsForOwner,
  type BotTemplateId,
} from '@/lib/bot-utils';
import { OwnerPicker } from '@/components/shared/owner-picker';
import { CLI_TYPES, isCliType, type CliType } from '@/lib/cli-types';
import {
  botProviderBindingFields,
  botProviderBindingFromSettings,
  parseBotSettings,
  type Bot,
  type BotStatus,
} from '@/types/bot';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import type { OwnerRef } from '@/types/org';
import { api } from '@/lib/api';
import { useNodes } from '@/lib/hooks/use-nodes';
import {
  buildNodesById,
  ensureLocalNode,
  extractBotNode,
  isNodeRemoved,
  sameOwner,
  sortNodes,
} from '@/types/node';
import type { EnvProvider } from '@/types/api';

interface BotFormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot?: Bot | null;
  initialTemplate?: BotTemplateId;
  onSaved?: (bot: Bot) => void;
}

function nodeIdForApi(nodeId: string | undefined, isLocal: boolean): number | string {
  if (isLocal) return 0;
  const trimmed = (nodeId ?? '').trim();
  if (!trimmed || trimmed === 'local') return 0;
  const numeric = Number(trimmed);
  return Number.isFinite(numeric) && numeric > 0 ? Math.trunc(numeric) : trimmed;
}

const DEFAULT_CLI: CliType = 'claude';
const PERMISSION_MODES = ['bypassPermissions', 'autohost', 'acceptEdits', 'default'] as const;
type BotPermissionMode = (typeof PERMISSION_MODES)[number];
const DEFAULT_PERMISSION_MODE: BotPermissionMode = 'bypassPermissions';

export function BotFormDialog({
  open,
  onOpenChange,
  bot,
  initialTemplate = 'general',
  onSaved,
}: BotFormDialogProps) {
  const { t } = useTranslation('bots');
  const { t: tNodes } = useTranslation('nodes');
  const isEdit = !!bot;
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId });
  const { projects } = useProjectsWithStats('active');
  const { data: linkedProjects } = useBotProjects(open && isEdit ? bot.id : undefined);
  const { data: nodesData, isError: nodesLoadError } = useNodes();
  const createBot = useCreateBot();
  const updateBot = useUpdateBot(bot?.id ?? '');
  const deleteBot = useDeleteBot();
  const addProject = useAddBotProject(bot?.id ?? '');
  const removeProject = useRemoveBotProject(bot?.id ?? '');
  const setDefaultProject = useSetBotDefaultProject(bot?.id ?? '');

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [template, setTemplate] = useState<BotTemplateId>(initialTemplate);
  const [cliType, setCliType] = useState<CliType>(DEFAULT_CLI);
  const [providerBinding, setProviderBinding] = useState('inherit');
  const [providers, setProviders] = useState<EnvProvider[]>([]);
  const [permissionMode, setPermissionMode] = useState<BotPermissionMode>(DEFAULT_PERMISSION_MODE);
  const [soul, setSoul] = useState('');
  const [nodeId, setNodeId] = useState('');
  const [status, setStatus] = useState<BotStatus>('active');
  const [selectedProjects, setSelectedProjects] = useState<number[]>([]);
  const [defaultProjectId, setDefaultProjectId] = useState<number | null>(null);
  const [soulTouched, setSoulTouched] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteConfirmName, setDeleteConfirmName] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!deleteOpen) setDeleteConfirmName('');
  }, [deleteOpen]);

  useEffect(() => {
    if (!open) return;
    if (bot) {
      const settings = parseBotSettings(bot.settings);
      const templateId = botTemplateById(settings.template);
      setName(bot.name);
      setDescription(bot.description ?? '');
      setTemplate(templateId.id);
      setCliType(isCliType(settings.cli_type ?? '') ? (settings.cli_type as CliType) : DEFAULT_CLI);
      setProviderBinding(botProviderBindingFromSettings(settings));
      const pm = typeof settings.permission_mode === 'string' ? settings.permission_mode : '';
      setPermissionMode(
        (PERMISSION_MODES as readonly string[]).includes(pm)
          ? (pm as BotPermissionMode)
          : DEFAULT_PERMISSION_MODE,
      );
      setSoul(settings.soul ?? '');
      const rawNodeId = bot.node_id ?? (typeof settings.node_id === 'string' || typeof settings.node_id === 'number' ? settings.node_id : null);
      const removedNode = bot.node_removed === true || bot.node_status === 'removed';
      setNodeId(removedNode || rawNodeId === null || rawNodeId === undefined ? '' : String(rawNodeId));
      setStatus(bot.status ?? 'active');
      setDefaultProjectId(bot.default_project_id ?? null);
      setOwner(botOwnerRef(bot));
      setSoulTouched(true);
    } else {
      const tpl = botTemplateById(initialTemplate);
      setName('');
      setDescription('');
      setTemplate(tpl.id);
      setCliType(isCliType(tpl.defaultCliType) ? (tpl.defaultCliType as CliType) : DEFAULT_CLI);
      setProviderBinding('inherit');
      setPermissionMode(DEFAULT_PERMISSION_MODE);
      setSoul(t(`form.templates.${tpl.id}.soul`));
      setNodeId('');
      setStatus('active');
      setSelectedProjects([]);
      setDefaultProjectId(null);
      setOwner({ type: 'user', id: currentUserId });
      setSoulTouched(false);
    }
  }, [open, bot, initialTemplate, t, currentUserId]);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    api
      .listEnvProviders()
      .then((list) => {
        if (!cancelled) setProviders(list ?? []);
      })
      .catch(() => {
        if (!cancelled) setProviders([]);
      });
    return () => {
      cancelled = true;
    };
  }, [open]);

  const namedGroups = useMemo(
    () =>
      [...new Set(providers.map((p) => p.group_name).filter(Boolean))].sort((a, b) =>
        a.localeCompare(b, 'zh-Hans-CN'),
      ),
    [providers],
  );

  useEffect(() => {
    if (!open || !bot || !linkedProjects) return;
    const nextIds = linkedProjects.map((p) => p.project_id);
    const def = linkedProjects.find((p) => p.is_default);
    const nextDefault = def?.project_id ?? bot.default_project_id ?? null;
    setSelectedProjects((prev) =>
      prev.length === nextIds.length && prev.every((id, i) => id === nextIds[i]) ? prev : nextIds,
    );
    setDefaultProjectId((prev) => (prev === nextDefault ? prev : nextDefault));
  }, [open, bot, linkedProjects]);

  const projectOptions = useMemo(
    () => projectsForOwner(projects ?? [], owner),
    [projects, owner],
  );
  const allNodes = useMemo(
    () => sortNodes(ensureLocalNode(nodesData ?? [], tNodes('card.local'))),
    [nodesData, tNodes],
  );
  const nodesById = useMemo(() => buildNodesById(allNodes), [allNodes]);
  const localNode = useMemo(
    () => allNodes.find((node) => node.local || node.isDefault) ?? allNodes[0] ?? null,
    [allNodes],
  );
  const localNodeId = localNode?.id ?? 'local';
  const eligibleNodes = useMemo(
    () =>
      allNodes.filter((node) => {
        if (isNodeRemoved(node)) return false;
        return sameOwner(node, owner);
      }),
    [allNodes, owner],
  );
  const botNodeRef = useMemo(
    () => (bot ? extractBotNode(bot, nodesById) : null),
    [bot, nodesById],
  );
  const botNodeRemoved =
    bot?.node_removed === true ||
    bot?.node_status === 'removed' ||
    (botNodeRef ? botNodeRef.removed : false);
  const effectiveNodeId = useMemo(() => {
    if (nodeId === '' || nodeId === 'local' || nodeId === '0') return localNodeId;
    return nodeId;
  }, [nodeId, localNodeId]);
  const needsNodeReassign = isEdit && botNodeRemoved;
  const selectedNode =
    needsNodeReassign && !nodeId
      ? null
      : (eligibleNodes.find((node) => node.id === effectiveNodeId) ?? null);
  const initialEffectiveNodeId = useMemo(() => {
    if (!bot) return '';
    const raw = bot.node_id ?? null;
    const rawStr = raw === null || raw === undefined ? '' : String(raw);
    if (rawStr === '' || rawStr === 'local' || rawStr === '0') return localNodeId;
    return rawStr;
  }, [bot, localNodeId]);
  const onlineNodes = eligibleNodes.filter((node) => node.online);

  useEffect(() => {
    if (!open || !needsNodeReassign) return;
    setNodeId((prev) => {
      if (!prev) return prev;
      const selectable = eligibleNodes.some((node) => node.id === prev && node.online);
      return selectable ? prev : '';
    });
  }, [open, needsNodeReassign, eligibleNodes]);

  useEffect(() => {
    if (!open || isEdit || owner.type !== 'org' || nodeId) return;
    const firstOnline = eligibleNodes.find((node) => node.online);
    if (firstOnline) setNodeId(firstOnline.id);
  }, [open, isEdit, owner.type, nodeId, eligibleNodes]);
  const busy = saving || createBot.isPending || updateBot.isPending || deleteBot.isPending;
  const deleteConfirmMatches =
    !!bot && deleteConfirmName.trim() !== '' && deleteConfirmName.trim() === bot.name.trim();
  const ownerLabel =
    owner.type === 'org'
      ? (myOrgs.find((o) => o.id === owner.id)?.name ?? t('form.orgFallback', { id: owner.id }))
      : t('common:ownerFilter.personal');
  const OwnerIcon = owner.type === 'org' ? Building2 : User;

  const handleOwnerChange = (next: OwnerRef) => {
    setOwner(next);
    if (!bot) {
      setSelectedProjects([]);
      setDefaultProjectId(null);
      setNodeId('');
    }
  };

  const handleTemplateChange = (value: string) => {
    const next = botTemplateById(value);
    setTemplate(next.id);
    if (!soulTouched) {
      setSoul(t(`form.templates.${next.id}.soul`));
    }
  };

  const toggleProject = (projectId: number, checked: boolean) => {
    setSelectedProjects((prev) => {
      if (checked) return Array.from(new Set([...prev, projectId]));
      return prev.filter((id) => id !== projectId);
    });
    setDefaultProjectId((prev) => {
      if (checked) return prev === null ? projectId : prev;
      return prev === projectId ? null : prev;
    });
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || busy) return;
    const baseSettings = bot ? parseBotSettings(bot.settings) : {};
    const providerFields = botProviderBindingFields(providerBinding);
    const settings = {
      ...baseSettings,
      template,
      cli_type: cliType,
      ...providerFields,
      permission_mode: permissionMode,
      soul: soul.trim(),
    };
    const selectedIsLocal =
      !selectedNode || selectedNode.local || selectedNode.id === 'local' || selectedNode.isDefault;
    const nodeChangedForEdit =
      isEdit &&
      effectiveNodeId !== initialEffectiveNodeId;
    const shouldSendNode =
      !isEdit ? !selectedIsLocal : nodeChangedForEdit;
    const nodeField = shouldSendNode
      ? { node_id: nodeIdForApi(selectedNode?.id, selectedIsLocal) }
      : {};
    if (needsNodeReassign && !selectedNode) return;
    setSaving(true);
    try {
      if (bot) {
        const updated = await updateBot.mutateAsync({
          name: name.trim(),
          description: description.trim(),
          status,
          settings,
          default_project_id: defaultProjectId,
          ...nodeField,
        });
        const currentIds = new Set((linkedProjects ?? []).map((p) => p.project_id));
        for (const pid of selectedProjects) {
          if (!currentIds.has(pid)) {
            await addProject.mutateAsync({ projectId: pid, isDefault: pid === defaultProjectId });
          }
        }
        for (const pid of currentIds) {
          if (!selectedProjects.includes(pid)) {
            await removeProject.mutateAsync(pid);
          }
        }
        if (defaultProjectId !== null && selectedProjects.includes(defaultProjectId)) {
          await setDefaultProject.mutateAsync(defaultProjectId);
        }
        toast.success(t('form.updateSuccess'));
        onSaved?.(updated);
      } else {
        const created = await createBot.mutateAsync({
          name: name.trim(),
          description: description.trim(),
          status,
          settings,
          project_ids: selectedProjects,
          default_project_id:
            defaultProjectId !== null && selectedProjects.includes(defaultProjectId)
              ? defaultProjectId
              : undefined,
          ...(owner.id > 0 ? { owner: { type: owner.type, id: owner.id } } : {}),
          ...nodeField,
        });
        toast.success(t('form.createSuccess'));
        onSaved?.(created);
      }
      onOpenChange(false);
    } catch (err) {
      toast.error(
        `${t(isEdit ? 'form.updateFailed' : 'form.createFailed')}: ${err instanceof Error ? err.message : String(err)}`,
      );
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (!bot) return;
    try {
      await deleteBot.mutateAsync(bot.id);
      toast.success(t('form.deleteSuccess'));
      setDeleteOpen(false);
      onOpenChange(false);
    } catch (err) {
      toast.error(`${t('form.deleteFailed')}: ${err instanceof Error ? err.message : String(err)}`);
    }
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="max-w-xl">
          <DialogHeader>
            <DialogTitle>
              {isEdit && bot
                ? t('form.editTitleNamed', { name: bot.name })
                : t('form.createTitle')}
            </DialogTitle>
            <DialogDescription>{t('form.description')}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            {isEdit ? (
              <div className="flex flex-col gap-1.5">
                <Label>{t('common:ownerFilter.label')}</Label>
                <div className="flex items-center gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm text-foreground">
                  <OwnerIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                  <span className="truncate">{ownerLabel}</span>
                </div>
                <p className="text-xs text-muted-foreground">{t('form.ownerImmutable')}</p>
              </div>
            ) : (
              <div className="flex flex-col gap-1">
                <OwnerPicker value={owner} onChange={handleOwnerChange} userId={currentUserId} />
                {myOrgs.length > 0 && (
                  <p className="text-xs text-muted-foreground">{t('form.ownerHint')}</p>
                )}
              </div>
            )}

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-name">{t('form.name')}</Label>
              <Input
                id="bot-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('form.namePlaceholder')}
                required
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-description">{t('form.descriptionLabel')}</Label>
              <Input
                id="bot-description"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t('form.descriptionPlaceholder')}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-node">{tNodes('form.runNode')}</Label>
              <Select
                value={selectedNode ? effectiveNodeId : '__none__'}
                onValueChange={(v) => {
                  if (v !== '__none__') setNodeId(v);
                }}
              >
                <SelectTrigger id="bot-node" data-testid="bot-node-select">
                  <SelectValue placeholder={tNodes('form.selectNodePlaceholder')} />
                </SelectTrigger>
                <SelectContent>
                  {!selectedNode && (
                    <SelectItem value="__none__" disabled>
                      {tNodes('form.selectNodePlaceholder')}
                    </SelectItem>
                  )}
                  {eligibleNodes.map((node) => {
                    const offline = !node.online;
                    return (
                      <SelectItem key={node.id} value={node.id} disabled={offline}>
                        {node.name}
                        {node.local ? tNodes('form.runNodeLocalSuffix') : ''}
                        {offline ? tNodes('form.runNodeOfflineSuffix') : ''}
                      </SelectItem>
                    );
                  })}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{tNodes('form.runNodeHint')}</p>
              {nodesLoadError && (
                <p className="text-xs text-warning">{tNodes('form.nodeLoadFailed')}</p>
              )}
              {needsNodeReassign && (
                <div
                  className="rounded-md border border-warning/30 bg-warning/10 p-2 text-xs text-warning"
                  data-testid="bot-node-removed-notice"
                >
                  {tNodes('form.nodeRemovedNotice')}
                </div>
              )}
              {onlineNodes.length === 0 && eligibleNodes.length > 0 && (
                <p className="text-xs text-warning">{tNodes('form.noOnlineNodeHint')}</p>
              )}
              <p className="text-[11px] text-muted-foreground">{tNodes('form.runNodeNotice')}</p>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-template">{t('form.template')}</Label>
              <Select value={template} onValueChange={handleTemplateChange}>
                <SelectTrigger id="bot-template">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {BOT_TEMPLATES.map((tpl) => (
                    <SelectItem key={tpl.id} value={tpl.id}>
                      {t(tpl.labelKey)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">
                {t(botTemplateById(template).descriptionKey)}
              </p>
            </div>

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="bot-cli">{t('form.cliType')}</Label>
                <Select value={cliType} onValueChange={(v) => setCliType(v as CliType)}>
                  <SelectTrigger id="bot-cli">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {CLI_TYPES.map((cli) => (
                      <SelectItem key={cli} value={cli}>
                        {cli}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="flex flex-col gap-1.5">
                <div className="flex items-center gap-1">
                  <Label htmlFor="bot-model">{t('form.model')}</Label>
                  <TooltipProvider delayDuration={150}>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          aria-label={t('form.modelHintLabel')}
                          className="inline-flex h-3.5 w-3.5 items-center justify-center rounded-full text-muted-foreground transition-colors hover:text-foreground"
                        >
                          <HelpCircle className="h-3.5 w-3.5" aria-hidden="true" />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent className="max-w-64 text-xs">{t('form.providerHint')}</TooltipContent>
                    </Tooltip>
                  </TooltipProvider>
                </div>
                <Select value={providerBinding} onValueChange={setProviderBinding}>
                  <SelectTrigger id="bot-model">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="inherit">{t('form.providerInherit')}</SelectItem>
                    <SelectItem value="none">{t('form.providerNone')}</SelectItem>
                    {namedGroups.length > 0 && (
                      <SelectGroup>
                        <SelectLabel>{t('form.providerGroups')}</SelectLabel>
                        {namedGroups.map((group) => (
                          <SelectItem key={`g:${group}`} value={`g:${group}`}>
                            {t('form.providerGroupLabel', { group })}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    )}
                    <SelectGroup>
                      <SelectLabel>{t('form.providerSingles')}</SelectLabel>
                      {providers.map((p) => (
                        <SelectItem key={p.id} value={`p:${p.id}`}>
                          {p.name}
                          {p.model ? ` · ${p.model}` : ''}
                          {!p.enabled ? t('form.providerDisabled') : ''}
                          {p.cooldown_until && new Date(p.cooldown_until).getTime() > Date.now()
                            ? t('form.providerLimited')
                            : ''}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <p className="-mt-2 text-xs text-muted-foreground">{t('form.providerModeHint')}</p>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-permission-mode">{t('form.permissionMode')}</Label>
              <Select
                value={permissionMode}
                onValueChange={(v) => setPermissionMode(v as BotPermissionMode)}
              >
                <SelectTrigger id="bot-permission-mode">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {PERMISSION_MODES.map((mode) => (
                    <SelectItem key={mode} value={mode}>
                      {t(`form.permissionModes.${mode}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{t('form.permissionModeHint')}</p>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label>{t('form.projects')}</Label>
              <p className="text-xs text-muted-foreground">{t('form.projectsHint')}</p>
              <div className="max-h-40 overflow-y-auto rounded-md border p-2">
                {projectOptions.length === 0 ? (
                  <p className="text-xs text-muted-foreground">{t('form.noProjects')}</p>
                ) : (
                  <div className="flex flex-col gap-2">
                    {projectOptions.map((project) => (
                      <label
                        key={project.id}
                        className="flex cursor-pointer items-center gap-2 text-sm"
                      >
                        <Checkbox
                          checked={selectedProjects.includes(project.id)}
                          onCheckedChange={(v) => toggleProject(project.id, v === true)}
                        />
                        <span className="truncate">{project.name}</span>
                      </label>
                    ))}
                  </div>
                )}
              </div>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-default-project">{t('form.defaultProject')}</Label>
              <Select
                value={defaultProjectId === null ? 'none' : String(defaultProjectId)}
                onValueChange={(v) => {
                  if (v === 'none') setDefaultProjectId(null);
                  else if (v && Number(v) > 0) setDefaultProjectId(Number(v));
                }}
                disabled={selectedProjects.length === 0}
              >
                <SelectTrigger id="bot-default-project">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">{t('form.defaultProjectAuto')}</SelectItem>
                  {projectOptions
                    .filter((p) => selectedProjects.includes(p.id))
                    .map((project) => (
                      <SelectItem key={project.id} value={String(project.id)}>
                        {project.name}
                      </SelectItem>
                    ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{t('form.defaultProjectHint')}</p>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="bot-soul">{t('form.soul')}</Label>
              <Textarea
                id="bot-soul"
                value={soul}
                onChange={(e) => {
                  setSoul(e.target.value);
                  setSoulTouched(true);
                }}
                placeholder={t('form.soulPlaceholder')}
                rows={4}
              />
              <p className="text-xs text-muted-foreground">{t('form.soulHint')}</p>
            </div>

            {isEdit && (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="bot-status">{t('form.status')}</Label>
                <Select value={status} onValueChange={(v) => setStatus(v as BotStatus)}>
                  <SelectTrigger id="bot-status">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="active">{t('status.bot.active')}</SelectItem>
                    <SelectItem value="paused">{t('status.bot.paused')}</SelectItem>
                    <SelectItem value="archived">{t('status.bot.archived')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}

            <DialogFooter className="items-center">
              {isEdit && (
                <Button
                  type="button"
                  variant="ghost"
                  className="mr-auto text-destructive-text hover:text-destructive-text"
                  disabled={busy}
                  onClick={() => setDeleteOpen(true)}
                >
                  <Trash2 className="h-4 w-4" aria-hidden="true" />
                  {t('form.delete')}
                </Button>
              )}
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
                disabled={busy}
              >
                {t('common:actions.cancel')}
              </Button>
              <Button
                type="submit"
                disabled={busy || !name.trim() || (needsNodeReassign && !selectedNode)}
              >
                {busy && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
                {t(isEdit ? 'form.save' : 'form.create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('form.deleteConfirmTitle')}</AlertDialogTitle>
            <AlertDialogDescription>{t('form.deleteConfirmDesc')}</AlertDialogDescription>
          </AlertDialogHeader>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="bot-delete-confirm">
              {t('form.deleteConfirmInputLabel', { name: bot?.name ?? '' })}
            </Label>
            <Input
              id="bot-delete-confirm"
              value={deleteConfirmName}
              onChange={(e) => setDeleteConfirmName(e.target.value)}
              placeholder={t('form.deleteConfirmInputPlaceholder', { name: bot?.name ?? '' })}
              autoComplete="off"
            />
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteBot.isPending}>
              {t('common:actions.cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteBot.isPending || !deleteConfirmMatches}
              onClick={(e) => {
                e.preventDefault();
                if (!deleteConfirmMatches) return;
                void handleDelete();
              }}
            >
              {t('form.deleteConfirmAction')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
