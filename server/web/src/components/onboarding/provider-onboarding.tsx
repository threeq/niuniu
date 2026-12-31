import { useEffect, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Check, KeyRound, LogIn, RefreshCw, Server, Sparkles } from 'lucide-react'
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
import { CLILoginTerminalDialog } from '@/components/system-deps/CLILoginTerminalDialog'
import { api } from '@/lib/api'
import { botApi } from '@/lib/bot-api'
import { openClaudeLoginTerminal, openCodexLoginTerminal } from '@/lib/shell'
import { useConfigStore } from '@/stores/config-store'
import {
  ONBOARDING_RUNTIMES,
  PROVIDER_PRESETS,
  SUBSCRIPTION_PLATFORMS,
  findProviderPreset,
  findSubscriptionPlatform,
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
  const [loginTool, setLoginTool] = useState<'claude' | 'codex' | null>(null)
  const [loginPending, setLoginPending] = useState(false)
  const [loginLaunched, setLoginLaunched] = useState(false)
  const [runtime, setRuntime] = useState<string>('niuniu')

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
  const subscription = findSubscriptionPlatform(platform)
  const isSubscription = !!subscription
  const {
    data: systemDeps,
    refetch: refetchSystemDeps,
    isFetched: systemDepsFetched,
    isFetching: systemDepsFetching,
    isError: systemDepsError,
  } = useQuery({
    queryKey: ['system-deps'],
    queryFn: () => api.getSystemDeps(),
    enabled: open,
    refetchOnWindowFocus: false,
  })
  const subscriptionTool = isSubscription
    ? systemDeps?.tools.find((tool) => tool.name === subscription.id)
    : undefined
  const subscriptionFound = !!subscriptionTool?.found
  const subscriptionLoggedIn = subscriptionFound && subscriptionTool?.logged_in === true
  const platformLabel = subscription
    ? t(subscription.labelKey)
    : preset
      ? t(preset.labelKey)
      : platform
  const platformModels = subscription ? subscription.models : (preset?.models ?? [])
  const selectedAccount = selectedAccountName
    ? accounts.find((a) => a.name === selectedAccountName)
    : undefined
  const hasKey = apiKey.trim() !== '' || (selectedAccount?.api_key.trim() ?? '') !== ''
  const runtimeToolFound = (toolName?: string) =>
    !!toolName && !!systemDeps?.tools.find((tool) => tool.name === toolName)?.found
  const isRuntimeInstalled = (id: string) => {
    if (id === 'niuniu') return true
    const option = ONBOARDING_RUNTIMES.find((item) => item.id === id)
    return runtimeToolFound(option?.toolName)
  }
  const runtimeOptions = ONBOARDING_RUNTIMES.filter(
    (option) => option.alwaysShow || isRuntimeInstalled(option.id),
  )
  const runtimeReady = isRuntimeInstalled(runtime)
  const runtimeFallback = isSubscription && systemDepsFetched && !subscriptionFound
  const installedRuntimeNames = runtimeOptions
    .filter((option) => isRuntimeInstalled(option.id))
    .map((option) => t(option.labelKey))
  const missingRuntimeNames = runtimeOptions
    .filter((option) => !isRuntimeInstalled(option.id))
    .map((option) => t(option.labelKey))
  const selectedRuntimeLabel = t(
    ONBOARDING_RUNTIMES.find((option) => option.id === runtime)?.labelKey ??
      'env.onboarding.runtimeNiuniu',
  )
  const canSave =
    runtimeReady &&
    (isSubscription ? subscriptionLoggedIn && model.trim() !== '' : hasKey && model.trim() !== '')

  // Auto-select the matching runtime when a Claude Code / Codex subscription
  // platform is chosen: use it when installed, otherwise fall back to niuniu.
  useEffect(() => {
    if (!isSubscription || !systemDepsFetched) return
    setRuntime(subscriptionFound ? (subscription?.cliType ?? 'niuniu') : 'niuniu')
  }, [isSubscription, subscription?.cliType, systemDepsFetched, subscriptionFound])

  const selectPlatform = (id: string) => {
    const nextSubscription = findSubscriptionPlatform(id)
    const nextPreset = findProviderPreset(id)
    if (!nextSubscription && !nextPreset) return
    setPlatform(id)
    setModel(nextSubscription ? nextSubscription.model : nextPreset!.model)
    setApiKey('')
    setSelectedAccountName('')
    setAccountPickerOpen(false)
    setLoginLaunched(false)
    setError('')
    if (nextSubscription) {
      const tool = systemDeps?.tools.find((item) => item.name === nextSubscription.cliType)
      setRuntime(tool?.found ? nextSubscription.cliType : 'niuniu')
    } else {
      setRuntime('niuniu')
    }
    if (savedProviderId !== null) setSavedProviderId(null)
  }

  const invalidateOnboardingQueries = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] }),
      queryClient.invalidateQueries({ queryKey: ['sessions'] }),
      queryClient.invalidateQueries({ queryKey: ['session-env'] }),
      queryClient.invalidateQueries({ queryKey: ['bots'] }),
      queryClient.invalidateQueries({ queryKey: ['projects'] }),
    ])
  }

  const persist = async (): Promise<boolean> => {
    if (isSubscription) {
      const chosenModel = model.trim()
      if (!chosenModel) {
        setError(t('env.onboarding.saveFailed'))
        return false
      }
      await api.onboardEnvProvider({ platform, model: chosenModel, cli_type: runtime })
      await invalidateOnboardingQueries()
      return true
    }
    const key = apiKey.trim()
    const accountName = selectedAccountName || undefined
    if (!key && !accountName) {
      setError(t('env.onboarding.saveFailed'))
      return false
    }
    const res = await api.onboardEnvProvider({
      platform,
      api_key: key,
      model: model.trim() || undefined,
      account_name: accountName,
      cli_type: runtime,
    })
    await invalidateOnboardingQueries()
    if ('provider' in res) setSavedProviderId(res.provider.id)
    return true
  }

  const handleSave = async () => {
    if (saving || !canSave) return
    setSaving(true)
    setError('')
    try {
      if (isSubscription || apiKey.trim() || savedProviderId === null) {
        if (!(await persist())) return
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
    if (isSubscription || saving || !canSave) return
    setSaving(true)
    setError('')
    try {
      if (savedProviderId === null) {
        if (!(await persist())) return
      }
      setRefreshOpen(true)
    } catch (err) {
      setError(t('env.onboarding.errorGeneric', { detail: err instanceof Error ? err.message : String(err) }))
    } finally {
      setSaving(false)
    }
  }

  const handleSubscriptionLogin = async () => {
    if (!subscription || loginPending) return
    setLoginPending(true)
    setError('')
    try {
      if (systemDeps?.browser_cli_login) {
        setLoginTool(subscription.cliType)
      } else if (subscription.cliType === 'claude') {
        await openClaudeLoginTerminal()
        setLoginLaunched(true)
      } else {
        await openCodexLoginTerminal()
        setLoginLaunched(true)
      }
    } catch {
      // Native terminal launch unavailable (e.g. headless host): fall back to
      // the existing in-app CLILoginTerminalDialog login entry.
      setLoginTool(subscription.cliType)
    } finally {
      setLoginPending(false)
    }
  }

  const handleSubscriptionRecheck = async () => {
    setLoginLaunched(false)
    try {
      const res = await refetchSystemDeps()
      const tool = res.data?.tools.find((item) => item.name === subscription?.id)
      if (tool?.found && tool.logged_in) {
        toast.success(t('env.onboarding.loginDetected'))
      }
    } catch {
      // probe errors surface through the query state
    }
  }

  const handleRuntimeRecheck = async () => {
    try {
      const res = await refetchSystemDeps()
      if (isSubscription) {
        const tool = res.data?.tools.find((item) => item.name === subscription?.cliType)
        if (tool?.found && tool.logged_in) {
          toast.success(t('env.onboarding.loginDetected'))
          return
        }
      }
      toast.success(t('systemDeps.recheckDone'))
    } catch {
      // probe errors surface through the query state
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
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                  {[
                    ...PROVIDER_PRESETS.map((item) => ({
                      id: item.id,
                      label: t(item.labelKey),
                      subscription: false,
                    })),
                    ...SUBSCRIPTION_PLATFORMS.map((item) => ({
                      id: item.id,
                      label: t(item.labelKey),
                      subscription: true,
                    })),
                  ].map((item) => {
                    const selected = platform === item.id
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-testid={`platform-option-${item.id}`}
                        aria-pressed={selected}
                        onClick={() => selectPlatform(item.id)}
                        className={`flex flex-col items-start gap-0.5 rounded-md border px-2.5 py-2 text-left text-sm transition-colors ${
                          selected
                            ? 'border-brand bg-brand-soft text-brand'
                            : 'border-border bg-background text-foreground hover:bg-accent'
                        }`}
                      >
                        <span className="flex items-center gap-2">
                          <Server className="h-3.5 w-3.5 flex-shrink-0" aria-hidden />
                          <span className="truncate">{item.label}</span>
                        </span>
                        {item.subscription && (
                          <span className="flex items-center gap-1 pl-5 text-xs text-muted-foreground">
                            <span>{t('env.onboarding.subscriptionBadge')}</span>
                            <span aria-hidden>·</span>
                            <span>{t('env.onboarding.subscriptionNoKey')}</span>
                          </span>
                        )}
                      </button>
                    )
                  })}
                </div>
              </div>

              {isSubscription && (
                <div className="space-y-1.5">
                  <div className="text-sm font-medium text-foreground">
                    {t('env.onboarding.subscriptionAccountLabel', { platform: platformLabel })}
                  </div>
                  <div
                    className={`flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 ${
                      subscriptionLoggedIn
                        ? 'border-success/30 bg-success/10'
                        : 'border-warning/30 bg-warning/10'
                    }`}
                  >
                    <div className="flex min-w-0 items-start gap-2">
                      <span
                        className={`mt-1 h-2 w-2 flex-shrink-0 rounded-full ${subscriptionLoggedIn ? 'bg-success' : 'bg-warning'}`}
                        aria-hidden
                      />
                      <div className="min-w-0">
                        <div className="text-sm text-foreground">
                          {!systemDepsFetched || systemDepsFetching
                            ? t('env.onboarding.subscriptionDetecting')
                            : !subscriptionFound
                              ? t('env.onboarding.subscriptionCliMissing', { platform: platformLabel })
                              : subscriptionLoggedIn
                                ? t('env.onboarding.subscriptionLoggedIn')
                                : t('env.onboarding.subscriptionNotLoggedIn')}
                        </div>
                        <p className="text-xs text-muted-foreground">
                          {!systemDepsFetched || systemDepsFetching
                            ? t('env.onboarding.subscriptionDetectingHint', { platform: platformLabel })
                            : !subscriptionFound
                              ? t('env.onboarding.subscriptionCliMissingHint', { platform: platformLabel })
                              : subscriptionLoggedIn
                                ? t('env.onboarding.subscriptionLoggedInHint', { platform: platformLabel })
                                : t('env.onboarding.subscriptionLoginHint', { platform: platformLabel })}
                        </p>
                        {subscriptionFound && !subscriptionLoggedIn && (
                          <p className="mt-1 text-xs text-warning">
                            {t('env.onboarding.subscriptionLoginRequired', { platform: platformLabel })}
                          </p>
                        )}
                        {loginLaunched && !subscriptionLoggedIn && (
                          <p className="mt-1 text-xs text-info">
                            {t('env.onboarding.subscriptionLoginLaunched')}
                          </p>
                        )}
                      </div>
                    </div>
                    <div className="flex flex-shrink-0 items-center gap-1.5">
                      {subscriptionFound && !subscriptionLoggedIn && (
                        <>
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={loginPending}
                            onClick={() => void handleSubscriptionLogin()}
                          >
                            <LogIn className="mr-1 h-3.5 w-3.5" />
                            {t('env.onboarding.subscriptionLoginAction', { platform: platformLabel })}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            data-testid="subscription-login-in-app"
                            disabled={loginPending}
                            onClick={() => setLoginTool(subscription.cliType)}
                          >
                            {t('env.onboarding.subscriptionLoginInApp')}
                          </Button>
                        </>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        data-testid="subscription-recheck"
                        disabled={systemDepsFetching}
                        onClick={() => void handleSubscriptionRecheck()}
                      >
                        {systemDepsFetching
                          ? t('env.onboarding.subscriptionDetecting')
                          : t('env.onboarding.subscriptionRecheck')}
                      </Button>
                    </div>
                  </div>
                </div>
              )}

              {!isSubscription && (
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

              )}

              <div className="space-y-1.5">
                <label htmlFor="onboarding-model" className="block text-sm font-medium text-foreground">
                  {t('env.onboarding.modelLabel')}
                </label>
                <div className="flex items-start gap-2">
                  <div className="min-w-0 flex-1">
                    <PlatformModelPicker
                      id="onboarding-model"
                      platform={platform}
                      candidates={platformModels}
                      value={model}
                      onChange={setModel}
                    />
                  </div>
                  {!isSubscription && (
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
                  )}
                </div>
                <p className="text-xs text-muted-foreground">
                  {t('env.onboarding.modelsHint', { platform: platformLabel })}
                </p>
              </div>

              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-sm font-medium text-foreground">
                    {t('env.onboarding.runtimeLabel')}
                  </div>
                  <button
                    type="button"
                    data-testid="runtime-recheck"
                    onClick={() => void handleRuntimeRecheck()}
                    disabled={systemDepsFetching}
                    className="text-xs font-normal text-info hover:text-info/80 disabled:opacity-50"
                  >
                    {systemDepsFetching
                      ? t('env.onboarding.subscriptionDetecting')
                      : t('env.onboarding.runtimeRecheck')}
                  </button>
                </div>
                {!systemDepsFetched && !systemDepsError ? (
                  <p className="text-xs text-muted-foreground">
                    {t('env.onboarding.runtimeDetecting')}
                  </p>
                ) : (
                  <>
                    {systemDepsError && (
                      <p className="text-xs text-destructive" role="alert">
                        {t('env.onboarding.runtimeDetectFailed')}
                      </p>
                    )}
                    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      {runtimeOptions.map((option) => {
                        const installed = isRuntimeInstalled(option.id)
                        const selected = runtime === option.id && installed
                        return (
                          <button
                            key={option.id}
                            type="button"
                            data-testid={`runtime-option-${option.id}`}
                            aria-pressed={selected}
                            disabled={!installed}
                            onClick={() => {
                              if (installed) setRuntime(option.id)
                            }}
                            className={`flex flex-col items-start gap-0.5 rounded-md border px-2 py-1.5 text-left transition-colors ${
                              selected
                                ? 'border-brand bg-brand-soft text-brand'
                                : 'border-border bg-background text-foreground hover:bg-accent'
                            } ${!installed ? 'cursor-not-allowed opacity-50' : ''}`}
                          >
                            <span className="w-full truncate text-sm">{t(option.labelKey)}</span>
                            <span
                              className={`text-xs ${installed ? 'text-success' : 'text-muted-foreground'}`}
                            >
                              {option.id === 'niuniu'
                                ? t('env.onboarding.runtimeStateDefault')
                                : installed
                                  ? t('env.onboarding.runtimeStateInstalled')
                                  : t('env.onboarding.runtimeStateMissing')}
                            </span>
                          </button>
                        )
                      })}
                    </div>
                    {runtimeFallback && (
                      <p className="text-xs text-warning" role="status">
                        {t('env.onboarding.runtimeFallbackHint', { platform: platformLabel })}
                      </p>
                    )}
                    <p className="text-xs text-muted-foreground">
                      {missingRuntimeNames.length > 0
                        ? t('env.onboarding.runtimeNoteWithMissing', {
                            installed: installedRuntimeNames.join('、'),
                            missing: missingRuntimeNames.join('、'),
                            selected: selectedRuntimeLabel,
                          })
                        : t('env.onboarding.runtimeNote', {
                            installed: installedRuntimeNames.join('、'),
                            selected: selectedRuntimeLabel,
                          })}
                    </p>
                  </>
                )}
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

      <CLILoginTerminalDialog
        tool={loginTool}
        onClose={() => setLoginTool(null)}
        onFinished={() => {
          void refetchSystemDeps()
        }}
      />
    </>
  )
}
