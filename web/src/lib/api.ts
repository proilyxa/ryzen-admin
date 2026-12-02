import type { FanChoice, FanStatus } from './fan'
import type { FreqSetting } from './freq'

export type Group = 'power' | 'temp' | 'current' | 'time' | 'freq' | 'ramp' | 'undervolt'
export type PerfMode = '' | 'power-saving' | 'max-performance'

export interface Def {
  key: string
  group: Group
  main: boolean
}

export interface Range {
  min: number
  max: number
}

export interface Bounds {
  groups: Partial<Record<Group, Range>>
  warnPowerW: number
}

export interface Defs {
  defs: Def[]
  undervoltDefs: Def[] // set-coall, set-cogfx: not manual input options
  groups: Group[]
  ceiling: Partial<Record<Group, number>>
  floor: Partial<Record<Group, number>> // lower bound for groups below zero (undervolt)
  defaultBounds: Bounds
  nameMax: number
}

export interface LimitSet {
  values: Record<string, number>
  perfMode: PerfMode
}

export interface Live {
  stapmW: number | null
  fastW: number | null
  slowW: number | null
  tctlC: number | null
}

export interface Active {
  kind: 'none' | 'preset' | 'manual'
  presetId?: string
}

// Learned by the service (ryzenadj accepted, the CPU holds less) or set manually.
export interface FirmwareCap {
  value: number
  source: 'learned' | 'manual'
  at: string | null // null for entries migrated from the old format
}

// Read via --info on the first start after a host boot, before the first apply.
export interface Factory {
  values: Record<string, number>
  bootId: string
  at: string
}

export interface Warning {
  key: string
  factory?: number
  threshold: number
}

export interface Status {
  available: boolean
  error?: string
  fake: boolean
  family: string
  actual: Record<string, number> | null
  live: Live
  desired: LimitSet | null
  mismatch: string[] | null
  capped: Record<string, number> | null // key -> value the CPU actually holds
  firmwareCaps: Record<string, FirmwareCap> | null
  active: Active
  appliedAt: string | null
  restoredAt: string | null
  notAccepted: NotAccepted[] | null // [] = all applied
  manual: LimitSet
  factory: Factory | null // null = not read yet (read on the next host boot)
  factorySet: LimitSet | null // what Restore factory applies; null = factory values not read
  fans?: FanStatus[]
  fanDriverMissing?: boolean // hwmon lists no fans though the service knows them: it87 driver not loaded
}

export interface NotAccepted {
  key: string // ryzenadj option or freq.maxMHz | freq.boost | freq.profile
  requested: number
  actual: number
  since: string
  requestedText?: string
  actualText?: string
}

export interface Preset {
  id: string
  name: string
  builtin: boolean
  set: LimitSet
  fans?: Record<string, FanChoice> // missing channel = left as is
  freq?: FreqSetting // absent = unchanged
}

export interface Settings {
  lang: 'ru' | 'en'
  bounds: Bounds
  reconcileEnabled: boolean
  reconcileSec: number
  benchStopTempC: number
}

export interface ApplyOutcome {
  failed: Record<string, string> | null
  mismatch: string[] | null
  capped: Record<string, number> | null // accepted but clamped by firmware: key -> actual
}

export interface FieldError {
  field: string
  code: string // out_of_range | unknown | invalid | empty | above_cap | nan (client only)
  min?: number
  max?: number
}

export interface ErrorBody {
  code?: string
  fields?: FieldError[]
  keys?: string[]
  warnings?: Warning[]
  message?: string
}

export class ApiError extends Error {
  code: string
  body: ErrorBody
  status: number

  constructor(code: string, body?: ErrorBody, status = 0) {
    super(code)
    this.code = code
    this.body = body ?? {}
    this.status = status
  }
}

const GET_TIMEOUT_MS = 10_000

export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = { method, headers: {} }
  // A stuck GET would hold the in-flight flag and freeze the page.
  if (method === 'GET') init.signal = AbortSignal.timeout(GET_TIMEOUT_MS)
  // Mutating requests need application/json even without a body (server CSRF check).
  if (method !== 'GET' && method !== 'HEAD') {
    init.headers = { 'Content-Type': 'application/json' }
  }
  if (body !== undefined) init.body = JSON.stringify(body)
  let res: Response
  try {
    res = await fetch(path, init)
  } catch {
    throw new ApiError('network')
  }
  if (res.status === 204) return null as T
  let data: unknown = null
  try {
    data = await res.json()
  } catch {
  }
  if (!res.ok) {
    const err = ((data as { error?: ErrorBody } | null)?.error ?? {}) as ErrorBody
    throw new ApiError(err.code || 'internal', err, res.status)
  }
  return data as T
}

export function asApiError(e: unknown): ApiError {
  return e instanceof ApiError ? e : new ApiError('internal')
}
