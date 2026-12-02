import { useState, type ReactNode } from 'react'
import { CircleHelpIcon } from 'lucide-react'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'

// Radix Tooltip closes on click and ignores touch, so the click is intercepted and the state
// toggled manually (preventDefault disables Radix's handler).
export function InfoTip({
  name,
  children,
  className,
  side = 'top',
}: {
  name: string
  children: ReactNode
  className?: string
  side?: 'top' | 'bottom' | 'left' | 'right'
}) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  return (
    <Tooltip open={open} onOpenChange={setOpen}>
      <TooltipTrigger asChild>
        <button
          type="button"
          aria-label={t('common.help', { name })}
          onClick={(e) => {
            e.preventDefault()
            e.stopPropagation()
            setOpen(true)
          }}
          className={cn(
            'relative inline-flex size-4 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:text-foreground focus-visible:text-foreground focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:outline-none',
            // Visible icon 16 px, hit area 32 px (44 px on touch screens).
            'after:absolute after:-inset-2 after:content-[""] pointer-coarse:after:-inset-3.5',
            className,
          )}
        >
          <CircleHelpIcon className="size-3.5" aria-hidden="true" />
        </button>
      </TooltipTrigger>
      <TooltipContent side={side} sideOffset={6} collisionPadding={12} className="block max-w-[min(20rem,calc(100vw-2rem))] px-3 py-2 text-[0.8125rem] leading-snug text-pretty">
        <div className="flex flex-col gap-1.5">{children}</div>
      </TooltipContent>
    </Tooltip>
  )
}

export function HelpBody({ title, text, note, meta }: { title: string; text: string; note?: string; meta?: string[] }) {
  return (
    <>
      <span className="font-semibold">{title}</span>
      <span>{text}</span>
      {note ? <span>{note}</span> : null}
      {meta?.length ? <span className="opacity-75">{meta.join(' ')}</span> : null}
    </>
  )
}
