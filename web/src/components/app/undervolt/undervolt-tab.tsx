import { useEffect, useRef, useState, type ReactNode } from 'react'
import { BookmarkPlusIcon, CheckIcon, FlaskConicalIcon, RotateCcwIcon, SaveIcon, SquareIcon, TriangleAlertIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { asApiError, type FieldError } from '@/lib/api'
import { readLocal, writeLocal } from '@/lib/storage'
import {
  applyUndervolt,
  createUvPreset,
  easeOffsets,
  knownVerification,
  parseOffset,
  resetUndervolt,
  sameOffsets,
  saveUndervolt,
  testUndervolt,
  UV_DEFAULT_MIN,
  UV_CRASH_STEP,
  UV_DURATIONS_MIN,
  type Offsets,
  type UndervoltOutcome,
  type UndervoltReason,
  type UndervoltState,
  type UndervoltStatus,
} from '@/lib/undervolt'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts, type Texts } from '@/app/texts'
import { BenchProgress } from '../bench/bench-live'
import { useBenchTexts } from '../bench/bench-texts'
import { useBench } from '../bench/use-bench'
import { useConfirm } from '../confirm'
import { HelpBody, InfoTip } from '../info-tip'
import { DurationToggle } from '../duration-toggle'
import { NameDialog } from '../name-dialog'
import { CustomDuration, type DurationUnit } from '../custom-duration'
import { OffsetField } from './offset-field'
import { UndervoltPresets } from './undervolt-presets'

const DURATION_KEY = 'ryzen-admin.undervolt.duration'
// Defaults until the bounds arrive from the server (limits.DefaultBounds).
const FALLBACK = { min: -30, max: 0 }
// Undervolt state poll while a test runs (the general poll is every 2 s).
const UV_TESTING_POLL_MS = 1000

interface Draft {
  coAll: string
  coGfx: string
}

const fmtDraft = (v: number | null | undefined) =>
  v === null || v === undefined ? '' : v < 0 ? `−${-v}` : String(v)

// If the saved values crashed the host, prefill them eased toward zero; reducedFrom = what crashed.
function draftOf(u: UndervoltState): { draft: Draft; reducedFrom: Offsets | null } {
  if (!u.trial && u.savedCrash) {
    const eased = easeOffsets(u.savedCrash)
    return { draft: { coAll: fmtDraft(eased.coAll), coGfx: fmtDraft(eased.coGfx) }, reducedFrom: u.savedCrash }
  }
  const src = u.trial ?? u.saved
  return { draft: { coAll: fmtDraft(src?.coAll), coGfx: fmtDraft(src?.coGfx) }, reducedFrom: null }
}

interface Duration {
  choice: string // '1' | '5' | '15' | 'custom'
  custom: string
  unit: DurationUnit
}

const PRESET_CHOICES = UV_DURATIONS_MIN.map(String)

// Old format: a plain number of minutes.
function loadDuration(): Duration {
  const fallback = { choice: String(UV_DEFAULT_MIN), custom: '30', unit: 'min' as DurationUnit }
  try {
    const raw = readLocal(DURATION_KEY)
    if (!raw) return fallback
    const v = JSON.parse(raw) as Partial<Duration> | number
    if (typeof v === 'number') return PRESET_CHOICES.includes(String(v)) ? { ...fallback, choice: String(v) } : fallback
    return {
      choice: v.choice && (PRESET_CHOICES.includes(v.choice) || v.choice === 'custom') ? v.choice : fallback.choice,
      custom: typeof v.custom === 'string' ? v.custom : fallback.custom,
      unit: v.unit === 'sec' || v.unit === 'hour' ? v.unit : 'min',
    }
  } catch {
    return fallback
  }
}

// null = custom value isn't a number, is under 60 s, or exceeds the safety bound.
function durationMinutes(d: Duration): number | null {
  if (d.choice !== 'custom') return Number(d.choice)
  const s = d.custom.trim().replace(',', '.')
  const n = Number(s)
  if (s === '' || !Number.isFinite(n)) return null
  const sec = Math.round(d.unit === 'sec' ? n : d.unit === 'hour' ? n * 3600 : n * 60)
  if (sec < UV_MIN_SEC || sec > UV_MAX_SEC) return null
  return sec / 60
}

const UV_MIN_SEC = 60
const UV_MAX_SEC = 365 * 24 * 3600 // overflow guard, same as the server

