import { useCallback, useEffect, useRef, useState } from 'react'
import {
  clearBenchHistory,
  fetchBench,
  startBench,
  stopBench,
  type BenchRequest,
  type BenchRun,
  type BenchSample,
  type BenchState,
  type BenchSummary,
} from '@/lib/bench'

// Poll slower when idle, just to notice runs started elsewhere.
const POLL_RUNNING_MS = 1000
const POLL_IDLE_MS = 5000

export interface BenchView {
  loaded: boolean
  running: boolean
  run: BenchRun | null
  elapsedSec: number
  samples: BenchSample[]
  summary: BenchSummary | null
  history: BenchSummary[]
  stressNgAvailable: boolean
}

const EMPTY: BenchView = {
  loaded: false,
  running: false,
  run: null,
  elapsedSec: 0,
  samples: [],
  summary: null,
  history: [],
  stressNgAvailable: false,
}

// Module-level cache: returning to the tab shows the last state instead of a loading screen.
let cached: BenchView = EMPTY

// Samples are fetched from index `next`; since=0 after a reload brings the whole chart.
export function useBench() {
  const [view, setViewState] = useState<BenchView>(() => cached)
  const setView = useCallback((next: BenchView | ((prev: BenchView) => BenchView)) => {
    setViewState((prev) => {
      const v = typeof next === 'function' ? next(prev) : next
      cached = v
      return v
    })
  }, [])
  const nextRef = useRef(0)
  const runIdRef = useRef<string | null>(null)
  const runningRef = useRef(false)
  // Start and stop bump the generation: a poll response sent before them is stale.
  const genRef = useRef(0)
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const tickRef = useRef<() => void>(() => {})

  // false = the run changed, a full fetch is needed.
  const accept = useCallback((s: BenchState, since: number): boolean => {
    const id = s.run?.id ?? null
    if (since > 0 && id !== runIdRef.current) return false
    runIdRef.current = id
    nextRef.current = s.next
    runningRef.current = s.running
    setView((prev) => {
      let samples = s.samples ?? []
      if (since > 0) {
        // Overlapping responses must not duplicate samples.
        const last = prev.samples.length ? prev.samples[prev.samples.length - 1].t : -Infinity
        samples = samples.length ? prev.samples.concat(samples.filter((p) => p.t > last)) : prev.samples
      }
      return {
        loaded: true,
        running: s.running,
        run: s.run,
        elapsedSec: s.elapsedSec,
        samples,
        summary: s.summary,
        history: s.history ?? [],
        stressNgAvailable: s.stressNgAvailable,
      }
    })
    return true
  }, [setView])

  const refresh = useCallback(async () => {
    const gen = genRef.current
    const since = nextRef.current
    const s = await fetchBench(since)
    if (gen !== genRef.current) return
    if (!accept(s, since)) {
      const full = await fetchBench(0)
      if (gen !== genRef.current) return
      accept(full, 0)
    }
  }, [accept])

  useEffect(() => {
    let stopped = false
    // Per-mount flag: in StrictMode the first mount unmounts mid-request; a shared flag blocked the
    // second mount and the first never rescheduled, so polling froze.
    let busy = false
    const tick = async () => {
      clearTimeout(timerRef.current)
      if (busy) return
      busy = true
      try {
        if (!document.hidden) await refresh()
      } catch {
        // Connection lost: the header shows the banner; keep polling.
      } finally {
        busy = false
      }
      if (stopped) return
      timerRef.current = setTimeout(() => void tick(), runningRef.current ? POLL_RUNNING_MS : POLL_IDLE_MS)
    }
    tickRef.current = () => void tick()
    void tick()
    const onVis = () => {
      if (!document.hidden) void tick()
    }
    document.addEventListener('visibilitychange', onVis)
    return () => {
      stopped = true
      clearTimeout(timerRef.current)
      document.removeEventListener('visibilitychange', onVis)
    }
  }, [refresh])

  const wake = useCallback(() => {
    // An in-flight poll makes tick skip; it schedules the next timer itself at the new state's rate.
    tickRef.current()
  }, [])

  const start = useCallback(
    async (req: BenchRequest) => {
      genRef.current++
      let run: BenchRun
      try {
        run = await startBench(req)
      } catch (e) {
        wake()
        throw e
      }
      genRef.current++
      runIdRef.current = run.id
      nextRef.current = 0
      runningRef.current = true
      setView((prev) => ({ ...prev, loaded: true, running: true, run, elapsedSec: 0, samples: [] }))
      wake()
      return run
    },
    [wake, setView],
  )

  const stop = useCallback(async () => {
    genRef.current++
    const since = nextRef.current
    const s = await stopBench(since)
    genRef.current++
    if (!accept(s, since)) accept(await fetchBench(0), 0)
    wake()
  }, [accept, wake])

  const clearHistory = useCallback(async () => {
    // Clear only what's visible; a run that finished while the dialog was open survives.
    const seen = cached.summary?.id ?? cached.history[0]?.id
    await clearBenchHistory(seen)
    // The server also forgets the last run's summary, so the Summary card goes with the history.
    setView((prev) => {
      const i = seen ? prev.history.findIndex((h) => h.id === seen) : -1
      const history = i > 0 ? prev.history.slice(0, i) : []
      const summary = prev.summary && history.some((h) => h.id === prev.summary?.id) ? prev.summary : null
      return { ...prev, history, summary }
    })
    wake()
  }, [wake, setView])

  return { view, start, stop, clearHistory, refresh: wake }
}
