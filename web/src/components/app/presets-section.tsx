import { useState } from 'react'
import { PencilIcon, PowerOffIcon, Undo2Icon } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { api, asApiError, type ApplyOutcome, type Preset, type Status } from '@/lib/api'
import type { DictKey } from '@/lib/dict'
import { FACTORY_ID, factoryPreset, isFactoryActive } from '@/lib/factory'
import { choiceLabel } from '@/lib/fan'
import { hasFreq } from '@/lib/freq'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { ApplyReport, useApplyRunner, type Report } from './apply-report'
import { HelpBody, InfoTip } from './info-tip'
import { PresetConfirm } from './preset-confirm'
import { PresetEditor } from './preset-editor'

const SUMMARY_KEYS = [
  ['stapm-limit', 'STAPM'],
  ['fast-limit', 'Fast'],
  ['slow-limit', 'Slow'],
  ['tctl-temp', 'Tctl'],
] as const

export function PresetsSection() {
  const { catalog, presets, status, applying, setApplying, setStatus, report: placed, setReport: place, fans } = useApp()
  const x = useTexts(catalog)
  const run = useApplyRunner()
  const setReport = (r: Report | null) => place('presets', r)
  const report = placed?.where === 'presets' ? placed.report : null
  const [editing, setEditing] = useState<Preset | null>(null)
  const [confirming, setConfirming] = useState<Preset | null>(null)

  const ready = !!catalog
  const isActive = (id: string) => status?.active.kind === 'preset' && status.active.presetId === id

  // Errors stay in the dialog; the rest of the report goes under the presets.
  const applyPreset = (p: Preset, fail: (text: string) => void) =>
    run({
      label: x.presetName(p),
      set: p.set,
      request: () => api<ApplyOutcome>('POST', '/api/apply', { presetId: p.id }),
      onReport: (r) => {
        if (r?.kind === 'error') {
          fail(r.lines.join(' '))
          setReport(null)
        } else setReport(r)
      },
    })

  const release = async () => {
    if (applying) return
    setApplying(true)
    setReport({ kind: 'pending', lines: [x.t('report.applying', { name: x.t('release.button') })] })
    try {
      setStatus(await api<Status>('POST', '/api/release', {}))
      setReport({ kind: 'ok', lines: [x.t('report.released')] })
    } catch (e) {
      setReport({ kind: 'error', lines: [x.t('report.failed', { error: x.errorText(asApiError(e)) })] })
    } finally {
      setApplying(false)
    }
  }

  const releaseDisabled = !ready || applying || !status || status.active.kind === 'none'

  // Values come from status on every render, even while the dialog is open.
  const factory = factoryPreset(status)
  const factoryActive = isFactoryActive(status)
  const factoryName = x.t('factoryPreset.button')
  const shown = confirming?.id === FACTORY_ID ? (factory ?? confirming) : confirming

  return (
    <section aria-labelledby="presets-h" className="flex flex-col gap-3">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <h2 id="presets-h" className="text-lg font-semibold tracking-tight">
          {x.t('presets.title')}
        </h2>
        <div className="flex items-center gap-2">
          <Button
            variant="outline"
            onClick={() => factory && setConfirming(factory)}
            disabled={!ready || applying || !factory}
            aria-pressed={factoryActive}
            className={cn('flex-1 sm:flex-none', factoryActive && 'border-heat')}
          >
            <Undo2Icon aria-hidden="true" />
            {factoryName}
          </Button>
          <InfoTip name={factoryName} side="bottom">
            <HelpBody
              title={factoryName}
              text={x.t('factoryPreset.help')}
              note={
                factory && status?.factory
                  ? x.t('factoryPreset.read', { time: x.fmtTime(status.factory.at) ?? '—' })
                  : x.t('factory.missingShort')
              }
            />
          </InfoTip>
        </div>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {presets.map((p) => {
          const active = isActive(p.id)
          const name = x.presetName(p)
          const v = p.set.values
          const extra = Object.keys(v).filter((k) => !catalog?.mainKeys.includes(k)).length + (p.set.perfMode ? 1 : 0)
          const fanBadges = Object.entries(p.fans ?? {}).map(([id, ch]) => ({
            id,
            text: x.t('fan.link.badge', {
              fan: x.fanName(fans?.fans.find((f) => f.id === id), id),
              name: choiceLabel(ch, fans?.presets, x.fanModeName),
            }),
          }))
          return (
            <div
              key={p.id}
              className={cn(
                'group/preset relative flex flex-col gap-3 rounded-xl bg-card p-4 ring-1 ring-foreground/10 transition-[box-shadow,background-color] hover:bg-muted/40',
                active && 'ring-2 ring-heat',
              )}
            >
              <div className="flex min-w-0 items-start gap-2">
                <div className="flex min-w-0 flex-1 flex-col gap-1">
                  <div className="flex min-w-0 items-center gap-1.5">
                    {/* The whole card is clickable: the button's stretched hit area covers it. */}
                    <button
                      type="button"
                      disabled={!ready || applying}
                      aria-pressed={active}
                      aria-label={x.t('presets.applyNamed', { name })}
                      onClick={() => setConfirming(p)}
                      className="min-w-0 text-left text-base font-semibold break-words outline-none after:absolute after:inset-0 after:rounded-xl after:content-[''] focus-visible:after:ring-3 focus-visible:after:ring-ring/50 disabled:cursor-not-allowed"
                    >
                      {name}
                    </button>
                    <span className="relative z-10 inline-flex">
                      <InfoTip name={name}>
                        <HelpBody
                          title={name}
                          text={
                            p.builtin && ['eco', 'balance', 'performance'].includes(p.id)
                              ? x.t(('help.preset.' + p.id) as DictKey)
                              : x.t('help.preset.custom')
                          }
                          note={p.builtin ? x.t('help.preset.builtin') : undefined}
                        />
                      </InfoTip>
                    </span>
                    {/* Badge in the title row so it doesn't change the card height. */}
                    {active ? <Badge className="shrink-0 bg-heat text-heat-foreground">{x.t('presets.active')}</Badge> : null}
                  </div>
                  {extra || fanBadges.length || hasFreq(p.freq) ? (
                  <div className="flex flex-wrap gap-1.5">
                    {extra ? (
                      <Badge variant="outline" className="tabular-nums">
                        {x.t('presets.extra', { n: extra })}
                      </Badge>
                    ) : null}
                    {fanBadges.map((b) => (
                      <Badge key={b.id} variant="outline" className="max-w-full truncate">
                        {b.text}
                      </Badge>
                    ))}
                    {hasFreq(p.freq) ? (
                      <Badge variant="outline" className="max-w-full truncate">
                        {x.t('freq.link.badge', { v: x.freqText(p.freq) })}
                      </Badge>
                    ) : null}
                  </div>
                  ) : null}
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  className="relative z-10 -mt-1 -mr-1"
                  aria-label={x.t('presets.editNamed', { name })}
                  title={x.t('presets.edit')}
                  onClick={() => setEditing(p)}
                  disabled={!ready}
                >
                  <PencilIcon aria-hidden="true" />
                </Button>
              </div>
              <dl className="mt-auto grid grid-cols-4 gap-1 text-xs">
                {SUMMARY_KEYS.map(([k, label]) => (
                  <div key={k} className="flex min-w-0 flex-col gap-0.5">
                    <dt className="text-muted-foreground" translate="no">
                      {label}
                    </dt>
                    <dd className="text-sm font-medium tabular-nums">
                      {x.num(v[k], 1)}
                      <span className="ml-0.5 text-xs font-normal text-muted-foreground">
                        {x.unitOf(k === 'tctl-temp' ? 'temp' : 'power')}
                      </span>
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          )
        })}
      </div>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
        <Button variant="outline" onClick={release} disabled={releaseDisabled} className="shrink-0">
          <PowerOffIcon aria-hidden="true" />
          {x.t('release.button')}
        </Button>
        <p className="max-w-prose text-xs leading-relaxed text-muted-foreground">{x.t('release.hint')}</p>
      </div>
      <ApplyReport report={report} />
      <PresetConfirm preset={shown} onApply={applyPreset} onClose={() => setConfirming(null)} />
      <PresetEditor
        preset={editing}
        onClose={() => setEditing(null)}
        onReport={setReport}
        onChanged={(p) => setEditing(p)}
      />
    </section>
  )
}
