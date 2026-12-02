import { useMemo, type ReactNode } from 'react'
import { CartesianGrid, Line, LineChart, ReferenceLine, XAxis, YAxis } from 'recharts'
import { ChartContainer, ChartLegend, ChartLegendContent, ChartTooltip, ChartTooltipContent, type ChartConfig } from '@/components/ui/chart'
import { sampleFans, type BenchChange, type BenchLimits, type BenchSample } from '@/lib/bench'
import { useApp } from '@/app/store'
import { cn } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import type { Texts } from '@/app/texts'
import { PARAM_NAMES } from '@/app/texts'
import type { BenchTexts } from './bench-texts'

// No more samples than this per chart: 2 hours at 1/s is 7200, and lines don't get more precise.
const MAX_POINTS = 720

const COLORS = {
  stapm: { light: 'oklch(0.52 0.17 285)', dark: 'oklch(0.74 0.14 285)' },
  fast: { light: 'oklch(0.6 0.19 40)', dark: 'oklch(0.75 0.16 48)' },
  slow: { light: 'oklch(0.55 0.14 230)', dark: 'oklch(0.74 0.12 230)' },
  tctl: { light: 'oklch(0.56 0.21 22)', dark: 'oklch(0.72 0.18 22)' },
  freq: { light: 'oklch(0.55 0.11 175)', dark: 'oklch(0.76 0.12 175)' },
} as const

const FAN_COLORS = [
  { light: 'oklch(0.5 0.13 260)', dark: 'oklch(0.75 0.11 250)' },
  { light: 'oklch(0.55 0.16 330)', dark: 'oklch(0.76 0.13 330)' },
  { light: 'oklch(0.55 0.12 130)', dark: 'oklch(0.78 0.13 130)' },
] as const

// Power line width and opacity (see the comment at the chart).
const LINE_STYLE = {
  slow: { width: 7, opacity: 0.55 },
  fast: { width: 2.5, opacity: 1 },
  stapm: { width: 2, opacity: 1 },
} as const

// Limit dashes. When STAPM = Slow the lines overlap: both use the "6 6" dash, but Slow is
// offset by half a period so the colors alternate. Fast uses a different pattern.
const LIMIT_DASH = {
  stapm: { array: '8 8', offset: 0 },
  slow: { array: '8 8', offset: 8 },
  fast: { array: '2 4', offset: 0 },
} as const

interface Row {
  t: number
  stapm: number | null
  fast: number | null
  slow: number | null
  tctl: number | null
  freq: number | null
  [fan: `fan${number}`]: number | null // RPM of the fan at this index in fanIds
}

const r1 = (v: number | null) => (v === null ? null : Math.round(v * 10) / 10)

function toRows(samples: BenchSample[], fanIds: string[]): Row[] {
  const step = Math.ceil(samples.length / MAX_POINTS) || 1
  const out: Row[] = []
  for (let i = 0; i < samples.length; i += step) {
    // Downsampling window: mean for power/frequency, max for temperature, so peaks aren't lost.
    const win = samples.slice(i, i + step)
    const avg = (pick: (s: BenchSample) => number | null) => {
      const v = win.map(pick).filter((n): n is number => n !== null)
      return v.length ? v.reduce((a, b) => a + b, 0) / v.length : null
    }
    const max = (pick: (s: BenchSample) => number | null) => {
      const v = win.map(pick).filter((n): n is number => n !== null)
      return v.length ? Math.max(...v) : null
    }
    const row: Row = {
      t: win[win.length - 1].t,
      stapm: r1(avg((s) => s.stapmW)),
      fast: r1(avg((s) => s.fastW)),
      slow: r1(avg((s) => s.slowW)),
      tctl: r1(max((s) => s.tctlC)),
      freq: (() => {
        const f = avg((s) => s.freqMHz)
        return f === null ? null : Math.round(f)
      })(),
    }
    fanIds.forEach((id, n) => {
      const f = avg((s) => sampleFans(s).find((q) => q.id === id)?.rpm ?? null)
      row[`fan${n}`] = f === null ? null : Math.round(f)
    })
    out.push(row)
  }
  return out
}

