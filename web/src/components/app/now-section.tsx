import { Card } from '@/components/ui/card'
import type { DictKey } from '@/lib/dict'
import { FACTORY_ID } from '@/lib/factory'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { LIVE_OF, PARAM_NAMES, useTexts } from '@/app/texts'
import { ParamHelp } from './param-help'
import { valueText } from './apply-report'
import { FanNowCard } from './fan/fan-now'
import { HelpBody, InfoTip } from './info-tip'
import { connectedFans } from '@/lib/fan'

// Up to six cards (4 limits + fans) fit in one row.
const GRID: Record<number, string> = { 4: 'lg:grid-cols-4', 5: 'lg:grid-cols-5', 6: 'lg:grid-cols-6' }

export function NowSection() {
  const { catalog, status, presets, fans } = useApp()
  const x = useTexts(catalog)
  if (!catalog) return null
  const s = status
  const actual = (s?.available && s.actual) || {}
  const desired = s?.desired?.values ?? {}
  const mism = new Set(s?.mismatch ?? [])
  const other = [...mism].filter((k) => !catalog.mainKeys.includes(k))
  // Firmware clamping isn't a mismatch for the server: show a calm note, not the yellow warning.
  const caps = s?.capped ?? {}
  const isCapped = (k: string) => !mism.has(k) && caps[k] !== undefined && desired[k] !== undefined && desired[k] > caps[k]
  const otherCapped = Object.keys(desired).filter((k) => !catalog.mainKeys.includes(k) && isCapped(k))
  // This machine's factory values: the row shows on all cards or on none.
  const factory = s?.factory?.values ?? {}
  const hasFactory = catalog.mainKeys.some((k) => factory[k] !== undefined)
  const fanCards = connectedFans(s?.fans)
  // No fan channels at all: show the driver note; channels exist but nothing is connected: stay silent.
  const noFans = !!s && !(s.fans ?? []).some((f) => f.available)

  const now = Date.now()
  const on = s && s.active.kind !== 'none' ? x.fmtAgo(s.appliedAt, now) : null
  const restoredLater =
    !!s?.restoredAt && !!s.appliedAt && new Date(s.restoredAt).getTime() > new Date(s.appliedAt).getTime()
  const restored = on && restoredLater ? x.fmtAgo(s?.restoredAt, now) : null

  let mode = '—'
  if (s) {
    if (s.active.kind === 'none') mode = x.t('mode.none')
    else if (s.active.kind === 'manual') mode = x.t('mode.manual')
    else if (s.active.presetId === FACTORY_ID) mode = x.t('preset.factory')
    else {
      const p = presets.find((p) => p.id === s.active.presetId)
      mode = p ? x.presetName(p) : (s.active.presetId ?? '—')
    }
  }

  return (
    <section aria-labelledby="now-h" className="flex flex-col gap-3">
      <h2 id="now-h" className="text-lg font-semibold tracking-tight">
        {x.t('now.title')}
      </h2>
      <div className={cn('grid grid-cols-2 gap-3', GRID[catalog.mainKeys.length + fanCards.length] ?? 'lg:grid-cols-4')}>
        {catalog.mainKeys.map((key) => {
          const group = catalog.byKey[key].group
          const limit = s?.available ? actual[key] : undefined
          const lv = s?.available ? s.live[LIVE_OF[key]] : undefined
          const pct =
            limit !== undefined && limit > 0 && lv !== undefined && lv !== null ? Math.min(100, (lv / limit) * 100) : 0
          const want = desired[key]
          const bad = mism.has(key)
          const capped = s?.available === true && isCapped(key)
          const live = lv === undefined || lv === null ? undefined : lv
          return (
            <Card key={key} size="sm" className={cn('gap-0 px-4 py-3.5', bad && 'ring-2 ring-warn/70')}>
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="shrink-0 text-sm font-semibold whitespace-nowrap" translate="no">
                  {PARAM_NAMES[key]}
                </span>
                <ParamHelp paramKey={key} />
              </div>
              <p className="mt-0.5 hidden text-xs text-pretty text-muted-foreground sm:block">
                {x.t(('pd.' + key) as DictKey)}
              </p>
              <div className="mt-2 flex items-baseline gap-1.5 whitespace-nowrap">
                <span className="text-3xl leading-none font-semibold tracking-tight tabular-nums sm:text-4xl">{x.num(live, 1)}</span>
                {live === undefined ? null : <span className="text-sm text-muted-foreground">{x.unitOf(group)}</span>}
                <span className="ml-auto text-xs text-muted-foreground">{x.t('now.live')}</span>
              </div>
              <div
                className="mt-3 h-1.5 overflow-hidden rounded-full bg-muted"
                role="meter"
                aria-label={`${PARAM_NAMES[key]}: ${x.t('now.live')} / ${x.t('now.limit')}`}
                aria-valuemin={0}
                aria-valuemax={limit ?? 0}
                aria-valuenow={lv ?? 0}
              >
                <div
                  className={cn(
                    'h-full rounded-full transition-[width] duration-700 ease-out motion-reduce:transition-none',
                    pct >= 90 ? 'bg-destructive' : 'bg-heat',
                  )}
                  style={{ width: `${pct.toFixed(1)}%` }}
                />
              </div>
              <div className="mt-1.5 flex items-baseline justify-between gap-2 text-xs">
                <span className="text-muted-foreground">{x.t('now.limit')}</span>
                <span className="font-medium whitespace-nowrap tabular-nums">{x.withUnit(limit, group, 1)}</span>
              </div>
              {hasFactory ? (
                <div className="mt-0.5 flex items-baseline justify-between gap-2 text-xs text-muted-foreground">
                  <span>{x.t('now.factory')}</span>
                  <span className="whitespace-nowrap tabular-nums">{x.withUnit(factory[key], group, 0)}</span>
                </div>
              ) : null}
              {want !== undefined && (bad || capped) ? (
                <p className={cn('mt-2 text-xs text-pretty', bad ? 'font-medium text-warn-foreground' : 'text-muted-foreground')}>
                  {x.t(bad ? 'now.requestedBad' : 'now.requestedCapped', { v: x.withUnit(want, group) })}
                </p>
              ) : null}
            </Card>
          )
        })}
        {fanCards.map((f) => (
          <FanNowCard
            key={f.id}
            x={x}
            st={f}
            presets={fans?.presets}
            className={cn(fanCards.length % 2 === 1 && 'col-span-2 lg:col-span-1')}
          />
        ))}
      </div>
      {noFans ? (
        <p className="text-xs text-muted-foreground">
          {x.t('fan.title')}: {x.t('fan.unavailableShort')} — {x.t('fan.unavailableHint')}
        </p>
      ) : null}
      {other.length ? (
        <p className="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-sm">
          {x.t('now.otherMismatch', {
            list: other
              .map((k) => `${x.paramName(k)} — ${x.t('now.mismatch', { want: valueText(x, k, desired[k]), got: valueText(x, k, actual[k]) })}`)
              .join('; '),
          })}
        </p>
      ) : null}
      {s?.available && otherCapped.length ? (
        <p className="text-sm text-muted-foreground">
          {x.t('now.otherCapped', {
            list: otherCapped.map((k) => `${x.paramName(k)} ${valueText(x, k, caps[k])}`).join('; '),
          })}
        </p>
      ) : null}
      {s?.available && !s.factory ? (
        <p className="text-xs text-muted-foreground">{x.t('factory.missingShort')}</p>
      ) : null}
      {/* "reverted" only if the firmware rolled the limits back after the mode was enabled. */}
      <p className="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-sm">
        <span className="text-muted-foreground">{x.t('now.mode')}</span>
        <span className="font-semibold">{mode}</span>
        {on ? (
          <span className="text-muted-foreground tabular-nums" title={x.fmtTime(s?.appliedAt) ?? undefined}>
            · {x.t('now.on', { time: on })}
          </span>
        ) : null}
        {restored ? (
          <span className="text-muted-foreground tabular-nums" title={x.fmtTime(s?.restoredAt) ?? undefined}>
            · {x.t('now.restoredAfter', { time: restored })}
          </span>
        ) : null}
        {on ? (
          <span className="inline-flex self-center">
            <InfoTip name={x.t('now.mode')}>
              <HelpBody title={x.t('now.mode')} text={x.t('now.datesHelp')} />
            </InfoTip>
          </span>
        ) : null}
      </p>
    </section>
  )
}
