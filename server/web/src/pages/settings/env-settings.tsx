import { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Plus, Trash2, Pencil, ChevronDown, ChevronRight, ChevronUp, Package, KeyRound, Server, Copy, Power, User, Building2, RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ModelInput } from '@/components/models/model-input'
import { ModelRefreshDialog } from '@/components/models/model-refresh-dialog'
import { listModels, upsertModel } from '@/lib/model-api'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import { api } from '@/lib/api'
import { confirm } from '@/lib/confirm'
import { OwnerBadge } from '@/components/shared/owner-badge'
import { OwnerPicker } from '@/components/shared/owner-picker'
import { useAuthStore } from '@/stores/auth-store'
import { useConfigStore } from '@/stores/config-store'
import type { OwnerRef } from '@/types/org'
import type { EnvPreset, CreateEnvPresetData, EnvAccount, CreateEnvAccountData, EnvProvider, CreateEnvProviderData } from '@/types/api'
import {
  combineOwnerGroups,
  isSystemOwner,
  ownerKeyOf,
  type OwnerInfo,
} from './env-owner-groups'

function OwnerGroupHeader({
  label,
  type,
  expanded,
  counts,
  onToggle,
}: {
  label: string
  type?: string
  expanded: boolean
  counts: string
  onToggle: () => void
}) {
  return (
    <button
      type="button"
      onClick={onToggle}
      aria-expanded={expanded}
      className="flex w-full items-center gap-2 px-4 py-3 text-left"
    >
      {expanded ? (
        <ChevronDown className="h-4 w-4 text-muted-foreground flex-shrink-0" aria-hidden />
      ) : (
        <ChevronRight className="h-4 w-4 text-muted-foreground flex-shrink-0" aria-hidden />
      )}
      {type === 'org' ? (
        <Building2 className="h-4 w-4 text-info flex-shrink-0" aria-hidden />
      ) : (
        <User className="h-4 w-4 text-muted-foreground flex-shrink-0" aria-hidden />
      )}
      <span className="text-sm font-medium text-foreground">{label}</span>
      <span className="ml-auto text-xs text-muted-foreground tabular-nums">{counts}</span>
    </button>
  )
}

const PROVIDER_CLI_TYPES = ['claude', 'codex', 'qwen', 'omp', 'goose'] as const
type ProviderCliType = (typeof PROVIDER_CLI_TYPES)[number]

// cooldown_until is RFC3339; only show the "rate-limited" state while it is
// still in the future (the backend treats a past value as healthy). Kept out of
// the component body so the render pass stays free of impure Date.now() calls.
function isInCooldown(provider: EnvProvider): boolean {
  if (!provider.cooldown_until) return false
  const ts = new Date(provider.cooldown_until).getTime()
  return Number.isFinite(ts) && ts > Date.now()
}

