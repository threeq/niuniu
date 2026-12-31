import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Check, KeyRound, RefreshCw, Server, Sparkles } from 'lucide-react'
import { toast } from 'sonner'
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
import { PlatformModelPicker } from '@/components/models/platform-model-picker'
import { ModelRefreshDialog } from '@/components/models/model-refresh-dialog'
import { api } from '@/lib/api'
import { botApi } from '@/lib/bot-api'
import { useConfigStore } from '@/stores/config-store'
import {
  PROVIDER_PRESETS,
  findProviderPreset,
  hasUsableProvider,
  maskSecret,
} from '@/lib/provider-presets'

export const PROVIDER_ONBOARDING_DISMISSED_KEY = 'niuniu.providerOnboarding.dismissed.v1'

function readDismissed(): boolean {
  try {
    return typeof window !== 'undefined' && window.localStorage.getItem(PROVIDER_ONBOARDING_DISMISSED_KEY) === '1'
  } catch {
    return false
  }
}

function writeDismissed() {
  try {
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(PROVIDER_ONBOARDING_DISMISSED_KEY, '1')
    }
  } catch {
    // localStorage unavailable (private mode / quota) — still dismiss in memory.
  }
}

/**
 * First-use configuration guide for the personal/Pro edition. Shown only when
 * a usable Provider (enabled + API key resolving to a non-empty account key)
 * is absent. Single welcome screen: pick a platform template, paste the API
 * key or reuse an existing account, pick the default model from the platform's
 * flagship/Flash candidates (or enter one manually), then start. The backend
 * creates/updates the account + provider and binds unbound bots/projects/
 * sessions, so the user lands in the chat with a working model selector.
 * "Set up later" (or closing the dialog) records a dismissal marker.
 */
export function ProviderOnboardingDialog() {
  const personalMode = useConfigStore((s) => s.personalMode)
  const configLoaded = useConfigStore((s) => s.loaded)
  const [dismissed, setDismissed] = useState(readDismissed)
  if (!configLoaded || !personalMode || dismissed) return null
  return (
    <ProviderOnboardingContent
      dismiss={() => {
        writeDismissed()
        setDismissed(true)
      }}
    />
  )
}

