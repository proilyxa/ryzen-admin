import { api } from './api'

export type FreqProfile = 'performance' | 'balance' | 'saving' | 'max-saving'
export const FREQ_PROFILES: FreqProfile[] = ['performance', 'balance', 'saving', 'max-saving']

// A missing field means leave it alone.
export interface FreqSetting {
  maxMHz?: number
  boost?: boolean
  profile?: FreqProfile
}

export interface FreqDefaults extends FreqSetting {
  bootId: string
  at: string
}

export interface FreqState {
  available: boolean
  driver?: string
  policies: number
  minMHz: number // lower bound for max frequency (lowest_nonlinear, else cpuinfo_min)
  maxMHz: number // frequency with boost
  ceilingMHz: number // scaling_max_freq
  curMHz: number | null
  boost: boolean | null // null = no boost
  governor: string
  epp: string
  profile: FreqProfile | '' // '' = matches none of the four profiles
  profiles: FreqProfile[]
  setting: FreqSetting // {} = the service doesn't manage frequency
  managed: boolean
  defaults: FreqDefaults | null
  mismatch: string[]
}

export const fetchFreq = () => api<FreqState>('GET', '/api/freq')
export const applyFreq = (s: FreqSetting) => api<FreqState>('PUT', '/api/freq', s)
export const resetFreq = () => api<FreqState>('POST', '/api/freq/reset', {})

export const isFreqProfile = (v: unknown): v is FreqProfile => FREQ_PROFILES.includes(v as FreqProfile)

export const hasFreq = (f: FreqSetting | null | undefined): f is FreqSetting =>
  !!f && (f.maxMHz !== undefined || f.boost !== undefined || f.profile !== undefined)

// Max frequency compared within 0.5 MHz.
export function sameFreq(a: FreqSetting | null | undefined, b: FreqSetting | null | undefined): boolean {
  if (!a || !b) return !a === !b
  const m = (v?: number) => (v === undefined ? NaN : v)
  const eqM = a.maxMHz === undefined ? b.maxMHz === undefined : b.maxMHz !== undefined && Math.abs(m(a.maxMHz) - m(b.maxMHz)) < 0.5
  return eqM && a.boost === b.boost && (a.profile ?? '') === (b.profile ?? '')
}