function PresetCard({ preset, onEdit, onDelete }: { preset: EnvPreset; onEdit: (p: EnvPreset) => void; onDelete: (id: number) => void }) {
  const { t } = useTranslation('settings')
  const [expanded, setExpanded] = useState(false)
  const envEntries = Object.entries(preset.env)

  return (
    <div className="border border-border rounded-lg p-4">
      <div className="flex items-center justify-between">
        <button
          onClick={() => setExpanded(!expanded)}
          className="flex items-center gap-2 text-left flex-1 min-w-0"
        >
          {expanded ? <ChevronDown className="h-4 w-4 text-muted-foreground flex-shrink-0" /> : <ChevronRight className="h-4 w-4 text-muted-foreground flex-shrink-0" />}
          <Package className="h-4 w-4 text-info flex-shrink-0" />
          <span className="font-medium text-sm text-foreground truncate">{preset.name}</span>
          {preset.owner && <OwnerBadge owner={preset.owner as OwnerRef} />}
          {preset.description && (
            <span className="text-xs text-muted-foreground truncate">{preset.description}</span>
          )}
        </button>
        <div className="flex items-center gap-1 flex-shrink-0 ml-2">
          <button
            onClick={() => onEdit(preset)}
            className="p-1 text-muted-foreground hover:text-info"
          >
            <Pencil className="h-3.5 w-3.5" />
          </button>
          <button
            onClick={async () => {
              if (!(await confirm(t('env.deleteConfirm', { name: preset.name })))) return
              onDelete(preset.id)
            }}
            className="p-1 text-muted-foreground hover:text-destructive"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      {expanded && envEntries.length > 0 && (
        <div className="mt-3 ml-6 space-y-1">
          {envEntries.map(([key, value]) => (
            <div key={key} className="flex items-center gap-2 text-xs font-mono">
              <span className="text-success font-medium">{key}</span>
              <span className="text-muted-foreground">=</span>
              <span className="text-foreground">{isSecretKey(key) ? maskKey(value) : value}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

// Mask a stored API key so it is never shown in full: keep the first 4 and
// last 4 characters, collapse the middle to "…". Empty/short keys stay as-is.
// isSecretKey reports whether an env var key name suggests it holds a secret.
function isSecretKey(key: string): boolean {
  const k = key.toUpperCase();
  return /TOKEN|API_KEY|SECRET|PASSWORD|CREDENTIAL|AUTH_TOKEN/.test(k);
}

function maskKey(key: string): string {
  if (!key) return ''
  if (key.length <= 12) return '••••••'
  return `${key.slice(0, 4)}…${key.slice(-4)}`
}

function AccountCard({ account, onEdit, onDelete }: { account: EnvAccount; onEdit: (a: EnvAccount) => void; onDelete: (id: number) => void }) {
  const { t } = useTranslation('settings')
  return (
    <div className="border border-border rounded-lg p-4">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2 text-left flex-1 min-w-0">
          <KeyRound className="h-4 w-4 text-info flex-shrink-0" />
          <span className="font-medium text-sm text-foreground truncate">{account.name}</span>
          {account.platform && (
            <span className="text-xs text-muted-foreground truncate">{account.platform}</span>
          )}
          {account.description && (
            <span className="text-xs text-muted-foreground truncate">{account.description}</span>
          )}
          <code className="text-xs text-muted-foreground font-mono">{maskKey(account.api_key)}</code>
        </div>
        <div className="flex items-center gap-1 flex-shrink-0 ml-2">
          <button
            onClick={() => onEdit(account)}
            className="p-1 text-muted-foreground hover:text-info"
          >
            <Pencil className="h-3.5 w-3.5" />
          </button>
          <button
            onClick={async () => {
              if (!(await confirm(t('env.accountDeleteConfirm', { name: account.name })))) return
              onDelete(account.id)
            }}
            className="p-1 text-muted-foreground hover:text-destructive"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
    </div>
  )
}

function ProviderCard({ provider, onEdit, onDelete, onDuplicate, onClearCooldown, onToggleEnabled, onMoveUp, onMoveDown, canMoveUp, canMoveDown }: {
  provider: EnvProvider
  onEdit: (p: EnvProvider) => void
  onDelete: (id: number) => void
  onDuplicate: (p: EnvProvider) => void
  onClearCooldown: (id: number) => void
  onToggleEnabled: (id: number, enabled: boolean) => void
  onMoveUp: () => void
  onMoveDown: () => void
  canMoveUp: boolean
  canMoveDown: boolean
}) {
  const { t } = useTranslation('settings')
  const [showPreview, setShowPreview] = useState(false)
  const [cliType, setCliType] = useState<ProviderCliType>('claude')
  const { data: previewEnv = {} } = useQuery({
    queryKey: ['provider-env', provider.id, cliType],
    queryFn: () => api.getProviderEnv(provider.id, cliType),
    enabled: showPreview,
  })

  const cliLabel = (c: string) => t(`env.providerCliType${c.charAt(0).toUpperCase()}${c.slice(1)}`)

  const inCooldown = isInCooldown(provider)

  return (
    <div className={`border rounded-lg p-4 ${provider.enabled ? 'border-border' : 'border-border bg-muted/40 opacity-70'}`}>
      {/* Row 1: order controls, enabled toggle, name, platform, model, account, group */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1 flex-shrink-0">
          <div className="flex flex-col -space-y-1">
            <button onClick={onMoveUp} disabled={!canMoveUp} title={t('env.providerMoveUp')}
              className="p-0.5 text-muted-foreground hover:text-info disabled:opacity-30 disabled:cursor-not-allowed">
              <ChevronUp className="h-3.5 w-3.5" />
            </button>
            <button onClick={onMoveDown} disabled={!canMoveDown} title={t('env.providerMoveDown')}
              className="p-0.5 text-muted-foreground hover:text-info disabled:opacity-30 disabled:cursor-not-allowed">
              <ChevronDown className="h-3.5 w-3.5" />
            </button>
          </div>
          <button
            onClick={() => onToggleEnabled(provider.id, !provider.enabled)}
            title={provider.enabled ? t('env.providerDisable') : t('env.providerEnable')}
            className={`p-1 rounded ${provider.enabled ? 'text-success hover:text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            <Power className="h-3.5 w-3.5" />
          </button>
        </div>
        <button
          onClick={() => setShowPreview((v) => !v)}
          className="flex items-center gap-2 text-left flex-1 min-w-0"
        >
          <Server className={`h-4 w-4 flex-shrink-0 ${provider.enabled ? 'text-info' : 'text-muted-foreground'}`} />
          <span className="font-medium text-sm text-foreground truncate">{provider.name}</span>
          {!provider.enabled && (
            <span className="text-xs text-muted-foreground truncate">{t('env.providerDisabled')}</span>
          )}
          {provider.platform && (
            <span className="text-xs text-muted-foreground truncate">{provider.platform}</span>
          )}
          {provider.model && (
            <span className="text-xs text-muted-foreground truncate">model: {provider.model}</span>
          )}
          {provider.group_name && (
            <span className="text-xs text-muted-foreground truncate">{t('env.providerGroup', { group: provider.group_name })}</span>
          )}
          {provider.api_key && (
            <span className="text-xs text-muted-foreground font-mono truncate">{maskKey(provider.api_key)}</span>
          )}
        </button>
        <div className="flex items-center gap-1 flex-shrink-0 ml-2">
          <button onClick={() => onDuplicate(provider)} className="p-1 text-muted-foreground hover:text-info" title={t('env.providerDuplicate')}>
            <Copy className="h-3.5 w-3.5" />
          </button>
          <button onClick={() => onEdit(provider)} className="p-1 text-muted-foreground hover:text-info">
            <Pencil className="h-3.5 w-3.5" />
          </button>
          <button
            onClick={async () => {
              if (!(await confirm(t('env.providerDeleteConfirm', { name: provider.name })))) return
              onDelete(provider.id)
            }}
            className="p-1 text-muted-foreground hover:text-destructive"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      {/* Row 2: rate-limit cooldown state + manual clear */}
      {inCooldown && (
        <div className="mt-2 ml-6 flex items-center gap-2 text-xs">
          <span className="text-destructive">
            {t('env.providerLimitedUntil', { time: new Date(provider.cooldown_until).toLocaleString() })}
          </span>
          <button
            onClick={async () => {
              if (!(await confirm(t('env.providerClearCooldownConfirm')))) return
              onClearCooldown(provider.id)
            }}
            className="text-info hover:text-info/80 underline underline-offset-2"
          >
            {t('env.providerClearCooldown')}
          </button>
        </div>
      )}
      {/* Row 3+: base_urls per protocol */}
      <div className="mt-1 ml-6 space-y-0.5">
        {Object.entries(provider.base_urls ?? {}).map(([proto, url]) => (
          <div key={proto} className="text-xs text-muted-foreground font-mono break-all">
            {proto}: {url}
          </div>
        ))}
      </div>

      {showPreview && (
        <div className="mt-3 ml-6">
          <div className="flex items-center gap-2 mb-2">
            <span className="text-xs text-muted-foreground">{t('env.providerCliTypeLabel')}</span>
            <select
              value={cliType}
              onChange={(e) => setCliType(e.target.value as ProviderCliType)}
              className="rounded border border-border bg-background px-2 py-1 text-xs focus:outline-none focus:ring-1 focus:ring-ring"
            >
              {PROVIDER_CLI_TYPES.map((c) => (
                <option key={c} value={c}>{cliLabel(c)}</option>
              ))}
            </select>
            <span className="text-xs text-muted-foreground">{t('env.providerPreviewLabel')}</span>
          </div>
          <div className="space-y-1">
            {Object.entries(previewEnv).map(([k, v]) => (
              <div key={k} className="flex items-center gap-2 text-xs font-mono">
                <span className="text-success font-medium">{k}</span>
                <span className="text-muted-foreground">=</span>
                <span className="text-foreground break-all">{maskKey(v)}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

export function EnvSettings({ mode = 'all' }: { mode?: 'all' | 'presets' | 'providers' }) {
  const { t } = useTranslation('settings')
  const queryClient = useQueryClient()
  const currentUser = useAuthStore((s) => s.user)
  const { data: presets = [], isLoading } = useQuery({
    queryKey: ['env-presets'],
    queryFn: () => api.listEnvPresets(),
  })

  const [dialogOpen, setDialogOpen] = useState(false)
  const [editingPreset, setEditingPreset] = useState<EnvPreset | null>(null)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [envVars, setEnvVars] = useState<{ key: string; value: string }[]>([])
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUser?.id ?? 0 })

  const createMutation = useMutation({
    mutationFn: (data: CreateEnvPresetData) => api.createEnvPreset(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-presets'] })
      setDialogOpen(false)
    },
  })

  const updateMutation = useMutation({
    mutationFn: ({ id, data }: { id: number; data: CreateEnvPresetData }) => api.updateEnvPreset(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-presets'] })
      setDialogOpen(false)
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (id: number) => api.deleteEnvPreset(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-presets'] })
    },
  })

  // --- Accounts ---
  const { data: accounts = [], isLoading: accountsLoading } = useQuery({
    queryKey: ['env-accounts'],
    queryFn: () => api.listEnvAccounts(),
  })

  const [accountDialogOpen, setAccountDialogOpen] = useState(false)
  const [editingAccount, setEditingAccount] = useState<EnvAccount | null>(null)
  const [accountName, setAccountName] = useState('')
  const [accountPlatform, setAccountPlatform] = useState('')
  const [accountDesc, setAccountDesc] = useState('')
  const [accountKey, setAccountKey] = useState('')
  const [accountOwner, setAccountOwner] = useState<OwnerRef>({ type: 'user', id: currentUser?.id ?? 0 })

  const createAccountMutation = useMutation({
    mutationFn: (data: CreateEnvAccountData) => api.createEnvAccount(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] })
      setAccountDialogOpen(false)
    },
  })

  const updateAccountMutation = useMutation({
    mutationFn: ({ id, data }: { id: number; data: CreateEnvAccountData }) => api.updateEnvAccount(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] })
      setAccountDialogOpen(false)
    },
  })

  const deleteAccountMutation = useMutation({
    mutationFn: (id: number) => api.deleteEnvAccount(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-accounts'] })
    },
  })

  const openCreateAccountDialog = () => {
    setEditingAccount(null)
    setAccountName('')
    setAccountPlatform('')
    setAccountDesc('')
    setAccountKey('')
    setAccountOwner({ type: 'user', id: currentUser?.id ?? 0 })
    setAccountDialogOpen(true)
  }

  const openEditAccountDialog = (account: EnvAccount) => {
    setEditingAccount(account)
    setAccountName(account.name)
    setAccountPlatform(account.platform)
    setAccountDesc(account.description)
    setAccountKey(account.api_key)
    setAccountDialogOpen(true)
  }

  const handleSaveAccount = () => {
    const data: CreateEnvAccountData = {
      name: accountName,
      platform: accountPlatform,
      description: accountDesc,
      api_key: accountKey,
      owner: editingAccount ? undefined : accountOwner,
    }
    if (editingAccount) {
      updateAccountMutation.mutate({ id: editingAccount.id, data })
    } else {
      createAccountMutation.mutate(data)
    }
  }

  const isSavingAccount = createAccountMutation.isPending || updateAccountMutation.isPending

  // --- Providers ---
  const { data: providers = [], isLoading: providersLoading } = useQuery({
    queryKey: ['env-providers'],
    queryFn: () => api.listEnvProviders(),
  })

  const [providerDialogOpen, setProviderDialogOpen] = useState(false)
  const [editingProvider, setEditingProvider] = useState<EnvProvider | null>(null)
  const [provName, setProvName] = useState('')
  const [provPlatform, setProvPlatform] = useState('')
  const [provDesc, setProvDesc] = useState('')
  const [provBaseUrls, setProvBaseUrls] = useState<{ protocol: string; url: string }[]>([])
  const [provApiKey, setProvApiKey] = useState('')
  const [provModel, setProvModel] = useState('')
  const [provHaiku, setProvHaiku] = useState('')
  const [provSonnet, setProvSonnet] = useState('')
  const [provOpus, setProvOpus] = useState('')
  const [provSubagent, setProvSubagent] = useState('')
  const [provCodexModel, setProvCodexModel] = useState('')
  const [provExtra, setProvExtra] = useState<{ key: string; value: string }[]>([])
  const [provGroup, setProvGroup] = useState('')
  const [provOwner, setProvOwner] = useState<OwnerRef>({ type: 'user', id: currentUser?.id ?? 0 })
  const [refreshDialogOpen, setRefreshDialogOpen] = useState(false)

  // Shared model library feeding the six model pickers. A failed read must not
  // block the form: the fields fall back to plain free-text inputs.
  const { data: libraryModels = [] } = useQuery({
    queryKey: ['models', 'library'],
    queryFn: () => listModels(false),
    retry: false,
  })
  const modelNames = libraryModels.map((m) => m.name)
  const addModelMutation = useMutation({
    mutationFn: (name: string) => upsertModel(name, name, true),
    onSuccess: (_data, name) => {
      queryClient.invalidateQueries({ queryKey: ['models', 'library'] })
      toast.success(t('models.addedToLibrary', { name }))
    },
    onError: (err) =>
      toast.error(
        t('models.addToLibraryFailed', {
          detail: err instanceof Error ? err.message : String(err),
        })
      ),
  })

  const createProviderMutation = useMutation({
    mutationFn: (data: CreateEnvProviderData) => api.createEnvProvider(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-providers'] })
      setProviderDialogOpen(false)
    },
  })
  const updateProviderMutation = useMutation({
    mutationFn: ({ id, data }: { id: number; data: CreateEnvProviderData }) => api.updateEnvProvider(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['env-providers'] })
      setProviderDialogOpen(false)
    },
  })
  const deleteProviderMutation = useMutation({
    mutationFn: (id: number) => api.deleteEnvProvider(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
  })
  const clearCooldownMutation = useMutation({
    mutationFn: (id: number) => api.clearProviderCooldown(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
  })
  const setEnabledMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: number; enabled: boolean }) => api.setProviderEnabled(id, enabled),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
  })
  const reorderMutation = useMutation({
    mutationFn: ({ groupName, orderedIds }: { groupName: string; orderedIds: number[] }) =>
      api.reorderProviders(groupName, orderedIds),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['env-providers'] }),
  })

  // Providers sorted by (group_position, id) within their group — the SAME key
  // the backend uses to pick a group member (sceneenv.GroupProvider), so what
  // you see in the settings list is exactly the fallback priority order.
  const orderedProviders = (ps: EnvProvider[]) =>
    [...ps].sort((a, b) => a.group_position - b.group_position || a.id - b.id)
  // Owner grouping: the page lists every owner's providers/accounts (personal +
  // each org), so rows are grouped by owner FIRST. System-seeded defaults
  // (owner_type='user', owner_id=0) fold into the single personal user in the
  // personal edition — that rule lives in env-owner-groups.ts.
  const personalMode = useConfigStore((s) => s.personalMode)
  const currentUserId = currentUser?.id ?? 0
  const ownerLabel = (owner?: OwnerInfo) => {
    if (!owner) return t('env.ownerGroup.none')
    if (owner.type === 'user') {
      if (owner.id === currentUserId && currentUserId > 0) {
        return t('env.ownerGroup.personal')
      }
      if (isSystemOwner(owner)) {
        return personalMode
          ? t('env.ownerGroup.personal')
          : t('env.ownerGroup.system')
      }
      return owner.name || t('env.ownerGroup.user', { id: owner.id })
    }
    return owner.name || owner.slug || t('env.ownerGroup.org', { id: owner.id })
  }
  // One collapsible block per owner, holding both kinds of row. A provider and
  // the account its API key references then sit together instead of in two
  // separate owner-grouped lists.
  const ownerGroups = combineOwnerGroups(providers, accounts, personalMode, currentUserId)
  // Collapsing is a per-owner, in-memory convenience; all blocks start expanded.
  const [collapsedOwners, setCollapsedOwners] = useState<Record<string, boolean>>({})
  const toggleOwnerGroup = (key: string) =>
    setCollapsedOwners((prev) => ({ ...prev, [key]: !prev[key] }))

  // Move a provider one slot up/down within its group, then persist the whole
  // group's new order. Scoped by owner: different owners may reuse the same
  // group name, and their orders are independent.
  const moveInGroup = (group: string, ownerKey: string, id: number, dir: -1 | 1) => {
    const ids = orderedProviders(
      providers.filter(
        (p) =>
          p.group_name === group &&
          ownerKeyOf(p, personalMode, currentUserId) === ownerKey,
      ),
    ).map((p) => p.id)
    const idx = ids.indexOf(id)
    const j = idx + dir
    if (idx < 0 || j < 0 || j >= ids.length) return
    ;[ids[idx], ids[j]] = [ids[j], ids[idx]]
    reorderMutation.mutate({ groupName: group, orderedIds: ids })
  }

  const openCreateProviderDialog = () => {
    setEditingProvider(null)
    setProvName(''); setProvPlatform(''); setProvDesc(''); setProvBaseUrls([]); setProvApiKey('')
    setProvModel(''); setProvHaiku(''); setProvSonnet(''); setProvOpus(''); setProvSubagent(''); setProvCodexModel('')
    setProvExtra([]); setProvGroup('')
    setProvOwner({ type: 'user', id: currentUser?.id ?? 0 })
    setProviderDialogOpen(true)
  }
  const openDuplicateProviderDialog = (p: EnvProvider) => {
    setEditingProvider(null)
    setProvName(p.name + ' (copy)'); setProvPlatform(p.platform); setProvDesc(p.description)
    setProvBaseUrls(Object.entries(p.base_urls ?? {}).map(([protocol, url]) => ({ protocol, url })))
    setProvApiKey(p.api_key)
    setProvModel(p.model); setProvHaiku(p.haiku_model); setProvSonnet(p.sonnet_model)
    setProvOpus(p.opus_model); setProvSubagent(p.subagent_model); setProvCodexModel(p.codex_model ?? '')
    setProvExtra(Object.entries(p.extra_env ?? {}).map(([key, value]) => ({ key, value })))
    setProvGroup(p.group_name ?? '')
    setProviderDialogOpen(true)
  }

  const openEditProviderDialog = (p: EnvProvider) => {
    setEditingProvider(p)
    setProvName(p.name); setProvPlatform(p.platform); setProvDesc(p.description); setProvBaseUrls(Object.entries(p.base_urls ?? {}).map(([protocol, url]) => ({ protocol, url }))); setProvApiKey(p.api_key)
    setProvModel(p.model); setProvHaiku(p.haiku_model); setProvSonnet(p.sonnet_model); setProvOpus(p.opus_model); setProvSubagent(p.subagent_model); setProvCodexModel(p.codex_model ?? '')
    setProvExtra(Object.entries(p.extra_env ?? {}).map(([key, value]) => ({ key, value })))
    setProvGroup(p.group_name ?? '')
    setProviderDialogOpen(true)
  }
  const handleSaveProvider = () => {
    const extra: Record<string, string> = {}
    for (const { key, value } of provExtra) {
      if (key.trim()) extra[key.trim()] = value
    }
    const data: CreateEnvProviderData = {
      name: provName, platform: provPlatform, description: provDesc,
      base_urls: Object.fromEntries(provBaseUrls.filter((b) => b.protocol && b.url.trim()).map((b) => [b.protocol, b.url.trim()])),
      api_key: provApiKey,
      model: provModel, haiku_model: provHaiku, sonnet_model: provSonnet, opus_model: provOpus, subagent_model: provSubagent, codex_model: provCodexModel,
      extra_env: extra,
      group_name: provGroup.trim(),
      // Order and enabled state are managed outside the dialog (group reorder
      // buttons / power toggle) — preserve them on edit so saving does not
      // reset the group ordering.
      group_position: editingProvider?.group_position,
      enabled: editingProvider?.enabled,
      owner: editingProvider ? undefined : provOwner,
    }
    if (editingProvider) updateProviderMutation.mutate({ id: editingProvider.id, data })
    else createProviderMutation.mutate(data)
  }
  const isSavingProvider = createProviderMutation.isPending || updateProviderMutation.isPending

  const openCreateDialog = () => {
    setEditingPreset(null)
    setName('')
    setDescription('')
    setEnvVars([])
    setOwner({ type: 'user', id: currentUser?.id ?? 0 })
    setDialogOpen(true)
  }

  const openEditDialog = (preset: EnvPreset) => {
    setEditingPreset(preset)
    setName(preset.name)
    setDescription(preset.description)
    setEnvVars(
      Object.entries(preset.env).map(([key, value]) => ({ key, value }))
    )
    setDialogOpen(true)
  }

  const handleSave = () => {
    const env: Record<string, string> = {}
    for (const { key, value } of envVars) {
      if (key.trim()) {
        env[key.trim()] = value
      }
    }
    const data: CreateEnvPresetData = { name, description, env, owner: editingPreset ? undefined : owner }

    if (editingPreset) {
      updateMutation.mutate({ id: editingPreset.id, data })
    } else {
      createMutation.mutate(data)
    }
  }

  const isSaving = createMutation.isPending || updateMutation.isPending

  return (
    <div className="space-y-4">
      {/* Subscription platform: providers + platform accounts, one collapsible
          block per owner so both kinds of row sit together. */}
      <div className={mode === 'presets' ? 'hidden' : ''}>
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0">
            <h3 className="text-sm font-medium text-foreground">{t('env.platformTitle')}</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              {t('env.platformDescription')}
            </p>
          </div>
          <div className="flex flex-shrink-0 items-center gap-2">
            <Button size="sm" variant="secondary" onClick={openCreateAccountDialog}>
              <Plus className="h-3.5 w-3.5 mr-1" />
              {t('env.newAccount')}
            </Button>
            <Button size="sm" onClick={openCreateProviderDialog}>
              <Plus className="h-3.5 w-3.5 mr-1" />
              {t('env.newProvider')}
            </Button>
          </div>
        </div>

        {providersLoading || accountsLoading ? (
          <p className="mt-3 text-sm text-muted-foreground">{t('common:actions.loading')}</p>
        ) : ownerGroups.length === 0 ? (
          <p className="mt-3 text-sm text-muted-foreground">{t('env.emptyPlatform')}</p>
        ) : (
          <div className="mt-3 space-y-3">
            {ownerGroups.map((ownerGroup) => {
              const ownerProviders = ownerGroup.providers
              const memberGroups = [...new Set(ownerProviders.map((p) => p.group_name).filter(Boolean))]
                .sort((a, b) => a.localeCompare(b, 'zh-Hans-CN'))
              const standalone = orderedProviders(ownerProviders.filter((p) => !p.group_name))
              const grouped = (group: string) =>
                orderedProviders(ownerProviders.filter((p) => p.group_name === group))
              const expanded = !collapsedOwners[ownerGroup.key]
              return (
                <div key={ownerGroup.key} className="overflow-hidden rounded-lg border border-border">
                  <OwnerGroupHeader
                    label={ownerLabel(ownerGroup.owner)}
                    type={ownerGroup.owner?.type}
                    expanded={expanded}
                    counts={t('env.ownerGroup.counts', {
                      providers: ownerProviders.length,
                      accounts: ownerGroup.accounts.length,
                    })}
                    onToggle={() => toggleOwnerGroup(ownerGroup.key)}
                  />
                  {expanded && (
                    <div className="space-y-5 border-t border-border px-4 py-4">
                      {ownerProviders.length > 0 && (
                        <section className="space-y-3">
                          <div className="flex items-center gap-2">
                            <Server className="h-4 w-4 text-info flex-shrink-0" aria-hidden />
                            <span className="text-sm font-medium text-foreground">{t('env.providersTitle')}</span>
                          </div>
                          {memberGroups.map((g) => {
                            const members = grouped(g)
                            return (
                              <div key={g} className="space-y-2">
                                <div className="flex items-center gap-2">
                                  <Package className="h-4 w-4 text-info flex-shrink-0" aria-hidden />
                                  <span className="text-sm font-medium text-foreground">{t('env.providerGroup', { group: g })}</span>
                                  <span className="text-xs text-muted-foreground">{t('env.groupOrderHint')}</span>
                                </div>
                                <div className="space-y-3">
                                  {members.map((p, i) => (
                                    <ProviderCard
                                      key={p.id}
                                      provider={p}
                                      onEdit={openEditProviderDialog}
                                      onDuplicate={openDuplicateProviderDialog}
                                      onDelete={(id) => deleteProviderMutation.mutate(id)}
                                      onClearCooldown={(id) => clearCooldownMutation.mutate(id)}
                                      onToggleEnabled={(id, enabled) => setEnabledMutation.mutate({ id, enabled })}
                                      onMoveUp={() => moveInGroup(g, ownerGroup.key, p.id, -1)}
                                      onMoveDown={() => moveInGroup(g, ownerGroup.key, p.id, 1)}
                                      canMoveUp={i > 0}
                                      canMoveDown={i < members.length - 1}
                                    />
                                  ))}
                                </div>
                              </div>
                            )
                          })}
                          {standalone.length > 0 && (
                            <div className="space-y-2">
                              <div className="flex items-center gap-2">
                                <Server className="h-4 w-4 text-muted-foreground flex-shrink-0" aria-hidden />
                                <span className="text-sm font-medium text-muted-foreground">{t('env.standaloneTitle')}</span>
                              </div>
                              <div className="space-y-3">
                                {standalone.map((p) => (
                                  <ProviderCard
                                    key={p.id}
                                    provider={p}
                                    onEdit={openEditProviderDialog}
                                    onDuplicate={openDuplicateProviderDialog}
                                    onDelete={(id) => deleteProviderMutation.mutate(id)}
                                    onClearCooldown={(id) => clearCooldownMutation.mutate(id)}
                                    onToggleEnabled={(id, enabled) => setEnabledMutation.mutate({ id, enabled })}
                                    onMoveUp={() => {}}
                                    onMoveDown={() => {}}
                                    canMoveUp={false}
                                    canMoveDown={false}
                                  />
                                ))}
                              </div>
                            </div>
                          )}
                        </section>
                      )}
                      {ownerGroup.accounts.length > 0 && (
                        <section className={ownerProviders.length > 0 ? 'space-y-3 border-t border-border pt-4' : 'space-y-3'}>
                          <div className="flex items-center gap-2">
                            <KeyRound className="h-4 w-4 text-info flex-shrink-0" aria-hidden />
                            <span className="text-sm font-medium text-foreground">{t('env.accountsTitle')}</span>
                          </div>
                          <div className="space-y-3">
                            {ownerGroup.accounts.map((account) => (
                              <AccountCard
                                key={account.id}
                                account={account}
                                onEdit={openEditAccountDialog}
                                onDelete={(id) => deleteAccountMutation.mutate(id)}
                              />
                            ))}
                          </div>
                        </section>
                      )}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Env presets — advanced/raw env (Provider is the primary path above) */}
      <div className={mode === 'providers' ? 'border-t border-border pt-4 hidden' : 'border-t border-border pt-4'}>
        <div className="flex items-center justify-between">
          <div>
            <h3 className="text-sm font-medium text-foreground">{t('env.presetsAdvancedTitle')}</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              {t('env.presetsAdvancedHint')}
            </p>
          </div>
          <Button size="sm" onClick={openCreateDialog} className="flex-shrink-0">
            <Plus className="h-3.5 w-3.5 mr-1" />
            {t('env.newPreset')}
          </Button>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">
          {t('env.oneShotHint')}
        </p>

        {isLoading ? (
          <p className="mt-3 text-sm text-muted-foreground">{t('common:actions.loading')}</p>
        ) : presets.length === 0 ? (
          <p className="mt-3 text-sm text-muted-foreground">{t('env.noPresets')}</p>
        ) : (
          <div className="mt-3 space-y-3">
            {presets.map((preset) => (
              <PresetCard
                key={preset.id}
                preset={preset}
                onEdit={openEditDialog}
                onDelete={(id) => deleteMutation.mutate(id)}
              />
            ))}
          </div>
        )}
      </div>

      {/* Create/Edit Dialog */}
      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="max-w-lg max-h-[85vh]">
          <DialogHeader>
            <DialogTitle>{editingPreset ? t('env.dialog.editTitle') : t('env.dialog.createTitle')}</DialogTitle>
            <DialogDescription>
              {t('env.dialog.description')}
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-4">
            {!editingPreset && (
              <OwnerPicker
                value={owner}
                onChange={setOwner}
                userId={currentUser?.id ?? 0}
                autoSelectDefault={true}
              />
            )}
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.dialog.nameLabel')}</label>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('env.dialog.namePlaceholder')}
              />
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.dialog.descLabel')}</label>
              <Input
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t('env.dialog.descPlaceholder')}
              />
            </div>

            <div>
              <div className="flex items-center justify-between mb-1">
                <label className="block text-sm font-medium text-foreground">{t('env.dialog.envVarsLabel')}</label>
                <button
                  onClick={() => setEnvVars((prev) => [...prev, { key: '', value: '' }])}
                  className="flex items-center gap-0.5 text-xs text-info hover:text-info/80"
                >
                  <Plus className="h-3 w-3" />
                  {t('common:actions.add')}
                </button>
              </div>
              {envVars.length === 0 ? (
                <p className="text-xs text-muted-foreground italic">{t('env.dialog.noEnvVars')}</p>
              ) : (
                <div className="space-y-1.5">
                  {envVars.map((item, index) => (
                    <div key={index} className="flex items-center gap-1.5">
                      <input
                        type="text"
                        value={item.key}
                        onChange={(e) =>
                          setEnvVars((prev) =>
                            prev.map((v, i) => (i === index ? { ...v, key: e.target.value } : v))
                          )
                        }
                        placeholder="KEY"
                        className="flex-1 min-w-0 rounded border border-border px-2 py-1 text-xs font-mono focus:outline-none focus:ring-1 focus:ring-ring"
                      />
                      <span className="text-muted-foreground text-xs">=</span>
                      <input
                        type="text"
                        value={item.value}
                        onChange={(e) =>
                          setEnvVars((prev) =>
                            prev.map((v, i) => (i === index ? { ...v, value: e.target.value } : v))
                          )
                        }
                        placeholder="value"
                        className="flex-1 min-w-0 rounded border border-border px-2 py-1 text-xs font-mono focus:outline-none focus:ring-1 focus:ring-ring"
                      />
                      <button
                        onClick={() => setEnvVars((prev) => prev.filter((_, i) => i !== index))}
                        className="p-1 text-muted-foreground hover:text-destructive"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => setDialogOpen(false)}>{t('common:actions.cancel')}</Button>
            <Button onClick={handleSave} disabled={isSaving || !name.trim()}>
              {isSaving ? t('common:actions.saving') : t('common:actions.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Account Create/Edit Dialog */}
      <Dialog open={accountDialogOpen} onOpenChange={setAccountDialogOpen}>
        <DialogContent className="max-w-lg max-h-[85vh]">
          <DialogHeader>
            <DialogTitle>{editingAccount ? t('env.account.editTitle') : t('env.account.createTitle')}</DialogTitle>
            <DialogDescription>
              {t('env.account.description')}
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-4">
            {!editingAccount && (
              <OwnerPicker
                value={accountOwner}
                onChange={setAccountOwner}
                userId={currentUser?.id ?? 0}
                autoSelectDefault={true}
              />
            )}
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.account.nameLabel')}</label>
              <Input
                value={accountName}
                onChange={(e) => setAccountName(e.target.value)}
                placeholder={t('env.account.namePlaceholder')}
              />
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.account.platformLabel')}</label>
              <Input
                value={accountPlatform}
                onChange={(e) => setAccountPlatform(e.target.value)}
                placeholder={t('env.account.platformPlaceholder')}
              />
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.account.descLabel')}</label>
              <Input
                value={accountDesc}
                onChange={(e) => setAccountDesc(e.target.value)}
                placeholder={t('env.account.descPlaceholder')}
              />
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.account.apiKeyLabel')}</label>
              <Input
                value={accountKey}
                onChange={(e) => setAccountKey(e.target.value)}
                placeholder={t('env.account.apiKeyPlaceholder')}
                type="password"
                autoComplete="new-password"
              />
              <p className="mt-1 text-xs text-muted-foreground">{t('env.account.apiKeyHint')}</p>
            </div>
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => setAccountDialogOpen(false)}>{t('common:actions.cancel')}</Button>
            <Button onClick={handleSaveAccount} disabled={isSavingAccount || !accountName.trim()}>
              {isSavingAccount ? t('common:actions.saving') : t('common:actions.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Provider Create/Edit Dialog */}
      <Dialog open={providerDialogOpen} onOpenChange={setProviderDialogOpen}>
        <DialogContent className="max-w-lg max-h-[90vh]">
          <DialogHeader>
            <DialogTitle>{editingProvider ? t('env.provider.editTitle') : t('env.provider.createTitle')}</DialogTitle>
            <DialogDescription>{t('env.provider.description')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-4 overflow-y-auto pr-1">
            {!editingProvider && (
              <OwnerPicker
                value={provOwner}
                onChange={setProvOwner}
                userId={currentUser?.id ?? 0}
                autoSelectDefault={true}
              />
            )}
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.nameLabel')}</label>
                <Input value={provName} onChange={(e) => setProvName(e.target.value)} placeholder={t('env.provider.namePlaceholder')} />
              </div>
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.platformLabel')}</label>
                <Input value={provPlatform} onChange={(e) => setProvPlatform(e.target.value)} placeholder={t('env.provider.platformPlaceholder')} />
              </div>
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.descLabel')}</label>
              <Input value={provDesc} onChange={(e) => setProvDesc(e.target.value)} placeholder={t('env.provider.descPlaceholder')} />
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.groupLabel')}</label>
              <Input value={provGroup} onChange={(e) => setProvGroup(e.target.value)} placeholder={t('env.provider.groupPlaceholder')} />
              <p className="mt-1 text-xs text-muted-foreground">{t('env.provider.groupHint')}</p>
            </div>
            <div>
              <div className="flex items-center justify-between mb-1">
                <label className="block text-sm font-medium text-foreground">{t('env.provider.baseUrlsLabel')}</label>
                <button
                  onClick={() => setProvBaseUrls((prev) => [...prev, { protocol: prev.some((b) => b.protocol === 'anthropic') ? 'openai' : 'anthropic', url: '' }])}
                  className="flex items-center gap-0.5 text-xs text-info hover:text-info/80"
                >
                  <Plus className="h-3 w-3" />
                  {t('common:actions.add')}
                </button>
              </div>
              <p className="text-xs text-muted-foreground mb-1.5">{t('env.provider.baseUrlsHint')}</p>
              {provBaseUrls.length === 0 ? (
                <p className="text-xs text-muted-foreground italic">{t('env.provider.baseUrlsEmpty')}</p>
              ) : (
                <div className="space-y-1.5">
                  {provBaseUrls.map((b, i) => (
                    <div key={i} className="flex items-center gap-1.5">
                      <select
                        value={b.protocol}
                        onChange={(e) => setProvBaseUrls((prev) => prev.map((x, idx) => (idx === i ? { ...x, protocol: e.target.value } : x)))}
                        className="rounded border border-border bg-background px-2 py-1 text-xs focus:outline-none focus:ring-1 focus:ring-ring"
                      >
                        <option value="anthropic">{t('env.provider.protocolAnthropic')}</option>
                        <option value="openai">{t('env.provider.protocolOpenai')}</option>
                      </select>
                      <input
                        type="text"
                        value={b.url}
                        onChange={(e) => setProvBaseUrls((prev) => prev.map((x, idx) => (idx === i ? { ...x, url: e.target.value } : x)))}
                        placeholder={t('env.provider.baseUrlPlaceholder')}
                        className="flex-1 min-w-0 rounded border border-border px-2 py-1 text-xs font-mono focus:outline-none focus:ring-1 focus:ring-ring"
                      />
                      <button onClick={() => setProvBaseUrls((prev) => prev.filter((_, idx) => idx !== i))} className="p-1 text-muted-foreground hover:text-destructive">
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
            <div>
              <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.apiKeyLabel')}</label>
              <select
                value={accounts.some((a) => provApiKey === `\${ACCOUNT:${a.name}}`) ? accounts.find((a) => provApiKey === `\${ACCOUNT:${a.name}}`)!.name : ''}
                onChange={(e) => setProvApiKey(e.target.value ? `\${ACCOUNT:${e.target.value}}` : '')}
                className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm focus:outline-none focus:ring-1 focus:ring-ring"
              >
                <option value="">{t('env.provider.apiKeyAccountNone')}</option>
                {accounts.map((a) => (
                  <option key={a.id} value={a.name}>{a.name}</option>
                ))}
              </select>
              <p className="mt-1 text-xs text-muted-foreground">{t('env.provider.apiKeyHint')}</p>
            </div>
            <div>
              <div className="mb-1 flex items-center justify-between">
                <span className="block text-sm font-medium text-foreground">{t('env.provider.modelsSectionLabel')}</span>
                {editingProvider ? (
                  <Button type="button" variant="outline" size="sm" onClick={() => setRefreshDialogOpen(true)}>
                    <RefreshCw className="mr-1 h-3.5 w-3.5" />
                    {t('models.refreshButton')}
                  </Button>
                ) : null}
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.modelLabel')}</label>
                  <ModelInput value={provModel} onChange={setProvModel} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} />
                </div>
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.haikuModelLabel')}</label>
                  <ModelInput value={provHaiku} onChange={setProvHaiku} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} />
                </div>
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.sonnetModelLabel')}</label>
                  <ModelInput value={provSonnet} onChange={setProvSonnet} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} />
                </div>
                <div>
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.opusModelLabel')}</label>
                  <ModelInput value={provOpus} onChange={setProvOpus} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} />
                </div>
                <div className="col-span-2">
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.subagentModelLabel')}</label>
                  <ModelInput value={provSubagent} onChange={setProvSubagent} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} />
                </div>
                <div className="col-span-2">
                  <label className="block text-sm font-medium text-foreground mb-1">{t('env.provider.codexModelLabel')}</label>
                  <ModelInput value={provCodexModel} onChange={setProvCodexModel} models={modelNames} onAdd={(name) => addModelMutation.mutate(name)} placeholder={provModel || undefined} />
                </div>
              </div>
            </div>
            <div>
              <div className="flex items-center justify-between mb-1">
                <label className="block text-sm font-medium text-foreground">{t('env.provider.extraEnvLabel')}</label>
                <button onClick={() => setProvExtra((prev) => [...prev, { key: '', value: '' }])} className="flex items-center gap-0.5 text-xs text-info hover:text-info/80">
                  <Plus className="h-3 w-3" />
                  {t('common:actions.add')}
                </button>
              </div>
              {provExtra.length === 0 ? (
                <p className="text-xs text-muted-foreground italic">{t('env.provider.extraEnvHint')}</p>
              ) : (
                <div className="space-y-1.5">
                  {provExtra.map((item, index) => (
                    <div key={index} className="flex items-center gap-1.5">
                      <input
                        type="text"
                        value={item.key}
                        onChange={(e) => setProvExtra((prev) => prev.map((v, i) => (i === index ? { ...v, key: e.target.value } : v)))}
                        placeholder="KEY"
                        className="flex-1 min-w-0 rounded border border-border px-2 py-1 text-xs font-mono focus:outline-none focus:ring-1 focus:ring-ring"
                      />
                      <span className="text-muted-foreground text-xs">=</span>
                      <input
                        type="text"
                        value={item.value}
                        onChange={(e) => setProvExtra((prev) => prev.map((v, i) => (i === index ? { ...v, value: e.target.value } : v)))}
                        placeholder="value"
                        className="flex-1 min-w-0 rounded border border-border px-2 py-1 text-xs font-mono focus:outline-none focus:ring-1 focus:ring-ring"
                      />
                      <button onClick={() => setProvExtra((prev) => prev.filter((_, i) => i !== index))} className="p-1 text-muted-foreground hover:text-destructive">
                        <Trash2 className="h-3 w-3" />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => setProviderDialogOpen(false)}>{t('common:actions.cancel')}</Button>
            <Button onClick={handleSaveProvider} disabled={isSavingProvider || !provName.trim()}>
              {isSavingProvider ? t('common:actions.saving') : t('common:actions.save')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ModelRefreshDialog
        open={refreshDialogOpen}
        onOpenChange={setRefreshDialogOpen}
        providerId={editingProvider?.id ?? null}
        providerName={editingProvider?.name ?? ''}
        onImported={() => queryClient.invalidateQueries({ queryKey: ['models', 'library'] })}
      />

    </div>
  )
}
