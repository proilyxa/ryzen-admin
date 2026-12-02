import { useMemo } from 'react'
import type { ApiError, FieldError, Group, Preset } from '@/lib/api'
import type { Offsets } from '@/lib/undervolt'
import { isFreqProfile, type FreqSetting } from '@/lib/freq'
import { channelOf, type FanConfig, type FanMode, type FanPreset, type FanStatus } from '@/lib/fan'
import type { DictKey } from '@/lib/dict'
import { useI18n } from '@/lib/i18n'
import type { Catalog } from './store'

// Short option names are the same in both languages; the description is translated (pd.<key>).
export const PARAM_NAMES: Record<string, string> = {
  'stapm-limit': 'STAPM',
  'fast-limit': 'Fast PPT',
  'slow-limit': 'Slow PPT',
  'tctl-temp': 'Tctl',
  'slow-time': 'Slow PPT time',
  'stapm-time': 'STAPM time',
  'apu-slow-limit': 'APU slow PPT',
  'skin-temp-limit': 'Skin temp power',
  'apu-skin-temp': 'APU skin temp',
  'dgpu-skin-temp': 'dGPU skin temp',
  'vrm-current': 'VDD TDC',
  'vrmsoc-current': 'SoC TDC',
  'vrmmax-current': 'VDD EDC',
  'vrmsocmax-current': 'SoC EDC',
  'psi0-current': 'PSI0 VDD',
  'psi0soc-current': 'PSI0 SoC',
  'max-socclk-frequency': 'SoC clk max',
  'min-socclk-frequency': 'SoC clk min',
  'max-fclk-frequency': 'FCLK max',
  'min-fclk-frequency': 'FCLK min',
  'max-vcn': 'VCN max',
  'min-vcn': 'VCN min',
  'max-lclk': 'LCLK max',
  'min-lclk': 'LCLK min',
  'max-gfxclk': 'GFX clk max',
  'min-gfxclk': 'GFX clk min',
  'prochot-deassertion-ramp': 'PROCHOT ramp',
}

export const LIVE_OF: Record<string, 'stapmW' | 'fastW' | 'slowW' | 'tctlC'> = {
  'stapm-limit': 'stapmW',
  'fast-limit': 'fastW',
  'slow-limit': 'slowW',
  'tctl-temp': 'tctlC',
}

export const PERF_MODES = ['', 'power-saving', 'max-performance'] as const

export function failedLines(text: string): string[] {
  return String(text || '')
    .split('\n')
    .filter((l) => l.trim() !== '')
}

