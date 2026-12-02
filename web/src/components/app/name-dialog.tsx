import { useEffect, useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useI18n } from '@/lib/i18n'

// onSubmit returns null (closes) or an error text.
export function NameDialog({
  open,
  title,
  text,
  nameMax,
  initial = '',
  minLength = 1,
  children,
  onSubmit,
  onClose,
}: {
  open: boolean
  title: string
  text: string
  nameMax: number
  initial?: string
  minLength?: number
  children?: ReactNode
  onSubmit: (name: string) => Promise<string | null>
  onClose: () => void
}) {
  const { t } = useI18n()
  const [name, setName] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (open) {
      setName(initial)
      setErr('')
    }
  }, [open, initial])

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    const v = name.trim()
    const n = [...v].length
    if (n < minLength || n > nameMax) {
      setErr(t('err.name', { min: Math.max(1, minLength), max: nameMax }))
      return
    }
    setBusy(true)
    const msg = await onSubmit(v)
    setBusy(false)
    if (msg) setErr(msg)
    else onClose()
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent closeLabel={t('common.close')} className="sm:max-w-md">
        <form onSubmit={submit} noValidate className="flex flex-col gap-4">
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>{text}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="name-input">{t('editor.name')}</Label>
            <Input
              id="name-input"
              name="preset-name"
              autoComplete="off"
              maxLength={nameMax}
              value={name}
              aria-invalid={err ? true : undefined}
              aria-describedby={err ? 'name-input-msg' : undefined}
              onChange={(e) => setName(e.target.value)}
              className="h-9"
            />
            {err ? (
              <p id="name-input-msg" role="alert" className="text-xs text-destructive">
                {err}
              </p>
            ) : null}
          </div>
          {children}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={busy}>
              {busy ? t('common.saving') : t('common.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
