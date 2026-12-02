import type { ReactNode } from 'react'
import { Badge } from '@/components/ui/badge'
import { changeKinds, changesOf, sampleFans, type BenchRun, type BenchSample } from '@/lib/bench'
import { useApp } from '@/app/store'
import { cn } from '@/lib/utils'
import type { Texts } from '@/app/texts'
import type { BenchTexts } from './bench-texts'
import { HelpBody, InfoTip } from '../info-tip'

export function BenchProgress({
  x,
  bx,
  run,
  elapsedSec,
  samples,
}: {
  x: Texts
  bx: BenchTexts
  run: BenchRun
  elapsedSec: number
  samples: BenchSample[]
}) {
  const elapsed = Math.min(elapsedSec, run.durationSec)
  const left = Math.max(0, run.durationSec - elapsedSec)
  const pct = run.durationSec > 0 ? Math.min(100, (elapsed / run.durationSec) * 100) : 0
  const last = samples.length ? samples[samples.length - 1] : null
  // The summary computes power from PPT FAST (fallback SLOW, then STAPM); show the same.
  const power = last ? (last.fastW ?? last.slowW ?? last.stapmW) : null
  const fans = useApp().fans
  const lastFans = last ? sampleFans(last) : []
  const fanName = (id: string) => (id ? x.fanName(fans?.fans.find((f) => f.id === id), id) : x.t('bench.now.fan'))
  const changes = changesOf(run)
  const first = changes[0]
  const cur = changes[changes.length - 1]
  const changed = changes.length > 1
  const startKinds = changed ? changeKinds(first, cur) : []
  const startWas = startKinds.includes('mode')
    ? bx.modeName(first.mode)
    : !startKinds.includes('limits') && startKinds.includes('freq')
      ? x.freqText(first.freq)
      : bx.limitsText(first.limits)

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-2">
        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-2">
            <span className="relative flex size-2.5" aria-hidden="true">
              <span className="absolute inline-flex size-full animate-ping rounded-full bg-heat opacity-60 motion-reduce:animate-none" />
              <span className="relative inline-flex size-2.5 rounded-full bg-heat" />
            </span>
            <span className="text-sm font-semibold">{x.t('bench.running')}</span>
            {run.fake ? (
              <Badge variant="outline" className="border-warn/50 text-warn-foreground">
                {x.t('demo')}
              </Badge>
            ) : null}
          </div>
          <p className="text-xs text-muted-foreground">
            {bx.loadName(run.load)} · {bx.threadsName(run.threads, run.workers)} ·{' '}
            {changed ? (
              <>
                <span className="font-medium text-foreground">{x.t('bench.since', { t: bx.clock(cur.t) })}</span> —{' '}
              </>
            ) : null}
            <span className={cn(changed && 'font-medium text-foreground')}>{bx.modeName(cur.mode)}</span> ·{' '}
            <span className={cn('whitespace-nowrap', changed && 'font-medium text-foreground')}>{bx.limitsText(cur.limits)}</span>
            {cur.freq ? (
              <>
                {' · '}
                <span className={cn(changed && 'font-medium text-foreground')}>{x.freqText(cur.freq)}</span>
              </>
            ) : null}
            {changed ? <span> ({x.t('bench.startWas', { v: startWas })})</span> : null}
          </p>
        </div>
        <div className="flex items-baseline gap-3 tabular-nums" aria-live="off">
          <span className="text-3xl leading-none font-semibold tracking-tight">{bx.clock(elapsed)}</span>
          <span className="text-sm text-muted-foreground">/ {bx.clock(run.durationSec)}</span>
        </div>
      </div>
      <div>
        <div
          className="h-2 overflow-hidden rounded-full bg-muted"
          role="progressbar"
          aria-label={x.t('bench.progress')}
          aria-valuemin={0}
          aria-valuemax={run.durationSec}
          aria-valuenow={Math.round(elapsed)}
          aria-valuetext={`${x.t('bench.elapsed', { v: bx.clock(elapsed) })}, ${x.t('bench.left', { v: bx.clock(left) })}`}
        >
          <div
            className="h-full rounded-full bg-heat transition-[width] duration-1000 ease-linear motion-reduce:transition-none"
            style={{ width: `${pct.toFixed(2)}%` }}
          />
        </div>
        <div className="mt-1.5 flex justify-between text-xs text-muted-foreground tabular-nums">
          <span>{x.t('bench.elapsed', { v: bx.clock(elapsed) })}</span>
          <span>{x.t('bench.left', { v: bx.clock(left) })}</span>
        </div>
      </div>
      <dl className={cn('grid grid-cols-2 gap-3', lastFans.length ? 'sm:grid-cols-3 lg:grid-cols-[repeat(auto-fit,minmax(9rem,1fr))]' : 'sm:grid-cols-4')}>
        <Tile label={x.t('bench.now.power')} help={x.t('bench.help.nowPower')} value={power === null ? '—' : x.withUnit(power, 'power', 1)} />
        <Tile label={x.t('bench.now.temp')} help={x.t('bench.help.nowTemp')} value={last?.tctlC == null ? '—' : x.withUnit(last.tctlC, 'temp', 1)} />
        <Tile label={x.t('bench.now.freq')} help={x.t('bench.help.avgFreq')} value={last?.freqMHz == null ? '—' : x.withUnit(last.freqMHz, 'freq', 0)} />
        {lastFans.map((f) => (
          <Tile
            key={f.id}
            label={fanName(f.id)}
            help={x.t('bench.help.nowFan')}
            value={
              <span className="whitespace-nowrap">
                {x.withUnit(f.rpm, 'rpm', 0)}
                {f.pct != null ? <span className="text-sm font-normal text-muted-foreground"> · {x.withUnit(f.pct, 'pct', 0)}</span> : null}
              </span>
            }
          />
        ))}
        <Tile
          label={x.t('bench.now.rate')}
          help={x.t('bench.help.rate')}
          value={
            last?.rate == null ? (
              '—'
            ) : (
              <span className="whitespace-nowrap">
                {bx.scoreNum(last.rate)}{'\u00a0'}
                <span className="text-sm font-normal text-muted-foreground">{bx.scoreUnit('ops/s')}</span>
              </span>
            )
          }
        />
      </dl>
    </div>
  )
}

function Tile({ label, help, value }: { label: string; help: string; value: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg bg-muted/50 px-3 py-2.5">
      <dt className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {label}
        <InfoTip name={label}>
          <HelpBody title={label} text={help} />
        </InfoTip>
      </dt>
      <dd className="text-lg leading-tight font-semibold break-words tabular-nums">{value}</dd>
    </div>
  )
}
