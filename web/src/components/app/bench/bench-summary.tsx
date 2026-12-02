import type { ReactNode } from 'react'
import { Badge } from '@/components/ui/badge'
import { changesOf, summaryFans, type BenchSegment, type BenchSummary, type StopReason } from '@/lib/bench'
import { useApp } from '@/app/store'
import { cn } from '@/lib/utils'
import type { Texts } from '@/app/texts'
import type { BenchTexts } from './bench-texts'
import { HelpBody, InfoTip } from '../info-tip'

export function ReasonBadge({ bx, reason }: { bx: BenchTexts; reason: StopReason }) {
  return (
    <Badge
      variant="outline"
      className={cn(
        reason === 'completed' && 'border-ok/50 text-ok-foreground',
        reason === 'stopped' && 'text-muted-foreground',
        reason === 'overheat' && 'border-warn/60 bg-warn/10 text-warn-foreground',
        reason === 'error' && 'border-destructive/50 bg-destructive/10 text-destructive',
      )}
    >
      {bx.reasonName(reason)}
    </Badge>
  )
}

export function BenchSummaryView({ x, bx, s }: { x: Texts; bx: BenchTexts; s: BenchSummary }) {
  const fans = useApp().fans
  const runFans = summaryFans(s)
  const fanName = (id: string) => (id ? x.fanName(fans?.fans.find((f) => f.id === id), id) : x.t('bench.now.fan'))
  const changed = bx.changedText(changesOf(s))
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm">
        <ReasonBadge bx={bx} reason={s.stopReason} />
        <span className="text-muted-foreground tabular-nums">{x.t('bench.summary.at', { time: x.fmtTime(s.startedAt) ?? '—' })}</span>
      </div>
      {s.error ? (
        <pre className="max-h-32 overflow-auto rounded-md border border-destructive/40 bg-destructive/8 px-2.5 py-1.5 font-mono text-xs whitespace-pre-wrap">
          {bx.runErrorText(s.error)}
        </pre>
      ) : null}
      <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        <Stat label={x.t('bench.sum.score')} help={x.t('bench.help.score')}>
          <span className="whitespace-nowrap">
            {bx.scoreNum(s.score)}{'\u00a0'}
            <span className="text-sm font-normal text-muted-foreground">{bx.scoreUnit(s.scoreUnit)}</span>
          </span>
        </Stat>
        <Stat label={x.t('bench.sum.avgPower')} help={x.t('bench.help.avgPower')}>
          {x.withUnit(s.avgPowerW, 'power', 1)}
        </Stat>
        <Stat label={x.t('bench.sum.peakPower')} help={x.t('bench.help.peakPower')}>
          {x.withUnit(s.peakPowerW, 'power', 1)}
        </Stat>
        <Stat label={x.t('bench.sum.maxTemp')} help={x.t('bench.help.maxTemp')}>
          {x.withUnit(s.maxTctlC, 'temp', 1)}
        </Stat>
        <Stat label={x.t('bench.sum.avgFreq')} help={x.t('bench.help.avgFreq')}>
          {s.avgFreqMHz === null ? '—' : x.withUnit(s.avgFreqMHz, 'freq', 0)}
        </Stat>
        <Stat label={x.t('bench.sum.duration')} help={x.t('bench.help.sumDuration')}>
          {bx.clock(s.durationSec)}
        </Stat>
      </dl>
      {changed ? (
        <div className="flex flex-col gap-3 rounded-lg border border-warn/50 bg-warn/8 px-3 py-2.5 text-sm">
          <p>
            <span className="font-medium">{changed}</span>
            <span className="text-muted-foreground"> — {x.t('bench.changed.mixed')}</span>
          </p>
          {s.segments?.length ? <Segments x={x} bx={bx} items={s.segments} /> : null}
        </div>
      ) : null}
      <dl className={cn('grid grid-cols-1 gap-x-8 gap-y-2 text-sm sm:grid-cols-2', runFans.length ? 'lg:grid-cols-[repeat(auto-fit,minmax(11rem,1fr))]' : 'lg:grid-cols-4')}>
        <Meta label={x.t('bench.sum.mode')} help={x.t('bench.help.mode')}>
          {bx.modeName(s.mode)}
        </Meta>
        <Meta label={x.t('bench.sum.limits')} help={x.t('bench.help.limits')}>
          {bx.limitsText(s.limits)}
        </Meta>
        <Meta label={x.t('bench.sum.load')} help={x.t('help.bench.load')}>
          {bx.loadName(s.load)} · {bx.threadsName(s.threads, s.workers)}
        </Meta>
        <Meta label={x.t('bench.sum.undervolt')} help={x.t('bench.help.undervolt')}>
          {s.undervolt ? x.uvValues(s.undervolt) : '—'}
        </Meta>
        {s.freq ? (
          <Meta label={x.t('bench.sum.freq')} help={x.t('bench.help.freq')}>
            {x.freqText(s.freq)}
          </Meta>
        ) : null}
        {runFans.map((f) => (
          <Meta key={f.id} label={x.t('bench.sum.fan', { fan: fanName(f.id) })} help={x.t('bench.help.fan')}>
            <span className="whitespace-nowrap">
              {x.num(f.avgRpm, 0)} / {x.withUnit(f.maxRpm, 'rpm', 0)}
            </span>
          </Meta>
        ))}
      </dl>
    </div>
  )
}