export function BenchCharts({
  x,
  bx,
  samples,
  durationSec,
  changes,
  stopTempC,
}: {
  x: Texts
  bx: BenchTexts
  samples: BenchSample[]
  durationSec: number // time axis width: the set duration while a run is in progress
  changes: BenchChange[] // mode changes (the first is the start): drive the stepped limits and vertical markers
  stopTempC: number | null
}) {
  const { locale } = useI18n()
  const fanState = useApp().fans
  // Old records have a single fan without an id.
  const fanIdsKey = JSON.stringify([...new Set(samples.flatMap((s) => sampleFans(s).map((f) => f.id)))])
  const fanIds = useMemo(() => JSON.parse(fanIdsKey) as string[], [fanIdsKey])
  const rows = useMemo(() => toRows(samples, fanIds), [samples, fanIds])
  const hasFreq = samples.some((s) => s.freqMHz !== null)
  const hasFan = fanIds.length > 0
  const small = 1 + (hasFreq ? 1 : 0) + (hasFan ? 1 : 0)
  const tMax = Math.max(durationSec, rows.length ? rows[rows.length - 1].t : 0, 1)
  const spans = changes.map((c, i) => ({ from: c.t, to: i + 1 < changes.length ? changes[i + 1].t : tMax, limits: c.limits }))
  const limitMax = (k: keyof BenchLimits) => Math.max(0, ...spans.map((s) => s.limits[k] ?? 0))
  // Limit values per segment without consecutive repeats: [65, 45].
  const limitPath = (k: keyof BenchLimits) => {
    const out: number[] = []
    for (const s of spans) {
      const v = s.limits[k]
      if (v !== undefined && (!out.length || Math.abs(out[out.length - 1] - v) > 0.05)) out.push(v)
    }
    return out
  }
  const steps = (k: keyof BenchLimits) => {
    const out: { key: string; from: { x: number; y: number }; to: { x: number; y: number } }[] = []
    let prev: number | undefined
    spans.forEach((s, i) => {
      const v = s.limits[k]
      if (v === undefined) return
      if (prev !== undefined && Math.abs(prev - v) > 0.05) out.push({ key: `v${i}`, from: { x: s.from, y: prev }, to: { x: s.from, y: v } })
      out.push({ key: `h${i}`, from: { x: s.from, y: v }, to: { x: Math.max(s.to, s.from), y: v } })
      prev = v
    })
    return out
  }
  const marks = changes.slice(1).map((c, i) => ({ t: c.t, label: bx.changeLabel(changes[i], c) }))
  const markLines = () =>
    marks.map((m) => (
      <ReferenceLine
        key={`m-${m.t}`}
        x={m.t}
        stroke="var(--muted-foreground)"
        strokeDasharray="3 3"
        strokeOpacity={0.8}
        ifOverflow="hidden"
        zIndex={460}
        label={<MarkLabel text={m.label} end={m.t > tMax * 0.7} />}
      />
    ))

  const xAxis = (
    <XAxis
      dataKey="t"
      type="number"
      domain={[0, tMax]}
      ticks={timeTicks(tMax)}
      interval={0}
      tickFormatter={(v: number) => bx.clock(v)}
      tickLine={false}
      axisLine={false}
      tickMargin={8}
      allowDecimals={false}
    />
  )
  // Tooltip label is the sample time, taken from the sample itself (the shadcn tooltip's label is the series name).
  const label = (_: unknown, payload: ReadonlyArray<{ payload?: { t?: number } }>) => bx.clock(payload?.[0]?.payload?.t)


  const powerCfg = {
    stapm: { label: PARAM_NAMES['stapm-limit'], theme: COLORS.stapm },
    fast: { label: PARAM_NAMES['fast-limit'], theme: COLORS.fast },
    slow: { label: PARAM_NAMES['slow-limit'], theme: COLORS.slow },
  } satisfies ChartConfig
  const tempCfg = { tctl: { label: 'Tctl', theme: COLORS.tctl } } satisfies ChartConfig
  const freqCfg = { freq: { label: x.t('bench.now.freq'), theme: COLORS.freq } } satisfies ChartConfig
  const fanCfg: ChartConfig = Object.fromEntries(
    fanIds.map((id, n) => [
      `fan${n}`,
      {
        label: id ? x.fanName(fanState?.fans.find((f) => f.id === id), id) : x.t('bench.now.fan'),
        theme: FAN_COLORS[n % FAN_COLORS.length],
      },
    ]),
  )

  const maxOf = (k: keyof Row) => rows.reduce((m, r) => (r[k] !== null && (r[k] as number) > m ? (r[k] as number) : m), 0)
  const minOf = (k: keyof Row) =>
    rows.reduce((m, r) => (r[k] !== null && (r[k] as number) < m ? (r[k] as number) : m), Number.POSITIVE_INFINITY)
  // Round ticks; limits and auto-stop always fit within the axis.
  const powerAxis = niceScale(
    0,
    Math.max(maxOf('stapm'), maxOf('fast'), maxOf('slow'), limitMax('stapm-limit'), limitMax('fast-limit'), limitMax('slow-limit')) * 1.05,
  )
  const tempHi = Math.max(maxOf('tctl'), limitMax('tctl-temp'), stopTempC ?? 0) + 2
  const tempMin = minOf('tctl')
  const tempAxis = niceScale(Math.max(0, (Number.isFinite(tempMin) ? tempMin : tempHi - 40) - 5), tempHi)
  const fMin = minOf('freq')
  const freqAxis = hasFreq ? niceScale(Math.max(0, fMin - 100), maxOf('freq') + 100) : null
  const fanAxis = hasFan ? niceScale(0, Math.max(...fanIds.map((_, n) => maxOf(`fan${n}`))) * 1.1 + 100) : null
  const tPath = limitPath('tctl-temp')
  const showStop = stopTempC !== null && !(tPath.length === 1 && tPath[0] === stopTempC)
  // Equal STAPM and Slow everywhere: one line labeled with both, not two overlapping dashes.
  const sameStapmSlow = spans.every((s) => {
    const a = s.limits['stapm-limit']
    const b = s.limits['slow-limit']
    return a !== undefined && b !== undefined && Math.abs(a - b) < 0.05
  })
  const powerLimits = (
    [
      { k: 'stapm', key: 'stapm-limit', label: sameStapmSlow ? null : PARAM_NAMES['stapm-limit'] },
      { k: 'fast', key: 'fast-limit', label: PARAM_NAMES['fast-limit'] },
      { k: 'slow', key: 'slow-limit', label: PARAM_NAMES['slow-limit'] },
    ] as const
  )
    .filter((l) => !(sameStapmSlow && l.k === 'slow'))
    .map((l) => ({ ...l, path: limitPath(l.key) }))
    .filter((l) => l.path.length > 0)
  const pathText = (path: number[], group: 'power' | 'temp', frac: number) =>
    [...path.slice(0, -1).map((v) => x.num(v, frac)), x.withUnit(path[path.length - 1], group, frac)].join(' → ')

  // Always one decimal ("35.0", not "35") so tooltip numbers share a format.
  const f1 = new Intl.NumberFormat(locale, { minimumFractionDigits: 1, maximumFractionDigits: 1 })
  const tooltip = (cfg: ChartConfig, fmt: (v: number) => string) => (
    <ChartTooltip
      isAnimationActive={false}
      content={
        <ChartTooltipContent
          labelFormatter={label}
          formatter={(value, name, item) => (
            <TipRow color={item.color} label={cfg[String(name)]?.label ?? name} value={fmt(Number(value))} />
          )}
        />
      }
    />
  )

  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <ChartCard title={x.t('bench.chart.power', { unit: x.unitOf('power') })} className="lg:col-span-2">
        <ChartContainer config={powerCfg} className="aspect-auto h-56 w-full sm:h-64">
          <LineChart data={rows} margin={{ top: 8, right: 20, left: 0, bottom: 0 }} accessibilityLayer>
            <CartesianGrid vertical={false} />
            {xAxis}
            <YAxis domain={[powerAxis.lo, powerAxis.hi]} ticks={powerAxis.ticks} interval={0} tickLine={false} axisLine={false} width={36} tickMargin={4} />
            {tooltip(powerCfg, (v) => `${f1.format(v)} ${x.unitOf('power')}`)}
            <ChartLegend content={<PowerLegend cfg={powerCfg} />} />
            {/* STAPM often equals Slow (35/35): Slow is a wide translucent band, STAPM a thin line on top. */}
            {(['slow', 'fast', 'stapm'] as const).map((k) => (
              <Line
                key={k}
                dataKey={k}
                name={k}
                type="monotone"
                stroke={`var(--color-${k})`}
                strokeWidth={LINE_STYLE[k].width}
                strokeOpacity={LINE_STYLE[k].opacity}
                strokeLinecap="round"
                dot={false}
                connectNulls
                isAnimationActive={false}
              />
            ))}
            {powerLimits.flatMap(({ k, key }) =>
              steps(key).map((st) => (
                <ReferenceLine
                  key={`l-${k}-${st.key}`}
                  segment={[st.from, st.to]}
                  stroke={`var(--color-${k})`}
                  strokeDasharray={LIMIT_DASH[k].array}
                  strokeDashoffset={LIMIT_DASH[k].offset}
                  strokeWidth={2}
                  strokeOpacity={0.85}
                  ifOverflow="extendDomain"
                  zIndex={450}
                />
              )),
            )}
            {markLines()}
          </LineChart>
        </ChartContainer>
        {powerLimits.length ? (
          // The legend is outside ChartContainer, so colors repeat COLORS.
          <ul
            aria-label={x.t('bench.chart.limits')}
            className="flex flex-wrap justify-center gap-x-4 gap-y-1 text-xs text-muted-foreground [--color-fast:oklch(0.6_0.19_40)] [--color-slow:oklch(0.55_0.14_230)] [--color-stapm:oklch(0.52_0.17_285)] dark:[--color-fast:oklch(0.75_0.16_48)] dark:[--color-slow:oklch(0.74_0.12_230)] dark:[--color-stapm:oklch(0.74_0.14_285)]"
          >
            <li className="whitespace-nowrap">{x.t('bench.chart.limits')}:</li>
            {powerLimits.map(({ k, label, path }) => (
              <li key={k} className="flex items-center gap-1.5">
                <DashSwatch color={`var(--color-${k})`} dash={LIMIT_DASH[k].array} />
                <span className="whitespace-nowrap">
                  {label === null ? x.t('bench.chart.stapmSlow', { v: pathText(path, 'power', 1) }) : `${label} ${pathText(path, 'power', 1)}`}
                </span>
              </li>
            ))}
          </ul>
        ) : null}
      </ChartCard>

      <ChartCard title={x.t('bench.chart.temp', { unit: x.unitOf('temp') })} className={small === 1 ? 'lg:col-span-2' : undefined}>
        <ChartContainer config={tempCfg} className="aspect-auto h-44 w-full sm:h-48">
          <LineChart data={rows} margin={{ top: 8, right: 20, left: 0, bottom: 0 }} accessibilityLayer>
            <CartesianGrid vertical={false} />
            {xAxis}
            <YAxis domain={[tempAxis.lo, tempAxis.hi]} ticks={tempAxis.ticks} interval={0} tickLine={false} axisLine={false} width={36} tickMargin={4} />
            {tooltip(tempCfg, (v) => `${f1.format(v)} ${x.unitOf('temp')}`)}
            {/* Labels go in the legend: limit and auto-stop are often degrees apart and their labels overlapped. */}
            {steps('tctl-temp').map((st) => (
              <ReferenceLine
                key={`t-${st.key}`}
                segment={[st.from, st.to]}
                stroke="var(--color-tctl)"
                strokeDasharray="5 4"
                strokeOpacity={0.75}
                zIndex={450}
                ifOverflow="extendDomain"
              />
            ))}
            {showStop ? (
              <ReferenceLine y={stopTempC} stroke="var(--destructive)" strokeDasharray="2 3" zIndex={450} ifOverflow="extendDomain" />
            ) : null}
            <Line dataKey="tctl" name="tctl" type="monotone" stroke="var(--color-tctl)" strokeWidth={2} dot={false} connectNulls isAnimationActive={false} />
            {markLines()}
          </LineChart>
        </ChartContainer>
        {tPath.length || showStop ? (
          // The legend is outside ChartContainer, so the Tctl color is set here, matching COLORS.tctl.
          <ul className="flex flex-wrap justify-center gap-x-4 gap-y-1 text-xs text-muted-foreground [--color-tctl:oklch(0.56_0.21_22)] dark:[--color-tctl:oklch(0.72_0.18_22)]">
            {tPath.length ? (
              <li className="flex items-center gap-1.5">
                <DashSwatch color="var(--color-tctl)" dash="5 4" />
                <span className="whitespace-nowrap">
                  {x.t('bench.chart.limit')} {pathText(tPath, 'temp', 0)}
                </span>
              </li>
            ) : null}
            {showStop && stopTempC !== null ? (
              <li className="flex items-center gap-1.5">
                <DashSwatch color="var(--destructive)" dash="2 3" />
                <span className="whitespace-nowrap">
                  {x.t('bench.chart.stopLine')} {x.withUnit(stopTempC, 'temp', 0)}
                </span>
              </li>
            ) : null}
          </ul>
        ) : null}
      </ChartCard>

      {hasFreq ? (
        <ChartCard title={x.t('bench.chart.freq', { unit: x.unitOf('freq') })}>
          <ChartContainer config={freqCfg} className="aspect-auto h-44 w-full sm:h-48">
            <LineChart data={rows} margin={{ top: 8, right: 20, left: 4, bottom: 0 }} accessibilityLayer>
              <CartesianGrid vertical={false} />
              {xAxis}
              <YAxis
                domain={freqAxis ? [freqAxis.lo, freqAxis.hi] : ['auto', 'auto']}
                ticks={freqAxis?.ticks}
                interval={0}
                tickLine={false}
                axisLine={false}
                width={44}
                tickMargin={4}
              />
              {tooltip(freqCfg, (v) => x.withUnit(v, 'freq', 0))}
              <Line dataKey="freq" name="freq" type="monotone" stroke="var(--color-freq)" strokeWidth={2} dot={false} connectNulls isAnimationActive={false} />
              {markLines()}
            </LineChart>
          </ChartContainer>
        </ChartCard>
      ) : null}
      {hasFan && fanAxis ? (
        <ChartCard title={x.t('bench.chart.fan', { unit: x.unitOf('rpm') })} className={small === 3 ? 'lg:col-span-2' : undefined}>
          <ChartContainer config={fanCfg} className="aspect-auto h-44 w-full sm:h-48">
            <LineChart data={rows} margin={{ top: 8, right: 20, left: 4, bottom: 0 }} accessibilityLayer>
              <CartesianGrid vertical={false} />
              {xAxis}
              <YAxis domain={[fanAxis.lo, fanAxis.hi]} ticks={fanAxis.ticks} interval={0} tickLine={false} axisLine={false} width={44} tickMargin={4} />
              {tooltip(fanCfg, (v) => x.withUnit(v, 'rpm', 0))}
              {fanIds.map((id, n) => (
                <Line
                  key={id || n}
                  dataKey={`fan${n}`}
                  name={`fan${n}`}
                  type="monotone"
                  stroke={`var(--color-fan${n})`}
                  strokeWidth={2}
                  dot={false}
                  connectNulls
                  isAnimationActive={false}
                />
              ))}
              {markLines()}
              {fanIds.length > 1 ? <ChartLegend content={<ChartLegendContent />} /> : null}
            </LineChart>
          </ChartContainer>
        </ChartCard>
      ) : null}
      <p className="text-xs text-muted-foreground lg:col-span-2">
        {x.t('bench.chart.note')}
        {marks.length ? ` ${x.t('bench.chart.noteChanges')}` : null}
      </p>
    </div>
  )
}

