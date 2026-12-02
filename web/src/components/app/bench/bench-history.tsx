import type { ReactNode } from 'react'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { changesOf, type BenchSummary } from '@/lib/bench'
import { cn } from '@/lib/utils'
import type { Texts } from '@/app/texts'
import type { BenchTexts } from './bench-texts'
import { HelpBody, InfoTip } from '../info-tip'
import { ReasonBadge } from './bench-summary'

// Wide: a table; narrower: a card per run, no horizontal scroll.
export function BenchHistory({ x, bx, items }: { x: Texts; bx: BenchTexts; items: BenchSummary[] }) {
  if (!items.length) {
    return <p className="py-2 text-sm text-muted-foreground">{x.t('bench.historyEmpty')}</p>
  }
  return (
    <>
      <ul className="grid gap-3 md:grid-cols-2 xl:hidden">
        {items.map((s) => (
          <HistoryCard key={s.id} x={x} bx={bx} s={s} />
        ))}
      </ul>
      <div className="hidden xl:block">
        <HistoryTable x={x} bx={bx} items={items} />
      </div>
    </>
  )
}

function HistoryTable({ x, bx, items }: { x: Texts; bx: BenchTexts; items: BenchSummary[] }) {
  return (
    <Table className="[&_td]:px-1.5 [&_th]:px-1.5">
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="h-auto py-2 pl-0! align-bottom">{x.t('bench.hist.date')}</TableHead>
          <Head label={x.t('bench.sum.mode')} help={<HelpBody title={x.t('bench.sum.mode')} text={x.t('bench.help.mode')} />} />
          <Head label={x.t('bench.hist.limits')} help={<HelpBody title={x.t('bench.hist.limits')} text={x.t('bench.help.limits')} />} />
          <Head label={x.t('bench.sum.undervolt')} help={<HelpBody title={x.t('bench.sum.undervolt')} text={x.t('bench.help.undervolt')} />} />
          <Head label={x.t('bench.hist.load')} help={<LoadHelp x={x} />} />
          <Head label={x.t('bench.sum.score')} help={<HelpBody title={x.t('bench.sum.score')} text={x.t('bench.help.score')} />} right />
          <Head
            label={x.t('bench.hist.powerShort')}
            sub={x.t('bench.hist.powerSub')}
            help={<HelpBody title={x.t('bench.hist.power')} text={x.t('bench.help.histPower')} />}
            right
          />
          <Head label={x.t('bench.hist.temp')} help={<HelpBody title={x.t('bench.hist.temp')} text={x.t('bench.help.maxTemp')} />} right />
          <Head label={x.t('bench.hist.freq')} help={<HelpBody title={x.t('bench.hist.freq')} text={x.t('bench.help.avgFreq')} />} right />
          <Head label={x.t('bench.sum.reason')} help={<HelpBody title={x.t('bench.sum.reason')} text={x.t('bench.help.reason')} />} last />
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((s) => (
          <TableRow key={s.id}>
            <TableCell className="pl-0! text-muted-foreground tabular-nums">
              <Lines parts={(x.fmtTime(s.startedAt) ?? '—').split(', ')} />
            </TableCell>
            <TableCell className="font-medium">
              {bx.modeShort(s.mode)}
              <ChangedMark x={x} bx={bx} s={s} short />
            </TableCell>
            <TableCell className="tabular-nums">
              <Lines parts={bx.limitsText(s.limits).split(' · ')} />
            </TableCell>
            <TableCell className="tabular-nums">
              {s.undervolt ? <Lines parts={x.uvValues(s.undervolt).split(' · ')} /> : <span className="text-muted-foreground">—</span>}
            </TableCell>
            <TableCell>
              <Lines parts={[bx.loadName(s.load), `${bx.threadsName(s.threads, s.workers)} · ${bx.clock(s.durationSec)}`]} />
            </TableCell>
            <TableCell className="text-right tabular-nums">
              <span className="block font-semibold">{bx.scoreNum(s.score)}</span>
              <span className="block text-xs text-muted-foreground">{bx.scoreUnit(s.scoreUnit)}</span>
            </TableCell>
            <TableCell className="text-right tabular-nums">{powerText(x, s)}</TableCell>
            <TableCell className="text-right tabular-nums">{x.withUnit(s.maxTctlC, 'temp', 1)}</TableCell>
            <TableCell className="text-right tabular-nums">{freqText(x, s)}</TableCell>
            <TableCell className="pr-0! whitespace-nowrap">
              <span title={s.error ? bx.runErrorText(s.error) : undefined}>
                <ReasonBadge bx={bx} reason={s.stopReason} />
              </span>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

function HistoryCard({ x, bx, s }: { x: Texts; bx: BenchTexts; s: BenchSummary }) {
  return (
    <li className="flex flex-col gap-3 rounded-lg border bg-card px-4 py-3">
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 flex-col">
          <span className="font-semibold">{bx.modeShort(s.mode)}</span>
          <span className="text-xs text-muted-foreground tabular-nums">{x.fmtTime(s.startedAt) ?? '—'}</span>
          <ChangedMark x={x} bx={bx} s={s} />
        </div>
        <span className="shrink-0" title={s.error ? bx.runErrorText(s.error) : undefined}>
          <ReasonBadge bx={bx} reason={s.stopReason} />
        </span>
      </div>
      <dl className="grid grid-cols-2 gap-x-4 gap-y-2.5 text-sm">
        <Pair label={x.t('bench.sum.score')}>
          <span className="font-semibold">{bx.scoreNum(s.score)}</span>{' '}
          <span className="text-xs text-muted-foreground">{bx.scoreUnit(s.scoreUnit)}</span>
        </Pair>
        <Pair label={x.t('bench.hist.power')}>{powerText(x, s)}</Pair>
        <Pair label={x.t('bench.hist.temp')}>{x.withUnit(s.maxTctlC, 'temp', 1)}</Pair>
        <Pair label={x.t('bench.hist.freq')}>{freqText(x, s)}</Pair>
        <Pair label={x.t('bench.hist.limits')}>
          <Lines parts={bx.limitsText(s.limits).split(' · ')} />
        </Pair>
        <Pair label={x.t('bench.sum.undervolt')}>{s.undervolt ? x.uvValues(s.undervolt) : '—'}</Pair>
        {s.freq ? <Pair label={x.t('bench.sum.freq')}>{x.freqText(s.freq)}</Pair> : null}
        <Pair label={x.t('bench.hist.load')} wide>
          {bx.loadName(s.load)} · {bx.threadsName(s.threads, s.workers)} · {bx.clock(s.durationSec)}
        </Pair>
      </dl>
    </li>
  )
}

// short: brief label in the table, mode path in the tooltip so the column doesn't widen.
function ChangedMark({ x, bx, s, short }: { x: Texts; bx: BenchTexts; s: BenchSummary; short?: boolean }) {
  const text = bx.changedText(changesOf(s))
  if (!text) return null
  return (
    <span className="mt-0.5 flex items-start gap-1 text-xs font-normal whitespace-normal text-warn-foreground">
      <span>{short ? x.t('bench.changed.short') : text}</span>
      <InfoTip name={text}>
        <HelpBody title={text} text={x.t('bench.help.mixed')} />
      </InfoTip>
    </span>
  )
}

function Pair({ label, wide, children }: { label: string; wide?: boolean; children: ReactNode }) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-0.5', wide && 'col-span-2')}>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="font-medium tabular-nums">{children}</dd>
    </div>
  )
}

const powerText = (x: Texts, s: BenchSummary) => `${x.num(s.avgPowerW, 1)} / ${x.withUnit(s.peakPowerW, 'power', 1)}`
const freqText = (x: Texts, s: BenchSummary) => (s.avgFreqMHz === null ? '—' : x.withUnit(s.avgFreqMHz, 'freq', 0))

function LoadHelp({ x }: { x: Texts }) {
  return <HelpBody title={x.t('bench.hist.load')} text={x.t('help.bench.load')} note={x.t('bench.help.sumDuration')} />
}

function Head({ label, sub, help, right, last }: { label: string; sub?: string; help: ReactNode; right?: boolean; last?: boolean }) {
  return (
    <TableHead className={cn('h-auto py-2 align-bottom whitespace-normal', right && 'text-right', last && 'pr-0!')}>
      <span className="inline-flex items-center gap-1">
        <span>{label}</span>
        <InfoTip name={label}>{help}</InfoTip>
      </span>
      {/* A second label line keeps the column no wider than its values. */}
      {sub ? <span className="block text-xs font-normal text-muted-foreground">{sub}</span> : null}
    </TableHead>
  )
}

function Lines({ parts }: { parts: string[] }) {
  return (
    <>
      {parts.map((p, i) => (
        <span key={i} className={cn('block', i > 0 && 'text-xs text-muted-foreground')}>
          {p}
        </span>
      ))}
    </>
  )
}