export function UndervoltTab() {
  const { catalog, bounds, undervolt, setUndervolt, refreshUndervolt, presets, settings } = useApp()
  const x = useTexts(catalog)
  const bx = useBenchTexts(x, presets)
  const confirm = useConfirm()
  const bench = useBench()
  // Undervolt state is already in the shared store, so the fields are filled at once when returning to the tab.
  const [draft, setDraft] = useState<Draft | null>(() => (undervolt ? draftOf(undervolt).draft : null))
  const [reducedFrom, setReducedFrom] = useState<Offsets | null>(() => (undervolt ? draftOf(undervolt).reducedFrom : null))
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [duration, setDurationState] = useState(loadDuration)
  const [durationErr, setDurationErr] = useState(false)
  const setDuration = (patch: Partial<Duration>) => {
    const next = { ...duration, ...patch }
    setDurationState(next)
    writeLocal(DURATION_KEY, JSON.stringify(next))
    setDurationErr(false)
  }
  const [busy, setBusy] = useState<null | 'test' | 'save' | 'apply' | 'reset' | 'stop'>(null)
  const [naming, setNaming] = useState(false)
  // Time of a send the CPU rejected: marks that "Sent to ryzenadj" entry as rejected.
  const [rejectedAt, setRejectedAt] = useState<string | null>(null)

  // Fields are filled once, when the state arrives; after that only the user changes them.
  useEffect(() => {
    if (undervolt && !draft) {
      const init = draftOf(undervolt)
      setDraft(init.draft)
      setReducedFrom(init.reducedFrom)
    }
  }, [undervolt, draft])

  const prevStatus = useRef<UndervoltStatus | null>(null)
  useEffect(() => {
    const st = undervolt?.status ?? null
    const prev = prevStatus.current
    prevStatus.current = st
    if (prev !== 'testing' || st === 'testing' || !undervolt) return
    if (st === 'verified') toast.success(x.t('uv.toast.verified'))
    else if (st === 'unverified') toast.warning(x.t('uv.toast.unverified', { reason: reasonText(x, undervolt.reason) }))
  }, [undervolt, x])

  // A test run is in progress: poll the benchmark right away instead of waiting for its slow poll.
  const serverTesting = undervolt?.status === 'testing'
  const { refresh } = bench
  useEffect(() => {
    if (serverTesting) refresh()
  }, [serverTesting, refresh])

  // Poll every second during a test, and right after the run ends so the result appears at once.
  const benchRunning = bench.view.running
  useEffect(() => {
    if (!serverTesting) return
    const id = setInterval(() => {
      if (!document.hidden) void refreshUndervolt()
    }, UV_TESTING_POLL_MS)
    return () => clearInterval(id)
  }, [serverTesting, refreshUndervolt])
  const wasBenchRunning = useRef(benchRunning)
  useEffect(() => {
    const ended = wasBenchRunning.current && !benchRunning
    wasBenchRunning.current = benchRunning
    if (ended) void refreshUndervolt()
  }, [benchRunning, refreshUndervolt])
  // The result came with the benchmark before /api/undervolt: stop showing "Testing…".
  const runFinished =
    serverTesting && !benchRunning && !!undervolt?.runId && bench.view.summary?.id === undervolt.runId
  const testing = serverTesting && !runFinished

  if (!catalog || !undervolt || !draft) {
    return <p className="py-16 text-center text-sm text-muted-foreground">{x.t('uv.loading')}</p>
  }

  const range = bounds?.groups.undervolt ?? FALLBACK
  const benchBusy = bench.view.running
  const verified = undervolt.status === 'verified'

  const setField = (k: keyof Draft, v: string) => {
    setDraft({ ...draft, [k]: v })
    setReducedFrom(null)
    if (errors[k] || errors.form) setErrors(({ [k]: _a, form: _b, ...rest }) => rest)
  }

  // Client-side field validation; null = errors are shown at the fields.
  const readDraft = (): Offsets | null => {
    const errs: Record<string, string> = {}
    const out: Offsets = { coAll: null, coGfx: null }
    for (const k of ['coAll', 'coGfx'] as const) {
      const p = parseOffset(draft[k])
      if (!p.ok) errs[k] = x.t('uv.err.int')
      else if (p.value !== null && (p.value < range.min || p.value > range.max))
        errs[k] = x.t('err.rangeUv', { min: x.offset(range.min), max: x.offset(range.max) })
      else out[k] = p.value
    }
    if (!Object.keys(errs).length && out.coAll === null && out.coGfx === null) errs.form = x.t('uv.err.empty')
    setErrors(errs)
    if (Object.keys(errs).length) {
      toast.warning(errs.form ?? x.t('toast.fixFields'))
      return null
    }
    return out
  }

  const showError = (e: unknown) => {
    const err = asApiError(e)
    if (err.code === 'validation') {
      const map: Record<string, string> = {}
      const rest: FieldError[] = []
      for (const fe of err.body.fields ?? []) {
        if (fe.field === 'coAll' || fe.field === 'coGfx') map[fe.field] = x.fieldErrText(fe)
        else rest.push(fe)
      }
      setErrors(map)
      if (rest.length) toast.error(x.errorText({ ...err, body: { ...err.body, fields: rest } } as typeof err))
      else toast.warning(x.t('toast.fixFields'))
      return
    }
    toast.error(x.errorText(err))
  }

  const showFailed = (out: UndervoltOutcome) => {
    const f = out.failed ?? {}
    const map: Record<string, string> = {}
    if (f['set-coall']) map.coAll = x.t('uv.failed', { text: f['set-coall'] })
    if (f['set-cogfx']) map.coGfx = x.t('uv.failed', { text: f['set-cogfx'] })
    if (f.unknown) map.form = x.t('uv.failed', { text: f.unknown })
    setErrors(map)
    const refused = Object.keys(map).length > 0
    if (refused) setRejectedAt(out.undervolt.lastSentAt)
    return refused
  }

  const onTest = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || testing || benchBusy) return
    const o = readDraft()
    if (!o) return
    const minutes = durationMinutes(duration)
    if (minutes === null) {
      setDurationErr(true)
      document.getElementById('uv-custom')?.focus()
      return
    }
    const ok = await confirm({
      title: x.t('uv.confirm.title', { values: x.uvValues(o) }),
      text: x.t('uv.confirm.text', { min: x.num(minutes, 1) }),
      ok: x.t('uv.confirm.ok'),
      danger: true,
    })
    if (!ok) return
    setBusy('test')
    try {
      const out = await testUndervolt({ coAll: o.coAll, coGfx: o.coGfx, durationSec: Math.round(minutes * 60) })
      setUndervolt(out.undervolt)
      if (showFailed(out)) toast.error(x.t('uv.toast.refused'))
      else toast.success(x.t('uv.toast.started'))
      refresh()
    } catch (err) {
      showError(err)
      void refreshUndervolt()
    } finally {
      setBusy(null)
    }
  }

  const onSave = async () => {
    setBusy('save')
    try {
      setUndervolt(await saveUndervolt())
      toast.success(x.t('uv.toast.saved'))
    } catch (err) {
      showError(err)
      void refreshUndervolt()
    } finally {
      setBusy(null)
    }
  }

  // Same danger dialog as Test, plus not-verified and crash lines when they apply.
  const onApply = async () => {
    if (busy || testing) return
    const o = readDraft()
    if (!o) return
    const notes: string[] = []
    if (sameOffsets(o, undervolt.savedCrash)) notes.push(x.t('uv.apply.crashed'))
    else if (sameOffsets(o, undervolt.lastCrash))
      notes.push(x.t('uv.apply.crashedLast', { time: x.fmtTime(undervolt.lastCrash?.at ?? null) ?? '—' }))
    if (!knownVerification(undervolt, o).verified) notes.push(x.t('uv.apply.notVerified'))
    const ok = await confirm({
      title: x.t('uv.apply.title', { values: x.uvValues(o) }),
      text: x.t('uv.apply.text'),
      note: notes.length ? notes.join(' ') : undefined,
      ok: x.t('uv.apply.ok'),
      danger: true,
    })
    if (!ok) return
    setBusy('apply')
    try {
      const out = await applyUndervolt(o, true)
      setUndervolt(out.undervolt)
      setReducedFrom(null)
      if (showFailed(out)) toast.error(x.t('uv.toast.refused'))
      else toast.success(x.t('uv.toast.applied'))
    } catch (err) {
      showError(err)
      void refreshUndervolt()
    } finally {
      setBusy(null)
    }
  }

  const onReset = async () => {
    const ok = await confirm({
      title: x.t('uv.resetConfirm.title'),
      text: x.t('uv.resetConfirm.text'),
      ok: x.t('uv.resetConfirm.ok'),
      danger: true,
    })
    if (!ok) return
    setBusy('reset')
    try {
      const out = await resetUndervolt()
      setUndervolt(out.undervolt)
      setDraft({ coAll: '', coGfx: '' })
      setReducedFrom(null)
      if (showFailed(out)) toast.error(x.t('uv.toast.refused'))
      else toast.success(x.t('uv.toast.reset'))
      refresh()
    } catch (err) {
      showError(err)
      void refreshUndervolt()
    } finally {
      setBusy(null)
    }
  }

  const onStop = async () => {
    setBusy('stop')
    try {
      await bench.stop()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(null)
      void refreshUndervolt()
    }
  }

  const onSaveAs = () => {
    if (readDraft()) setNaming(true)
  }
  const draftOffsets = (): Offsets => ({ coAll: parseOffset(draft.coAll).value, coGfx: parseOffset(draft.coGfx).value })

  const run = bench.view.run
  const showProgress = testing && bench.view.running && run && (!undervolt.runId || run.id === undervolt.runId)
  const locked = busy !== null || testing

  return (
    <div className="flex flex-col gap-6">
      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-semibold">{x.t('uv.title')}</CardTitle>
          <CardDescription className="max-w-prose text-pretty">{x.t('uv.intro')}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-6">
          <div role="note" className="flex gap-3 rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm">
            <TriangleAlertIcon className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
            <div className="flex flex-col gap-0.5">
              <p className="font-semibold">{x.t('uv.warn.title')}</p>
              <p className="text-pretty">{x.t('uv.warn.text')}</p>
            </div>
          </div>

          {/* Wide: buttons span the full width below so they fit on one row. */}
          <div className="flex flex-col gap-6 lg:grid lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)] lg:gap-x-10">
            <form id="uv-form" onSubmit={onTest} noValidate className="flex flex-col gap-5 lg:col-start-1 lg:row-start-1">
              <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2">
                <OffsetField
                  id="uv-coall"
                  x={x}
                  label={x.t('uv.coAll')}
                  help={x.t('uv.help.coAll')}
                  value={draft.coAll}
                  min={range.min}
                  max={range.max}
                  invalid={!!errors.coAll}
                  message={errors.coAll}
                  disabled={locked}
                  onChange={(v) => setField('coAll', v)}
                />
                <OffsetField
                  id="uv-cogfx"
                  x={x}
                  label={x.t('uv.coGfx')}
                  help={x.t('uv.help.coGfx')}
                  value={draft.coGfx}
                  min={range.min}
                  max={range.max}
                  invalid={!!errors.coGfx}
                  message={errors.coGfx}
                  disabled={locked}
                  onChange={(v) => setField('coGfx', v)}
                />
              </div>
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="flex min-h-5 items-center gap-1.5">
                  <span id="uv-duration-label" className="text-sm font-medium">
                    {x.t('uv.duration')}
                  </span>
                  <InfoTip name={x.t('uv.duration')}>
                    <HelpBody title={x.t('uv.duration')} text={x.t('uv.help.duration')} meta={[x.t('uv.durationRange')]} />
                  </InfoTip>
                </div>
                <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
                  <DurationToggle
                    id="uv-duration"
                    aria-labelledby="uv-duration-label"
                    value={duration.choice}
                    options={[
                      ...PRESET_CHOICES.map((m) => ({ value: m, label: x.t('uv.min', { n: m }) })),
                      { value: 'custom', label: x.t('uv.durationCustom') },
                    ]}
                    onChange={(v) => setDuration({ choice: v })}
                    disabled={locked}
                    className="sm:w-auto sm:min-w-80"
                  />
                  {duration.choice === 'custom' ? (
                    <div className="sm:w-44">
                      <CustomDuration
                        x={x}
                        id="uv-custom"
                        ariaLabel={x.t('uv.customDuration')}
                        value={duration.custom}
                        unit={duration.unit}
                        invalid={durationErr}
                        disabled={locked}
                        onValue={(v) => setDuration({ custom: v })}
                        onUnit={(u) => setDuration({ unit: u })}
                      />
                    </div>
                  ) : null}
                </div>
                {duration.choice === 'custom' ? (
                  <p role={durationErr ? 'alert' : undefined} className={cn('text-xs', durationErr ? 'text-destructive' : 'text-muted-foreground')}>
                    {x.t('uv.durationRange')}
                  </p>
                ) : null}
              </div>
              {reducedFrom ? (
                <p role="note" className="-mt-2 text-xs text-warn-foreground">
                  {x.t('uv.reducedAfterCrash', { step: UV_CRASH_STEP, values: x.uvValues(reducedFrom) })}
                </p>
              ) : null}
              {errors.form ? (
                <p role="alert" className="-mt-2 text-xs text-destructive">
                  {errors.form}
                </p>
              ) : null}
            </form>

            <div className="flex flex-col gap-2 lg:col-span-2 lg:row-start-2">
              <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
                  <Button type="submit" form="uv-form" size="lg" disabled={locked || benchBusy} className="w-full sm:w-auto">
                    <FlaskConicalIcon aria-hidden="true" />
                    {testing || busy === 'test' ? x.t('uv.testing') : x.t('uv.test')}
                  </Button>
                  {verified ? (
                    <Button type="button" size="lg" variant="default" className="w-full bg-ok text-white hover:bg-ok/85 sm:w-auto" onClick={onSave} disabled={busy !== null}>
                      <CheckIcon aria-hidden="true" />
                      {x.t('uv.save')}
                    </Button>
                  ) : null}
                  <Button type="button" size="lg" variant="outline" onClick={onApply} disabled={locked} className="w-full sm:w-auto">
                    <SaveIcon aria-hidden="true" />
                    {busy === 'apply' ? x.t('uv.applying') : x.t('uv.apply')}
                  </Button>
                </div>
                <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
                  <Button type="button" size="lg" variant="outline" onClick={onSaveAs} disabled={busy !== null} className="w-full sm:w-auto">
                    <BookmarkPlusIcon aria-hidden="true" />
                    {x.t('uv.saveAs')}
                  </Button>
                  <Button
                    type="button"
                    size="lg"
                    variant="ghost"
                    onClick={onReset}
                    disabled={busy !== null}
                    className="w-full text-muted-foreground hover:text-destructive sm:w-auto"
                  >
                    <RotateCcwIcon aria-hidden="true" />
                    {x.t('uv.reset')}
                  </Button>
                </div>
            </div>
            {benchBusy && !testing ? <p className="text-xs text-muted-foreground">{x.t('bench.err.bench_running')}</p> : null}
            </div>

            <div className="lg:col-start-2 lg:row-start-1">
              <StatePanel x={x} u={undervolt} rejectedAt={rejectedAt} reconcileSec={settings?.reconcileEnabled ? settings.reconcileSec : null} />
            </div>
          </div>

          {showProgress && run ? (
            <div className="flex flex-col gap-3 rounded-lg border p-4">
              <p className="text-sm font-semibold">{x.t('uv.progress', { values: x.uvValues(run.undervolt) })}</p>
              <BenchProgress x={x} bx={bx} run={run} elapsedSec={bench.view.elapsedSec} samples={bench.view.samples} />
              <div className="flex flex-wrap items-center gap-2">
                <Button type="button" variant="outline" onClick={onStop} disabled={busy === 'stop'}>
                  <SquareIcon aria-hidden="true" />
                  {x.t('uv.progress.stop')}
                </Button>
                <Button asChild variant="link" className="px-0">
                  <a href="#bench">{x.t('uv.progress.open')}</a>
                </Button>
              </div>
            </div>
          ) : null}

          <ResultNote x={x} u={undervolt} />
        </CardContent>
      </Card>

      <UndervoltPresets x={x} onLoad={(o) => {
        setDraft({ coAll: fmtDraft(o.coAll), coGfx: fmtDraft(o.coGfx) })
        setReducedFrom(null)
        setErrors({})
      }} busy={locked} />

      <NameDialog
        open={naming}
        title={x.t('uv.presets.saveTitle')}
        text={x.t('uv.presets.saveText', { values: x.uvValues(draftOffsets()) })}
        nameMax={catalog.nameMax}
        onClose={() => setNaming(false)}
        onSubmit={async (name) => {
          try {
            const p = await createUvPreset(name, draftOffsets())
            toast.success(x.t('uv.presets.created', { name: p.name }))
            void refreshUndervolt()
            return null
          } catch (err) {
            const e2 = asApiError(err)
            return x.errorText(e2)
          }
        }}
      />
    </div>
  )
}