// Step 1/2/2.5/5 × 10ⁿ, at most maxTicks ticks: 0…46 -> 0/10/…/50.
function niceScale(lo: number, hi: number, maxTicks = 6): { lo: number; hi: number; ticks: number[] } {
  if (!Number.isFinite(lo)) lo = 0
  if (!Number.isFinite(hi) || hi <= lo) hi = lo + 10
  const raw = (hi - lo) / Math.max(1, maxTicks - 1)
  const pow = 10 ** Math.floor(Math.log10(raw))
  let step = pow * 10
  for (const m of [1, 2, 2.5, 5, 10]) {
    const s = m * pow
    if (Math.ceil(hi / s) - Math.floor(lo / s) <= maxTicks - 1) {
      step = s
      break
    }
  }
  const a = Math.floor(lo / step) * step
  const b = Math.ceil(hi / step) * step
  const ticks: number[] = []
  for (let v = a; v <= b + step / 2; v += step) ticks.push(Math.round(v * 1000) / 1000)
  return { lo: a, hi: b, ticks }
}

// The last label isn't pinned to the axis end, otherwise it collides with the previous one.
function timeTicks(tMax: number): number[] {
  const steps = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 28800, 43200, 86400]
  const step = steps.find((s) => Math.floor(tMax / s) <= 5) ?? 86400
  const out: number[] = []
  for (let v = 0; v <= tMax; v += step) out.push(v)
  return out
}

