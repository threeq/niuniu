import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown, HelpCircle, Plus, RefreshCw, Server, Trash2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { ModelInput } from '@/components/models/model-input'
import { PlatformModelPicker } from '@/components/models/platform-model-picker'
import { ModelRefreshDialog } from '@/components/models/model-refresh-dialog'
import { OwnerPicker } from '@/components/shared/owner-picker'
import { api } from '@/lib/api'
import {
  CUSTOM_TEMPLATE,
  PROVIDER_PRESETS,
  accountRef,
  findProviderPreset,
  maskSecret,
  parseAccountRef,
  resolveProviderTemplate,
  type ProviderPresetDefinition,
} from '@/lib/provider-presets'
import type { OwnerRef } from '@/types/org'
import type { CreateEnvProviderData, EnvAccount, EnvProvider } from '@/types/api'

type KeyValueRow = { key: string; value: string }
type BaseUrlRow = { protocol: string; url: string }

function baseUrlRowsOf(urls: Record<string, string> | undefined): BaseUrlRow[] {
  return Object.entries(urls ?? {}).map(([protocol, url]) => ({ protocol, url }))
}

function keyValueRowsOf(map: Record<string, string> | undefined): KeyValueRow[] {
  return Object.entries(map ?? {}).map(([key, value]) => ({ key, value }))
}

function rowsToRecord(rows: KeyValueRow[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const row of rows) {
    if (row.key.trim()) out[row.key.trim()] = row.value
  }
  return out
}

export interface ProviderEditDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Provider being edited; null for create / duplicate. */
  provider: EnvProvider | null
  /** Source provider when creating a copy; null otherwise. */
  duplicateFrom?: EnvProvider | null
  accounts: EnvAccount[]
  currentUserId: number
  modelNames: string[]
  onAddModel: (name: string) => void
  onSaved: () => void
}

