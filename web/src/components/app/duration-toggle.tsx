import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { cn } from '@/lib/utils'

// Clicking the selected button again doesn't deselect it: there is always a choice.
export function DurationToggle({
  id,
  value,
  options,
  onChange,
  disabled,
  className,
  'aria-labelledby': labelledBy,
}: {
  id?: string
  value: string
  options: { value: string; label: string }[]
  onChange: (v: string) => void
  disabled?: boolean
  className?: string
  'aria-labelledby'?: string
}) {
  return (
    <ToggleGroup
      id={id}
      type="single"
      variant="outline"
      size="lg"
      spacing={0}
      value={value}
      onValueChange={(v) => {
        if (v) onChange(v)
      }}
      disabled={disabled}
      aria-labelledby={labelledBy}
      className={cn('w-full', className)}
    >
      {options.map((o) => (
        <ToggleGroupItem
          key={o.value}
          value={o.value}
          className="flex-1 px-3 tabular-nums data-[state=on]:bg-primary data-[state=on]:text-primary-foreground data-[state=on]:hover:bg-primary/90"
        >
          {o.label}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  )
}
