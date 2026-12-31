import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown, Zap } from 'lucide-react'
import { toast } from 'sonner'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { api } from '@/lib/api'
import { findProviderPreset, parseAccountRef, providerHasKey } from '@/lib/provider-presets'
import type { Session } from '@/types/api'

/**
 * Compact provider/model/account selector shown in the chat input status bar.
 * Once a platform is configured the user can switch the session's provider
 * (platform + default model + referenced account) right from the conversation,
 * without opening Settings.
 */
export function SessionProviderSelector({ workspace }: { workspace: Session }) {
  const { t } = useTranslation('sessions')
  const { t: tSettings } = useTranslation('settings')
  const queryClient = useQueryClient()

  const { data: providers = [] } = useQuery({
    queryKey: ['env-providers'],
    queryFn: () => api.listEnvProviders(),
  })
  const { data: accounts = [] } = useQuery({
    queryKey: ['env-accounts'],
    queryFn: () => api.listEnvAccounts(),
  })

  const switchProvider = useMutation({
    mutationFn: (providerId: number) => api.setSessionEnvProvider(workspace.id, providerId),
    onSuccess: (_data, providerId) => {
      const provider = providers.find((p) => p.id === providerId)
      queryClient.invalidateQueries({ queryKey: ['session', workspace.id] })
      queryClient.invalidateQueries({ queryKey: ['sessions'] })
      if (provider) {
        toast.success(t('panels.chatInput.providerSelectorSwitched', { name: provider.name }))
      }
    },
    onError: () => {
      toast.error(t('panels.chatInput.providerSelectorFailed'))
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

  const platformLabel = (platform: string) => {
    const preset = findProviderPreset(platform)
    return preset ? tSettings(preset.labelKey) : platform
  }

  const triggerLabel = current?.name ?? workspace.active_env_provider_name ?? t('panels.chatInput.providerSelectorLabel')

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={t('panels.chatInput.providerSelectorLabel')}
          className="flex max-w-64 items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Zap className="h-3 w-3 flex-shrink-0" aria-hidden />
          <span className="truncate">{triggerLabel}</span>
          {current?.model ? (
            <span className="hidden truncate text-muted-foreground sm:inline">· {current.model}</span>
          ) : null}
          <ChevronDown className="h-3 w-3 flex-shrink-0" aria-hidden />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-72">
        <DropdownMenuLabel>{t('panels.chatInput.providerSelectorLabel')}</DropdownMenuLabel>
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
                <span className="truncate font-medium">{provider.name}</span>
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
                {provider.model && (
                  <span>{t('panels.chatInput.providerSelectorModel', { model: provider.model })}</span>
                )}
                {accountName && (
                  <span>{t('panels.chatInput.providerSelectorAccount', { account: accountName })}</span>
                )}
              </span>
            </DropdownMenuItem>
          )
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
