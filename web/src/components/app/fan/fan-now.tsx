import { FanIcon } from 'lucide-react'
import { Card } from '@/components/ui/card'
import type { FanPreset, FanStatus } from '@/lib/fan'
import { cn } from '@/lib/utils'
import type { ReactNode } from 'react'
import type { Texts } from '@/app/texts'
import { HelpBody, InfoTip } from '../info-tip'
import { fanModeLabel } from './drafts'

// When the chip drives the fan it reports no speed (pct null): show "auto (chip)", and the bar
// is RPM against the known max, if any.
export function FanNowCard({
  x,
  st,
  presets,
  showTemp = false,
  className,
}: {
  x: Texts
  st: FanStatus
  presets: FanPreset[] | null | undefined
  showTemp?: boolean
  className?: string
}) {
  const name = x.fanName(st, st.id)
  const byChip = st.pct === null && st.rpm !== null
  const maxRpm = st.maxRpm ?? null
  const bar = !byChip ? (st.pct ?? 0) : maxRpm && maxRpm > 0 ? ((st.rpm ?? 0) / maxRpm) * 100 : null
  return (
    <Card size="sm" className={cn('gap-0 px-4 py-3.5', st.fallback && 'ring-2 ring-warn/70', className)}>
      <div className="flex min-w-0 items-center gap-1.5">
        <FanIcon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 truncate text-sm font-semibold">{name}</span>
        <InfoTip name={name}>
          <HelpBody title={name} text={x.t(showTemp ? 'fan.help.now' : 'now.fan.help')} />
        </InfoTip>
      </div>
      <div className="mt-2 flex items-baseline gap-1.5 whitespace-nowrap">
        <span className="text-3xl leading-none font-semibold tracking-tight tabular-nums sm:text-4xl">{x.num(st.rpm, 0)}</span>
        {st.rpm === null ? null : <span className="text-sm text-muted-foreground">{x.unitOf('rpm')}</span>}
        <span className="ml-auto text-xs text-muted-foreground">{x.t('now.live')}</span>
      </div>
      {bar === null ? null : (
        <div
          className="mt-3 h-1.5 overflow-hidden rounded-full bg-muted"
          role="meter"
          aria-label={`${name}: ${byChip ? x.t('fan.barRpm', { v: x.withUnit(maxRpm, 'rpm', 0) }) : x.t('fan.speed')}`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(Math.min(100, Math.max(0, bar)))}
        >
          <div
            className="h-full rounded-full bg-heat transition-[width] duration-700 ease-out motion-reduce:transition-none"
            style={{ width: `${Math.min(100, Math.max(0, bar)).toFixed(1)}%` }}
          />
        </div>
      )}
      {byChip ? (
        <Row
          label={x.t('fan.speed')}
          strong
          value={
            <span className="inline-flex items-center gap-1">
              {x.t('fan.speedAuto')}
              <InfoTip name={x.t('fan.speedAuto')}>
                <HelpBody title={x.t('fan.speedAuto')} text={x.t('fan.help.speedAuto')} />
              </InfoTip>
            </span>
          }
        />
      ) : (
        <Row label={x.t('fan.speed')} value={x.withUnit(st.pct, 'pct', 0)} strong />
      )}
      <Row label={x.t('fan.mode')} value={fanModeLabel(x, st, presets)} truncate />
      {showTemp && st.tempC !== null ? (
        <Row label={x.t(`fan.source.${st.source}`)} value={x.withUnit(st.tempC, 'temp', 1)} />
      ) : null}
    </Card>
  )
}

function Row({ label, value, strong, truncate }: { label: string; value: ReactNode; strong?: boolean; truncate?: boolean }) {
  return (
    <div className="mt-1.5 flex min-w-0 items-baseline justify-between gap-2 text-xs first-of-type:mt-1.5">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span className={cn('min-w-0 tabular-nums', strong && 'font-medium', truncate ? 'truncate' : 'whitespace-nowrap')}>{value}</span>
    </div>
  )
}
