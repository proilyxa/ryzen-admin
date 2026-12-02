import { useState } from 'react'
import { PencilIcon, PlusIcon, XIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { api, asApiError, type FirmwareCap, type Status } from '@/lib/api'
import type { DictKey } from '@/lib/dict'
import { useApp } from '@/app/store'
import { PARAM_NAMES, useTexts } from '@/app/texts'
import { HelpBody, InfoTip } from './info-tip'
import { NumberInput } from './number-input'

type Caps = Record<string, FirmwareCap>

// Target of "Configure caps" in the pause banner.
export const FIRMWARE_CAPS_ID = 'firmware-caps'

// Caps come with status (polled every 2 s), so a newly learned one shows up by itself.
export function FirmwareCapsCard() {
  const { catalog, status, setStatus, refreshStatus } = useApp()
  const x = useTexts(catalog)
  // key null = Add cap; n = open counter, so the form is recreated with fresh values.
  const [editing, setEditing] = useState<{ key: string | null; n: number } | null>(null)
  const [opened, setOpened] = useState(0)
  const [busyKey, setBusyKey] = useState<string | null>(null)
  if (!catalog) return null
  const caps: Caps = status?.firmwareCaps ?? {}
  const rows = catalog.defs.filter((d) => caps[d.key])

  const edit = (key: string | null) => {
    setOpened(opened + 1)
    setEditing({ key, n: opened + 1 })
  }

  // PUT/DELETE return all caps: show them right away without waiting for the poll.
  const applyCaps = (next: Caps) => {
    if (status) {
      const capped = Object.fromEntries(Object.entries(next).map(([k, c]) => [k, c.value]))
      setStatus({ ...status, firmwareCaps: next, capped } satisfies Status)
    }
    void refreshStatus()
  }

  const forget = async (key: string) => {
    setBusyKey(key)
    try {
      applyCaps(await api<Caps>('DELETE', `/api/firmware-caps/${encodeURIComponent(key)}`))
      toast.success(x.t('toast.capForgotten', { name: x.paramName(key) }))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    } finally {
      setBusyKey(null)
    }
  }

  const sourceText = (c: FirmwareCap) => {
    if (c.source === 'manual') return x.t('caps.manual')
    const time = x.fmtTime(c.at)
    return time ? x.t('caps.learned', { time }) : x.t('caps.learnedNoTime')
  }

  return (
    <Card id={FIRMWARE_CAPS_ID} className="scroll-mt-28">
      <CardHeader>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <CardTitle className="flex items-center gap-1.5 text-lg font-semibold">
            {x.t('caps.title')}
            <InfoTip name={x.t('caps.title')}>
              <HelpBody title={x.t('caps.title')} text={x.t('help.caps')} />
            </InfoTip>
          </CardTitle>
          <Button type="button" variant="outline" size="sm" className="sm:ml-auto" onClick={() => edit(null)}>
            <PlusIcon aria-hidden="true" />
            {x.t('caps.add')}
          </Button>
        </div>
        <CardDescription className="max-w-prose">{x.t('caps.hint')}</CardDescription>
      </CardHeader>
      <CardContent className="px-0 sm:px-4">
        {rows.length === 0 ? (
          <p className="mx-4 rounded-lg border border-dashed px-4 py-5 text-center text-sm text-muted-foreground sm:mx-0">{x.t('caps.empty')}</p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="pl-4 sm:pl-2">{x.t('caps.param')}</TableHead>
                <TableHead className="text-right sm:text-left">{x.t('caps.value')}</TableHead>
                <TableHead className="hidden md:table-cell">{x.t('caps.source')}</TableHead>
                <TableHead className="pr-4 sm:pr-2">
                  <span className="sr-only">{x.t('caps.edit')}</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((def) => {
                const c = caps[def.key]
                const name = x.paramName(def.key)
                const manual = c.source === 'manual'
                return (
                  <TableRow key={def.key} className="hover:bg-transparent">
                    <TableCell className="pl-4 align-top whitespace-normal sm:pl-2">
                      <div className="font-medium" translate="no">
                        {name}
                      </div>
                      <div className="text-xs text-muted-foreground">{x.t(('pd.' + def.key) as DictKey)}</div>
                      <div className="mt-1 md:hidden">
                        <SourceBadge manual={manual} text={sourceText(c)} />
                      </div>
                    </TableCell>
                    <TableCell className="text-right align-top font-semibold tabular-nums sm:text-left">{x.withUnit(c.value, def.group, 2)}</TableCell>
                    <TableCell className="hidden align-top whitespace-normal md:table-cell">
                      <SourceBadge manual={manual} text={sourceText(c)} />
                    </TableCell>
                    <TableCell className="pr-4 align-top sm:pr-2">
                      <div className="-my-1 flex justify-end gap-1">
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          className="max-sm:size-8 max-sm:px-0"
                          aria-label={x.t('caps.editAria', { name })}
                          onClick={() => edit(def.key)}
                        >
                          <PencilIcon aria-hidden="true" />
                          <span className="max-sm:sr-only">{x.t('caps.edit')}</span>
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          className="text-muted-foreground max-sm:size-8 max-sm:px-0"
                          aria-label={x.t('caps.forgetAria', { name })}
                          disabled={busyKey === def.key}
                          onClick={() => forget(def.key)}
                        >
                          <XIcon aria-hidden="true" />
                          <span className="max-sm:sr-only">{x.t('caps.forget')}</span>
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        )}
      </CardContent>
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)}>
        <DialogContent closeLabel={x.t('common.close')} className="sm:max-w-md">
          {editing ? <CapForm key={editing.n} fixedKey={editing.key} caps={caps} onSaved={applyCaps} onClose={() => setEditing(null)} /> : null}
        </DialogContent>
      </Dialog>
    </Card>
  )
}

function SourceBadge({ manual, text }: { manual: boolean; text: string }) {
  return manual ? (
    <Badge variant="secondary" className="whitespace-normal">
      {text}
    </Badge>
  ) : (
    <span className="text-xs text-muted-foreground">{text}</span>
  )
}

// Saving makes the cap manual: auto-learning no longer touches it.
function CapForm({
  fixedKey,
  caps,
  onSaved,
  onClose,
}: {
  fixedKey: string | null
  caps: Caps
  onSaved: (caps: Caps) => void
  onClose: () => void
}) {
  const { catalog, status } = useApp()
  const x = useTexts(catalog)
  const [key, setKey] = useState(fixedKey ?? '')
  // On open: the manual cap, otherwise the current value; polling doesn't reset the input.
  const [value, setValue] = useState(() => {
    const cur = fixedKey ? (caps[fixedKey]?.value ?? status?.actual?.[fixedKey]) : undefined
    return cur === undefined ? '' : String(cur)
  })
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  if (!catalog) return null
  const def = key ? catalog.byKey[key] : undefined
  const existing = key ? caps[key] : undefined
  const ceil = def ? catalog.ceiling[def.group] : undefined

  const pick = (k: string) => {
    setKey(k)
    setErr('')
    if (value.trim() === '') {
      const cur = caps[k]?.value ?? status?.actual?.[k]
      if (cur !== undefined) setValue(String(cur))
    }
  }

  const rangeText = (max: number | undefined) => (def ? x.t('caps.err.value', { max: x.num(max ?? 0), unit: x.unitOf(def.group) }).trim() : '')

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    // In the React tree this dialog sits inside the settings form: its submit must not fire.
    e.stopPropagation()
    if (!def) {
      setErr(x.t('caps.dialog.pick'))
      return
    }
    const v = Number(value.trim().replace(',', '.'))
    if (value.trim() === '' || !Number.isFinite(v) || v <= 0 || (ceil !== undefined && v > ceil)) {
      setErr(rangeText(ceil))
      return
    }
    setBusy(true)
    try {
      const next = await api<Caps>('PUT', `/api/firmware-caps/${encodeURIComponent(def.key)}`, { value: v })
      onSaved(next)
      toast.success(x.t('toast.capSaved', { name: x.paramName(def.key), v: x.withUnit(v, def.group, 2) }))
      onClose()
    } catch (e2) {
      const ae = asApiError(e2)
      const fe = ae.code === 'validation' ? ae.body.fields?.[0] : undefined
      setErr(fe?.field === 'value' ? rangeText(fe.max) : x.errorText(ae))
    } finally {
      setBusy(false)
    }
  }

  let note: string | null = null
  if (def && existing?.source === 'learned') note = x.t('caps.dialog.learned', { v: x.withUnit(existing.value, def.group, 2) })
  else if (def && existing && !fixedKey) note = x.t('caps.dialog.exists', { v: x.withUnit(existing.value, def.group, 2) })

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <DialogHeader>
        <DialogTitle>{fixedKey ? x.t('caps.dialog.edit', { name: x.paramName(fixedKey) }) : x.t('caps.dialog.add')}</DialogTitle>
        <DialogDescription>{x.t('caps.dialog.text')}</DialogDescription>
      </DialogHeader>
      {fixedKey ? null : (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="cap-key">{x.t('caps.param')}</Label>
          <Select value={key} onValueChange={pick}>
            <SelectTrigger id="cap-key" className="h-9 w-full" aria-invalid={err && !def ? true : undefined}>
              <SelectValue placeholder={x.t('caps.dialog.pick')} />
            </SelectTrigger>
            <SelectContent position="popper" className="max-h-72">
              {catalog.defs.map((d) => (
                <SelectItem key={d.key} value={d.key}>
                  <span translate="no">{PARAM_NAMES[d.key] ?? d.key}</span>
                  <span className="text-muted-foreground">· {x.t(('pd.' + d.key) as DictKey)}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {err && !def ? (
            <p role="alert" className="text-xs text-destructive">
              {err}
            </p>
          ) : null}
        </div>
      )}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="cap-value">{x.t('caps.value')}</Label>
        <NumberInput
          id="cap-value"
          value={value}
          unit={def ? x.unitOf(def.group) : undefined}
          invalid={!!err && !!def}
          message={def ? err || null : null}
          note={note}
          onChange={(v) => {
            setValue(v)
            if (err) setErr('')
          }}
          size="lg"
          disabled={!def}
        />
      </div>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {x.t('common.cancel')}
        </Button>
        <Button type="submit" disabled={busy}>
          {busy ? x.t('common.saving') : x.t('common.save')}
        </Button>
      </DialogFooter>
    </form>
  )
}
