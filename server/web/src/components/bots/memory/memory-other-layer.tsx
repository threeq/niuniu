import { useTranslation } from 'react-i18next';
import {
  useBotLocalMemory,
} from '@/lib/hooks/use-bots';
import {
  formatByteSize,
  formatMemoryTime,
} from './memory-utils';
import {
  LayerEmptyState,
  LayerLoading,
} from './memory-shared';

function sourceTitleKey(key: string): string {
  if (key === 'claude_auto_memory') return 'memoryCenter.otherSourceClaude';
  if (key === 'workspace_instructions') return 'memoryCenter.otherSourceInstructions';
  return key;
}

function sourceDescKey(key: string): string | null {
  if (key === 'claude_auto_memory') return 'memoryCenter.otherSourceClaudeDesc';
  if (key === 'workspace_instructions') return 'memoryCenter.otherSourceInstructionsDesc';
  return null;
}

export function BotMemoryOtherLayer({
  botId,
  workspaceId,
}: {
  botId: number | string;
  workspaceId?: number;
}) {
  const { t } = useTranslation('bots');
  const { data, isLoading, isError } = useBotLocalMemory(botId, workspaceId);

  if (isLoading) return <LayerLoading label={t('memory.loading')} />;
  if (isError || !data) return <LayerEmptyState title={t('memoryCenter.error')} />;
  if (!data.available) {
    return (
      <LayerEmptyState
        title={
          data.reason === 'no_workspace'
            ? t('memoryCenter.reasonNoWorkspace')
            : t('memoryCenter.reasonUnavailable')
        }
      />
    );
  }

  const titleKey = (key: string) => sourceTitleKey(key);
  const descKey = (key: string) => sourceDescKey(key);

  if (data.total === 0) {
    return (
      <LayerEmptyState
        testId="bot-memory-other-empty"
        title={t('memoryCenter.emptyOther')}
        hint={t('memoryCenter.emptyHintOther')}
      />
    );
  }

  return (
    <div className="flex flex-col gap-3" data-testid="bot-memory-other-layer">
      {data.sources.map((source) => (
        <section
          key={source.key}
          className="flex flex-col gap-1.5"
          data-testid={`local-memory-source-${source.key}`}
        >
          <div className="flex flex-col gap-0.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <h4 className="text-xs font-semibold text-foreground">{t(titleKey(source.key))}</h4>
              <span
                className={
                  source.included_in_context
                    ? 'rounded bg-success/10 px-1.5 py-px text-[11px] text-success'
                    : 'rounded bg-muted px-1.5 py-px text-[11px] text-muted-foreground'
                }
              >
                {source.included_in_context
                  ? t('memoryCenter.otherIncluded')
                  : t('memoryCenter.otherNotIncluded')}
              </span>
              <span className="rounded bg-muted px-1.5 py-px text-[11px] text-muted-foreground">
                {source.managed_by_niuniu
                  ? t('memoryCenter.otherManagedByNiuniu')
                  : t('memoryCenter.otherExternal')}
              </span>
              <span className="text-[11px] text-muted-foreground">
                {t('memoryCenter.totalCount', { count: source.entry_count })}
              </span>
            </div>
            {descKey(source.key) && (
              <p className="text-[11px] text-muted-foreground">{t(descKey(source.key)!)}</p>
            )}
            <code className="break-all font-mono text-[11px] text-muted-foreground">
              {source.storage_path}
            </code>
          </div>
          {!source.available ? (
            <p className="text-xs text-muted-foreground">{t('memoryCenter.reasonUnavailable')}</p>
          ) : source.entries.length === 0 ? (
            <p className="text-xs text-muted-foreground">{t('memoryCenter.otherEmptySource')}</p>
          ) : (
            <div className="flex flex-col gap-1">
              {source.entries.map((entry) => (
                <details
                  key={entry.storage_path}
                  className="rounded border border-warm-border bg-warm-muted/40 p-1.5 text-xs"
                  data-testid={`local-memory-item-${entry.name}`}
                >
                  <summary className="flex cursor-pointer flex-wrap items-center gap-1.5 text-foreground">
                    <span className="min-w-0 flex-1 truncate font-mono text-[11px]">{entry.name}</span>
                    <span className="text-[11px] text-muted-foreground">
                      {formatByteSize(entry.size)}
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      {formatMemoryTime(entry.updated_at)}
                    </span>
                  </summary>
                  <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 text-[11px] text-foreground">
                    {entry.preview || '—'}
                  </pre>
                  {entry.truncated && (
                    <p className="mt-1 text-[11px] text-warning">{t('memoryCenter.sessionTruncated')}</p>
                  )}
                  <code className="mt-1 block break-all font-mono text-[11px] text-muted-foreground">
                    {entry.storage_path}
                  </code>
                </details>
              ))}
            </div>
          )}
        </section>
      ))}
    </div>
  );
}
