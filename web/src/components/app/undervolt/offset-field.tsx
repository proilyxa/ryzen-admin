import { MinusIcon, PlusIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { parseOffset } from '@/lib/undervolt'
import type { Texts } from '@/app/texts'
import { HelpBody, InfoTip } from '../info-tip'
import { NumberInput } from '../number-input'

// ±1 buttons: phone numeric keypads have no minus.
export function OffsetField({
  id,
  x,
  label,
  help,
  value,
  min,
  max,
  invalid,
  message,
  disabled,
  onChange,
}: {
  id: string
  x: Texts
  label: string
  help: string
  value: string
  min: number
  max: number
  invalid?: boolean
  message?: string | null
  disabled?: boolean
  onChange: (v: string) => void
}) {
  const parsed = parseOffset(value)
  const cur = parsed.ok ? parsed.value : null
  // Stepping from an empty field starts at zero.
  const step = (d: number) => {
    const base = cur ?? 0
    const next = Math.min(max, Math.max(min, base + d))
    onChange(next === 0 ? '0' : next < 0 ? `−${-next}` : String(next))
  }
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex min-h-5 items-center gap-1.5">
        <label htmlFor={id} className="text-sm font-medium">
          {label}
        </label>
        <InfoTip name={label}>
          <HelpBody
            title={label}
            text={help}
            note={`${x.t('uv.help.risk')} ${x.t('uv.help.howto')}`}
            meta={[x.t('uv.help.range', { min: x.offset(min), max: x.offset(max) })]}
          />
        </InfoTip>
      </div>
      <div className="flex items-start gap-1.5">
        <Button
          type="button"
          variant="outline"
          size="icon-lg"
          disabled={disabled || (cur !== null && cur <= min)}
          aria-label={x.t('uv.dec', { name: label })}
          onClick={() => step(-1)}
        >
          <MinusIcon aria-hidden="true" />
        </Button>
        <div className="flex min-w-0 flex-1 flex-col">
          <NumberInput
            id={id}
            signed
            size="lg"
            value={value}
            placeholder="—"
            invalid={invalid}
            message={message}
            disabled={disabled}
            onChange={onChange}
            className="[&_input]:text-center"
          />
        </div>
        <Button
          type="button"
          variant="outline"
          size="icon-lg"
          disabled={disabled || (cur !== null && cur >= max)}
          aria-label={x.t('uv.inc', { name: label })}
          onClick={() => step(1)}
        >
          <PlusIcon aria-hidden="true" />
        </Button>
      </div>
    </div>
  )
}
