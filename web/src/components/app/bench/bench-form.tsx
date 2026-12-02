import { useEffect, useRef, useState, type ReactNode } from 'react'
import { PlayIcon, SquareIcon, ThermometerIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { BENCH_MAX_SEC, BENCH_MIN_SEC, type BenchLoad, type BenchRequest, type BenchThreads } from '@/lib/bench'
import { readLocal, writeLocal } from '@/lib/storage'
import { cn } from '@/lib/utils'
import type { Texts } from '@/app/texts'
import { HelpBody, InfoTip } from '../info-tip'
import { DurationToggle } from '../duration-toggle'
import { CustomDuration, type DurationUnit } from '../custom-duration'

const FORM_KEY = 'ryzen-admin.bench'
const PRESET_DURATIONS = ['60', '300', '900'] as const
type DurationChoice = (typeof PRESET_DURATIONS)[number] | 'custom'
type CustomUnit = DurationUnit

interface Form {
  load: BenchLoad
  threads: BenchThreads
  duration: DurationChoice
  custom: string
  unit: CustomUnit
}

// Disabled briefly after a run ends so a late click on Stop doesn't start a new run.
const START_COOLDOWN_MS = 1500

const DEFAULT_FORM: Form = { load: 'builtin', threads: 'all', duration: '60', custom: '20', unit: 'sec' }

function loadForm(): Form {
  try {
    const raw = readLocal(FORM_KEY)
    if (!raw) return DEFAULT_FORM
    const v = JSON.parse(raw) as Partial<Form>
    return {
      load: v.load === 'stress-ng' ? 'stress-ng' : 'builtin',
      threads: v.threads === 'one' ? 'one' : 'all',
      duration: v.duration && [...PRESET_DURATIONS, 'custom'].includes(v.duration) ? v.duration : '60',
      custom: typeof v.custom === 'string' ? v.custom : DEFAULT_FORM.custom,
      unit: v.unit === 'min' || v.unit === 'hour' ? v.unit : 'sec',
    }
  } catch {
    return DEFAULT_FORM
  }
}

// null = not a number, under 10 s, or over the safety bound.
function customSeconds(f: Form): number | null {
  const n = Number(f.custom.trim().replace(',', '.'))
  if (f.custom.trim() === '' || !Number.isFinite(n)) return null
  const sec = f.unit === 'hour' ? Math.round(n * 3600) : f.unit === 'min' ? Math.round(n * 60) : n
  if (!Number.isInteger(sec) || sec < BENCH_MIN_SEC || sec > BENCH_MAX_SEC) return null
  return sec
}

export function BenchForm({
  x,
  running,
  stressNgAvailable,
  stopTempC,
  fake,
  onStart,
  onStop,
}: {
  x: Texts
  running: boolean
  stressNgAvailable: boolean
  stopTempC: number | null
  fake: boolean
  onStart: (req: BenchRequest) => Promise<boolean>
  onStop: () => Promise<void>
}) {
  const [form, setFormState] = useState<Form>(loadForm)
  const [pending, setPending] = useState<'start' | 'stop' | null>(null)
  const [customErr, setCustomErr] = useState(false)
  const [cooldown, setCooldown] = useState(false)
  const wasRunning = useRef(running)
  useEffect(() => {
    const ended = wasRunning.current && !running
    wasRunning.current = running
    if (!ended) return
    setCooldown(true)
    const id = setTimeout(() => setCooldown(false), START_COOLDOWN_MS)
    return () => clearTimeout(id)
  }, [running])

  const setForm = (patch: Partial<Form>) => {
    const next = { ...form, ...patch }
    setFormState(next)
    writeLocal(FORM_KEY, JSON.stringify(next))
    if (customErr && ('custom' in patch || 'unit' in patch || 'duration' in patch)) setCustomErr(false)
  }

  // stress-ng disappeared from the host: fall back to the built-in load.
  const load: BenchLoad = form.load === 'stress-ng' && !stressNgAvailable ? 'builtin' : form.load
  const locked = running || pending !== null

  const start = async (e: React.FormEvent) => {
    e.preventDefault()
    if (locked || cooldown) return
    let durationSec: number
    if (form.duration === 'custom') {
      const sec = customSeconds(form)
      if (sec === null) {
        setCustomErr(true)
        document.getElementById('bench-custom')?.focus()
        return
      }
      durationSec = sec
    } else durationSec = Number(form.duration)
    setPending('start')
    try {
      await onStart({ load, threads: form.threads, durationSec })
    } finally {
      setPending(null)
    }
  }

  const stop = async () => {
    setPending('stop')
    try {
      await onStop()
    } finally {
      setPending(null)
    }
  }

  const durLabel = (d: DurationChoice) => x.t(`bench.duration.${d}`)

  return (
    <form onSubmit={start} noValidate className="flex flex-col gap-5">
      <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
        <Field
          id="bench-load"
          label={x.t('bench.load')}
          help={<HelpBody title={x.t('bench.load')} text={x.t('help.bench.load')} />}
        >
          <Select value={load} onValueChange={(v) => setForm({ load: v as BenchLoad })} disabled={locked}>
            <SelectTrigger id="bench-load" className="h-9 w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper">
              <SelectItem value="builtin">{x.t('bench.load.builtin')}</SelectItem>
              <SelectItem value="stress-ng" disabled={!stressNgAvailable}>
                stress-ng
                {!stressNgAvailable ? <span className="text-xs text-muted-foreground">— {x.t('bench.notInstalled')}</span> : null}
              </SelectItem>
            </SelectContent>
          </Select>
          {!stressNgAvailable ? (
            <p className="text-xs leading-snug text-muted-foreground">
              {x.t('bench.stressMissing')} <code className="rounded bg-muted px-1 py-0.5 font-mono text-[0.7rem] text-foreground">apt install stress-ng</code>
            </p>
          ) : null}
        </Field>

        <Field
          id="bench-threads"
          label={x.t('bench.threads')}
          help={<HelpBody title={x.t('bench.threads')} text={x.t('help.bench.threads')} />}
        >
          <Select value={form.threads} onValueChange={(v) => setForm({ threads: v as BenchThreads })} disabled={locked}>
            <SelectTrigger id="bench-threads" className="h-9 w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper">
              <SelectItem value="all">{x.t('bench.threads.all')}</SelectItem>
              <SelectItem value="one">{x.t('bench.threads.one')}</SelectItem>
            </SelectContent>
          </Select>
        </Field>

        <Field
          id="bench-duration"
          label={x.t('bench.duration')}
          help={
            <HelpBody
              title={x.t('bench.duration')}
              text={x.t('help.bench.duration')}
              meta={[x.t('bench.durationRange')]}
            />
          }
          className="sm:col-span-2 lg:col-span-1"
        >
          <DurationToggle
            id="bench-duration"
            aria-labelledby="bench-duration-label"
            value={form.duration}
            options={[...PRESET_DURATIONS, 'custom' as const].map((d) => ({ value: d, label: durLabel(d) }))}
            onChange={(v) => setForm({ duration: v as DurationChoice })}
            disabled={locked}
          />
          {form.duration === 'custom' ? (
            <CustomDuration
              x={x}
              id="bench-custom"
              ariaLabel={x.t('bench.custom')}
              value={form.custom}
              unit={form.unit}
              invalid={customErr}
              disabled={locked}
              onValue={(v) => setForm({ custom: v })}
              onUnit={(u) => setForm({ unit: u })}
            />
          ) : null}
          {form.duration === 'custom' ? (
            <p role={customErr ? 'alert' : undefined} className={cn('text-xs', customErr ? 'text-destructive' : 'text-muted-foreground')}>
              {x.t('bench.durationRange')}
            </p>
          ) : null}
        </Field>
      </div>

      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        {running ? (
          <Button type="button" size="lg" variant="destructive-solid" className="min-w-32" onClick={stop} disabled={pending !== null}>
            <SquareIcon aria-hidden="true" className="fill-current" />
            {pending === 'stop' ? x.t('bench.stopping') : x.t('bench.stop')}
          </Button>
        ) : (
          <Button type="submit" size="lg" className="min-w-32" disabled={locked || cooldown}>
            <PlayIcon aria-hidden="true" className="fill-current" />
            {pending === 'start' ? x.t('bench.starting') : x.t('bench.start')}
          </Button>
        )}
        {stopTempC !== null ? (
          <span className="flex items-center gap-1.5 text-sm text-muted-foreground">
            <ThermometerIcon aria-hidden="true" className="size-4" />
            {x.t('bench.stopTemp', { temp: x.withUnit(stopTempC, 'temp', 0) })}
            <InfoTip name={x.t('settings.benchStop')}>
              <HelpBody title={x.t('settings.benchStop')} text={x.t('help.bench.stopTemp')} />
            </InfoTip>
          </span>
        ) : null}
      </div>
      {fake ? <p className="-mt-2 text-xs text-muted-foreground">{x.t('bench.demo')}</p> : null}
    </form>
  )
}

function Field({
  id,
  label,
  help,
  children,
  className,
}: {
  id: string
  label: string
  help: ReactNode
  children: ReactNode
  className?: string
}) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-1.5', className)}>
      <div className="flex min-h-5 items-center gap-1.5">
        <label id={`${id}-label`} htmlFor={id} className="text-sm font-medium">
          {label}
        </label>
        <InfoTip name={label}>{help}</InfoTip>
      </div>
      {children}
    </div>
  )
}
