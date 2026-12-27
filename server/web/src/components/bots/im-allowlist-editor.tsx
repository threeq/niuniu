import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { parseListInput } from './bot-connection-utils';

interface Props {
  value: string[];
  onChange: (next: string[]) => void;
  disabled?: boolean;
  inputId?: string;
  ariaLabel?: string;
  suggestions?: Array<{ id: string; label?: string }>;
}

// Allowlist editor shared by the Bot IM binding form and the pending chat
// request approval form. Owner is always allowed; an empty list means only the
// Owner may trigger the Bot (mirrors the backend allowlist semantics).
export function ImAllowlistEditor({
  value,
  onChange,
  disabled,
  inputId,
  ariaLabel,
  suggestions,
}: Props) {
  const { t } = useTranslation('bots');
  const [draft, setDraft] = useState('');
  const remainingSuggestions = (suggestions ?? []).filter(
    (item) => item.id && !value.includes(item.id),
  );

  const addEntries = () => {
    const entries = parseListInput(draft);
    if (entries.length === 0) return;
    const next = Array.from(new Set([...value, ...entries]));
    onChange(next);
    setDraft('');
  };

  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        {value.length === 0 ? (
          <span className="text-xs text-muted-foreground">{t('connection.allowlistEmpty')}</span>
        ) : (
          value.map((entry) => (
            <span
              key={entry}
              className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-xs text-foreground"
            >
              <span className="max-w-40 truncate font-mono">{entry}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-4 w-4 rounded-sm"
                disabled={disabled}
                aria-label={t('connection.allowlistRemove', { name: entry })}
                onClick={() => onChange(value.filter((v) => v !== entry))}
              >
                <X className="h-3 w-3" aria-hidden="true" />
              </Button>
            </span>
          ))
        )}
      </div>
      {remainingSuggestions.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5" data-testid="allowlist-suggestions">
          <span className="text-xs text-muted-foreground">
            {t('connection.knownActorsPick')}
          </span>
          {remainingSuggestions.map((item) => (
            <Button
              key={item.id}
              type="button"
              variant="outline"
              size="sm"
              className="h-6 gap-1 px-1.5 text-xs"
              disabled={disabled}
              onClick={() => onChange(Array.from(new Set([...value, item.id])))}
            >
              <Plus className="h-3 w-3" aria-hidden="true" />
              <span className="max-w-40 truncate">
                {item.label ? `${item.label} · ${item.id}` : item.id}
              </span>
            </Button>
          ))}
        </div>
      )}
      <div className="flex items-center gap-1.5">
        <Input
          id={inputId}
          className="h-8 flex-1 text-xs"
          value={draft}
          disabled={disabled}
          placeholder={t('connection.allowlistAddPlaceholder')}
          aria-label={ariaLabel ?? t('connection.allowlist')}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              addEntries();
            }
          }}
        />
        <Button
          type="button"
          variant="secondary"
          size="sm"
          className="h-8 gap-1 text-xs"
          disabled={disabled || !draft.trim()}
          onClick={addEntries}
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          {t('connection.allowlistAdd')}
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">{t('connection.allowlistHint')}</p>
      {value.length === 0 && (
        <p className="text-xs text-muted-foreground">{t('connection.allowlistEmptyHint')}</p>
      )}
    </div>
  );
}
