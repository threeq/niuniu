// AddConnectionDialog — the settings-page twin of the chat flow. Pick a service
// and a project, then the shared ConnectionChatCard takes over: fill the token
// through the one-time link, click 允许并连接, done.

import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Plug } from 'lucide-react';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { connectionsApi, type OwnerScope } from '@/lib/connections-api';
import { useProjects } from '@/lib/hooks/use-projects';
import { useAuthStore } from '@/stores/auth-store';
import { cn } from '@/lib/utils';
import { ConnectionChatCard } from './ConnectionChatCard';
import type { ConnectionPreset, ConnectionStartResult } from '@/types/connection';

interface Props {
  owner: OwnerScope;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function AddConnectionDialog({ owner, open, onOpenChange }: Props) {
  const { t } = useTranslation('settings');
  const queryClient = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? 0);
  const { projects } = useProjects();
  const { data: presets = [] } = useQuery({
    queryKey: ['connections', 'catalog'],
    queryFn: connectionsApi.catalog,
    enabled: open,
  });

  const [serviceKey, setServiceKey] = useState<string>('');
  const [projectId, setProjectId] = useState<string>('');
  const [started, setStarted] = useState<ConnectionStartResult | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const scopedProjects = useMemo(
    () =>
      (projects ?? []).filter((p) => {
        if (owner.type === 'org') {
          return p.owner?.type === 'org' && p.owner.id === owner.id;
        }
        if (!p.owner) return true;
        return p.owner.type === 'user' && (p.owner.id === userId || p.owner.id === 0);
      }),
    [projects, owner.type, owner.id, userId],
  );

  const selected: ConnectionPreset | undefined = presets.find((p) => p.key === serviceKey);

  const start = async () => {
    if (!selected || selected.custom || !projectId) return;
    setPending(true);
    setError(null);
    try {
      setStarted(
        await connectionsApi.start({
          project_id: Number(projectId),
          service: selected.key,
        }),
      );
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };

  const close = (next: boolean) => {
    if (!next) {
      setStarted(null);
      setServiceKey('');
      setProjectId('');
      setError(null);
    }
    onOpenChange(next);
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('integrations.connections.dialog.title')}</DialogTitle>
          <DialogDescription>
            {t('integrations.connections.sectionDescription')}
          </DialogDescription>
        </DialogHeader>

        {started ? (
          <div className="space-y-2">
            <ConnectionChatCard
              card={started}
              onConnected={() => {
                void queryClient.invalidateQueries({ queryKey: ['connections'] });
                close(false);
              }}
            />
            <Button variant="outline" size="sm" onClick={() => close(false)}>
              {t('common:actions.close')}
            </Button>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="grid gap-2">
              <Label>{t('integrations.connections.dialog.pickService')}</Label>
              <div className="grid grid-cols-2 gap-2">
                {presets.map((p) => (
                  <button
                    key={p.key}
                    type="button"
                    disabled={p.custom}
                    onClick={() => setServiceKey(p.key)}
                    className={cn(
                      'flex flex-col items-start gap-1 rounded-md border border-warm-border p-3 text-left text-sm',
                      p.custom && 'cursor-not-allowed opacity-60',
                      serviceKey === p.key && 'border-brand bg-brand/[0.03]',
                    )}
                    title={p.custom ? t('integrations.connections.dialog.customHint') : p.label}
                  >
                    <span className="flex items-center gap-1.5 font-medium">
                      <Plug className="h-3.5 w-3.5" aria-hidden="true" />
                      {p.label}
                    </span>
                    <span className="text-xs text-warm-text-muted">
                      {p.custom
                        ? t('integrations.connections.dialog.customHint')
                        : p.auth_mode}
                    </span>
                  </button>
                ))}
              </div>
            </div>

            {selected && !selected.custom && (
              <div className="grid gap-2">
                <Label>{t('integrations.connections.dialog.pickProject')}</Label>
                {scopedProjects.length === 0 ? (
                  <p className="text-sm text-warm-text-muted">
                    {t('integrations.connections.dialog.noProject')}
                  </p>
                ) : (
                  <Select value={projectId} onValueChange={setProjectId}>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {scopedProjects.map((p) => (
                        <SelectItem key={p.id} value={String(p.id)}>
                          {p.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                )}
              </div>
            )}

            {error && <p className="text-sm text-destructive">{error}</p>}

            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => close(false)}>
                {t('common:actions.cancel')}
              </Button>
              <Button
                onClick={start}
                disabled={pending || !selected || selected.custom || !projectId}
              >
                {t('integrations.connections.dialog.start')}
              </Button>
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