// Power legend: the swatch is a stroke with the same width and opacity as the chart line.
function PowerLegend({ cfg, payload }: { cfg: ChartConfig; payload?: ReadonlyArray<{ dataKey?: unknown; color?: string }> }) {
  if (!payload?.length) return null
  return (
    <div className="flex items-center justify-center gap-4 pt-3">
      {payload.map((item) => {
        const k = String(item.dataKey) as keyof typeof LINE_STYLE
        const st = LINE_STYLE[k]
        return (
          <div key={k} className="flex items-center gap-1.5">
            <svg aria-hidden="true" width="18" height="8" className="shrink-0">
              <line x1="3" y1="4" x2="15" y2="4" stroke={item.color} strokeWidth={Math.min(st?.width ?? 2, 7)} strokeOpacity={st?.opacity ?? 1} strokeLinecap="round" />
            </svg>
            {cfg[k]?.label}
          </div>
        )
      })}
    </div>
  )
}

// Card-colored backing so the label doesn't blend into the lines; flips left near the right edge.
function MarkLabel({ text, end, viewBox }: { text: string; end: boolean; viewBox?: { x?: number; y?: number } }) {
  const x0 = viewBox?.x ?? 0
  const y0 = (viewBox?.y ?? 0) + 11
  return (
    <text
      x={end ? x0 - 4 : x0 + 4}
      y={y0}
      textAnchor={end ? 'end' : 'start'}
      fontSize={11}
      fontWeight={500}
      fill="var(--foreground)"
      stroke="var(--card)"
      strokeWidth={4}
      strokeLinejoin="round"
      paintOrder="stroke"
    >
      {text}
    </text>
  )
}

function DashSwatch({ color, dash }: { color: string; dash: string }) {
  return (
    <svg aria-hidden="true" width="18" height="6" className="shrink-0">
      <line x1="0" y1="3" x2="18" y2="3" stroke={color} strokeWidth="2" strokeDasharray={dash} />
    </svg>
  )
}

function ChartCard({ title, className, children }: { title: string; className?: string; children: ReactNode }) {
  return (
    <figure className={cn('flex min-w-0 flex-col gap-2 rounded-xl bg-card p-3 ring-1 ring-foreground/10 sm:p-4', className)}>
      <figcaption className="text-sm font-medium">{title}</figcaption>
      {children}
    </figure>
  )
}

function TipRow({ color, label, value }: { color?: string; label: ReactNode; value: string }) {
  return (
    <>
      <div className="size-2.5 shrink-0 rounded-[2px]" style={{ backgroundColor: color }} />
      <div className="flex flex-1 items-center justify-between gap-3 leading-none">
        <span className="text-muted-foreground">{label}</span>
        <span className="font-mono font-medium text-foreground tabular-nums">{value}</span>
      </div>
    </>
  )
}
