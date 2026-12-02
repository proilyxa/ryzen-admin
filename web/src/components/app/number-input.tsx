import { cn } from '@/lib/utils'

// type=text (inputmode=decimal) accepts both "12,5" and "12.5" and keeps the input on error.
export function NumberInput({
  id,
  value,
  unit,
  placeholder,
  invalid,
  warn,
  message,
  note,
  onChange,
  onBlur,
  inputRef,
  size = 'default',
  integer = false,
  signed = false,
  disabled = false,
  messageClassName,
  className,
  'aria-label': ariaLabel,
}: {
  id: string
  value: string
  unit?: string
  placeholder?: string
  invalid?: boolean
  warn?: boolean
  message?: string | null
  note?: string | null // calm hint when there's no message (e.g. firmware cap)
  onChange: (v: string) => void
  onBlur?: () => void
  inputRef?: (el: HTMLInputElement | null) => void
  size?: 'default' | 'lg'
  integer?: boolean
  // Negative values: phone numeric/decimal keypads have no minus key.
  signed?: boolean
  disabled?: boolean
  messageClassName?: string
  className?: string
  'aria-label'?: string
}) {
  const msgId = `${id}-msg`
  const shown = message || note
  // Padding by unit length so "4000 MHz" fits and short units don't leave extra space.
  const unitPad = unit ? { paddingRight: `calc(${unit.length}ch + 0.875rem)` } : undefined
  return (
    <>
      <div className={cn('relative min-w-0', className)}>
        <input
          id={id}
          ref={inputRef}
          type="text"
          inputMode={signed ? 'text' : integer ? 'numeric' : 'decimal'}
          autoComplete="off"
          spellCheck={false}
          name={id}
          value={value}
          placeholder={placeholder}
          aria-label={ariaLabel}
          aria-invalid={invalid || undefined}
          aria-describedby={shown ? msgId : undefined}
          onChange={(e) => onChange(e.target.value)}
          onBlur={onBlur}
          disabled={disabled}
          style={unitPad}
          className={cn(
            'w-full min-w-0 rounded-lg border border-input bg-background px-2.5 font-medium text-foreground tabular-nums shadow-xs transition-[border-color,box-shadow] outline-none dark:bg-input/30',
            'placeholder:font-normal placeholder:text-muted-foreground placeholder:italic',
            'focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50',
            'aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20',
            size === 'lg' ? 'h-10 text-base' : 'h-8 text-sm',
            'disabled:cursor-not-allowed disabled:opacity-50',
            warn && 'border-warn ring-3 ring-warn/20',
          )}
        />
        {unit ? (
          <span
            aria-hidden="true"
            className="pointer-events-none absolute inset-y-0 right-2.5 flex items-center text-xs whitespace-nowrap text-muted-foreground"
          >
            {unit}
          </span>
        ) : null}
      </div>
      {message ? (
        <p
          id={msgId}
          role={invalid ? 'alert' : undefined}
          className={cn('mt-0.5 text-xs leading-snug', invalid ? 'text-destructive' : 'text-warn-foreground', messageClassName)}
        >
          {message}
        </p>
      ) : note ? (
        <p id={msgId} className={cn('mt-0.5 text-xs leading-snug text-muted-foreground', messageClassName)}>
          {note}
        </p>
      ) : null}
    </>
  )
}
