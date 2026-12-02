import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { api, asApiError, type Bounds, type Def, type Defs, type Group, type Preset, type Settings, type Status } from '@/lib/api'
import { FACTORY_ID } from '@/lib/factory'
import { fetchUndervolt, type UndervoltState } from '@/lib/undervolt'
import { fetchFans, type FansState } from '@/lib/fan'
import { fetchFreq, type FreqState } from '@/lib/freq'
import { useI18n } from '@/lib/i18n'
import { useTexts } from './texts'
import type { Report } from '@/components/app/apply-report'

const POLL_MS = 2000
const DEFS_RETRY_MS = 2000

export interface Catalog {
  defs: Def[]
  byKey: Record<string, Def>
  mainKeys: string[]
  advGroups: Group[]
  groups: Group[]
  ceiling: Partial<Record<Group, number>>
  floor: Partial<Record<Group, number>>
  undervoltDefs: Def[]
  defaultBounds: Bounds
  nameMax: number
}

function toCatalog(d: Defs): Catalog {
  const advGroups: Group[] = []
  for (const x of d.defs) if (!x.main && !advGroups.includes(x.group)) advGroups.push(x.group)
  return {
    defs: d.defs,
    byKey: Object.fromEntries(d.defs.map((x) => [x.key, x])),
    mainKeys: d.defs.filter((x) => x.main).map((x) => x.key),
    advGroups,
    groups: d.groups,
    ceiling: d.ceiling,
    floor: d.floor ?? {},
    undervoltDefs: d.undervoltDefs ?? [],
    defaultBounds: d.defaultBounds,
    nameMax: d.nameMax,
  }
}

interface AppState {
  catalog: Catalog | null
  settings: Settings | null
  setSettings: (s: Settings) => void
  presets: Preset[]
  loadPresets: () => Promise<void>
  status: Status | null
  setStatus: (s: Status) => void
  refreshStatus: () => Promise<Status | null>
  online: boolean
  applying: boolean
  setApplying: (on: boolean) => void
  bounds: Bounds | null
  // Only the latest report is kept, so two contradicting ones never coexist.
  report: PlacedReport | null
  setReport: (where: ReportPlace, r: Report | null) => void
  undervolt: UndervoltState | null
  setUndervolt: (u: UndervoltState) => void
  refreshUndervolt: () => Promise<void>
  // Live fan readings are in status.fans.
  fans: FansState | null
  setFans: (f: FansState) => void
  refreshFans: () => Promise<void>
  freq: FreqState | null
  setFreq: (f: FreqState) => void
  refreshFreq: () => Promise<void>
  // Until then tabs show skeletons so the page doesn't jump.
  booted: boolean
}

export type ReportPlace = 'presets' | 'manual'
export interface PlacedReport {
  where: ReportPlace
  report: Report
}

const Ctx = createContext<AppState | null>(null)