function ProviderOnboardingContent({ dismiss }: { dismiss: () => void }) {
  const { t } = useTranslation('settings')
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const [platform, setPlatform] = useState(PROVIDER_PRESETS[0].id)
  const [apiKey, setApiKey] = useState('')
  const [selectedAccountName, setSelectedAccountName] = useState('')
  const [accountPickerOpen, setAccountPickerOpen] = useState(false)
  const [model, setModel] = useState(PROVIDER_PRESETS[0].model)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [savedProviderId, setSavedProviderId] = useState<number | null>(null)
  const [refreshOpen, setRefreshOpen] = useState(false)

  const { data: providers = [], isFetched: providersFetched } = useQuery({
    queryKey: ['env-providers'],
    queryFn: () => api.listEnvProviders(),
  })
  const { data: accounts = [], isFetched: accountsFetched } = useQuery({
    queryKey: ['env-accounts'],
    queryFn: () => api.listEnvAccounts(),
  })
  const loaded = providersFetched && accountsFetched
  const usable = hasUsableProvider(providers, accounts)
  const open = loaded && !usable

  const preset = findProviderPreset(platform)
  const platformLabel = preset ? t(preset.labelKey) : platform
  const selectedAccount = selectedAccountName
    ? accounts.find((a) => a.name === selectedAccountName)
    : undefined
  const hasKey = apiKey.trim() !== '' || (selectedAccount?.api_key.trim() ?? '') !== ''
  const canSave = hasKey && model.trim() !== ''

  const selectPlatform = (id: string) => {
    const next = findProviderPreset(id)
    if (!next) return
    setPlatform(id)
    setModel(next.model)
    setApiKey('')
    setSelectedAccountName('')
    setAccountPickerOpen(false)
    setError('')
    if (savedProviderId !== null) setSavedProviderId(null)
  }

  const persist = async (): Promise<number | null> => {
    const key = apiKey.trim()
    const accountName = selectedAccountName || undefined
    if (!key && !accountName) {
      setError(t('env.onboarding.saveFailed'))
      return null
    }
    const res = await api.onboardEnvProvider({
      platform,
      api_key: key,
      model: model.trim() || undefined,
      account_name: accountName,
    })
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] }),
      queryClient.invalidateQueries({ queryKey: ['sessions'] }),
      queryClient.invalidateQueries({ queryKey: ['bots'] }),
      queryClient.invalidateQueries({ queryKey: ['projects'] }),
    ])
    setSavedProviderId(res.provider.id)
    return res.provider.id
  }

  const handleSave = async () => {
    if (saving || !canSave) return
    setSaving(true)
    setError('')
    try {
      let providerId = savedProviderId
      if (apiKey.trim() || providerId === null) {
        providerId = await persist()
        if (providerId === null) return
      }
      toast.success(t('env.onboarding.success'))
      dismiss()
      let targetBotId: string | null = null
      try {
        const bots = await botApi.list(undefined, { scope: 'all' })
        const targetBot = bots.find((b) => b.main_session_id != null) ?? bots[0]
        if (targetBot) targetBotId = String(targetBot.id)
      } catch {
        // Bot lookup is best-effort: fall back to the sessions list.
      }
      if (targetBotId) {
        void navigate({ to: '/bots/$id', params: { id: targetBotId } })
      } else {
        void navigate({ to: '/sessions' })
      }
    } catch (err) {
      setError(t('env.onboarding.errorGeneric', { detail: err instanceof Error ? err.message : String(err) }))
    } finally {
      setSaving(false)
    }
  }

  const handleRefreshModels = async () => {
    if (saving || !canSave) return
    setSaving(true)
    setError('')
    try {
      if (savedProviderId === null) {
        const providerId = await persist()
        if (providerId === null) return
      }
      setRefreshOpen(true)
    } catch (err) {
      setError(t('env.onboarding.errorGeneric', { detail: err instanceof Error ? err.message : String(err) }))
    } finally {
      setSaving(false)
    }
  }

  const keyPlaceholder = selectedAccount?.api_key
    ? maskSecret(selectedAccount.api_key)
    : t('env.onboarding.apiKeyPlatformPlaceholder', { platform: platformLabel })
  const keyConfiguredLabel = apiKey.trim()
    ? t('env.onboarding.keyFilled')
    : (selectedAccount?.api_key.trim() ?? '') !== ''
      ? t('env.onboarding.keySelectedAccount', { name: selectedAccountName })
      : ''

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) dismiss()
        }}
      >
        <DialogContent className="sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Sparkles className="h-4 w-4 text-brand" aria-hidden />
              {t('env.onboarding.title')}
            </DialogTitle>
            <DialogDescription>{t('env.onboarding.description')}</DialogDescription>
          </DialogHeader>

          <div className="grid grid-cols-1 gap-5 sm:grid-cols-[220px_1fr]">
            <aside className="hidden flex-col rounded-lg border border-border bg-muted/40 p-4 sm:flex">
              <div className="mb-3 flex items-center gap-2">
                <span className="flex h-8 w-8 items-center justify-center rounded-md bg-brand-soft text-sm font-semibold text-brand">
                  牛
                </span>
                <div>
                  <div className="text-sm font-semibold text-foreground">{t('env.onboarding.brandName')}</div>
                  <div className="text-xs text-muted-foreground">{t('env.onboarding.brandSub')}</div>
                </div>
              </div>
              <h3 className="text-base font-semibold text-foreground">
                {t('env.onboarding.welcomeHeadline')}
              </h3>
              <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
                {t('env.onboarding.welcomeBody')}
              </p>
              <ol className="mt-4 space-y-2">
                {[
                  ['1', 'env.onboarding.stepPlatform'],
                  ['2', 'env.onboarding.stepKey'],
                  ['3', 'env.onboarding.stepModel'],
                  ['4', 'env.onboarding.stepRuntime'],
                ].map(([num, key]) => (
                  <li key={key} className="flex items-start gap-2 text-xs text-foreground">
                    <span className="flex h-5 w-5 flex-shrink-0 items-center justify-center rounded-full border border-border text-[10px] text-muted-foreground">
                      {num}
                    </span>
                    <span className="pt-0.5">{t(key)}</span>
                  </li>
                ))}
              </ol>
              <p className="mt-auto pt-4 text-[11px] leading-relaxed text-muted-foreground">
                {t('env.onboarding.leftFoot')}
              </p>
            </aside>

            <div className="space-y-4">
              <div className="space-y-1.5">
                <label className="block text-sm font-medium text-foreground">
                  {t('env.onboarding.platformLabel')}
                </label>
                <div className="grid grid-cols-2 gap-2">
                  {PROVIDER_PRESETS.map((item) => {
                    const selected = platform === item.id
                    return (
                      <button
                        key={item.id}
                        type="button"
                        aria-pressed={selected}
                        onClick={() => selectPlatform(item.id)}
                        className={`flex items-center gap-2 rounded-md border px-2.5 py-2 text-left text-sm transition-colors ${
                          selected
                            ? 'border-brand bg-brand-soft text-brand'
                            : 'border-border bg-background text-foreground hover:bg-accent'
                        }`}
                      >
                        <Server className="h-3.5 w-3.5 flex-shrink-0" aria-hidden />
                        <span className="truncate">{t(item.labelKey)}</span>
                      </button>
                    )
                  })}
                </div>
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor="onboarding-api-key" className="block text-sm font-medium text-foreground">
                    {t('env.onboarding.apiKeyLabel')}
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
                  <KeyRound className="h-4 w-4 flex-shrink-0 text-muted-foreground" aria-hidden />
                  <Input
                    id="onboarding-api-key"
                    type="password"
                    autoComplete="new-password"
                    value={apiKey}
                    onChange={(e) => setApiKey(e.target.value)}
                    placeholder={keyPlaceholder}
                  />
                  {keyConfiguredLabel && (
                    <span className="flex flex-shrink-0 items-center gap-1 text-xs text-success">
                      <span className="h-1.5 w-1.5 rounded-full bg-success" aria-hidden />
                      {keyConfiguredLabel}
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
                              setSelectedAccountName(account.name)
                              setApiKey('')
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
                <p className="text-xs text-muted-foreground">{t('env.onboarding.apiKeyHint')}</p>
              </div>

              <div className="space-y-1.5">
                <label htmlFor="onboarding-model" className="block text-sm font-medium text-foreground">
                  {t('env.onboarding.modelLabel')}
                </label>
                <div className="flex items-start gap-2">
                  <div className="min-w-0 flex-1">
                    <PlatformModelPicker
                      id="onboarding-model"
                      platform={platform}
                      value={model}
                      onChange={setModel}
                    />
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="flex-shrink-0"
                    disabled={saving || !canSave}
                    onClick={() => void handleRefreshModels()}
                  >
                    <RefreshCw className="mr-1 h-3.5 w-3.5" />
                    {t('env.onboarding.refreshModel')}
                  </Button>
                </div>
                <p className="text-xs text-muted-foreground">
                  {t('env.onboarding.modelsHint', { platform: platformLabel })}
                </p>
              </div>

              <div className="space-y-1">
                <div className="text-sm font-medium text-foreground">{t('env.onboarding.runtimeLabel')}</div>
                <div className="inline-flex items-center gap-2 rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground">
                  <span className="h-1.5 w-1.5 rounded-full bg-success" aria-hidden />
                  {t('env.onboarding.runtimeDefault')}
                </div>
                <p className="text-xs text-muted-foreground">{t('env.onboarding.runtimeNote')}</p>
              </div>

              {error && (
                <p className="text-xs text-destructive" role="alert">
                  {error}
                </p>
              )}
            </div>
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={dismiss}>
              {t('env.onboarding.skip')}
            </Button>
            <Button onClick={() => void handleSave()} disabled={saving || !canSave}>
              {saving ? t('env.onboarding.saving') : t('env.onboarding.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ModelRefreshDialog
        open={refreshOpen}
        onOpenChange={setRefreshOpen}
        providerId={savedProviderId}
        providerName={preset?.accountName ?? platform}
        onImported={() => queryClient.invalidateQueries({ queryKey: ['models', 'library'] })}
      />
    </>
  )
}
