// ConnectionsPanel — Settings → 连接. Rows are grouped by (service, token), as
// the user thinks of them: one TAPD token can serve several projects.

import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { KeyRound, Plus, Plug, RefreshCw, Trash2, FolderCog } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { confirm } from '@/lib/confirm';
import { connectionsApi, type OwnerScope } from '@/lib/connections-api';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import { AddConnectionDialog } from './AddConnectionDialog';
import { ConnectionProjectsDialog } from './ConnectionProjectsDialog';
import type { ConnectionView } from '@/types/connection';

export function ConnectionsPanel() {
  const { t } = useTranslation('settings');
  const queryClient = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const [ownerKey, setOwnerKey] = useState<string>(
    myOrgs.length === 1 ? `org:${myOrgs[0].id}` : `user:${userId}`,
  );
  const owner: OwnerScope = useMemo(() => {
    const [type, id] = ownerKey.split(':');
    return type === 'org'
      ? { type: 'org', id: Number(id) }
      : { type: 'user', id: userId };
  }, [ownerKey, userId]);

  const { data: items = [], isLoading } = useQuery({
    queryKey: ['connections', owner.type, owner.id],
    queryFn: () => connectionsApi.list(owner),
  });

  const [addOpen, setAddOpen] = useState(false);
  const [managing, setManaging] = useState<ConnectionView | null>(null);
  const [pendingId, setPendingId] = useState<number | null>(null);

  const refresh = () => queryClient.invalidateQueries({ queryKey: ['connections'] });

  const rotate = async (row: ConnectionView) => {
    const projectID = row.projects[0]?.project_id;
    setPendingId(row.id);
    try {
      const res = await connectionsApi.rotate(row.id, projectID);
      window.open(res.credential_url, '_blank', 'noopener,noreferrer');
      toast.success(t('integrations.connections.rotateHint'));
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setPendingId(null);
    }
  };

  const remove = async (row: ConnectionView) => {
    const ok = await confirm(
      t('integrations.connections.deleteConfirm', { name: row.credential_alias }),
    );
    if (!ok) return;
    setPendingId(row.id);
    try {
      await connectionsApi.delete(row.id);
      await refresh();
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setPendingId(null);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <p className="text-sm text-warm-text-muted">
          {t('integrations.connections.sectionDescription')}
        </p>
        <div className="ml-auto flex items-center gap-2">
          {myOrgs.length > 0 && (
            <Select value={ownerKey} onValueChange={setOwnerKey}>
              <SelectTrigger className="h-8 w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={`user:${userId}`}>
                  {t('integrations.connections.ownerPersonal')}
                </SelectItem>
                {myOrgs.map((org) => (
                  <SelectItem key={org.id} value={`org:${org.id}`}>
                    {org.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <Button size="sm" onClick={() => setAddOpen(true)}>
            <Plus className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
            {t('integrations.connections.add')}
          </Button>
        </div>
      </div>

      {isLoading ? null : items.length === 0 ? (
        <div className="rounded-md border border-warm-border bg-warm-muted/50 p-4 text-sm">
          <p className="font-medium">{t('integrations.connections.empty')}</p>
          <p className="mt-1 text-warm-text-muted">
            {t('integrations.connections.emptyHint')}
          </p>
        </div>
      ) : (
        <ul className="flex flex-col gap-2">
          {items.map((row) => (
            <li
              key={row.id}
              className="flex flex-col gap-2 rounded-md border border-warm-border p-3 text-sm"
              data-testid="connection-row"
            >
              <div className="flex flex-wrap items-center gap-2">
                <Plug className="h-4 w-4 shrink-0 text-brand" aria-hidden="true" />
                <span className="font-medium">{row.label}</span>
                <span className="text-warm-text-muted">{row.credential_alias}</span>
                <Badge variant={row.status === 'connected' ? 'default' : 'secondary'}>
                  {t(`integrations.connections.status.${row.status}`)}
                </Badge>
                <div className="ml-auto flex items-center gap-1">
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={pendingId === row.id}
                    onClick={() => void rotate(row)}
                  >
                    <KeyRound className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                    {t('integrations.connections.rotate')}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={pendingId === row.id}
                    onClick={() => setManaging(row)}
                  >
                    <FolderCog className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                    {t('integrations.connections.manageProjects')}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={pendingId === row.id}
                    onClick={() => void remove(row)}
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-1.5 pl-6 text-xs">
                <span className="text-warm-text-muted">
                  {t('integrations.connections.projectsLabel')}:
                </span>
                {row.projects.length === 0 ? (
                  <span className="text-warm-text-muted">
                    {t('integrations.connections.noProjects')}
                  </span>
                ) : (
                  row.projects.map((p) => (
                    <Badge key={p.source_id} variant="secondary">
                      {p.project_name || `#${p.project_id}`}
                    </Badge>
                  ))
                )}
                {row.health_status && row.status === 'connected' && (
                  <span className="ml-auto flex items-center gap-1 text-warm-text-muted">
                    <RefreshCw className="h-3 w-3" aria-hidden="true" />
                    {row.health_status}
                  </span>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}

      <AddConnectionDialog owner={owner} open={addOpen} onOpenChange={setAddOpen} />
      {managing && (
        <ConnectionProjectsDialog
          connection={managing}
          open
          onOpenChange={(open) => {
            if (!open) {
              setManaging(null);
              void refresh();
            }
          }}
        />
      )}
    </div>
  );
}
