import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { Texts } from '@/app/texts'
import { NumberInput } from './number-input'

export type DurationUnit = 'sec' | 'min' | 'hour'

// The select needs h-9 via data-size, otherwise its own h-8 wins.
export function CustomDuration({
  x,
  id,
  value,
  unit,
  invalid,
  disabled,
  ariaLabel,
  onValue,
  onUnit,
}: {
  x: Texts
  id: string
  value: string
  unit: DurationUnit
  invalid?: boolean
  disabled?: boolean
  ariaLabel: string
  onValue: (v: string) => void
  onUnit: (u: DurationUnit) => void
}) {
  return (
    <div className="flex items-start gap-2">
      <div className="flex min-w-0 flex-[2_1_0%] flex-col">
        <NumberInput id={id} aria-label={ariaLabel} value={value} invalid={invalid} disabled={disabled} onChange={onValue} className="[&_input]:h-9" />
      </div>
      <Select value={unit} onValueChange={(v) => onUnit(v as DurationUnit)} disabled={disabled}>
        <SelectTrigger aria-label={x.t('bench.customUnit')} className="w-auto min-w-0 flex-1 data-[size=default]:h-9">
          <SelectValue />
        </SelectTrigger>
        <SelectContent position="popper">
          <SelectItem value="sec">{x.t('bench.unit.sec')}</SelectItem>
          <SelectItem value="min">{x.t('bench.unit.min')}</SelectItem>
          <SelectItem value="hour">{x.t('bench.unit.hour')}</SelectItem>
        </SelectContent>
      </Select>
    </div>
  )
}
