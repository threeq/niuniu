// Manage which projects a connection may be used from. Binding is additive and
// non-destructive: unbind removes only that one project's source row.

import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { X } from 'lucide-react';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Badge } from '@/components/ui/badge';
import { confirm } from '@/lib/confirm';
import { connectionsApi } from '@/lib/connections-api';
import { useProjects } from '@/lib/hooks/use-projects';
import { useAuthStore } from '@/stores/auth-store';
import type { ConnectionView } from '@/types/connection';

interface Props {
  connection: ConnectionView;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function ConnectionProjectsDialog({ connection, open, onOpenChange }: Props) {
  const { t } = useTranslation('settings');
  const queryClient = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? 0);
  const { projects } = useProjects();
  const [picked, setPicked] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const candidates = useMemo(() => {
    const bound = new Set(connection.projects.map((p) => p.project_id));
    return (projects ?? []).filter((p) => {
      if (bound.has(Number(p.id))) return false;
      if (connection.owner_type === 'org') {
        return p.owner?.type === 'org' && p.owner.id === connection.owner_id;
      }
      if (!p.owner) return true;
      return p.owner.type === 'user' && (p.owner.id === userId || p.owner.id === 0);
    });
  }, [projects, connection.projects, connection.owner_type, connection.owner_id, userId]);

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ['connections'] });

  const bind = async () => {
    if (!picked) return;
    setPending(true);
    setError(null);
    try {
      await connectionsApi.bind(connection.id, Number(picked));
      setPicked('');
      await invalidate();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };

  const unbind = async (projectId: number, sourceId: number, projectName: string) => {
    const ok = await confirm(t('integrations.connections.unbindConfirm', { name: projectName }));
    if (!ok) return;
    setPending(true);
    setError(null);
    try {
      await connectionsApi.unbind(projectId, sourceId);
      await invalidate();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('integrations.connections.manageProjects')}</DialogTitle>
          <DialogDescription>
            {connection.label} · {connection.credential_alias}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-1">
            <p className="text-sm font-medium">{t('integrations.connections.projectsLabel')}</p>
            {connection.projects.length === 0 ? (
              <p className="text-sm text-warm-text-muted">
                {t('integrations.connections.noProjects')}
              </p>
            ) : (
              <ul className="space-y-1">
                {connection.projects.map((p) => (
                  <li key={p.source_id} className="flex items-center gap-2 text-sm">
                    <Badge variant="secondary">{p.source_key}</Badge>
                    <span className="truncate">{p.project_name}</span>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="ml-auto"
                      disabled={pending}
                      onClick={() => void unbind(p.project_id, p.source_id, p.project_name)}
                    >
                      <X className="h-3.5 w-3.5" aria-hidden="true" />
                      {t('integrations.connections.unbind')}
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>

          <div className="space-y-1">
            <p className="text-sm font-medium">{t('integrations.connections.bindProject')}</p>
            <div className="flex gap-2">
              <Select value={picked} onValueChange={setPicked} disabled={candidates.length === 0}>
                <SelectTrigger className="flex-1">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {candidates.map((p) => (
                    <SelectItem key={p.id} value={String(p.id)}>
                      {p.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button size="sm" onClick={bind} disabled={pending || !picked}>
                {t('integrations.connections.bind')}
              </Button>
            </div>
          </div>

          {error && <p className="text-sm text-destructive">{error}</p>}
        </div>
      </DialogContent>
    </Dialog>
  );
}
