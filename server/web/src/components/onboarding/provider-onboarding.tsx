import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { KeyRound, RefreshCw, Server, Sparkles } from 'lucide-react'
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
import { ModelInput } from '@/components/models/model-input'
import { ModelRefreshDialog } from '@/components/models/model-refresh-dialog'
import { api } from '@/lib/api'
import { botApi } from '@/lib/bot-api'
import { listModels, upsertModel } from '@/lib/model-api'
import { useConfigStore } from '@/stores/config-store'
import {
  PROVIDER_PRESETS,
  findProviderPreset,
  hasUsableProvider,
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
 * is absent. One screen: pick a platform template, paste the API key, confirm
 * the default model, save. The backend creates/updates the account + provider
 * and binds unbound bots/projects/sessions, so the user lands in the chat with
 * a working model selector. "Set up later" (or closing the dialog) records a
 * dismissal marker so it is not shown again.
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
  const { data: libraryModels = [] } = useQuery({
    queryKey: ['models', 'library'],
    queryFn: () => listModels(false),
    retry: false,
  })
  const modelNames = useMemo(() => libraryModels.map((m) => m.name), [libraryModels])
  const addModelMutation = useMutation({
    mutationFn: (name: string) => upsertModel(name, name, true),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['models', 'library'] }),
  })

  const loaded = providersFetched && accountsFetched
  const usable = hasUsableProvider(providers, accounts)
  const open = loaded && !usable

  const selectPlatform = (id: string) => {
    const preset = findProviderPreset(id)
    if (!preset) return
    setPlatform(id)
    setModel(preset.model)
    setError('')
    if (savedProviderId !== null) setSavedProviderId(null)
  }

  const persist = async (): Promise<number | null> => {
    const key = apiKey.trim()
    if (!key) {
      setError(t('env.onboarding.saveFailed'))
      return null
    }
    const res = await api.onboardEnvProvider({
      platform,
      api_key: key,
      model: model.trim() || undefined,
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
    if (saving) return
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
    if (saving) return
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

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) dismiss()
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Sparkles className="h-4 w-4 text-brand" aria-hidden />
              {t('env.onboarding.title')}
            </DialogTitle>
            <DialogDescription>{t('env.onboarding.description')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-4">
            <div className="space-y-1.5">
              <label className="block text-sm font-medium text-foreground">
                {t('env.onboarding.platformLabel')}
              </label>
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                {PROVIDER_PRESETS.map((preset) => {
                  const selected = platform === preset.id
                  return (
                    <button
                      key={preset.id}
                      type="button"
                      aria-pressed={selected}
                      onClick={() => selectPlatform(preset.id)}
                      className={`flex items-center gap-2 rounded-md border px-2.5 py-2 text-left text-sm transition-colors ${
                        selected
                          ? 'border-brand bg-brand-soft text-brand'
                          : 'border-border bg-background text-foreground hover:bg-accent'
                      }`}
                    >
                      <Server className="h-3.5 w-3.5 flex-shrink-0" aria-hidden />
                      <span className="truncate">{t(preset.labelKey)}</span>
                    </button>
                  )
                })}
              </div>
            </div>

            <div className="space-y-1.5">
              <label htmlFor="onboarding-api-key" className="block text-sm font-medium text-foreground">
                {t('env.onboarding.apiKeyLabel')}
              </label>
              <div className="flex items-center gap-2">
                <KeyRound className="h-4 w-4 flex-shrink-0 text-muted-foreground" aria-hidden />
                <Input
                  id="onboarding-api-key"
                  type="password"
                  autoComplete="new-password"
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder={t('env.onboarding.apiKeyPlaceholder')}
                />
              </div>
              <p className="text-xs text-muted-foreground">{t('env.onboarding.apiKeyHint')}</p>
            </div>

            <div className="space-y-1.5">
              <label htmlFor="onboarding-model" className="block text-sm font-medium text-foreground">
                {t('env.onboarding.modelLabel')}
              </label>
              <div className="flex items-center gap-2">
                <div className="min-w-0 flex-1">
                  <ModelInput
                    id="onboarding-model"
                    value={model}
                    onChange={setModel}
                    models={modelNames}
                    onAdd={(name) => addModelMutation.mutate(name)}
                  />
                </div>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="flex-shrink-0"
                  disabled={saving}
                  onClick={() => void handleRefreshModels()}
                >
                  <RefreshCw className="mr-1 h-3.5 w-3.5" />
                  {t('env.onboarding.refreshModel')}
                </Button>
              </div>
              <p className="text-xs text-muted-foreground">{t('env.onboarding.modelHint')}</p>
            </div>

            {error && (
              <p className="text-xs text-destructive" role="alert">
                {error}
              </p>
            )}
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={dismiss}>
              {t('env.onboarding.skip')}
            </Button>
            <Button onClick={() => void handleSave()} disabled={saving || !apiKey.trim()}>
              {saving ? t('env.onboarding.saving') : t('env.onboarding.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ModelRefreshDialog
        open={refreshOpen}
        onOpenChange={setRefreshOpen}
        providerId={savedProviderId}
        providerName={findProviderPreset(platform)?.accountName ?? platform}
        onImported={() => queryClient.invalidateQueries({ queryKey: ['models', 'library'] })}
      />
    </>
  )
}
