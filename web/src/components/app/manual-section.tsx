import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { BookmarkPlusIcon, EraserIcon, Loader2Icon, RotateCcwIcon, SaveIcon, Undo2Icon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { api, asApiError, type ApplyOutcome, type LimitSet, type Preset } from '@/lib/api'
import { FACTORY_ID, factoryPreset } from '@/lib/factory'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { ApplyReport, useApplyRunner, type Report } from './apply-report'
import { NameDialog } from './name-dialog'
import { SetFormView, useSetForm } from './set-form'
import { fromServerWarnings, useConfirmHigh } from './use-confirm-high'

export function ManualSection() {
  const { catalog, bounds, status, presets, applying, loadPresets, report: placed, setReport: place } = useApp()
  const x = useTexts(catalog)
  const form = useSetForm(catalog, bounds)
  const run = useApplyRunner()
  const confirmHigh = useConfirmHigh()
  const setReport = (r: Report | null) => place('manual', r)
  const report = placed?.where === 'manual' ? placed.report : null
  const [naming, setNaming] = useState<LimitSet | null>(null)
  // Only this button shows "Applying…"; a preset apply just disables it via the shared flag.
  const [busy, setBusy] = useState(false)
  const filled = useRef(false)

  // Factory isn't a list preset: its values come from status.
  const activePreset =
    status?.active.kind !== 'preset'
      ? null
      : status.active.presetId === FACTORY_ID
        ? factoryPreset(status)
        : (presets.find((p) => p.id === status.active.presetId) ?? null)
  const factorySet = status?.factorySet ?? null
  const followKey = activePreset ? activePreset.id + JSON.stringify(activePreset.set) : null
  const followed = useRef<string | null>(null)
  // A preset was applied while the form has unapplied edits: don't wipe them, offer to fill in.
  const [pending, setPending] = useState<Preset | null>(null)
  const [sourceId, setSourceId] = useState<string | null>(null)
  const fromPreset = (p: Preset | null) => setSourceId(p && p.id !== FACTORY_ID ? p.id : null)

  // On open: the active preset, else the last manual values, else actual values from --info.
  useEffect(() => {
    if (filled.current || !catalog || !status) return
    if (status.active.kind === 'preset') {
      if (!activePreset) return // preset list hasn't arrived yet
      form.fill(activePreset.set)
      fromPreset(activePreset)
    } else {
      const m = status.manual
      const hasManual = Object.keys(m?.values ?? {}).length > 0 || !!m?.perfMode
      if (hasManual) form.fill(m)
      else if (status.available) {
        const values: Record<string, number> = {}
        for (const k of catalog.mainKeys) if (status.actual?.[k] !== undefined) values[k] = status.actual[k]
        form.fill({ values, perfMode: '' })
      } else return // neither manual nor actual values yet: wait for the next poll
    }
    followed.current = followKey
    filled.current = true
  }, [catalog, status, activePreset])

  // Follow a newly applied preset unless the form has unapplied edits.
  useEffect(() => {
    if (!filled.current || followKey === followed.current) return
    followed.current = followKey
    if (!activePreset) {
      setPending(null)
      return
    }
    if (form.dirty) setPending(activePreset)
    else {
      form.fill(activePreset.set)
      fromPreset(activePreset)
      setPending(null)
    }
  }, [followKey])

  const fillFromPreset = () => {
    if (!pending) return
    form.fill(pending.set)
    fromPreset(pending)
    setPending(null)
  }

  const source = sourceId ? (presets.find((p) => p.id === sourceId) ?? null) : null
  const sourceChanged = !!source && form.differsFrom(source.set)

  // Editing a preset doesn't apply it, so apply the active one right away.
  const saveToSource = async () => {
    if (!source || applying) return
    const r = form.read()
    if (!r.ok) {
      toast.warning(x.t('toast.fixFields'))
      return
    }
    if (!Object.keys(r.set.values).length && !r.set.perfMode) {
      toast.warning(x.t('toast.nothing'))
      return
    }
    if (r.warns.length && !(await confirmHigh(r.warns, r.set, 'save'))) return
    try {
      const saved = await api<Preset>('PUT', `/api/presets/${encodeURIComponent(source.id)}`, { set: r.set })
      await loadPresets()
      form.markClean()
      const isActive = status?.active.kind === 'preset' && status.active.presetId === saved.id
      if (isActive) {
        await run({
          label: x.presetName(saved),
          set: saved.set,
          request: () => api<ApplyOutcome>('POST', '/api/apply', { presetId: saved.id }),
          onReport: setReport,
        }).catch(() => undefined)
      } else toast.success(x.t('manual.savedTo', { name: x.presetName(saved) }))
    } catch (err) {
      const e2 = asApiError(err)
      if (e2.code === 'validation') {
        const rest = form.showServerErrors(e2.body.fields)
        if (rest.length) toast.error(x.errorText(e2))
      } else toast.error(x.errorText(e2))
    }
  }

  const ready = !!catalog

  const apply = async (e: React.FormEvent) => {
    e.preventDefault()
    if (applying || !ready) return
    const r = form.read()
    if (!r.ok) {
      setReport({ kind: 'warn', lines: [x.t('toast.fixFields')] })
      return
    }
    if (!Object.keys(r.set.values).length && !r.set.perfMode) {
      setReport({ kind: 'warn', lines: [x.t('toast.nothing')] })
      return
    }
    let confirmed = false
    if (r.warns.length) {
      if (!(await confirmHigh(r.warns, r.set, 'apply'))) return
      confirmed = true
    }
    setBusy(true)
    try {
      await applyLoop(r.set, confirmed)
    } finally {
      setBusy(false)
    }
  }

  const applyLoop = async (set: LimitSet, confirmedIn: boolean) => {
    let confirmed = confirmedIn
    for (;;) {
      try {
        await run({
          label: x.t('mode.manualValues'),
          set,
          request: () => api<ApplyOutcome>('POST', '/api/apply', { manual: set, confirmed }),
          onReport: setReport,
        })
        filled.current = true
        form.markClean()
        setPending(null)
        return
      } catch (err) {
        const e2 = asApiError(err)
        if (e2.code === 'needs_confirm' && !confirmed) {
          // Threshold or factory values changed while the form was open: ask based on the server's reply.
          const ws = e2.body.warnings?.length
            ? fromServerWarnings(e2.body.warnings)
            : (e2.body.keys ?? []).map((key) => ({ key, threshold: bounds?.warnPowerW ?? 0, factory: false }))
          setBusy(false)
          if (!(await confirmHigh(ws, set, 'apply'))) return
          setBusy(true)
          confirmed = true
          continue
        }
        if (e2.code === 'validation') {
          const rest = form.showServerErrors(e2.body.fields)
          setReport({ kind: 'warn', lines: [rest.length ? x.errorText(e2) : x.t('toast.fixFields')] })
        } else setReport({ kind: 'error', lines: [x.t('report.failed', { error: x.errorText(e2) })] })
        return
      }
    }
  }

  const saveAs = async () => {
    const r = form.read()
    if (!r.ok) {
      toast.warning(x.t('toast.fixFields'))
      return
    }
    if (!Object.keys(r.set.values).length && !r.set.perfMode) {
      toast.warning(x.t('toast.nothing'))
      return
    }
    if (r.warns.length && !(await confirmHigh(r.warns, r.set, 'save'))) return
    setNaming(r.set)
  }

  const createPreset = async (name: string): Promise<string | null> => {
    if (!naming) return null
    try {
      const p = await api<Preset>('POST', '/api/presets', { name, set: naming })
      toast.success(x.t('toast.created', { name: p.name }))
      await loadPresets()
      return null
    } catch (err) {
      const e2 = asApiError(err)
      if (e2.code === 'validation') {
        const rest = form.showServerErrors(e2.body.fields)
        const nameFe = rest.find((fe) => fe.field === 'name')
        return nameFe ? x.fieldErrText(nameFe) : x.errorText(e2)
      }
      return x.errorText(e2)
    }
  }

  return (
    <section aria-labelledby="manual-h" className="flex flex-col gap-3">
      <h2 id="manual-h" className="text-lg font-semibold tracking-tight">
        {x.t('manual.title')}
      </h2>
      <Card className="px-4 py-4 sm:px-5">
        {catalog ? (
          <form onSubmit={apply} noValidate className="flex flex-col gap-5">
            <SetFormView
              form={form}
              catalog={catalog}
             
              idPrefix="m"
              placeholders={status?.available ? status.actual : null}
            />
            <div className="flex flex-col gap-3">
              <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
                <Button type="submit" size="lg" disabled={!ready || applying} className="w-full sm:w-auto sm:min-w-32">
                  {busy ? <Loader2Icon className="animate-spin motion-reduce:animate-none" aria-hidden="true" /> : null}
                  {busy ? x.t('manual.applying') : x.t('manual.apply')}
                </Button>
                {sourceChanged && source ? (
                  <Button type="button" size="lg" variant="outline" onClick={saveToSource} disabled={!ready || applying} className="w-full sm:w-auto">
                    <SaveIcon aria-hidden="true" />
                    <span className="truncate">{x.t('manual.saveTo', { name: x.presetName(source) })}</span>
                  </Button>
                ) : null}
                <Button type="button" size="lg" variant="outline" onClick={saveAs} disabled={!ready} className="w-full sm:w-auto">
                  <BookmarkPlusIcon aria-hidden="true" />
                  {x.t('manual.saveAs')}
                </Button>
                <div className="grid grid-cols-2 gap-2 sm:ml-auto sm:flex">
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={() => status?.available && form.fillMain(status.actual ?? {})}
                    disabled={!status?.available}
                  >
                    <RotateCcwIcon aria-hidden="true" />
                    {x.t('manual.fromActual')}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={() => factorySet && form.fillValues(factorySet.values)}
                    disabled={!factorySet}
                    title={factorySet ? undefined : x.t('factory.missingShort')}
                  >
                    <Undo2Icon aria-hidden="true" />
                    {x.t('manual.fromFactory')}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    className="col-span-2 sm:col-auto"
                    onClick={() => form.fill({ values: {}, perfMode: '' })}
                  >
                    <EraserIcon aria-hidden="true" />
                    {x.t('manual.clear')}
                  </Button>
                </div>
              </div>
              {pending && pending.id === activePreset?.id ? (
                <p className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-sm">
                  <span>{x.t('manual.followDirty')}</span>
                  <span aria-hidden="true" className="text-muted-foreground">
                    ·
                  </span>
                  <Button type="button" variant="link" size="sm" className="h-auto p-0" onClick={fillFromPreset}>
                    {x.t('manual.followFill', { name: x.presetName(pending) })}
                  </Button>
                </p>
              ) : null}
              <ApplyReport report={report} />
              <p className="max-w-prose text-xs leading-relaxed text-muted-foreground">{x.t('manual.factoryHint')}</p>
            </div>
          </form>
        ) : null}
      </Card>
      <NameDialog
        open={!!naming}
        title={x.t('name.title')}
        text={x.t('name.text')}
        nameMax={catalog?.nameMax ?? 40}
        onSubmit={createPreset}
        onClose={() => setNaming(null)}
      />
    </section>
  )
}
