import { api, ApiError } from './api'
import type { BenchLoad, BenchRun } from './bench'

export interface Offsets {
  coAll: number | null
  coGfx: number | null
}

// verifiedAt: null if never tested or the date is unknown.
export interface SavedOffsets extends Offsets {
  verified: boolean
  verifiedAt: string | null
}

export interface UndervoltTrial extends Offsets {
  startedAt: string
  verifiedAt?: string
}

export interface UndervoltCrash extends Offsets {
  at: string
  verified?: boolean // the run passed but Save wasn't pressed
  // 'apply': crashed after Apply and save that ryzenadj accepted partly or didn't answer, so part
  // of the offset may have reached the CPU. Absent: crashed during Test.
  source?: 'apply'
}

export interface UndervoltPreset extends Offsets {
  id: string
  name: string
  verifiedAt: string | null
}

export type UndervoltStatus = 'none' | 'testing' | 'verified' | 'unverified'
export type UndervoltReason = 'stopped' | 'overheat' | 'error' | 'refused' | 'adjuster' | 'restarted'

export interface UndervoltState {
  saved: SavedOffsets | null
  trial: UndervoltTrial | null
  status: UndervoltStatus
  reason?: UndervoltReason
  runId?: string
  lastCrash: UndervoltCrash | null
  // Saved offset crashed the host at boot; suspended until Apply again or Reset.
  savedCrash: UndervoltCrash | null
  lastSent: Offsets | null
  lastSentAt: string | null
  // false: lastSent is from a previous boot and may not be on the CPU now.
  sentSinceStart: boolean
  presets: UndervoltPreset[]
}

export interface UndervoltOutcome {
  failed: Record<string, string> | null
  run: BenchRun | null
  undervolt: UndervoltState
}

// Test durations, minutes (the server accepts from 60 s).
export const UV_DURATIONS_MIN = [1, 5, 15] as const
export const UV_DEFAULT_MIN = 5

export interface UndervoltTestRequest {
  coAll: number | null
  coGfx: number | null
  durationSec: number
  load?: BenchLoad // empty: the server uses stress-ng if present, else the built-in load
}

export const fetchUndervolt = () => api<UndervoltState>('GET', '/api/undervolt')
export const testUndervolt = (req: UndervoltTestRequest) => api<UndervoltOutcome>('POST', '/api/undervolt/test', req)
export const saveUndervolt = () => api<UndervoltState>('POST', '/api/undervolt/save', {})
// Without confirmed the server returns 409 needs_confirm.
export const applyUndervolt = (o: Offsets, confirmed: boolean) =>
  api<UndervoltOutcome>('POST', '/api/undervolt/apply', { coAll: o.coAll, coGfx: o.coGfx, confirmed })
export const resetUndervolt = () => api<UndervoltOutcome>('POST', '/api/undervolt/reset', {})
export const reapplyUndervolt = () => api<UndervoltOutcome>('POST', '/api/undervolt/reapply', {})
export const dismissCrash = () => api<UndervoltState>('POST', '/api/undervolt/dismiss-crash', {})
export const createUvPreset = (name: string, o: Offsets) =>
  api<UndervoltPreset>('POST', '/api/undervolt/presets', { name, coAll: o.coAll, coGfx: o.coGfx })
export const renameUvPreset = (id: string, name: string) =>
  api<UndervoltPreset>('PUT', `/api/undervolt/presets/${encodeURIComponent(id)}`, { name })
export const deleteUvPreset = (id: string) => api<null>('DELETE', `/api/undervolt/presets/${encodeURIComponent(id)}`)
// Untested presets and savedCrash values need confirmed (else 409 needs_confirm).
export const applyUvPreset = (id: string, confirmed = false) =>
  api<UndervoltOutcome>('POST', `/api/undervolt/presets/${encodeURIComponent(id)}/apply`, { confirmed })
export const UV_EXPORT_URL = '/api/undervolt/presets/export'

// Non-JSON gets the same error as from the server (bad_file).
export async function importUvPresets(text: string): Promise<{ added: number }> {
  let body: unknown
  try {
    body = JSON.parse(text)
  } catch {
    throw new ApiError('bad_file', { code: 'bad_file' }, 400)
  }
  return api<{ added: number }>('POST', '/api/undervolt/presets/import', body)
}

export const sameOffsets = (a: Offsets | null | undefined, b: Offsets | null | undefined) =>
  !!a && !!b && (a.coAll ?? null) === (b.coAll ?? null) && (a.coGfx ?? null) === (b.coGfx ?? null)

// Mirrors the server on save: a verified trial, the saved values, or presets with the same values.
export function knownVerification(u: UndervoltState, o: Offsets): { verified: boolean; at: string | null } {
  let verified = false
  let at: string | null = null
  const add = (t: string | null | undefined) => {
    verified = true
    if (t && (!at || Date.parse(t) > Date.parse(at))) at = t
  }
  if (u.trial?.verifiedAt && sameOffsets(u.trial, o)) add(u.trial.verifiedAt)
  if (u.saved?.verified && sameOffsets(u.saved, o)) add(u.saved.verifiedAt)
  for (const p of u.presets) if (p.verifiedAt && sameOffsets(p, o)) add(p.verifiedAt)
  return { verified, at }
}

export const UV_CRASH_STEP = 5

export const easeOffsets = (o: Offsets): Offsets => {
  const ease = (v: number | null) => (v === null ? null : Math.min(0, v + UV_CRASH_STEP))
  return { coAll: ease(o.coAll ?? null), coGfx: ease(o.coGfx ?? null) }
}

// Empty = not set; accepts −, – and -; integers only.
export function parseOffset(raw: string): { value: number | null; ok: boolean } {
  const s = raw.trim().replace(/[−–]/g, '-')
  if (s === '') return { value: null, ok: true }
  if (!/^[-+]?\d+$/.test(s)) return { value: null, ok: false }
  return { value: Number(s), ok: true }
}