// The CPU rejected the offset during Test (rejected by SMU): nothing was applied.
const isRefused = (u: UndervoltState) => u.status === 'unverified' && u.reason === 'refused'

function reasonText(x: Texts, r: UndervoltReason | undefined) {
  return r ? x.t(`uv.reason.${r}`) : '—'
}

function StatusBadge({ x, u }: { x: Texts; u: UndervoltState }) {
  return (
    <Badge
      variant="outline"
      className={cn(
        u.status === 'testing' && 'border-heat/60 bg-heat/10 text-heat',
        u.status === 'verified' && 'border-ok/50 bg-ok/10 text-ok-foreground',
        u.status === 'unverified' && 'border-warn/60 bg-warn/10 text-warn-foreground',
        u.status === 'none' && 'text-muted-foreground',
      )}
    >
      {x.t(`uv.status.${u.status}`)}
      {u.status === 'unverified' && u.reason ? ` · ${reasonText(x, u.reason)}` : ''}
    </Badge>
  )
}

// The offset can't be read back, hence "sent", not "current". Before this service run sends
// anything, lastSent is from the previous boot and isn't shown as active.
function StatePanel({
  x,
  u,
  reconcileSec,
  rejectedAt,
}: {
  x: Texts
  u: UndervoltState
  reconcileSec: number | null
  rejectedAt: string | null
}) {
  const last = u.lastSent && u.lastSentAt ? { values: x.uvValues(u.lastSent), time: x.fmtTime(u.lastSentAt) ?? '—' } : null
  // Rejected by the CPU (test or Apply refusal): the value isn't in effect.
  const rejected = !!last && (isRefused(u) || (rejectedAt !== null && rejectedAt === u.lastSentAt))
  return (
    <dl className="flex flex-col gap-4 rounded-lg bg-muted/50 px-4 py-3.5 text-sm">
      <Row label={x.t('uv.sent')} help={x.t('uv.help.sent')}>
        {u.sentSinceStart && last ? (
          <>
            <span className={cn('tabular-nums', rejected && 'text-muted-foreground line-through decoration-destructive/60')}>
              {x.t('uv.sentAt', last)}
            </span>
            {rejected ? (
              <Badge variant="outline" className="ml-2 border-destructive/50 bg-destructive/10 align-middle text-destructive">
                {x.t('uv.sentRejected')}
              </Badge>
            ) : null}
          </>
        ) : (
          <>
            <span>{last ? x.t('uv.sentNotThisBoot') : x.t('uv.sentNever')}</span>
            {last ? <span className="block text-xs font-normal text-muted-foreground tabular-nums">{x.t('uv.sentBefore', last)}</span> : null}
          </>
        )}
      </Row>
      <Row label={x.t('uv.saved')} help={x.t('uv.help.saved')}>
        <span className="tabular-nums">{u.saved ? x.uvValues(u.saved) : x.t('uv.savedNone')}</span>
        {u.saved ? (
          <span className={cn('font-normal', u.saved.verified ? 'text-ok-foreground' : 'text-warn-foreground')}>
            {' · '}
            {u.saved.verified
              ? u.saved.verifiedAt
                ? x.t('uv.savedVerified', { date: (x.fmtTime(u.saved.verifiedAt) ?? '').split(',')[0] })
                : x.t('uv.savedVerifiedNoDate')
              : x.t('uv.savedUnverified')}
          </span>
        ) : null}
        {u.saved && u.savedCrash ? (
          <span className="block text-xs font-normal text-destructive">{x.t('uv.savedSuspended')}</span>
        ) : u.saved && reconcileSec ? (
          <span className="block text-xs font-normal text-muted-foreground">{x.t('uv.savedEvery', { sec: reconcileSec })}</span>
        ) : null}
      </Row>
      <Row label={x.t('uv.status')} help={x.t('uv.help.duration')}>
        <StatusBadge x={x} u={u} />
      </Row>
    </dl>
  )
}

function Row({ label, help, children }: { label: string; help: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <dt className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {label}
        <InfoTip name={label}>
          <HelpBody title={label} text={help} />
        </InfoTip>
      </dt>
      <dd className="font-medium">{children}</dd>
    </div>
  )
}

function ResultNote({ x, u }: { x: Texts; u: UndervoltState }) {
  if (u.status === 'verified' && u.trial) {
    return (
      <p role="status" className="rounded-lg border border-ok/50 bg-ok/10 px-4 py-3 text-sm text-pretty">
        {x.t(sameOffsets(u.trial, u.saved) ? 'uv.result.verifiedSaved' : 'uv.result.verified', { values: x.uvValues(u.trial) })}
      </p>
    )
  }
  if (isRefused(u)) {
    return (
      <p role="status" className="rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm text-pretty">
        {x.t('uv.result.refused')}
      </p>
    )
  }
  if (u.status === 'unverified') {
    return (
      <p role="status" className="rounded-lg border border-warn/50 bg-warn/10 px-4 py-3 text-sm text-pretty">
        {x.t('uv.result.unverified', { reason: reasonText(x, u.reason) })}
      </p>
    )
  }
  return null
}