export function ProviderEditDialog({
  open,
  onOpenChange,
  provider,
  duplicateFrom = null,
  accounts,
  currentUserId,
  modelNames,
  onAddModel,
  onSaved,
}: ProviderEditDialogProps) {
  const { t } = useTranslation('settings')
  const queryClient = useQueryClient()

  const [name, setName] = useState('')
  const [templateId, setTemplateId] = useState<string>(CUSTOM_TEMPLATE)
  const [platform, setPlatform] = useState('')
  const [description, setDescription] = useState('')
  const [baseUrls, setBaseUrls] = useState<BaseUrlRow[]>([])
  const [apiKeyRef, setApiKeyRef] = useState('')
  const [pastedKey, setPastedKey] = useState('')
  const [accountPickerOpen, setAccountPickerOpen] = useState(false)
  const [model, setModel] = useState('')
  const [haiku, setHaiku] = useState('')
  const [sonnet, setSonnet] = useState('')
  const [opus, setOpus] = useState('')
  const [subagent, setSubagent] = useState('')
  const [codexModel, setCodexModel] = useState('')
  const [extraEnv, setExtraEnv] = useState<KeyValueRow[]>([])
  const [groupName, setGroupName] = useState('')
  const [contextWindow, setContextWindow] = useState(0)
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId })
  const [showRoles, setShowRoles] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [refreshOpen, setRefreshOpen] = useState(false)

  const applyPreset = (preset: ProviderPresetDefinition) => {
    setPlatform(preset.id)
    setBaseUrls(baseUrlRowsOf(preset.baseUrls))
    setModel(preset.model)
    setHaiku(preset.haikuModel ?? '')
    setSonnet(preset.sonnetModel ?? '')
    setOpus(preset.opusModel ?? '')
    setSubagent(preset.subagentModel ?? '')
    setCodexModel(preset.codexModel ?? '')
    setExtraEnv(keyValueRowsOf(preset.extraEnv))
    setContextWindow(preset.contextWindow ?? 0)
  }

  useEffect(() => {
    if (!open) return
    setError('')
    setPastedKey('')
    setAccountPickerOpen(false)
    setShowRoles(false)
    setShowAdvanced(false)
    const source = provider ?? duplicateFrom
    if (!source) {
      const preset = PROVIDER_PRESETS[0]
      setTemplateId(preset.id)
      setName(preset.accountName)
      setDescription('')
      setGroupName('')
      setApiKeyRef('')
      setOwner({ type: 'user', id: currentUserId })
      applyPreset(preset)
      return
    }
    setTemplateId(resolveProviderTemplate(source.platform))
    setPlatform(source.platform)
    setName(provider ? source.name : `${source.name} (copy)`)
    setDescription(source.description)
    setBaseUrls(baseUrlRowsOf(source.base_urls))
    setApiKeyRef(source.api_key)
    setModel(source.model)
    setHaiku(source.haiku_model)
    setSonnet(source.sonnet_model)
    setOpus(source.opus_model)
    setSubagent(source.subagent_model)
    setCodexModel(source.codex_model ?? '')
    setExtraEnv(keyValueRowsOf(source.extra_env))
    setGroupName(source.group_name ?? '')
    setContextWindow(source.context_window ?? 0)
    setOwner({ type: 'user', id: currentUserId })
    // provider / duplicateFrom objects are stable while the dialog is open.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, provider, duplicateFrom, currentUserId])

  const preset = findProviderPreset(templateId)
  const selectedAccountName = parseAccountRef(apiKeyRef)
  const selectedAccount = selectedAccountName
    ? accounts.find((a) => a.name === selectedAccountName)
    : undefined

  const handleTemplateChange = (value: string) => {
    const previous = findProviderPreset(templateId)
    setTemplateId(value)
    const next = findProviderPreset(value)
    if (next) {
      if (!name.trim() || (previous && name === previous.accountName)) {
        setName(next.accountName)
      }
      applyPreset(next)
    } else if (previous && platform === previous.id) {
      setPlatform('')
    }
  }

  const configuredLabel = pastedKey.trim()
    ? t('env.provider.apiKeyConfigured')
    : selectedAccountName
      ? selectedAccount
        ? selectedAccount.api_key.trim()
          ? t('env.provider.apiKeyConfiguredAccount', { name: selectedAccountName })
          : ''
        : t('env.provider.apiKeyConfiguredUnknownAccount', { name: selectedAccountName })
      : (apiKeyRef ?? '').trim()
        ? t('env.provider.apiKeyConfigured')
        : ''

  const handleSave = async () => {
    if (!name.trim() || saving) return
    setSaving(true)
    setError('')
    try {
      let resolvedRef = apiKeyRef
      const pasted = pastedKey.trim()
      if (pasted) {
        const targetName = selectedAccountName || preset?.accountName || name.trim()
        const existing = accounts.find((a) => a.name === targetName)
        if (existing) {
          await api.updateEnvAccount(existing.id, {
            name: existing.name,
            description: existing.description,
            api_key: pasted,
          })
        } else {
          await api.createEnvAccount({
            name: targetName,
            description: '',
            api_key: pasted,
            owner: provider ? undefined : owner,
          })
        }
        resolvedRef = accountRef(targetName)
      }
      const baseUrlMap = Object.fromEntries(
        baseUrls
          .filter((b) => b.protocol && b.url.trim())
          .map((b) => [b.protocol, b.url.trim()])
      )
      const data: CreateEnvProviderData = {
        name: name.trim(),
        platform: templateId === CUSTOM_TEMPLATE ? platform.trim() : templateId,
        description,
        base_urls: baseUrlMap,
        api_key: resolvedRef,
        model,
        haiku_model: haiku,
        sonnet_model: sonnet,
        opus_model: opus,
        subagent_model: subagent,
        codex_model: codexModel,
        extra_env: rowsToRecord(extraEnv),
        context_window: contextWindow,
        group_name: groupName.trim(),
        group_position: provider?.group_position,
        enabled: provider?.enabled,
        owner: provider ? undefined : owner,
      }
      if (provider) {
        await api.updateEnvProvider(provider.id, data)
      } else {
        await api.createEnvProvider(data)
      }
      queryClient.invalidateQueries({ queryKey: ['env-providers'] })
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] })
      onSaved()
      onOpenChange(false)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="sm:max-w-xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Server className="h-4 w-4 text-info" aria-hidden />
              {provider
                ? `${t('env.provider.editTitle')}${provider.name ? ` · ${provider.name}` : ''}`
                : t('env.provider.createTitle')}
            </DialogTitle>
            <DialogDescription>{t('env.provider.description')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-4">
            {!provider && (
              <OwnerPicker
                value={owner}
                onChange={setOwner}
                userId={currentUserId}
                autoSelectDefault={true}
              />
            )}

            <section className="space-y-3">
              <h4 className="text-xs font-medium text-muted-foreground">
                {t('env.provider.sectionBasic')}
              </h4>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <label htmlFor="provider-name" className="block text-sm font-medium text-foreground">
                    {t('env.provider.nameLabel')}
                  </label>
                  <Input
                    id="provider-name"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={t('env.provider.namePlaceholder')}
                  />
                </div>
                <div className="space-y-1.5" data-testid="platform-template-select">
                  <label htmlFor="provider-template" className="block text-sm font-medium text-foreground">
                    {t('env.provider.platformLabel')}
                  </label>
                  <Select value={templateId} onValueChange={handleTemplateChange}>
                    <SelectTrigger id="provider-template" aria-label={t('env.provider.platformLabel')}>
                      <SelectValue placeholder={t('env.provider.platformPlaceholder')} />
                    </SelectTrigger>
                    <SelectContent>
                      {PROVIDER_PRESETS.map((p) => (
                        <SelectItem key={p.id} value={p.id}>
                          {t(p.labelKey)}
                        </SelectItem>
                      ))}
                      <SelectItem value={CUSTOM_TEMPLATE}>
                        {t('env.provider.templateCustom')}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

              {templateId === CUSTOM_TEMPLATE && (
                <div className="space-y-1.5">
                  <label htmlFor="provider-platform" className="block text-sm font-medium text-foreground">
                    {t('env.provider.customPlatformLabel')}
                  </label>
                  <Input
                    id="provider-platform"
                    value={platform}
                    onChange={(e) => setPlatform(e.target.value)}
                    placeholder={t('env.provider.customPlatformPlaceholder')}
                  />
                </div>
              )}

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor="provider-api-key" className="block text-sm font-medium text-foreground">
                    {t('env.provider.apiKeyLabel')}
                  </label>
                  <button
                    type="button"
                    onClick={() => setAccountPickerOpen((v) => !v)}
                    aria-expanded={accountPickerOpen}
                    className="text-xs font-normal text-info hover:text-info/80"
                  >
                    {selectedAccountName
                      ? t('env.provider.changeAccount')
                      : t('env.provider.useExistingAccount')}
                  </button>
                </div>
                <div className="flex items-center gap-2">
                  <Input
                    id="provider-api-key"
                    type="password"
                    autoComplete="new-password"
                    value={pastedKey}
                    onChange={(e) => setPastedKey(e.target.value)}
                    placeholder={
                      selectedAccount?.api_key
                        ? maskSecret(selectedAccount.api_key)
                        : t('env.provider.apiKeyPlaceholder')
                    }
                  />
                  {configuredLabel && (
                    <span className="flex flex-shrink-0 items-center gap-1 text-xs text-success">
                      <span className="h-1.5 w-1.5 rounded-full bg-success" aria-hidden />
                      {configuredLabel}
                    </span>
                  )}
                </div>
                {accountPickerOpen && (
                  <div className="overflow-hidden rounded-md border border-border bg-background">
                    {accounts.length === 0 ? (
                      <p className="px-2 py-1.5 text-xs text-muted-foreground">
                        {t('env.provider.accountPickerEmpty')}
                      </p>
                    ) : (
                      accounts.map((account) => {
                        const selected = selectedAccountName === account.name
                        return (
                          <button
                            key={account.id}
                            type="button"
                            onClick={() => {
                              setApiKeyRef(accountRef(account.name))
                              setPastedKey('')
                              setAccountPickerOpen(false)
                            }}
                            className="flex w-full items-center justify-between gap-2 border-b border-border px-2 py-1.5 text-left text-xs text-foreground last:border-b-0 hover:bg-accent"
                          >
                            <span className="min-w-0 truncate">
                              {account.name}
                              {account.description ? (
                                <span className="ml-1 text-muted-foreground">{account.description}</span>
                              ) : null}
                            </span>
                            <span className="flex flex-shrink-0 items-center gap-1 text-muted-foreground">
                              {account.api_key.trim()
                                ? maskSecret(account.api_key)
                                : t('env.provider.accountNotConfigured')}
                              {selected && <Check className="h-3 w-3 text-info" aria-hidden />}
                            </span>
                          </button>
                        )
                      })
                    )}
                  </div>
                )}
                <p className="text-xs text-muted-foreground">
                  {selectedAccountName
                    ? t('env.provider.apiKeyHint')
                    : t('env.provider.apiKeyPasteHint')}
                </p>
              </div>

              <div className="space-y-1.5">
                <label htmlFor="provider-model" className="block text-sm font-medium text-foreground">
                  {t('env.provider.modelLabel')}
                </label>
                <div className="flex items-start gap-2">
                  <div className="min-w-0 flex-1">
                    <PlatformModelPicker
                      id="provider-model"
                      platform={templateId === CUSTOM_TEMPLATE ? '' : templateId}
                      value={model}
                      onChange={setModel}
                    />
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="flex-shrink-0"
                    disabled={!provider}
                    title={provider ? undefined : t('env.provider.refreshAfterSave')}
                    onClick={() => setRefreshOpen(true)}
                  >
                    <RefreshCw className="mr-1 h-3.5 w-3.5" />
                    {t('models.refreshButton')}
                  </Button>
                </div>
                <p className="text-xs text-muted-foreground">
                  {t('env.provider.defaultModelHint')}
                </p>
              </div>

              <div>
                <button
                  type="button"
                  onClick={() => setShowRoles((v) => !v)}
                  aria-expanded={showRoles}
                  className="flex w-full items-center justify-between rounded-md border border-border bg-background px-3 py-2 text-left text-sm font-medium text-foreground hover:bg-accent"
                >
                  <span>
                    {t('env.provider.roleModelsToggle')}{' '}
                    <span className="text-xs font-normal text-muted-foreground">
                      {t('env.provider.roleModelsSummary')}
                    </span>
                  </span>
                  <ChevronDown
                    className={`h-4 w-4 flex-shrink-0 text-muted-foreground transition-transform duration-150 ${showRoles ? 'rotate-180' : ''}`}
                    aria-hidden
                  />
                </button>
                {showRoles && (
                  <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <label className="block text-xs font-medium text-foreground">
                        {t('env.provider.haikuModelLabel')}
                      </label>
                      <ModelInput
                        value={haiku}
                        onChange={setHaiku}
                        models={modelNames}
                        onAdd={onAddModel}
                        placeholder={t('env.provider.modelPlaceholderFollowDefault')}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label className="block text-xs font-medium text-foreground">
                        {t('env.provider.sonnetModelLabel')}
                      </label>
                      <ModelInput
                        value={sonnet}
                        onChange={setSonnet}
                        models={modelNames}
                        onAdd={onAddModel}
                        placeholder={t('env.provider.modelPlaceholderFollowDefault')}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label className="block text-xs font-medium text-foreground">
                        {t('env.provider.opusModelLabel')}
                      </label>
                      <ModelInput
                        value={opus}
                        onChange={setOpus}
                        models={modelNames}
                        onAdd={onAddModel}
                        placeholder={t('env.provider.modelPlaceholderFollowDefault')}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label className="block text-xs font-medium text-foreground">
                        {t('env.provider.subagentModelLabel')}
                      </label>
                      <ModelInput
                        value={subagent}
                        onChange={setSubagent}
                        models={modelNames}
                        onAdd={onAddModel}
                        placeholder={t('env.provider.modelPlaceholderFollowDefault')}
                      />
                    </div>
                    <div className="space-y-1.5 sm:col-span-2">
                      <label className="block text-xs font-medium text-foreground">
                        {t('env.provider.codexModelLabel')}
                      </label>
                      <ModelInput
                        value={codexModel}
                        onChange={setCodexModel}
                        models={modelNames}
                        onAdd={onAddModel}
                        placeholder={model || t('env.provider.modelPlaceholderFollowDefault')}
                      />
                    </div>
                    <p className="text-xs text-muted-foreground sm:col-span-2">
                      {t('env.provider.roleModelsHint')}
                    </p>
                  </div>
                )}
              </div>
            </section>

            <section>
              <button
                type="button"
                onClick={() => setShowAdvanced((v) => !v)}
                aria-expanded={showAdvanced}
                className="flex w-full items-center justify-between rounded-md border border-border bg-background px-3 py-2 text-left text-sm font-medium text-foreground hover:bg-accent"
              >
                <span>
                  {t('env.provider.advancedToggle')}{' '}
                  <span className="text-xs font-normal text-muted-foreground">
                    {t('env.provider.advancedSummary')}
                  </span>
                </span>
                <ChevronDown
                  className={`h-4 w-4 flex-shrink-0 text-muted-foreground transition-transform duration-150 ${showAdvanced ? 'rotate-180' : ''}`}
                  aria-hidden
                />
              </button>
              {showAdvanced && (
                <div className="mt-3 space-y-4">
                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="block text-sm font-medium text-foreground">
                        {t('env.provider.baseUrlsLabel')}
                      </span>
                      <button
                        type="button"
                        onClick={() =>
                          setBaseUrls((prev) => [
                            ...prev,
                            {
                              protocol: prev.some((b) => b.protocol === 'anthropic') ? 'openai' : 'anthropic',
                              url: '',
                            },
                          ])
                        }
                        className="flex items-center gap-0.5 text-xs text-info hover:text-info/80"
                      >
                        <Plus className="h-3 w-3" />
                        {t('env.provider.addProtocol')}
                      </button>
                    </div>
                    {baseUrls.length === 0 ? (
                      <p className="text-xs italic text-muted-foreground">
                        {t('env.provider.baseUrlsEmpty')}
                      </p>
                    ) : (
                      <div className="space-y-1.5">
                        {baseUrls.map((b, i) => (
                          <div key={i} className="flex items-center gap-1.5">
                            <Select
                              value={b.protocol}
                              onValueChange={(value) =>
                                setBaseUrls((prev) =>
                                  prev.map((x, idx) => (idx === i ? { ...x, protocol: value } : x))
                                )
                              }
                            >
                              <SelectTrigger className="w-32 flex-shrink-0" aria-label={t('env.provider.protocolLabel')}>
                                <SelectValue />
                              </SelectTrigger>
                              <SelectContent>
                                <SelectItem value="anthropic">{t('env.provider.protocolAnthropic')}</SelectItem>
                                <SelectItem value="openai">{t('env.provider.protocolOpenai')}</SelectItem>
                              </SelectContent>
                            </Select>
                            <Input
                              type="text"
                              value={b.url}
                              onChange={(e) =>
                                setBaseUrls((prev) =>
                                  prev.map((x, idx) => (idx === i ? { ...x, url: e.target.value } : x))
                                )
                              }
                              placeholder={t('env.provider.baseUrlPlaceholder')}
                              className="min-w-0 flex-1 font-mono text-xs"
                            />
                            <button
                              type="button"
                              aria-label={t('common:actions.delete')}
                              onClick={() => setBaseUrls((prev) => prev.filter((_, idx) => idx !== i))}
                              className="p-1 text-muted-foreground hover:text-destructive"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        ))}
                      </div>
                    )}
                    <p className="text-xs text-muted-foreground">
                      {t('env.provider.baseUrlsAutoFilledHint')}
                    </p>
                  </div>

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <label htmlFor="provider-desc" className="block text-sm font-medium text-foreground">
                        {t('env.provider.descLabel')}
                      </label>
                      <Input
                        id="provider-desc"
                        value={description}
                        onChange={(e) => setDescription(e.target.value)}
                        placeholder={t('env.provider.descPlaceholder')}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <div className="flex items-center gap-1.5">
                        <label htmlFor="provider-group" className="block text-sm font-medium text-foreground">
                          {t('env.provider.groupLabel')}
                        </label>
                        <TooltipProvider delayDuration={0}>
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <button
                                type="button"
                                aria-label={t('env.provider.groupHint')}
                                className="inline-flex h-5 w-5 items-center justify-center rounded text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                              >
                                <HelpCircle className="h-3.5 w-3.5" aria-hidden />
                              </button>
                            </TooltipTrigger>
                            <TooltipContent className="max-w-xs text-xs">
                              {t('env.provider.groupHint')}
                            </TooltipContent>
                          </Tooltip>
                        </TooltipProvider>
                      </div>
                      <Input
                        id="provider-group"
                        value={groupName}
                        onChange={(e) => setGroupName(e.target.value)}
                        placeholder={t('env.provider.groupPlaceholder')}
                      />
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="block text-sm font-medium text-foreground">
                        {t('env.provider.extraEnvLabel')}
                      </span>
                      <button
                        type="button"
                        onClick={() => setExtraEnv((prev) => [...prev, { key: '', value: '' }])}
                        className="flex items-center gap-0.5 text-xs text-info hover:text-info/80"
                      >
                        <Plus className="h-3 w-3" />
                        {t('common:actions.add')}
                      </button>
                    </div>
                    {extraEnv.length > 0 && (
                      <div className="space-y-1.5">
                        {extraEnv.map((item, index) => (
                          <div key={index} className="flex items-center gap-1.5">
                            <input
                              type="text"
                              value={item.key}
                              onChange={(e) =>
                                setExtraEnv((prev) =>
                                  prev.map((v, i) => (i === index ? { ...v, key: e.target.value } : v))
                                )
                              }
                              placeholder="KEY"
                              className="min-w-0 flex-1 rounded border border-border px-2 py-1 font-mono text-xs focus:outline-none focus:ring-1 focus:ring-ring"
                            />
                            <span className="text-xs text-muted-foreground">=</span>
                            <input
                              type="text"
                              value={item.value}
                              onChange={(e) =>
                                setExtraEnv((prev) =>
                                  prev.map((v, i) => (i === index ? { ...v, value: e.target.value } : v))
                                )
                              }
                              placeholder="value"
                              className="min-w-0 flex-1 rounded border border-border px-2 py-1 font-mono text-xs focus:outline-none focus:ring-1 focus:ring-ring"
                            />
                            <button
                              type="button"
                              aria-label={t('common:actions.delete')}
                              onClick={() => setExtraEnv((prev) => prev.filter((_, i) => i !== index))}
                              className="p-1 text-muted-foreground hover:text-destructive"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        ))}
                      </div>
                    )}
                    <p className="text-xs text-muted-foreground">{t('env.provider.extraEnvHint')}</p>
                  </div>
                </div>
              )}
            </section>

            {error && (
              <p className="text-xs text-destructive" role="alert">
                {error}
              </p>
            )}
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              {t('common:actions.cancel')}
            </Button>
            <Button onClick={() => void handleSave()} disabled={saving || !name.trim()}>
              {saving ? t('common:actions.saving') : t('env.provider.saveProvider')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ModelRefreshDialog
        open={refreshOpen}
        onOpenChange={setRefreshOpen}
        providerId={provider?.id ?? null}
        providerName={name || provider?.name || ''}
        onImported={() => queryClient.invalidateQueries({ queryKey: ['models', 'library'] })}
      />
    </>
  )
}
