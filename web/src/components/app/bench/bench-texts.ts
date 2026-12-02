import { useMemo } from 'react'
import type { ApiError, Preset } from '@/lib/api'
import type { BenchChange, BenchLimits, BenchLoad, BenchThreads, ChangeKind, ScoreUnit, StopReason } from '@/lib/bench'
import { BENCH_MIN_SEC, changeKinds } from '@/lib/bench'
import { FACTORY_ID } from '@/lib/factory'
import { useI18n } from '@/lib/i18n'
import type { Texts } from '@/app/texts'

export function useBenchTexts(x: Texts, presets: Preset[]) {
  const { locale } = useI18n()
  return useMemo(() => {
    const t = x.t
    const two = (n: number) => String(n).padStart(2, '0')

    // 75 → «1:15», 3725 → «1:02:05».
    const clock = (sec: number | null | undefined) => {
      if (sec === null || sec === undefined || !Number.isFinite(sec)) return '—'
      const s = Math.max(0, Math.round(sec))
      const h = Math.floor(s / 3600)
      const m = Math.floor((s % 3600) / 60)
      return h ? `${h}:${two(m)}:${two(s % 60)}` : `${m}:${two(s % 60)}`
    }

    const modeName = (mode: string) => {
      if (mode === 'none') return t('mode.noneShort')
      if (mode === 'manual') return t('mode.manual')
      if (mode === FACTORY_ID) return t('preset.factory')
      const p = presets.find((p) => p.id === mode)
      if (p) return x.presetName(p)
      if (mode === 'eco' || mode === 'balance' || mode === 'performance') return t(`preset.${mode}`)
      return mode
    }

    const modeShort = modeName

    const loadName = (l: BenchLoad) => (l === 'stress-ng' ? 'stress-ng' : t('bench.load.builtin'))
    const threadsName = (th: BenchThreads, workers?: number) =>
      th === 'one' ? t('bench.threads.oneShort') : workers ? t('bench.threads.allN', { n: workers }) : t('bench.threads.all')
    const reasonName = (r: StopReason) => t(`bench.reason.${r}`)

    const compact = new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 2 })
    const scoreNum = (v: number | null | undefined) =>
      v === null || v === undefined || !Number.isFinite(v) ? '—' : v >= 10000 ? compact.format(v) : x.num(v, 1)
    const scoreUnit = (u: ScoreUnit) => (u === 'bogo ops/s' ? 'bogo ops/s' : t('bench.score.ops'))

    // "25 / 35 / 30 W · 90 °C": STAPM / Fast / Slow and the Tctl limit.
    const limitsText = (l: BenchLimits | null | undefined) => {
      if (!l) return t('bench.noLimits')
      const p = [l['stapm-limit'], l['fast-limit'], l['slow-limit']]
      const parts: string[] = []
      // Non-breaking spaces so "35 W" and "25 / 35" never wrap.
      if (p.some((v) => v !== undefined)) parts.push(`${p.map((v) => x.num(v, 1)).join('\u00a0/ ')}\u00a0${x.unitOf('power')}`)
      if (l['tctl-temp'] !== undefined) parts.push(x.withUnit(l['tctl-temp'], 'temp', 0))
      return parts.length ? parts.join(' · ') : t('bench.noLimits')
    }

    const errorText = (e: ApiError) => {
      switch (e.code) {
        case 'bench_running':
          return t('bench.err.bench_running')
        case 'stress_ng_missing':
          return t('bench.err.stress_ng_missing')
        case 'no_temperature':
          return t('bench.err.no_temperature')
        case 'validation': {
          const fields = e.body.fields ?? []
          if (!fields.length) return t('err.validation')
          // Unreadable Tctl isn't an input error: the start is refused because auto-stop can't work.
          if (fields.some((f) => f.code === 'no_temperature')) return t('bench.err.no_temperature')
          const msg = fields.map((f) =>
            f.field === 'durationSec'
              ? t('bench.err.duration', { min: BENCH_MIN_SEC })
              : f.field === 'load'
                ? t('bench.err.load')
                : f.field === 'threads'
                  ? t('bench.err.threads')
                  : x.fieldErrText(f),
          )
          return `${t('err.validation')}: ${msg.join('; ')}`
        }
        default:
          return x.errorText(e)
      }
    }

    const runErrorText = (err: string) => (err === 'no_temperature' ? t('bench.runErr.no_temperature') : err)

    const kindName = (k: Exclude<ChangeKind, 'mode'>) => t(`bench.changed.${k}`)
    const changeLabel = (prev: BenchChange, next: BenchChange) => {
      const kinds = changeKinds(prev, next)
      if (kinds.includes('mode') || !kinds.length) return modeName(next.mode)
      return kindName(kinds[0] as Exclude<ChangeKind, 'mode'>)
    }

    // "mode changed: A -> B" or "changed: limits"; null = no changes.
    const changedText = (changes: BenchChange[]) => {
      if (changes.length < 2) return null
      const path: string[] = []
      for (const c of changes) if (path[path.length - 1] !== c.mode) path.push(c.mode)
      if (path.length > 1) return t('bench.changed.mode', { path: path.map(modeName).join(' → ') })
      const kinds = new Set<ChangeKind>()
      for (let i = 1; i < changes.length; i++) for (const k of changeKinds(changes[i - 1], changes[i])) kinds.add(k)
      kinds.delete('mode')
      const what = [...kinds].map((k) => kindName(k as Exclude<ChangeKind, 'mode'>))
      return t('bench.changed.what', { what: what.length ? what.join(', ') : t('bench.changed.limits') })
    }

    return {
      clock,
      modeName,
      modeShort,
      loadName,
      threadsName,
      reasonName,
      scoreNum,
      scoreUnit,
      limitsText,
      errorText,
      runErrorText,
      changeLabel,
      changedText,
    }
  }, [x, presets, locale])
}

export type BenchTexts = ReturnType<typeof useBenchTexts>