// stress-ng has no per-segment score.
function Segments({ x, bx, items }: { x: Texts; bx: BenchTexts; items: BenchSegment[] }) {
  const span = (g: BenchSegment) => `${bx.clock(g.from)}–${bx.clock(g.to)}`
  const score = (g: BenchSegment) => (g.score === null ? '—' : `${bx.scoreNum(g.score)}\u00a0${bx.scoreUnit('ops/s')}`)
  const cols = [
    { label: x.t('bench.seg.power'), v: (g: BenchSegment) => x.withUnit(g.avgPowerW, 'power', 1) },
    { label: x.t('bench.seg.temp'), v: (g: BenchSegment) => x.withUnit(g.avgTctlC, 'temp', 1) },
    { label: x.t('bench.seg.freq'), v: (g: BenchSegment) => x.withUnit(g.avgFreqMHz, 'freq', 0) },
    { label: x.t('bench.sum.score'), v: score },
  ]
  return (
    <section aria-label={x.t('bench.seg.title')} className="flex flex-col gap-2">
      <h3 className="text-xs font-medium text-muted-foreground">{x.t('bench.seg.title')}</h3>
      <table className="hidden w-full text-left tabular-nums md:table">
        <thead className="text-xs text-muted-foreground">
          <tr>
            <th className="py-1 pr-3 font-normal">{x.t('bench.seg.span')}</th>
            <th className="py-1 pr-3 font-normal">{x.t('bench.sum.mode')}</th>
            {cols.map((c) => (
              <th key={c.label} className="py-1 pr-3 text-right font-normal last:pr-0">
                {c.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {items.map((g) => (
            <tr key={g.from} className="border-t border-warn/30">
              <td className="py-1.5 pr-3 whitespace-nowrap">{span(g)}</td>
              <td className="py-1.5 pr-3">
                <span className="font-medium">{bx.modeName(g.mode)}</span>
                <span className="block text-xs text-muted-foreground">{bx.limitsText(g.limits)}</span>
              </td>
              {cols.map((c) => (
                <td key={c.label} className="py-1.5 pr-3 text-right whitespace-nowrap last:pr-0">
                  {c.v(g)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      <ul className="flex flex-col gap-2 md:hidden">
        {items.map((g) => (
          <li key={g.from} className="flex flex-col gap-1.5 border-t border-warn/30 pt-2 first:border-t-0 first:pt-0">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span className="font-medium">{bx.modeName(g.mode)}</span>
              <span className="text-xs text-muted-foreground tabular-nums">{span(g)}</span>
            </div>
            <span className="text-xs text-muted-foreground tabular-nums">{bx.limitsText(g.limits)}</span>
            <dl className="grid grid-cols-2 gap-x-4 gap-y-1 tabular-nums">
              {cols.map((c) => (
                <div key={c.label} className="flex min-w-0 flex-col">
                  <dt className="text-xs text-muted-foreground">{c.label}</dt>
                  <dd className="font-medium">{c.v(g)}</dd>
                </div>
              ))}
            </dl>
          </li>
        ))}
      </ul>
    </section>
  )
}

function Stat({ label, help, children }: { label: string; help: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg bg-muted/50 px-3 py-2.5">
      <dt className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <span className="truncate">{label}</span>
        <InfoTip name={label}>
          <HelpBody title={label} text={help} />
        </InfoTip>
      </dt>
      <dd className="text-lg leading-tight font-semibold tabular-nums">{children}</dd>
    </div>
  )
}

function Meta({ label, help, children }: { label: string; help: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {label}
        <InfoTip name={label}>
          <HelpBody title={label} text={help} />
        </InfoTip>
      </dt>
      <dd className="font-medium tabular-nums">{children}</dd>
    </div>
  )
}
