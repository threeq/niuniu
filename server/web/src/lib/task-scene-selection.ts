import type { TaskSceneSelectionItem } from '@/types/bot';

export function taskSceneSourceLabelKey(source: string): string {
  if (source === 'default') return 'taskScene.sourceDefault';
  if (source === 'explicit') return 'taskScene.sourceManual';
  if (source === 'rule' || source === 'llm') return 'taskScene.sourceAuto';
  return 'taskScene.sourceUnknown';
}

export function taskSceneItemLabel(item: TaskSceneSelectionItem): string {
  return item.name || item.slug || `#${item.scene_id}`;
}

export function taskSceneConfidencePercent(confidence: number | undefined): number | null {
  if (typeof confidence !== 'number' || !Number.isFinite(confidence)) return null;
  const clamped = Math.min(1, Math.max(0, confidence));
  return Math.round(clamped * 100);
}

export function taskSceneSelectionModeLabelKey(mode: string): string {
  if (mode === 'disabled') return 'task.sceneSelectionModeManual';
  if (mode === 'explicit') return 'task.sceneSelectionModeExplicit';
  return 'task.sceneSelectionModeAuto';
}

export function taskSceneItemTooltip(
  item: TaskSceneSelectionItem,
  t: (key: string, options?: Record<string, unknown>) => string,
): string {
  const parts: string[] = [];
  if (item.reason) parts.push(`${t('taskScene.reasonLabel')}: ${item.reason}`);
  const percent = taskSceneConfidencePercent(item.confidence);
  if (percent !== null) parts.push(t('taskScene.confidence', { percent }));
  return parts.length > 0 ? parts.join(' · ') : t('taskScene.reasonFallback');
}
