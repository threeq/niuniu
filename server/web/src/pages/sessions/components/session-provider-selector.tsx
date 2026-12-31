import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown, Sparkles, Zap } from 'lucide-react'
import { toast } from 'sonner'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { api } from '@/lib/api'
import {
  findProviderPreset,
  getPresetModelCandidates,
  parseAccountRef,
  providerHasKey,
  providerUpdatePayload,
} from '@/lib/provider-presets'
import type { Session } from '@/types/api'

/**
 * Model/provider selector shown in the chat input status bar. The trigger
 * displays the current model (falling back to the provider name). Clicking it
 * lets the user:
 *  - switch to another configured platform/provider (which rebinds the
 *    session via env_provider_id and syncs the model list), or
 *  - pick a flagship/Flash candidate model for the current platform, or
 *  - type any model name manually.
 * Model changes update the current provider's default model so the next agent
 * spawn picks them up without opening Settings.
 */
export function SessionProviderSelector({ workspace }: { workspace: Session }) {
  const { t } = useTranslation('sessions')
  const { t: tSettings } = useTranslation('settings')
  const queryClient = useQueryClient()
  const [manualModel, setManualModel] = useState('')

  const { data: providers = [] } = useQuery({
    queryKey: ['env-providers'],
    queryFn: () => api.listEnvProviders(),
  })
  const { data: accounts = [] } = useQuery({
    queryKey: ['env-accounts'],
    queryFn: () => api.listEnvAccounts(),
  })

  const invalidateProviderState = () => {
    queryClient.invalidateQueries({ queryKey: ['env-providers'] })
    queryClient.invalidateQueries({ queryKey: ['session', workspace.id] })
    queryClient.invalidateQueries({ queryKey: ['sessions'] })
  }

  const switchProvider = useMutation({
    mutationFn: (providerId: number) => api.setSessionEnvProvider(workspace.id, providerId),
    onSuccess: (_data, providerId) => {
      const provider = providers.find((p) => p.id === providerId)
      invalidateProviderState()
      if (provider) {
        toast.success(t('panels.chatInput.providerSelectorSwitched', { name: provider.name }))
      }
    },
    onError: () => {
      toast.error(t('panels.chatInput.providerSelectorFailed'))
    },
  })

  const changeModel = useMutation({
    mutationFn: ({ providerId, model }: { providerId: number; model: string }) => {
      const provider = providers.find((p) => p.id === providerId)
      if (!provider) throw new Error('provider not found')
      return api.updateEnvProvider(providerId, providerUpdatePayload(provider, { model }))
    },
    onSuccess: (_data, { model }) => {
      invalidateProviderState()
      toast.success(t('panels.chatInput.providerSelectorModelSwitched', { model }))
    },
    onError: () => {
      toast.error(t('panels.chatInput.providerSelectorModelFailed'))
    },
  })

  const enabledProviders = providers.filter((p) => p.enabled !== false)

  if (enabledProviders.length === 0) {
    if (!workspace.active_env_provider_name) return null
    return (
      <span
        className="flex items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground"
        title={t('panels.chatInput.activeProvider')}
      >
        <Zap className="h-3 w-3" />
        <span className="max-w-32 truncate">{workspace.active_env_provider_name}</span>
      </span>
    )
  }

  const current =
    (workspace.env_provider_id != null
      ? enabledProviders.find((p) => p.id === workspace.env_provider_id)
      : undefined) ??
    enabledProviders.find((p) => p.name === workspace.active_env_provider_name)

  const currentModel = current?.model?.trim() ?? ''
  const presetCandidates = current ? getPresetModelCandidates(current.platform) : []
  const modelOptions = Array.from(
    new Set([
      ...presetCandidates,
      ...(currentModel && !presetCandidates.includes(currentModel) ? [currentModel] : []),
    ]),
  )

  const platformLabel = (platform: string) => {
    const preset = findProviderPreset(platform)
    return preset ? tSettings(preset.labelKey) : platform
  }

  const triggerLabel =
    currentModel || current?.name || workspace.active_env_provider_name || t('panels.chatInput.providerSelectorLabel')

  const applyManualModel = () => {
    const model = manualModel.trim()
    if (!model || !current) return
    setManualModel('')
    if (model !== currentModel) {
      changeModel.mutate({ providerId: current.id, model })
    }
  }

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={t('panels.chatInput.providerSelectorLabel')}
          title={t('panels.chatInput.providerSelectorLabel')}
          className="flex max-w-56 items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Sparkles className="h-3 w-3 flex-shrink-0" aria-hidden />
          <span className="truncate">{triggerLabel}</span>
          <ChevronDown className="h-3 w-3 flex-shrink-0" aria-hidden />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-80">
        <DropdownMenuLabel>{t('panels.chatInput.providerSelectorProviderSection')}</DropdownMenuLabel>
        {enabledProviders.map((provider) => {
          const accountName = parseAccountRef(provider.api_key)
          const hasKey = providerHasKey(provider, accounts)
          const selected = current?.id === provider.id || provider.name === workspace.active_env_provider_name
          return (
            <DropdownMenuItem
              key={provider.id}
              disabled={switchProvider.isPending}
              onSelect={() => {
                if (!selected) switchProvider.mutate(provider.id)
              }}
              className="flex flex-col items-start gap-0.5"
            >
              <span className="flex w-full items-center gap-1.5">
                <span className="truncate font-medium">{provider.model || provider.name}</span>
                {selected && <Check className="h-3.5 w-3.5 flex-shrink-0 text-info" aria-hidden />}
                {!hasKey && (
                  <span className="ml-auto flex-shrink-0 text-xs text-warning">
                    {t('panels.chatInput.providerSelectorNoKey')}
                  </span>
                )}
              </span>
              <span className="flex flex-wrap gap-x-2 text-xs text-muted-foreground">
                {provider.platform && (
                  <span>{t('panels.chatInput.providerSelectorPlatform', { platform: platformLabel(provider.platform) })}</span>
                )}
                {provider.name && <span>{provider.name}</span>}
                {accountName && (
                  <span>{t('panels.chatInput.providerSelectorAccount', { account: accountName })}</span>
                )}
              </span>
            </DropdownMenuItem>
          )
        })}

        {current && modelOptions.length > 0 && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t('panels.chatInput.providerSelectorModelSection')}</DropdownMenuLabel>
            {modelOptions.map((model, index) => (
              <DropdownMenuItem
                key={model}
                disabled={changeModel.isPending}
                onSelect={() => {
                  if (model !== currentModel) {
                    changeModel.mutate({ providerId: current.id, model })
                  }
                }}
                className="flex items-center justify-between gap-2"
              >
                <span className="flex min-w-0 items-center gap-1.5">
                  <span className="truncate">{model}</span>
                  {model === currentModel && <Check className="h-3.5 w-3.5 flex-shrink-0 text-info" aria-hidden />}
                </span>
                <span className="flex-shrink-0 text-xs text-muted-foreground">
                  {index === 0
                    ? `${platformLabel(current.platform)} · ${tSettings('env.provider.modelRecommended')}`
                    : platformLabel(current.platform)}
                </span>
              </DropdownMenuItem>
            ))}
          </>
        )}

        {current && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t('panels.chatInput.providerSelectorManualLabel')}</DropdownMenuLabel>
            <div className="px-1.5 pb-1.5">
              <Input
                aria-label={t('panels.chatInput.providerSelectorManualLabel')}
                value={manualModel}
                onChange={(e) => setManualModel(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    applyManualModel()
                  }
                }}
                placeholder={t('panels.chatInput.providerSelectorManualPlaceholder')}
              />
            </div>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
