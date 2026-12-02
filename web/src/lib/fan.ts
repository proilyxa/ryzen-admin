import { api } from './api'

export type FanMode = 'bios' | 'chip' | 'curve' | 'fixed'
export const FAN_MODES: FanMode[] = ['bios', 'chip', 'curve', 'fixed']
export type FanSource = 'tctl' | 'chip1' | 'chip2' | 'chip3'
export const FAN_SOURCES: FanSource[] = ['tctl', 'chip1', 'chip2', 'chip3']
export type FanFallbackReason = 'temp_unavailable' | 'write_failed'

// Bounds the server enforces (fan.ValidateConfig).
export const FAN_TEMP_MAX = 100
export const CHIP_START_MAX = 255
export const CHIP_SLOPE_MAX = 127

export interface FanPoint {
  tempC: number
  pct: number
}

export interface ChipCurve {
  start: number // PWM 0–255
  slope: number // pwmN_auto_slope units, 0–127
  points: [number, number, number] // °C, ascending
}

export interface FanConfig {
  mode: FanMode
  chip?: ChipCurve
  curve?: FanPoint[]
  source?: FanSource // absent = tctl
  fixedPct?: number
}

export interface FanActive extends FanConfig {
  presetId: string // "" = mode not set from a preset
}

export interface FanPreset extends FanConfig {
  id: string
  name: string
  fanId?: string
}

export interface FanFallback {
  reason: FanFallbackReason
  since: string
}

export interface FanStatus {
  available: boolean
  id: string // "it8613:2"
  name: string // "" = default name "Fan {channel}"
  chip: string
  channel: number
  connected: boolean
  rpm: number | null
  pct: number | null // null = the chip drives it and doesn't report speed
  maxRpm: number | null // highest RPM seen at 100 %; null = unknown yet
  mode: FanMode
  presetId: string
  tempC: number | null // null in chip modes
  source: FanSource
  fallback?: FanFallback
}

// Taken when the fan is first detected.
export interface BiosSnapshot {
  start: number
  slope: number
  point1TempC: number
  point1HystC: number
  point2TempC: number
  point3TempC: number
  channelsTemp: number
  chip: string
  channel: number
  at: string
}

export interface FanView extends FanStatus {
  active: FanActive
  bios: BiosSnapshot | null
  chipCurve: boolean
}

export interface FansState {
  fans: FanView[]
  presets: FanPreset[]
  sources: FanSource[]
  curvePointsMin: number
  curvePointsMax: number
}

export type FanChoice = { presetId: string } | { mode: 'bios' }

const enc = encodeURIComponent

export const fetchFans = () => api<FansState>('GET', '/api/fans')
export const setFanMode = (fanId: string, body: FanConfig | { presetId: string }) =>
  api<FansState>('PUT', `/api/fans/${enc(fanId)}/mode`, body)
export const renameFan = (fanId: string, name: string) => api<FansState>('PUT', `/api/fans/${enc(fanId)}`, { name })
export const createFanPreset = (name: string, fanId: string, cfg: FanConfig) =>
  api<FanPreset>('POST', '/api/fan/presets', { name, ...(fanId ? { fanId } : {}), ...normalizeConfig(cfg) })
export const renameFanPreset = (id: string, name: string) => api<FanPreset>('PUT', `/api/fan/presets/${enc(id)}`, { name })
// Where the preset is selected, the server applies the new settings right away.
export const updateFanPreset = (id: string, cfg: FanConfig) =>
  api<FanPreset>('PUT', `/api/fan/presets/${enc(id)}`, normalizeConfig(cfg))
export const deleteFanPreset = (id: string) => api<null>('DELETE', `/api/fan/presets/${enc(id)}`)

// Like Normalize on the server.
export function normalizeConfig(c: FanConfig): FanConfig {
  switch (c.mode) {
    case 'chip':
      return { mode: 'chip', chip: c.chip }
    case 'curve':
      return { mode: 'curve', curve: c.curve, source: c.source ?? 'tctl' }
    case 'fixed':
      return { mode: 'fixed', fixedPct: c.fixedPct }
    default:
      return { mode: 'bios' }
  }
}

export function sameConfig(a: FanConfig, b: FanConfig): boolean {
  return configKey(a) === configKey(b)
}

// Independent of field order in the server's JSON.
export function configKey(c: FanConfig): string {
  const n = normalizeConfig(c)
  return JSON.stringify([
    n.mode,
    n.chip ? [n.chip.start, n.chip.slope, ...n.chip.points] : null,
    n.curve ? n.curve.map((p) => [p.tempC, p.pct]) : null,
    n.source ?? null,
    n.fixedPct ?? null,
  ])
}

export const presetsFor = (presets: FanPreset[], fanId: string) => presets.filter((p) => !p.fanId || p.fanId === fanId)

// Unconnected channels aren't shown in Now.
export const connectedFans = <T extends FanStatus>(fans: T[] | null | undefined): T[] =>
  (fans ?? []).filter((f) => f.available && f.connected)

export function channelOf(id: string): number {
  const n = Number(id.split(':').pop())
  return Number.isFinite(n) ? n : 0
}

// Same as fan.Interpolate on the server.
export function interpolate(curve: FanPoint[], tempC: number): number {
  if (!curve.length) return 100
  if (tempC <= curve[0].tempC) return curve[0].pct
  for (let i = 1; i < curve.length; i++) {
    const a = curve[i - 1]
    const b = curve[i]
    if (tempC <= b.tempC) return a.pct + ((b.pct - a.pct) * (tempC - a.tempC)) / (b.tempC - a.tempC)
  }
  return curve[curve.length - 1].pct
}

export const DEFAULT_CURVE: FanPoint[] = [
  { tempC: 35, pct: 25 },
  { tempC: 55, pct: 35 },
  { tempC: 70, pct: 55 },
  { tempC: 85, pct: 100 },
]
export const DEFAULT_FIXED_PCT = 50

export function chipFromBios(b: BiosSnapshot | null): ChipCurve {
  if (!b) return { start: 64, slope: 16, points: [40, 60, 80] }
  return { start: b.start, slope: b.slope, points: [b.point1TempC, b.point2TempC, b.point3TempC] }
}

export const startPct = (start: number) => Math.round((start * 100) / CHIP_START_MAX)

// Reaching full speed only at or above this temperature counts as too late.
export const CHIP_LATE_FULL_C = 95

export type ChipRisk = 'start' | 'late'

// Only a warning: Apply and save aren't blocked. Chip model: speed = start at point 1, rises by
// slope, 100 % at point 3. 'start': start 0, the fan may stand until point 1; 'late': point 3 ≥ 95 °C.
export function chipRisks(chip: ChipCurve): ChipRisk[] {
  const out: ChipRisk[] = []
  if (chip.start === 0) out.push('start')
  if (chip.points[2] >= CHIP_LATE_FULL_C) out.push('late')
  return out
}

export function choiceLabel(choice: FanChoice, presets: FanPreset[] | null | undefined, modeName: (m: FanMode) => string): string {
  if ('presetId' in choice) return presets?.find((p) => p.id === choice.presetId)?.name ?? choice.presetId
  return modeName(choice.mode)
}
