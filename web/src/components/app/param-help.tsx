import type { DictKey } from '@/lib/dict'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { HelpBody, InfoTip } from './info-tip'

export function ParamHelp({ paramKey }: { paramKey: string }) {
  const { catalog, bounds } = useApp()
  const x = useTexts(catalog)
  const name = x.paramName(paramKey)
  const title = `${name} — ${x.t(('pd.' + paramKey) as DictKey)}`
  if (paramKey === 'perfMode') {
    return (
      <InfoTip name={name}>
        <HelpBody title={title} text={x.t('help.perfMode')} />
      </InfoTip>
    )
  }
  const def = catalog?.byKey[paramKey]
  const meta: string[] = []
  if (def) {
    const unit = x.unitOf(def.group)
    const r = bounds?.groups[def.group]
    if (r) {
      meta.push(
        unit
          ? x.t('help.range', { min: x.num(r.min, 2), max: x.num(r.max, 2), unit })
          : x.t('help.rangeNoUnit', { min: x.num(r.min, 2), max: x.num(r.max, 2) }),
      )
    } else if (unit) meta.push(x.t('help.unit', { unit }))
    meta.push(x.t('help.empty'))
  }
  return (
    <InfoTip name={name}>
      <HelpBody
        title={title}
        text={x.t(('help.' + paramKey) as DictKey)}
        note={def?.group === 'freq' ? x.t('help.freqNote') : undefined}
        meta={meta}
      />
    </InfoTip>
  )
}
