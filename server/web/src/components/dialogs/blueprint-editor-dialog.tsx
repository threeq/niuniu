import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { X } from 'lucide-react';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { Badge } from '@/components/ui/badge';
import { sceneApi } from '@/lib/api';
import type { Scene } from '@/types/api';
import { projectBlueprintApi, type BlueprintScene } from '@/lib/project-blueprint-api';

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mode: 'create' | 'edit';
  initial?: { id?: number; name: string; description: string; scenes?: BlueprintScene[] };
  owner?: { type: string; id: number };
  onSaved?: () => void;
}

/**
 * Create / edit a project template: name, description and the default scene
 * set (scenes-only after the Session model convergence).
 */
export function BlueprintEditorDialog({ open, onOpenChange, mode, initial, owner, onSaved }: Props) {
  const { t } = useTranslation('projects');
  const qc = useQueryClient();

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [scenes, setScenes] = useState<BlueprintScene[]>([]);
  const [pickScene, setPickScene] = useState('');

  const { data: availableScenes = [] } = useQuery({
    queryKey: ['scenes'],
    queryFn: () => sceneApi.list(),
    enabled: open,
  });

  const targetKey = `${open ? 1 : 0}:${initial?.id ?? 'new'}`;
  const [seenKey, setSeenKey] = useState('');
  if (open && seenKey !== targetKey) {
    setSeenKey(targetKey);
    setName(initial?.name ?? '');
    setDescription(initial?.description ?? '');
    setScenes(initial?.scenes ?? []);
    setPickScene('');
  }

  const addScene = (slug: string) => {
    const sc = (availableScenes as Scene[]).find((s) => s.slug === slug);
    if (!sc || scenes.some((x) => x.slug === sc.slug)) return;
    setScenes((cur) => [...cur, { slug: sc.slug, display_name: sc.display_name, source: sc.source }]);
    setPickScene('');
  };
  const removeScene = (slug: string) => setScenes((cur) => cur.filter((s) => s.slug !== slug));
  const sceneCandidates = (availableScenes as Scene[]).filter((s) => !scenes.some((x) => x.slug === s.slug));

  const mut = useMutation({
    mutationFn: () => {
      const body = { name: name.trim(), description: description.trim(), scenes };
      if (mode === 'edit' && initial?.id) {
        return projectBlueprintApi.update(initial.id, body);
      }
      return projectBlueprintApi.create({ ...body, owner });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['project-blueprints'] });
      toast.success(t('tabs.settings.templates.editor.saved'));
      onSaved?.();
      onOpenChange(false);
    },
    onError: (e: unknown) => {
      toast.error(t('tabs.settings.templates.editor.saveFailed', { message: e instanceof Error ? e.message : String(e) }));
    },
  });

  const canSave = name.trim().length > 0 && !mut.isPending;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[560px] max-h-[85vh]">
        <DialogHeader>
          <DialogTitle>
            {mode === 'edit'
              ? t('tabs.settings.templates.editor.titleEdit')
              : t('tabs.settings.templates.editor.titleCreate')}
          </DialogTitle>
          <DialogDescription>{t('tabs.settings.templates.editor.description')}</DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (canSave) mut.mutate();
          }}
          className="grid gap-4 py-2"
        >
          <div className="grid gap-2">
            <Label htmlFor="bp-name">
              {t('tabs.settings.templates.nameLabel')} <span className="text-destructive">*</span>
            </Label>
            <Input id="bp-name" value={name} onChange={(e) => setName(e.target.value)} placeholder={t('tabs.settings.templates.namePlaceholder')} />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="bp-desc">{t('tabs.settings.templates.descriptionLabel')}</Label>
            <Input id="bp-desc" value={description} onChange={(e) => setDescription(e.target.value)} placeholder={t('tabs.settings.templates.descriptionPlaceholder')} />
          </div>

          <div className="grid gap-2">
            <Label>{t('tabs.settings.templates.editor.scenes')}</Label>
            <p className="text-xs text-muted-foreground">{t('tabs.settings.templates.editor.scenesHint')}</p>
            {scenes.length > 0 ? (
              <div className="flex flex-wrap gap-1.5">
                {scenes.map((s) => (
                  <Badge key={s.slug} variant="secondary" className="font-normal gap-1 pr-1">
                    {s.display_name || s.slug}
                    <button
                      type="button"
                      onClick={() => removeScene(s.slug)}
                      className="rounded-sm hover:bg-destructive/10 hover:text-destructive"
                      aria-label={t('tabs.settings.templates.editor.removeScene')}
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </Badge>
                ))}
              </div>
            ) : (
              <p className="text-xs text-muted-foreground">{t('tabs.settings.templates.editor.noScenes')}</p>
            )}
            <select
              value={pickScene}
              onChange={(e) => { if (e.target.value) addScene(e.target.value); }}
              disabled={sceneCandidates.length === 0}
              className="h-9 rounded-md border border-warm-border bg-warm-surface px-2 text-sm"
            >
              <option value="">
                {sceneCandidates.length === 0
                  ? t('tabs.settings.templates.editor.allScenesAdded')
                  : t('tabs.settings.templates.editor.addScene')}
              </option>
              {sceneCandidates.map((s) => (
                <option key={s.id} value={s.slug}>{s.display_name}</option>
              ))}
            </select>
          </div>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              {t('tabs.settings.templates.editor.cancel')}
            </Button>
            <Button type="submit" disabled={!canSave}>
              {mut.isPending ? t('tabs.settings.templates.editor.saving') : t('tabs.settings.templates.editor.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