export function useTexts(catalog: Catalog | null) {
  const { t, locale } = useI18n()
  return useMemo(() => {
    const byKey = catalog?.byKey ?? {}
    const groups = catalog?.groups ?? []
    const nf = new Map<number, Intl.NumberFormat>()
    const num = (v: number | null | undefined, frac = 1): string => {
      if (v === null || v === undefined || !Number.isFinite(v)) return '—'
      let f = nf.get(frac)
      if (!f) {
        f = new Intl.NumberFormat(locale, { maximumFractionDigits: frac })
        nf.set(frac, f)
      }
      return f.format(v)
    }
    const unitOf = (group: Group | string) => t(('unit.' + group) as DictKey)
    // Non-breaking space so "35 W" never wraps.
    const withUnit = (v: number | null | undefined, group: Group | string, frac = 1) => {
      if (v === null || v === undefined || !Number.isFinite(v)) return '—'
      const u = unitOf(group)
      return u ? `${num(v, frac)} ${u}` : num(v, frac)
    }
    const dtf = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' })
    const fmtTime = (iso: string | null | undefined) => {
      if (!iso) return null
      const d = new Date(iso)
      return Number.isNaN(d.getTime()) ? null : dtf.format(d)
    }
    const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' })
    const fmtAgo = (iso: string | null | undefined, now: number) => {
      if (!iso) return null
      const d = new Date(iso).getTime()
      if (Number.isNaN(d)) return null
      const sec = Math.max(0, Math.round((now - d) / 1000))
      if (sec < 45) return t('time.justNow')
      const min = Math.round(sec / 60)
      if (min < 60) return rtf.format(-min, 'minute')
      const h = Math.round(min / 60)
      if (h < 24) return rtf.format(-h, 'hour')
      return rtf.format(-Math.round(h / 24), 'day')
    }
    const groupOf = (key: string): Group | undefined => byKey[key]?.group
    const paramName = (key: string) =>
      key === 'perfMode'
        ? t('perf.title')
        : key === 'freq.maxMHz' || key === 'freq.boost' || key === 'freq.profile'
          ? t(`notAccepted.${key}`)
          : (PARAM_NAMES[key] ?? key)
    const presetName = (p: Preset) => (p.builtin ? t(('preset.' + p.id) as DictKey) : p.name)

    const offset = (v: number | null | undefined) => {
      if (v === null || v === undefined || !Number.isFinite(v)) return '—'
      return v < 0 ? `\u2212${Math.abs(v)}` : String(v)
    }
    const uvValues = (o: Offsets | null | undefined) => {
      const parts: string[] = []
      if (o?.coAll !== null && o?.coAll !== undefined) parts.push(t('uv.valueAll', { v: offset(o.coAll) }))
      if (o?.coGfx !== null && o?.coGfx !== undefined) parts.push(t('uv.valueGfx', { v: offset(o.coGfx) }))
      return parts.length ? parts.join(' · ') : '—'
    }

    const fanModeName = (m: FanMode | string) =>
      m === 'bios' || m === 'chip' || m === 'curve' || m === 'fixed' ? t(`fan.mode.${m}`) : m
    const fanPresetName = (p: FanPreset) => p.name || p.id
    const fanPresetLabel = (p: FanPreset) => `${fanPresetName(p)} · ${fanModeName(p.mode)}`
    const fanName = (f: Pick<FanStatus, 'name' | 'channel'> | null | undefined, id = '') =>
      f?.name || t('fan.defaultName', { n: f?.channel ?? channelOf(id) })
    const fanDetails = (c: FanConfig): string => {
      switch (c.mode) {
        case 'chip':
          return c.chip
            ? t('fan.sum.chip', { start: c.chip.start, slope: c.chip.slope, points: c.chip.points.map((v) => num(v, 0)).join('/') })
            : ''
        case 'curve': {
          const pts = c.curve ?? []
          if (!pts.length) return ''
          const range = `${num(pts[0].tempC, 0)}–${withUnit(pts[pts.length - 1].tempC, 'temp', 0)} → ${num(pts[0].pct, 0)}–${withUnit(pts[pts.length - 1].pct, 'pct', 0)}`
          return t('fan.sum.curve', { n: pts.length, range })
        }
        case 'fixed':
          return t('fan.sum.fixed', { v: withUnit(c.fixedPct, 'pct', 0) })
        default:
          return t('fan.sum.bios')
      }
    }
    const fanSummary = (c: FanConfig) => {
      const d = fanDetails(c)
      return d ? t('fan.sum.modeWith', { mode: fanModeName(c.mode), details: d }) : fanModeName(c.mode)
    }

    const ghz = (mhz: number | null | undefined) =>
      mhz === null || mhz === undefined || !Number.isFinite(mhz) ? '—' : `${num(mhz / 1000, 2)} ${t('unit.ghz')}`
    const profileName = (p: string | null | undefined) => (isFreqProfile(p) ? t(`freq.profile.${p}`) : p || '—')
    const freqText = (f: FreqSetting | null | undefined) => {
      const parts: string[] = []
      if (f?.maxMHz !== undefined) parts.push(ghz(f.maxMHz))
      if (f?.boost !== undefined) parts.push(t(f.boost ? 'freq.boostOn' : 'freq.boostOff'))
      if (f?.profile) parts.push(profileName(f.profile))
      return parts.length ? parts.join(' · ') : '—'
    }

    // Import field "presets[2].coAll" -> preset number in the file and the field itself.
    const presetField = (field: string) => {
      const m = /^presets\[(\d+)\]\.(\w+)$/.exec(field)
      return m ? { n: Number(m[1]) + 1, field: m[2] } : null
    }

    const fieldLabel = (field: string): string => {
      // Fan curve fields: curve.2.tempC, chip.points.0, chip.start.
      const cm = /^curve\.(\d+)\.(tempC|pct)$/.exec(field)
      if (cm) return `${t('fan.mode.curve')}, ${Number(cm[1]) + 1}: ${t(cm[2] === 'pct' ? 'fan.curve.pct' : 'fan.curve.temp')}`
      const pm = /^chip\.points\.(\d)$/.exec(field)
      if (pm) return `${t('fan.mode.chip')}: ${t((['fan.chip.p1', 'fan.chip.p2', 'fan.chip.p3'] as const)[Number(pm[1])] ?? 'fan.chip.p1')}`
      const pf = presetField(field)
      if (pf) return `${t('uv.presetN', { n: pf.n })}: ${fieldLabel(pf.field)}`
      if (byKey[field] || field === 'perfMode') return paramName(field)
      if (groups.includes(field as Group)) return t(('group.' + field) as DictKey)
      switch (field) {
        case 'name':
          return t('editor.name')
        case 'warnPowerW':
          return t('settings.warn')
        case 'reconcileSec':
          return t('settings.interval')
        case 'benchStopTempC':
          return t('settings.benchStop')
        case 'lang':
          return t('settings.lang')
        case 'maxMHz':
        case 'freq.maxMHz':
          return t('freq.ceiling')
        case 'boost':
        case 'freq.boost':
          return t('freq.boost')
        case 'profile':
        case 'freq.profile':
          return t('freq.profile')
        case 'freq':
          return t('freq.link.label')
        case 'coAll':
          return t('uv.coAll')
        case 'coGfx':
          return t('uv.coGfx')
        case 'durationSec':
          return t('uv.duration')
        case 'source':
          return t('fan.sensor')
        case 'fixedPct':
          return t('fan.mode.fixed')
        case 'fans':
          return t('fan.link.label')
        case 'mode':
          return t('fan.modes.title')
        case 'curve':
          return t('fan.mode.curve')
        case 'chip':
          return t('fan.mode.chip')
        case 'chip.start':
          return `${t('fan.mode.chip')}: ${t('fan.chip.start')}`
        case 'chip.slope':
          return `${t('fan.mode.chip')}: ${t('fan.chip.slope')}`
        default:
          return field
      }
    }

    const fieldErrText = (fe: FieldError): string => {
      const pf = presetField(fe.field)
      if (pf) return fieldErrText({ ...fe, field: pf.field })
      if (fe.code === 'no_temperature') return t('bench.err.no_temperature')
      if (fe.code === 'not_ascending') return t(/^curve\.\d+\.pct$/.test(fe.field) ? 'fan.curve.err.pctOrder' : 'fan.chip.err.order')
      if (fe.code === 'unsupported') return t('err.unsupported')
      if (fe.code === 'unavailable') return t('err.freq_unavailable')
      if ((fe.field === 'maxMHz' || fe.field === 'freq.maxMHz') && fe.code === 'out_of_range')
        return t('err.range', { min: num(fe.min, 0), max: num(fe.max, 0), unit: unitOf('freq') }).trim()
      if (fe.field === 'curve' && fe.code === 'invalid') return t('fan.err.count', { min: fe.min ?? 2, max: fe.max ?? 16 })
      if (/^(curve\.|chip\.|fixedPct)/.test(fe.field) && fe.code === 'out_of_range')
        return t('err.range', { min: num(fe.min, 0), max: num(fe.max, 0), unit: '' }).trim()
      if (fe.field === 'undervolt' && fe.code === 'empty') return t('uv.err.empty')
      if (fe.field === 'undervolt' && fe.code === 'out_of_range') return t('err.boundsUv', { min: offset(fe.min), max: offset(fe.max) })
      if ((fe.field === 'coAll' || fe.field === 'coGfx') && fe.code === 'out_of_range')
        return t('err.rangeUv', { min: offset(fe.min), max: offset(fe.max) })
      if (fe.field === 'durationSec') return t('uv.err.duration')
      if (fe.code === 'nan') return t('err.number')
      if (fe.code === 'int') return t('err.integer')
      if (fe.code === 'empty') return t('err.empty')
      const range = (unit: string) => t('err.range', { min: num(fe.min, 2), max: num(fe.max, 2), unit }).trim()
      const def = byKey[fe.field]
      if (def) {
        if (fe.code === 'out_of_range') return range(unitOf(def.group))
        if (fe.code === 'above_cap') return t('cap.above', { v: withUnit(fe.max, def.group, 2) })
        if (fe.code === 'unknown') return t('err.unknownKey')
        return t('err.invalid')
      }
      if (groups.includes(fe.field as Group)) {
        if (fe.code === 'out_of_range') return t('err.boundsCeil', { max: num(fe.max), unit: unitOf(fe.field) }).trim()
        if (fe.code === 'invalid') return t('err.boundsOrder')
        return t('err.invalid')
      }
      switch (fe.field) {
        case 'warnPowerW':
          return t('err.boundsCeil', { max: num(fe.max), unit: unitOf('power') })
        case 'reconcileSec':
          return t('err.atLeast', { min: num(fe.min), unit: unitOf('time') }).trim()
        case 'benchStopTempC':
          return range(unitOf('temp'))
        case 'name':
          return t('err.name', { min: fe.min || 1, max: fe.max || catalog?.nameMax || 40 })
        default:
          return t('err.invalid')
      }
    }

    const errorText = (e: ApiError): string => {
      const code = e?.code || 'internal'
      switch (code) {
        case 'adjuster':
          return t('err.adjuster', { message: e.body.message || '' })
        case 'fan_write':
          return t('err.fan_write', { message: e.body.message || '' })
        case 'fan_unavailable':
          return t('err.fan_unavailable')
        case 'freq_write':
          return t('err.freq_write', { message: e.body.message || '' })
        case 'freq_unavailable':
          return t('err.freq_unavailable')
        case 'validation': {
          const fields = e.body.fields || []
          if (!fields.length) return t('err.validation')
          if (fields.some((f) => f.code === 'no_temperature')) return t('bench.err.no_temperature')
          return (
            t('err.validation') +
            ': ' +
            fields
              .map((fe) => (fe.code === 'empty' ? fieldErrText(fe) : `${fieldLabel(fe.field)} — ${fieldErrText(fe)}`))
              .join('; ')
          )
        }
        case 'network':
        case 'bad_request':
        case 'needs_confirm':
        case 'not_found':
        case 'builtin':
        case 'name_taken':
        case 'internal':
        case 'unsupported_media_type':
        case 'not_verified':
        case 'bad_file':
        case 'factory_unknown':
          return t(('err.' + code) as DictKey)
        case 'bench_running':
        case 'stress_ng_missing':
          return t(('bench.err.' + code) as DictKey)
        default:
          return t('err.internal')
      }
    }

    return {
      t,
      num,
      unitOf,
      withUnit,
      groupOf,
      fmtTime,
      fmtAgo,
      paramName,
      presetName,
      fieldLabel,
      fieldErrText,
      errorText,
      offset,
      uvValues,
      fanModeName,
      fanPresetName,
      fanPresetLabel,
      fanName,
      fanDetails,
      fanSummary,
      ghz,
      profileName,
      freqText,
    }
  }, [t, locale, catalog])
}

export type Texts = ReturnType<typeof useTexts>
