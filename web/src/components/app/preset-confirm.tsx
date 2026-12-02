import { useEffect, useState } from 'react'
import { Loader2Icon, TriangleAlertIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { asApiError, type Preset } from '@/lib/api'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { warnForValue } from './set-form'
import { valueText } from './apply-report'
import { fanModeLabel } from './fan/drafts'
import { choiceLabel } from '@/lib/fan'
import { hasFreq } from '@/lib/freq'

// onApply returns true if applied; the dialog then closes.
export function PresetConfirm({
  preset,
  onApply,
  onClose,
}: {
  preset: Preset | null
  onApply: (p: Preset, fail: (text: string) => void) => Promise<boolean>
  onClose: () => void
}) {
  const { catalog, status, bounds, fans, freq } = useApp()
  const x = useTexts(catalog)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  // Keep the name after closing while the close animation runs.
  const [last, setLast] = useState<Preset | null>(null)
  useEffect(() => {
    if (preset) {
      setLast(preset)
      setErr('')
    }
  }, [preset])
  const p = preset ?? last
  if (!p) return null

  const factory = status?.factory?.values
  const actual = status?.available ? status.actual : null
  const rows = (catalog?.defs ?? [])
    .filter((d) => p.set.values[d.key] !== undefined)
    .map((d) => {
      const next = p.set.values[d.key]
      const now = actual?.[d.key]
      const warn = warnForValue(d, next, factory, bounds?.warnPowerW)
      return {
        key: d.key,
        now: valueText(x, d.key, now),
        next: valueText(x, d.key, next),
        changed: now === undefined || Math.abs(now - next) > 0.01,
        warn: warn
          ? warn.factory
            ? x.t('warn.factory', { v: x.withUnit(warn.threshold, d.group, 0) })
            : x.t('warn.power', { warn: x.withUnit(warn.threshold, d.group, 0) })
          : '',
      }
    })
  if (p.set.perfMode) {
    const now = status?.desired?.perfMode
    rows.push({
      key: 'perfMode',
      now: now ? x.t(('perf.' + now) as 'perf.power-saving') : '—',
      next: x.t(('perf.' + p.set.perfMode) as 'perf.power-saving'),
      changed: now !== p.set.perfMode,
      warn: '',
    })
  }
  const fanRows = new Map<string, string>()
  for (const [id, ch] of Object.entries(p.fans ?? {})) {
    const fs = status?.fans?.find((f) => f.id === id)
    const now = fs?.available ? fanModeLabel(x, fs, fans?.presets) : x.t('fan.unavailableShort')
    const changed = !fs || ('presetId' in ch ? fs.presetId !== ch.presetId : fs.mode !== ch.mode || !!fs.presetId)
    const key = `fan:${id}`
    fanRows.set(key, x.fanName(fs ?? fans?.fans.find((f) => f.id === id), id))
    rows.push({ key, now, next: choiceLabel(ch, fans?.presets, x.fanModeName), changed, warn: '' })
  }
  if (hasFreq(p.freq)) {
    const f = p.freq
    const on = freq?.available ? freq : null
    if (f.maxMHz !== undefined) {
      const now = on ? on.ceilingMHz : undefined
      rows.push({ key: 'freq.maxMHz', now: x.ghz(now), next: x.ghz(f.maxMHz), changed: now === undefined || Math.abs(now - f.maxMHz) > 0.5, warn: '' })
    }
    if (f.boost !== undefined) {
      const now = on?.boost ?? null
      const txt = (b: boolean | null) => (b === null ? '—' : x.t(b ? 'freq.on' : 'freq.off'))
      rows.push({ key: 'freq.boost', now: txt(now), next: txt(f.boost), changed: now !== f.boost, warn: '' })
    }
    if (f.profile) {
      const now = on?.profile ?? ''
      rows.push({ key: 'freq.profile', now: now ? x.profileName(now) : '—', next: x.profileName(f.profile), changed: now !== f.profile, warn: '' })
    }
  }
  const anyWarn = rows.some((r) => r.warn)

  const submit = async () => {
    if (busy) return
    setBusy(true)
    setErr('')
    try {
      const ok = await onApply(p, setErr)
      if (ok) onClose()
    } catch (e) {
      setErr(x.t('report.failed', { error: x.errorText(asApiError(e)) }))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={!!preset} onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent showCloseButton={false} className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{x.t('presetConfirm.title', { name: x.presetName(p) })}</DialogTitle>
          <DialogDescription className="text-pretty">{x.t('presetConfirm.text')}</DialogDescription>
        </DialogHeader>
        <div className="max-h-[50vh] overflow-auto rounded-lg border">
          <table className="w-full text-sm tabular-nums">
            <thead className="bg-muted/50 text-left text-xs text-muted-foreground">
              <tr>
                <th className="px-3 py-1.5 font-medium">{x.t('presetConfirm.param')}</th>
                <th className="px-3 py-1.5 font-medium">{x.t('presetConfirm.now')}</th>
                <th className="px-3 py-1.5 font-medium">{x.t('presetConfirm.next')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.key} className={cn('border-t align-top', r.changed && 'bg-heat/8')}>
                  <td className="px-3 py-1.5" translate="no">
                    {fanRows.get(r.key) ?? x.paramName(r.key)}
                  </td>
                  <td className="px-3 py-1.5 text-muted-foreground">{r.now}</td>
                  <td className={cn('px-3 py-1.5', r.changed && 'font-semibold')}>
                    {r.next}
                    {r.warn ? (
                      <span className="mt-0.5 flex items-start gap-1 text-xs font-normal text-warn-foreground">
                        <TriangleAlertIcon className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                        {r.warn}
                      </span>
                    ) : null}
                    {r.changed && !r.warn ? <span className="sr-only"> ({x.t('presetConfirm.changed')})</span> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {anyWarn ? <p className="text-xs text-pretty text-muted-foreground">{x.t('presetConfirm.warnText')}</p> : null}
        {err ? (
          <p role="alert" className="rounded-lg border border-destructive/40 bg-destructive/8 px-3 py-2 text-sm break-words">
            {err}
          </p>
        ) : null}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            {x.t('common.cancel')}
          </Button>
          <Button autoFocus disabled={busy} onClick={submit}>
            {busy ? <Loader2Icon className="animate-spin motion-reduce:animate-none" aria-hidden="true" /> : null}
            {busy ? x.t('presetConfirm.applying') : x.t('presetConfirm.apply')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
