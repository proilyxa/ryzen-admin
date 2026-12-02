import { CHIP_SLOPE_MAX, CHIP_START_MAX, FAN_TEMP_MAX, type ChipCurve, type FanPoint, type FanPreset, type FanStatus } from '@/lib/fan'
import type { Texts } from '@/app/texts'

const TEMP_MAX = FAN_TEMP_MAX

// Strings as in the inputs ("12,5" survives typing); id keeps React rows stable on insert/delete.
export interface CurvePoint {
  id: number
  t: string
  p: string
}

let nextId = 1
export const newPointId = () => nextId++

export function toCurvePoints(curve: FanPoint[]): CurvePoint[] {
  return curve.map((pt) => ({ id: newPointId(), t: String(pt.tempC), p: String(pt.pct) }))
}

export function parseNum(raw: string): number {
  const s = raw.trim().replace(',', '.').replace(/[−–]/g, '-')
  return s === '' ? NaN : Number(s)
}

export interface CurveCheck {
  curve: FanPoint[] | null // null = has errors
  general: string[] // errors for the whole curve (point count)
  rows: Record<number, { t?: string; p?: string }>
}

// Same rules as fan.ValidateConfig. A speed order error goes on the point lower than the previous one.
export function checkCurve(x: Texts, pts: CurvePoint[], minN: number, maxN: number): CurveCheck {
  const out: CurveCheck = { curve: null, general: [], rows: {} }
  if (pts.length < minN || pts.length > maxN) out.general.push(x.t('fan.err.count', { min: minN, max: maxN }))
  const curve: FanPoint[] = []
  let prevT = NaN
  let prevP = NaN
  pts.forEach((pt, i) => {
    const n = i + 1
    const t = parseNum(pt.t)
    const p = parseNum(pt.p)
    const row: { t?: string; p?: string } = {}
    if (!Number.isFinite(t)) row.t = x.t('fan.err.number', { n })
    else if (t < 0 || t > TEMP_MAX) row.t = x.t('fan.err.temp', { n })
    else if (Number.isFinite(prevT) && !(t > prevT)) row.t = x.t('fan.err.order', { n, prev: n - 1 })
    if (!Number.isFinite(p)) row.p = x.t('fan.err.number', { n })
    else if (p < 0 || p > 100) row.p = x.t('fan.err.pct', { n })
    else if (Number.isFinite(prevP) && p < prevP) row.p = x.t('fan.err.pctOrder', { n, prev: n - 1, v: x.withUnit(prevP, 'pct', 0) })
    if (row.t || row.p) out.rows[pt.id] = row
    if (Number.isFinite(t)) prevT = t
    if (Number.isFinite(p)) prevP = p
    curve.push({ tempC: t, pct: p })
  })
  if (!out.general.length && !Object.keys(out.rows).length) out.curve = curve
  return out
}

// Into the middle of the widest temperature gap (or after the last point if there's more room).
export function addPoint(points: CurvePoint[]): { pts: CurvePoint[]; id: number } | null {
  const ps = points.map((pt) => ({ t: parseNum(pt.t), p: parseNum(pt.p) }))
  if (ps.some((q) => !Number.isFinite(q.t) || !Number.isFinite(q.p))) return null
  let at = ps.length
  let t = 50
  let p = 50
  if (ps.length) {
    let best = TEMP_MAX - ps[ps.length - 1].t
    t = Math.round((ps[ps.length - 1].t + TEMP_MAX) / 2)
    p = ps[ps.length - 1].p
    for (let i = 1; i < ps.length; i++) {
      const gap = ps[i].t - ps[i - 1].t
      if (gap > best) {
        best = gap
        at = i
        t = Math.round((ps[i].t + ps[i - 1].t) / 2)
        // Between neighbors: keep the curve non-decreasing (also with fractional speeds after rounding).
        p = Math.min(Math.max(Math.round((ps[i].p + ps[i - 1].p) / 2), ps[i - 1].p), ps[i].p)
      }
    }
    if (ps[0].t > best) {
      at = 0
      t = Math.round(ps[0].t / 2)
      p = ps[0].p
    }
    if (best < 2 && ps[0].t < 2) return null
  }
  const id = newPointId()
  const pts = [...points.slice(0, at), { id, t: String(t), p: String(p) }, ...points.slice(at)]
  return { pts, id }
}

export interface ChipDraft {
  start: string
  slope: string
  p: [string, string, string]
}

export const toChipDraft = (c: ChipCurve): ChipDraft => ({
  start: String(c.start),
  slope: String(c.slope),
  p: [String(c.points[0]), String(c.points[1]), String(c.points[2])],
})

export interface ChipCheck {
  chip: ChipCurve | null
  errors: Partial<Record<'start' | 'slope' | 'p0' | 'p1' | 'p2', string>>
}

// Same rules as fan.ValidateConfig.
export function checkChip(x: Texts, d: ChipDraft): ChipCheck {
  const errors: ChipCheck['errors'] = {}
  const start = parseNum(d.start)
  const slope = parseNum(d.slope)
  if (!Number.isInteger(start) || start < 0 || start > CHIP_START_MAX) errors.start = x.t('fan.chip.err.start')
  if (!Number.isInteger(slope) || slope < 0 || slope > CHIP_SLOPE_MAX) errors.slope = x.t('fan.chip.err.slope')
  const pts = d.p.map(parseNum)
  pts.forEach((v, i) => {
    const k = `p${i}` as 'p0' | 'p1' | 'p2'
    if (!Number.isFinite(v) || v < 0 || v > FAN_TEMP_MAX) errors[k] = x.t('fan.chip.err.point')
    else if (i > 0 && Number.isFinite(pts[i - 1]) && !(v > pts[i - 1])) errors[k] = x.t('fan.chip.err.order')
  })
  if (Object.keys(errors).length) return { chip: null, errors }
  return { chip: { start, slope, points: [pts[0], pts[1], pts[2]] }, errors }
}


export function fanModeLabel(x: Texts, st: Pick<FanStatus, 'mode' | 'presetId'>, presets: FanPreset[] | null | undefined): string {
  const p = st.presetId ? presets?.find((q) => q.id === st.presetId) : undefined
  return p ? p.name : x.fanModeName(st.mode)
}
