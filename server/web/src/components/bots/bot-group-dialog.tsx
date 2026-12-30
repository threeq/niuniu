import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { OwnerPicker } from '@/components/shared/owner-picker';
import { useAuthStore } from '@/stores/auth-store';
import { useOrgStore } from '@/stores/org-store';
import { useCreateBotGroup, useUpdateBotGroup } from '@/lib/hooks/use-bots';
import type { BotGroup } from '@/types/bot';
import type { OwnerRef } from '@/types/org';

function errorText(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

interface BotGroupDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** When set, the dialog edits this group instead of creating a new one. */
  group?: BotGroup | null;
  onSaved?: (group: BotGroup) => void;
}

export function BotGroupDialog({ open, onOpenChange, group, onSaved }: BotGroupDialogProps) {
  const { t } = useTranslation('bots');
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{group ? t('groups.editTitle') : t('groups.createTitle')}</DialogTitle>
          <DialogDescription>{t('groups.description')}</DialogDescription>
        </DialogHeader>
        {/* DialogContent unmounts when closed, so the form state resets on each open. */}
        <BotGroupForm
          group={group ?? null}
          onCancel={() => onOpenChange(false)}
          onDone={(saved) => {
            onSaved?.(saved);
            onOpenChange(false);
          }}
        />
      </DialogContent>
    </Dialog>
  );
}

function BotGroupForm({
  group,
  onCancel,
  onDone,
}: {
  group: BotGroup | null;
  onCancel: () => void;
  onDone: (group: BotGroup) => void;
}) {
  const { t } = useTranslation('bots');
  const currentUserId = useAuthStore((s) => s.user?.id ?? 0);
  const myOrgs = useOrgStore((s) => s.myOrgs);
  const ownerKey = group ? `${group.owner_type}:${group.owner_id}` : undefined;
  const createGroup = useCreateBotGroup();
  const updateGroup = useUpdateBotGroup(group?.id ?? '', ownerKey);

  const [name, setName] = useState(group?.name ?? '');
  const [description, setDescription] = useState(group?.description ?? '');
  const [owner, setOwner] = useState<OwnerRef>({ type: 'user', id: currentUserId });
  const [saving, setSaving] = useState(false);

  const handleSave = async () => {
    setSaving(true);
    try {
      if (group) {
        const updated = await updateGroup.mutateAsync({
          name: name.trim(),
          description: description.trim(),
        });
        toast.success(t('groups.updateSuccess'));
        onDone(updated);
      } else {
        const created = await createGroup.mutateAsync({
          name: name.trim(),
          description: description.trim(),
          owner: myOrgs.length > 0 ? owner : undefined,
        });
        toast.success(t('groups.createSuccess'));
        onDone(created);
      }
    } catch (err) {
      toast.error(t('groups.actionFailed', { detail: errorText(err) }));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <div className="flex flex-col gap-3">
        {!group && myOrgs.length > 0 && (
          <OwnerPicker
            value={owner}
            onChange={setOwner}
            userId={currentUserId}
            autoSelectDefault={false}
          />
        )}
        <div className="flex flex-col gap-1">
          <Label htmlFor="bot-group-name">{t('groups.name')}</Label>
          <Input
            id="bot-group-name"
            value={name}
            placeholder={t('groups.namePlaceholder')}
            onChange={(e) => setName(e.target.value)}
            maxLength={100}
          />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor="bot-group-description">{t('groups.descriptionLabel')}</Label>
          <Textarea
            id="bot-group-description"
            value={description}
            placeholder={t('groups.descriptionPlaceholder')}
            onChange={(e) => setDescription(e.target.value)}
            rows={3}
          />
        </div>
      </div>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel}>
          {t('groups.cancel')}
        </Button>
        <Button
          type="button"
          disabled={!name.trim() || saving}
          onClick={() => void handleSave()}
          data-testid="save-group-button"
        >
          {t('groups.save')}
        </Button>
      </DialogFooter>
    </>
  );
}
