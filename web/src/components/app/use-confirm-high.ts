import { useCallback } from 'react'
import type { LimitSet, Warning } from '@/lib/api'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { useConfirm } from './confirm'
import type { WarnInfo } from './set-form'

export function fromServerWarnings(ws: Warning[] | undefined): WarnInfo[] {
  return (ws ?? []).map((w) => ({ key: w.key, threshold: w.factory ?? w.threshold, factory: w.factory !== undefined }))
}

// Until factory values are read, power is checked against the general threshold.
export function useConfirmHigh() {
  const { catalog } = useApp()
  const x = useTexts(catalog)
  const confirm = useConfirm()
  return useCallback(
    (warns: WarnInfo[], set: LimitSet, mode: 'apply' | 'save') => {
      const anyFactory = warns.some((w) => w.factory)
      const groupOf = (k: string) => catalog?.byKey[k]?.group ?? 'power'
      return confirm({
        title: x.t(anyFactory ? 'confirm.high.titleFactory' : 'confirm.high.title'),
        text: x.t(anyFactory ? 'confirm.high.text' : 'confirm.high.textPower'),
        items: warns.map((w) =>
          x.t(w.factory ? 'confirm.high.itemFactory' : 'confirm.high.itemPower', {
            name: x.paramName(w.key),
            v: x.withUnit(set.values[w.key], groupOf(w.key)),
            f: x.withUnit(w.threshold, groupOf(w.key), 0),
          }),
        ),
        ok: x.t(mode === 'save' ? 'confirm.high.save' : 'confirm.high.apply'),
        danger: true,
      })
    },
    [confirm, x, catalog],
  )
}
