import { TriangleAlertIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { chipFromBios, chipRisks, startPct, type BiosSnapshot } from '@/lib/fan'
import type { Texts } from '@/app/texts'
import { HelpBody, InfoTip } from '../info-tip'
import { NumberInput } from '../number-input'
import { parseNum, toChipDraft, type ChipCheck, type ChipDraft } from './drafts'

export function ChipEditor({
  x,
  draft,
  onChange,
  bios,
  check,
}: {
  x: Texts
  draft: ChipDraft
  onChange: (d: ChipDraft) => void
  bios: BiosSnapshot | null
  check: ChipCheck
}) {
  const start = parseNum(draft.start)
  const sp = Number.isFinite(start) ? startPct(start) : null
  const pLabels = [x.t('fan.chip.p1'), x.t('fan.chip.p2'), x.t('fan.chip.p3')]
  const setP = (i: number, v: string) => {
    const p = [...draft.p] as ChipDraft['p']
    p[i] = v
    onChange({ ...draft, p })
  }
  // Warnings use the validated values (the ones Apply will send).
  const valid = check.chip
  const risks = valid
    ? chipRisks(valid).map((r) =>
        r === 'start' ? x.t('fan.chip.warn.start') : x.t('fan.chip.warn.late', { t: x.withUnit(valid.points[2], 'temp', 0) }),
      )
    : []
  const biosRows = bios
    ? [
        { label: x.t('fan.chip.start'), bios: `${bios.start} (${x.withUnit(startPct(bios.start), 'pct', 0)})`, yours: draft.start },
        { label: x.t('fan.chip.slope'), bios: String(bios.slope), yours: draft.slope },
        { label: pLabels[0], bios: x.withUnit(bios.point1TempC, 'temp', 0), yours: draft.p[0] },
        { label: pLabels[1], bios: x.withUnit(bios.point2TempC, 'temp', 0), yours: draft.p[1] },
        { label: pLabels[2], bios: x.withUnit(bios.point3TempC, 'temp', 0), yours: draft.p[2] },
      ]
    : []

  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,20rem)]">
      <div className="flex flex-col gap-4">
        <div className="grid grid-cols-2 gap-x-4 gap-y-4 sm:max-w-md">
          <Field id="chip-start" label={x.t('fan.chip.start')} help={x.t('fan.chip.help.start')}>
            <NumberInput
              id="chip-start"
              integer
              value={draft.start}
              unit="PWM"
              invalid={!!check.errors.start}
              message={check.errors.start}
              note={sp !== null ? x.t('fan.chip.pwmPct', { v: sp }) : null}
              onChange={(v) => onChange({ ...draft, start: v })}
              className="[&_input]:h-9"
            />
          </Field>
          <Field id="chip-slope" label={x.t('fan.chip.slope')} help={x.t('fan.chip.help.slope')}>
            <NumberInput
              id="chip-slope"
              integer
              value={draft.slope}
              invalid={!!check.errors.slope}
              message={check.errors.slope}
              onChange={(v) => onChange({ ...draft, slope: v })}
              className="[&_input]:h-9"
            />
          </Field>
        </div>
        <fieldset className="flex flex-col gap-1.5">
          <legend className="mb-1.5 flex items-center gap-1.5 text-sm font-medium">
            {x.t('fan.chip.points')}
            <InfoTip name={x.t('fan.chip.points')}>
              <HelpBody title={x.t('fan.mode.chip')} text={x.t('fan.chip.help.points')} />
            </InfoTip>
          </legend>
          <div className="grid grid-cols-3 gap-3 sm:max-w-md">
            {[0, 1, 2].map((i) => {
              const k = `p${i}` as 'p0' | 'p1' | 'p2'
              return (
                <div key={i} className="flex min-w-0 flex-col gap-1">
                  <label htmlFor={`chip-p${i}`} className="truncate text-xs text-muted-foreground">
                    {pLabels[i]}
                  </label>
                  <NumberInput
                    id={`chip-p${i}`}
                    value={draft.p[i]}
                    unit={x.unitOf('temp')}
                    invalid={!!check.errors[k]}
                    message={check.errors[k] ?? null}
                    onChange={(v) => setP(i, v)}
                    className="[&_input]:h-9"
                  />
                </div>
              )
            })}
          </div>
        </fieldset>
        {risks.length ? (
          <ul role="note" className="flex flex-col gap-1 text-sm text-pretty text-warn-foreground">
            {risks.map((text) => (
              <li key={text} className="flex items-start gap-1.5">
                <TriangleAlertIcon className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                <span>{text}</span>
              </li>
            ))}
          </ul>
        ) : null}
      </div>

      <div className="flex min-w-0 flex-col gap-2">
        <div className="flex items-center justify-between gap-2">
          <h4 className="text-sm font-medium">{x.t('fan.chip.compare')}</h4>
          {bios ? (
            <Button type="button" variant="outline" size="sm" onClick={() => onChange(toChipDraft(chipFromBios(bios)))}>
              {x.t('fan.chip.fromBios')}
            </Button>
          ) : null}
        </div>
        {bios ? (
          <>
            <table className="w-full overflow-hidden rounded-lg text-sm tabular-nums ring-1 ring-foreground/10">
              <thead className="bg-muted/50 text-left text-xs text-muted-foreground">
                <tr>
                  <th className="px-3 py-1.5 font-medium">{x.t('fan.chip.param')}</th>
                  <th className="px-3 py-1.5 font-medium">{x.t('fan.chip.bios')}</th>
                  <th className="px-3 py-1.5 font-medium">{x.t('fan.chip.yours')}</th>
                </tr>
              </thead>
              <tbody>
                {biosRows.map((r) => (
                  <tr key={r.label} className="border-t">
                    <td className="px-3 py-1.5 text-muted-foreground">{r.label}</td>
                    <td className="px-3 py-1.5 whitespace-nowrap">{r.bios}</td>
                    <td className="px-3 py-1.5 font-medium whitespace-nowrap">{r.yours || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <p className="text-xs text-muted-foreground">{x.t('fan.bios.taken', { time: x.fmtTime(bios.at) ?? '—' })}</p>
          </>
        ) : (
          <p className="text-sm text-muted-foreground">{x.t('fan.chip.noBios')}</p>
        )}
      </div>
    </div>
  )
}

function Field({ id, label, help, children }: { id: string; label: string; help: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-center gap-1.5">
        <label htmlFor={id} className="text-sm font-medium">
          {label}
        </label>
        <InfoTip name={label}>
          <HelpBody title={label} text={help} />
        </InfoTip>
      </div>
      {children}
    </div>
  )
}