export function AppProvider({ children }: { children: ReactNode }) {
  const { lang, setLang } = useI18n()
  const [catalog, setCatalog] = useState<Catalog | null>(null)
  const [settings, setSettings] = useState<Settings | null>(null)
  const [presets, setPresets] = useState<Preset[]>([])
  const [status, setStatus] = useState<Status | null>(null)
  const [online, setOnline] = useState(true)
  const [applying, setApplying] = useState(false)
  const [report, setPlaced] = useState<PlacedReport | null>(null)
  const [undervolt, setUndervolt] = useState<UndervoltState | null>(null)
  const [fans, setFans] = useState<FansState | null>(null)
  const [freq, setFreq] = useState<FreqState | null>(null)
  const [booted, setBooted] = useState(false)
  const setReport = useCallback((where: ReportPlace, r: Report | null) => {
    setPlaced((prev) => (r ? { where, report: r } : prev?.where === where ? null : prev))
  }, [])
  const texts = useTexts(catalog)
  const textsRef = useRef(texts)
  useEffect(() => {
    textsRef.current = texts
  }, [texts])

  const inflight = useRef(false)
  const refreshStatus = useCallback(async (): Promise<Status | null> => {
    if (inflight.current) return null
    inflight.current = true
    try {
      const s = await api<Status>('GET', '/api/status')
      setStatus(s)
      setOnline(true)
      return s
    } catch (e) {
      const err = asApiError(e)
      if (err.code === 'network' || err.status >= 500) setOnline(false)
      return null
    } finally {
      inflight.current = false
    }
  }, [])

  const uvInflight = useRef(false)
  const refreshUndervolt = useCallback(async () => {
    if (uvInflight.current) return
    uvInflight.current = true
    try {
      setUndervolt(await fetchUndervolt())
    } catch {
      // connection lost: the status indicator shows it
    } finally {
      uvInflight.current = false
    }
  }, [])

  const fanInflight = useRef(false)
  const refreshFans = useCallback(async () => {
    if (fanInflight.current) return
    fanInflight.current = true
    try {
      setFans(await fetchFans())
    } catch {
      // connection lost: the status indicator shows it
    } finally {
      fanInflight.current = false
    }
  }, [])

  const freqInflight = useRef(false)
  const refreshFreq = useCallback(async () => {
    if (freqInflight.current) return
    freqInflight.current = true
    try {
      setFreq(await fetchFreq())
    } catch {
      // connection lost: the status indicator shows it
    } finally {
      freqInflight.current = false
    }
  }, [])

  const loadPresets = useCallback(async () => {
    try {
      setPresets(await api<Preset[]>('GET', '/api/presets'))
    } catch (e) {
      toast.error(textsRef.current.errorText(asApiError(e)))
    }
  }, [])

  // Catalog first (forms can't be built without it, so retry), then the rest in parallel.
  useEffect(() => {
    let stop = false
    ;(async () => {
      for (;;) {
        try {
          const d = await api<Defs>('GET', '/api/defs')
          if (stop) return
          setCatalog(toCatalog(d))
          setOnline(true)
          break
        } catch {
          if (stop) return
          setOnline(false)
          await new Promise((r) => setTimeout(r, DEFS_RETRY_MS))
        }
      }
      const loadSettings = async () => {
        try {
          const s = await api<Settings>('GET', '/api/settings')
          if (!stop) setSettings(s)
        } catch (e) {
          toast.error(textsRef.current.errorText(asApiError(e)))
        }
      }
      await Promise.all([loadSettings(), loadPresets(), refreshStatus(), refreshUndervolt(), refreshFans(), refreshFreq()])
      if (!stop) setBooted(true)
    })()
    return () => {
      stop = true
    }
  }, [loadPresets, refreshStatus, refreshUndervolt, refreshFans, refreshFreq])

  useEffect(() => {
    if (settings && settings.lang !== lang) setLang(settings.lang)
    // lang is intentionally not a dependency: switching language in the header must not revert
  }, [settings, setLang])

  useEffect(() => {
    if (!catalog) return
    const id = setInterval(() => {
      if (!document.hidden) {
        void refreshStatus()
        void refreshUndervolt()
      }
    }, POLL_MS)
    const onVis = () => {
      if (!document.hidden) {
        void refreshStatus()
        void loadPresets()
        void refreshUndervolt()
        void refreshFans()
        void refreshFreq()
      }
    }
    document.addEventListener('visibilitychange', onVis)
    return () => {
      clearInterval(id)
      document.removeEventListener('visibilitychange', onVis)
    }
  }, [catalog, refreshStatus, loadPresets, refreshUndervolt, refreshFans, refreshFreq])

  // Fan mode changed elsewhere (limits preset, another tab): reload fans.
  const fanKey = status?.fans ? status.fans.map((f) => `${f.id}=${f.mode}/${f.presetId}`).join(',') : null
  // Reload once per new status value, so no loop if they never converge.
  const fanKeySeen = useRef<string | null>(null)
  useEffect(() => {
    if (!fans || fanKey === null || fanKey === fanKeySeen.current) return
    fanKeySeen.current = fanKey
    const known = fans.fans.map((f) => `${f.id}=${f.active.mode}/${f.active.presetId ?? ''}`).join(',')
    if (fanKey !== known) void refreshFans()
  }, [fanKey, fans, refreshFans])

  // Active preset created in another tab: reload the list.
  const activeId = status?.active.kind === 'preset' ? status.active.presetId : undefined
  useEffect(() => {
    if (activeId && activeId !== FACTORY_ID && presets.length && !presets.some((p) => p.id === activeId)) void loadPresets()
  }, [activeId, presets, loadPresets])

  const bounds = settings?.bounds ?? catalog?.defaultBounds ?? null

  const value = useMemo<AppState>(
    () => ({
      catalog,
      settings,
      setSettings,
      presets,
      loadPresets,
      status,
      setStatus,
      refreshStatus,
      online,
      applying,
      setApplying,
      bounds,
      report,
      setReport,
      undervolt,
      setUndervolt,
      refreshUndervolt,
      fans,
      setFans,
      refreshFans,
      freq,
      setFreq,
      refreshFreq,
      booted,
    }),
    [catalog, settings, presets, loadPresets, status, refreshStatus, online, applying, bounds, report, setReport, undervolt, refreshUndervolt, fans, refreshFans, freq, refreshFreq, booted],
  )
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useApp(): AppState {
  const v = useContext(Ctx)
  if (!v) throw new Error('useApp outside AppProvider')
  return v
}
