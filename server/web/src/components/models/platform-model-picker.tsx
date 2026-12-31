import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { findProviderPreset } from '@/lib/provider-presets'

const MANUAL_VALUE = '__manual__'

export interface PlatformModelPickerProps {
  id?: string
  /** Platform type value (preset id). Unknown platforms fall back to manual input. */
  platform: string
  value: string
  onChange: (value: string) => void
  /** Explicit candidate list (e.g. CLI subscription platforms). Takes precedence over preset lookup. */
  candidates?: string[]
}

/**
 * Model selector for a platform template: lists the platform's flagship/Flash
 * candidates (first one is the recommended default) and adds a "manual model
 * name" option so advanced users can enter any model id. When the platform has
 * no preset candidates (custom template) it renders a plain manual input.
 */
export function PlatformModelPicker({
  id,
  platform,
  value,
  onChange,
  candidates: candidatesProp,
}: PlatformModelPickerProps) {
  const { t } = useTranslation('settings')
  const candidates = candidatesProp ?? findProviderPreset(platform)?.models ?? []
  const [manual, setManual] = useState(() => value !== '' && !candidates.includes(value))

  // Keep manual mode in sync when the platform or external value changes.
  // An empty value while manual mode is active means "the user just picked
  // the manual option" — keep the manual input open.
  useEffect(() => {
    if (value === '') return
    setManual(!candidates.includes(value))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [platform, value, candidatesProp])

  if (candidates.length === 0) {
    return (
      <Input
        id={id}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={t('env.provider.modelManualPlaceholder')}
      />
    )
  }

  const selectValue = manual
    ? MANUAL_VALUE
    : value && candidates.includes(value)
      ? value
      : candidates[0]

  return (
    <div className="space-y-1.5" data-testid="platform-model-picker">
      <Select
        value={selectValue}
        onValueChange={(next) => {
          if (next === MANUAL_VALUE) {
            setManual(true)
            onChange('')
          } else {
            setManual(false)
            onChange(next)
          }
        }}
      >
        <SelectTrigger id={id} aria-label={t('env.provider.modelLabel')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {candidates.map((model, index) => (
            <SelectItem key={model} value={model}>
              {model}
              {index === 0 ? ` · ${t('env.provider.modelRecommended')}` : ''}
            </SelectItem>
          ))}
          <SelectItem value={MANUAL_VALUE}>{t('env.provider.modelManualOption')}</SelectItem>
        </SelectContent>
      </Select>
      {manual && (
        <Input
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={t('env.provider.modelManualPlaceholder')}
          aria-label={t('env.provider.modelManualInputLabel')}
        />
      )}
    </div>
  )
}
