import { api } from './api'
import type { Offsets } from './undervolt'
import { sameFreq, type FreqSetting } from './freq'

export type BenchLoad = 'builtin' | 'stress-ng'
export type BenchThreads = 'all' | 'one'
export type StopReason = 'completed' | 'stopped' | 'overheat' | 'error'
export type ScoreUnit = 'ops/s' | 'bogo ops/s'

export const BENCH_LIMIT_KEYS = ['stapm-limit', 'fast-limit', 'slow-limit', 'tctl-temp'] as const
export type BenchLimits = Partial<Record<(typeof BENCH_LIMIT_KEYS)[number], number>>

// Duration bounds the server enforces (bench.MinDurationSec / MaxDurationSec).
export const BENCH_MIN_SEC = 10
// The upper one only guards against overflow (365 days); it is not a real limit.
export const BENCH_MAX_SEC = 365 * 24 * 3600

export interface BenchRequest {
  load: BenchLoad
  threads: BenchThreads
  durationSec: number
}

export interface BenchRun {
  id: string
  startedAt: string
  load: BenchLoad
  threads: BenchThreads
  workers: number
  durationSec: number
  mode: string // preset id | manual | none
  limits: BenchLimits
  stopTempC: number
  fake: boolean
  undervolt: Offsets | null
  freq?: FreqSetting | null // freq at start; null = no cpufreq
  changes?: BenchChange[] // the first is the start; absent from older servers
}

export interface BenchFanMode {
  id: string
  mode: string
  presetId?: string
}

// The first change is the start (t = 0).
export interface BenchChange {
  t: number
  mode: string
  limits: BenchLimits
  undervolt?: Offsets | null
  fans?: BenchFanMode[]
  freq?: FreqSetting // absent = no cpufreq
}

export interface BenchSegment {
  from: number
  to: number
  mode: string
  limits: BenchLimits
  avgPowerW: number | null
  avgTctlC: number | null
  avgFreqMHz: number | null
  score: number | null // average score/s; null for stress-ng
}

export interface BenchSample {
  t: number
  stapmW: number | null
  fastW: number | null
  slowW: number | null
  tctlC: number | null
  freqMHz: number | null
  rate: number | null // null for stress-ng
  fanRPM?: number | null // legacy: first connected fan; null = no fan
  fanPct?: number | null
  fans?: BenchFanSample[]
}

export interface BenchFanSample {
  id: string
  rpm: number | null
  pct: number | null
}

export interface BenchFanSummary {
  id: string
  avgRpm: number | null
  maxRpm: number | null
}

export interface BenchSummary {
  id: string
  startedAt: string
  durationSec: number
  load: BenchLoad
  threads: BenchThreads
  workers: number
  mode: string
  limits: BenchLimits
  avgPowerW: number
  peakPowerW: number
  maxTctlC: number
  avgFreqMHz: number | null
  score: number
  scoreUnit: ScoreUnit
  stopReason: StopReason
  error?: string
  undervolt?: Offsets | null // absent = none sent (or an old record)
  avgFanRPM?: number | null // null = no fan (or an old record)
  maxFanRPM?: number | null
  fans?: BenchFanSummary[] // absent in old records
  freq?: FreqSetting // absent = no cpufreq or an old record
  changes?: BenchChange[] // the first is the start; absent in old records
  segments?: BenchSegment[] // only if there were changes
}

export interface BenchState {
  running: boolean
  run: BenchRun | null
  elapsedSec: number
  samples: BenchSample[]
  next: number
  summary: BenchSummary | null
  stressNgAvailable: boolean
  history: BenchSummary[]
}

export const fetchBench = (since: number) => api<BenchState>('GET', `/api/bench?since=${since}`)
export const startBench = (req: BenchRequest) => api<BenchRun>('POST', '/api/bench/start', req)
export const stopBench = (since: number) => api<BenchState>('POST', `/api/bench/stop?since=${since}`, {})
// seen = newest summary the user has seen: the server keeps runs that finished later.
export const clearBenchHistory = (seen?: string) =>
  api<null>('DELETE', '/api/bench/history' + (seen ? '?seen=' + encodeURIComponent(seen) : ''))

export function sampleFans(s: BenchSample): BenchFanSample[] {
  if (s.fans?.length) return s.fans
  return s.fanRPM !== null && s.fanRPM !== undefined ? [{ id: '', rpm: s.fanRPM, pct: s.fanPct ?? null }] : []
}

export function summaryFans(s: BenchSummary): BenchFanSummary[] {
  if (s.fans?.length) return s.fans
  return s.avgFanRPM !== null && s.avgFanRPM !== undefined ? [{ id: '', avgRpm: s.avgFanRPM, maxRpm: s.maxFanRPM ?? null }] : []
}

// Old records get a single event built from the start mode and limits.
export function changesOf(r: Pick<BenchRun, 'mode' | 'limits' | 'changes'> & { undervolt?: Offsets | null; freq?: FreqSetting | null }): BenchChange[] {
  return r.changes?.length ? r.changes : [{ t: 0, mode: r.mode, limits: r.limits, undervolt: r.undervolt ?? null, freq: r.freq ?? undefined }]
}

export type ChangeKind = 'mode' | 'limits' | 'undervolt' | 'fans' | 'freq'

export function changeKinds(prev: BenchChange, next: BenchChange): ChangeKind[] {
  const out: ChangeKind[] = []
  if (prev.mode !== next.mode) out.push('mode')
  if (BENCH_LIMIT_KEYS.some((k) => Math.abs((prev.limits[k] ?? NaN) - (next.limits[k] ?? NaN)) > 0.05)) out.push('limits')
  const uv = (c: BenchChange) => `${c.undervolt?.coAll ?? 0}/${c.undervolt?.coGfx ?? 0}`
  if (uv(prev) !== uv(next)) out.push('undervolt')
  const fans = (c: BenchChange) => JSON.stringify((c.fans ?? []).map((f) => [f.id, f.mode, f.presetId ?? '']))
  if (fans(prev) !== fans(next)) out.push('fans')
  if (!sameFreq(prev.freq, next.freq)) out.push('freq')
  return out
}
