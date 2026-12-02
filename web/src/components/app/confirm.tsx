import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { useI18n } from '@/lib/i18n'

// In-page dialog instead of window.confirm.

export interface ConfirmOptions {
  title: string
  text: string
  items?: string[]
  note?: string
  ok: string
  danger?: boolean
}

type ConfirmFn = (o: ConfirmOptions) => Promise<boolean>
const Ctx = createContext<ConfirmFn | null>(null)

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n()
  const [opts, setOpts] = useState<ConfirmOptions | null>(null)
  const [open, setOpen] = useState(false)
  const resolver = useRef<((v: boolean) => void) | null>(null)

  const confirm = useCallback<ConfirmFn>((o) => {
    resolver.current?.(false)
    setOpts(o)
    setOpen(true)
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve
    })
  }, [])

  const finish = (v: boolean) => {
    resolver.current?.(v)
    resolver.current = null
    setOpen(false)
  }

  return (
    <Ctx.Provider value={confirm}>
      {children}
      <Dialog open={open} onOpenChange={(o) => !o && finish(false)}>
        <DialogContent showCloseButton={false} className="sm:max-w-md">
          {opts ? (
            <>
              <DialogHeader>
                <DialogTitle>{opts.title}</DialogTitle>
                <DialogDescription className="text-pretty">{opts.text}</DialogDescription>
              </DialogHeader>
              {opts.note ? (
                <p role="note" className="rounded-lg border border-warn/50 bg-warn/10 px-3 py-2 text-sm font-medium text-warn-foreground text-pretty">
                  {opts.note}
                </p>
              ) : null}
              {opts.items?.length ? (
                <ul className="flex flex-col gap-1 rounded-lg border bg-muted/40 px-3 py-2 text-sm tabular-nums">
                  {opts.items.map((it) => (
                    <li key={it}>{it}</li>
                  ))}
                </ul>
              ) : null}
              <DialogFooter>
                {/* For a dangerous action focus Cancel, so Enter doesn't confirm by accident. */}
                <Button variant="outline" autoFocus={opts.danger} onClick={() => finish(false)}>
                  {t('common.cancel')}
                </Button>
                <Button variant={opts.danger ? 'destructive-solid' : 'default'} autoFocus={!opts.danger} onClick={() => finish(true)}>
                  {opts.ok}
                </Button>
              </DialogFooter>
            </>
          ) : null}
        </DialogContent>
      </Dialog>
    </Ctx.Provider>
  )
}

export function useConfirm(): ConfirmFn {
  const v = useContext(Ctx)
  if (!v) throw new Error('useConfirm outside ConfirmProvider')
  return v
}
