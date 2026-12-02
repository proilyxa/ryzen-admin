import { useCallback, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronDownIcon } from 'lucide-react'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { Bounds, Def, FieldError, Group, LimitSet, PerfMode } from '@/lib/api'
import type { DictKey } from '@/lib/dict'
import { useApp, type Catalog } from '@/app/store'
import { PARAM_NAMES, PERF_MODES, useTexts } from '@/app/texts'
import { ParamHelp } from './param-help'
import { NumberInput } from './number-input'

type Parsed = { empty: true } | { bad: true } | { value: number }

function parseRaw(raw: string): Parsed {
  const s = raw.trim().replace(',', '.')
  if (s === '') return { empty: true }
  const v = Number(s)
  if (!Number.isFinite(v)) return { bad: true }
  return { value: v }
}

export interface WarnInfo {
  key: string
  threshold: number
  factory: boolean
}

// Same as limits.Warnings on the server.
const WARN_GROUPS: Group[] = ['power', 'current', 'temp']
// Comparison slack: --info prints 89.001, so an input of "89" is not above factory.
const FACTORY_EPSILON = 0.01

// Where factory is unknown, power is checked against the general threshold.
export function warnForValue(
  def: Def,
  value: number,
  factory: Record<string, number> | undefined,
  warnPowerW: number | undefined,
): WarnInfo | null {
  if (!WARN_GROUPS.includes(def.group)) return null
  const f = factory?.[def.key]
  if (f !== undefined) return value > f + FACTORY_EPSILON ? { key: def.key, threshold: f, factory: true } : null
  if (def.group === 'power' && warnPowerW !== undefined && value > warnPowerW)
    return { key: def.key, threshold: warnPowerW, factory: false }
  return null
}

export interface ReadResult {
  ok: boolean
  set: LimitSet
  warns: WarnInfo[]
}

function snapshotOf(raw: Record<string, string>, perf: PerfMode): string {
  const vals: Record<string, string> = {}
  for (const k of Object.keys(raw).sort()) {
    const p = parseRaw(raw[k])
    if ('value' in p) vals[k] = String(p.value)
    else if ('bad' in p) vals[k] = raw[k].trim()
  }
  return JSON.stringify([vals, perf])
}

export function useSetForm(catalog: Catalog | null, bounds: Bounds | null) {
  const [raw, setRawState] = useState<Record<string, string>>({})
  const [perf, setPerf] = useState<PerfMode>('')
  const [errors, setErrors] = useState<Record<string, FieldError>>({})
  const [advOpen, setAdvOpen] = useState(false)
  const inputs = useRef<Record<string, HTMLInputElement | null>>({})
  // Any difference means unapplied edits.
  const [baseline, setBaseline] = useState(() => snapshotOf({}, ''))
  const status = useApp().status
  // A manually set firmware cap is the field's upper bound (the server checks the same).
  const firmwareCaps = status?.firmwareCaps
  const factory = status?.factory?.values
  const capsKey = JSON.stringify(firmwareCaps ?? {})
  const manualCaps = useMemo(() => {
    const out: Record<string, number> = {}
    for (const [k, c] of Object.entries(JSON.parse(capsKey) as NonNullable<typeof firmwareCaps>)) {
      if (c.source === 'manual') out[k] = c.value
    }
    return out
  }, [capsKey])

  const check = useCallback(
    (def: Def, value: string): FieldError | null => {
      const p = parseRaw(value)
      if ('bad' in p) return { field: def.key, code: 'nan' }
      if ('value' in p) {
        const r = bounds?.groups[def.group]
        if (r && (p.value < r.min || p.value > r.max)) return { field: def.key, code: 'out_of_range', min: r.min, max: r.max }
        const cap = manualCaps[def.key]
        if (cap !== undefined && p.value > cap) return { field: def.key, code: 'above_cap', max: cap }
      }
      return null
    },
    [bounds, manualCaps],
  )

  const warnOf = (def: Def, value: string | undefined): WarnInfo | null => {
    if (value === undefined) return null
    const p = parseRaw(value)
    return 'value' in p ? warnForValue(def, p.value, factory, bounds?.warnPowerW) : null
  }

  const setRaw = (key: string, value: string) => {
    setRawState((prev) => ({ ...prev, [key]: value }))
    setErrors((prev) => {
      if (!prev[key] || !catalog) return prev
      const fe = check(catalog.byKey[key], value)
      const next = { ...prev }
      if (fe) next[key] = fe
      else delete next[key]
      return next
    })
  }

  const blur = (key: string) => {
    if (!catalog) return
    const fe = check(catalog.byKey[key], raw[key] ?? '')
    setErrors((prev) => {
      const next = { ...prev }
      if (fe) next[key] = fe
      else delete next[key]
      return next
    })
  }

  const focusField = (def: Def) => {
    if (!def.main) setAdvOpen(true)
    // A field in the collapsed block appears in the DOM on the next frame.
    requestAnimationFrame(() => inputs.current[def.key]?.focus())
  }

  const read = (): ReadResult => {
    const values: Record<string, number> = {}
    const warns: WarnInfo[] = []
    const errs: Record<string, FieldError> = {}
    let firstBad: Def | null = null
    for (const def of catalog?.defs ?? []) {
      const r = raw[def.key] ?? ''
      const fe = check(def, r)
      if (fe) {
        errs[def.key] = fe
        firstBad ??= def
        continue
      }
      const p = parseRaw(r)
      if ('value' in p) {
        values[def.key] = p.value
        const w = warnOf(def, r)
        if (w) warns.push(w)
      }
    }
    setErrors(errs)
    if (firstBad) focusField(firstBad)
    return { ok: !firstBad, set: { values, perfMode: perf }, warns }
  }

  const fill = (set: LimitSet | null | undefined) => {
    const values = set?.values ?? {}
    const next: Record<string, string> = {}
    let advanced = false
    for (const def of catalog?.defs ?? []) {
      const v = values[def.key]
      if (v !== undefined && v !== null) {
        next[def.key] = String(v)
        if (!def.main) advanced = true
      }
    }
    setRawState(next)
    setPerf(set?.perfMode ?? '')
    setBaseline(snapshotOf(next, set?.perfMode ?? ''))
    setErrors({})
    setAdvOpen(advanced || !!set?.perfMode)
  }

  const fillMain = (values: Record<string, number>) => {
    setRawState((prev) => {
      const next = { ...prev }
      for (const key of catalog?.mainKeys ?? []) {
        const v = values[key]
        next[key] = v === undefined || v === null ? '' : String(v)
      }
      return next
    })
    setErrors((prev) => {
      const next = { ...prev }
      for (const key of catalog?.mainKeys ?? []) delete next[key]
      return next
    })
  }

  // Given keys replace fields, others stay; expands Advanced if needed.
  const fillValues = (values: Record<string, number>) => {
    const keys = Object.keys(values).filter((k) => catalog?.byKey[k])
    setRawState((prev) => {
      const next = { ...prev }
      for (const key of keys) next[key] = String(values[key])
      return next
    })
    setErrors((prev) => {
      const next = { ...prev }
      for (const key of keys) delete next[key]
      return next
    })
    if (keys.some((k) => !catalog?.byKey[k]?.main)) setAdvOpen(true)
  }

  // Returns the errors that don't belong to the form.
  const showServerErrors = (list: FieldError[] | undefined): FieldError[] => {
    const rest: FieldError[] = []
    const errs: Record<string, FieldError> = {}
    let first: Def | null = null
    for (const fe of list ?? []) {
      const def = catalog?.byKey[fe.field]
      if (def) {
        errs[fe.field] = fe
        first ??= def
      } else if (fe.field === 'perfMode') {
        errs.perfMode = fe
        setAdvOpen(true)
      } else rest.push(fe)
    }
    setErrors(errs)
    if (first) focusField(first)
    return rest
  }

  const dirty = snapshotOf(raw, perf) !== baseline
  const markClean = () => setBaseline(snapshotOf(raw, perf))
  const differsFrom = (set: LimitSet) => {
    const r: Record<string, string> = {}
    for (const [k, v] of Object.entries(set.values)) if (catalog?.byKey[k]) r[k] = String(v)
    return snapshotOf(raw, perf) !== snapshotOf(r, set.perfMode ?? '')
  }

  const advCount =
    (catalog?.defs ?? []).filter((d) => !d.main && (raw[d.key] ?? '').trim() !== '').length + (perf ? 1 : 0)

  return {
    raw,
    setRaw,
    blur,
    perf,
    setPerf,
    errors,
    advOpen,
    setAdvOpen,
    advCount,
    inputs,
    warnOf,
    dirty,
    markClean,
    differsFrom,
    read,
    fill,
    fillMain,
    fillValues,
    showServerErrors,
  }
}

export type SetForm = ReturnType<typeof useSetForm>

export function SetFormView({
  form,
  catalog,
  idPrefix,
  placeholders,
}: {
  form: SetForm
  catalog: Catalog
  idPrefix: string
  placeholders?: Record<string, number> | null
}) {
  const x = useTexts(catalog)
  // Firmware caps the service has already seen: asking for more is pointless, the cap wins.
  const caps = useApp().status?.capped ?? {}
  const fieldProps = (def: Def) => {
    const id = `${idPrefix}-${def.key}`
    const value = form.raw[def.key] ?? ''
    const err = form.errors[def.key]
    const w = err ? null : form.warnOf(def, value)
    const warn = !!w
    const ph = placeholders?.[def.key]
    let message: string | null = null
    if (err) message = x.fieldErrText(err)
    else if (w?.factory) message = x.t('warn.factory', { v: x.withUnit(w.threshold, def.group, 0) })
    else if (w) message = x.t('warn.power', { warn: x.withUnit(w.threshold, 'power') })
    const cap = caps[def.key]
    return {
      id,
      value,
      unit: x.unitOf(def.group),
      invalid: !!err,
      warn,
      message,
      note: cap === undefined ? null : x.t('cap.hint', { v: x.withUnit(cap, def.group, 0) }),
      placeholder: ph === undefined ? undefined : x.t('ph.now', { v: x.num(ph, 2) }),
      onChange: (v: string) => form.setRaw(def.key, v),
      onBlur: () => form.blur(def.key),
      inputRef: (el: HTMLInputElement | null) => {
        form.inputs.current[def.key] = el
      },
    }
  }

  const renderGroup = (g: Group) => (
    <fieldset key={g} className="rounded-md border bg-card px-3 pt-2 pb-3">
      <legend className="px-1 text-xs font-semibold text-muted-foreground">{x.t(('group.' + g) as DictKey)}</legend>
      {g === 'freq' ? <p className="mb-2 text-xs text-muted-foreground">{x.t('manual.freqHint')}</p> : null}
      <div className="flex flex-col gap-2">
        {catalog.defs
          .filter((d) => !d.main && d.group === g)
          .map((def) => {
            const p = fieldProps(def)
            return (
              <div key={def.key} className="grid grid-cols-1 gap-1.5 @md:grid-cols-[minmax(0,1fr)_8rem] @md:items-center @md:gap-x-3 @md:gap-y-0">
                <div className="flex min-w-0 flex-col">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <label htmlFor={p.id} className="truncate text-sm font-medium" translate="no">
                      {PARAM_NAMES[def.key]}
                    </label>
                    <ParamHelp paramKey={def.key} />
                  </div>
                  <span className="truncate text-xs text-muted-foreground">
                    {x.t(('pd.' + def.key) as DictKey)}
                  </span>
                </div>
                <NumberInput {...p} messageClassName="@md:col-span-2" />
              </div>
            )
          })}
      </div>
    </fieldset>
  )

  const perfErr = form.errors.perfMode
  const perfBlock = (
    <fieldset key="perf" className="rounded-md border bg-card px-3 pt-2 pb-3">
      <legend className="px-1 text-xs font-semibold text-muted-foreground">{x.t('perf.title')}</legend>
      <div className="grid grid-cols-1 gap-1.5 @md:grid-cols-[minmax(0,1fr)_minmax(8rem,auto)] @md:items-center @md:gap-x-3 @md:gap-y-0">
        <div className="flex min-w-0 flex-col">
          <div className="flex min-w-0 items-center gap-1.5">
            <label id={`${idPrefix}-perf-label`} className="truncate text-sm font-medium">
              {x.t('perf.title')}
            </label>
            <ParamHelp paramKey="perfMode" />
          </div>
          <span className="truncate text-xs text-muted-foreground">{x.t('pd.perfMode')}</span>
        </div>
        <Select value={form.perf || 'none'} onValueChange={(v) => form.setPerf((v === 'none' ? '' : v) as PerfMode)}>
          <SelectTrigger
            id={`${idPrefix}-perf`}
            aria-labelledby={`${idPrefix}-perf-label`}
            aria-invalid={perfErr ? true : undefined}
            className="w-full"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent position="popper" align="end">
            {PERF_MODES.map((m) => (
              <SelectItem key={m || 'none'} value={m || 'none'}>
                {x.t(('perf.' + m) as DictKey)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {perfErr ? (
          <p role="alert" className="mt-1 text-xs text-destructive @md:col-span-2">
            {x.fieldErrText(perfErr)}
          </p>
        ) : null}
      </div>
    </fieldset>
  )
  // Weight = row count, used for the column layout. Frequencies (the longest) go after CPU mode.
  const groupBlock = (g: Group): AdvBlock => ({
    key: g,
    weight: catalog.defs.filter((d) => !d.main && d.group === g).length + 0.9 + (g === 'freq' ? 0.75 : 0),
    node: renderGroup(g),
  })
  const advBlocks: AdvBlock[] = [
    ...catalog.advGroups.filter((g) => g !== 'freq').map(groupBlock),
    { key: 'perf', weight: 1.9, node: perfBlock },
    ...catalog.advGroups.filter((g) => g === 'freq').map(groupBlock),
  ]
  return (
    <div className="@container flex flex-col gap-5">
      <div className="grid grid-cols-2 gap-x-4 gap-y-4 @2xl:grid-cols-4">
        {catalog.defs
          .filter((d) => d.main)
          .map((def) => {
            const p = fieldProps(def)
            return (
              <div key={def.key} className="flex min-w-0 flex-col gap-1.5">
                <div className="flex h-5 min-w-0 items-center gap-1.5">
                  <label htmlFor={p.id} className="shrink-0 text-sm font-semibold" translate="no">
                    {PARAM_NAMES[def.key]}
                  </label>
                  <ParamHelp paramKey={def.key} />
                  <span className="hidden min-w-0 truncate text-xs text-muted-foreground @3xl:inline">
                    {x.t(('pd.' + def.key) as DictKey)}
                  </span>
                </div>
                <NumberInput {...p} size="lg" />
              </div>
            )
          })}
      </div>

      <Collapsible open={form.advOpen} onOpenChange={form.setAdvOpen} className="rounded-lg border bg-muted/30">
        <CollapsibleTrigger className="group flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-sm font-semibold outline-none hover:bg-muted/60 focus-visible:ring-3 focus-visible:ring-ring/50">
          <ChevronDownIcon
            className="size-4 -rotate-90 text-muted-foreground transition-transform group-data-[state=open]:rotate-0"
            aria-hidden="true"
          />
          {x.t('manual.advanced')}
          {form.advCount > 0 ? (
            <span className="rounded-md bg-background px-1.5 py-0.5 text-xs font-medium text-muted-foreground tabular-nums ring-1 ring-border">
              {x.t('manual.advancedCount', { n: form.advCount })}
            </span>
          ) : null}
        </CollapsibleTrigger>
        <CollapsibleContent className="px-3 pb-3">
          <p className="mb-3 max-w-prose text-xs leading-relaxed text-muted-foreground">{x.t('manual.advancedHint')}</p>
          <AdvancedColumns blocks={advBlocks} />
        </CollapsibleContent>
      </Collapsible>
    </div>
  )
}

interface AdvBlock {
  key: string
  weight: number // estimated height in rows until the block is measured
  node: ReactNode
}

// Columns by the block's width, not the window's: the form is used both full-page and in the preset dialog.
function useColumnCount(ref: React.RefObject<HTMLDivElement | null>): number {
  const [n, setN] = useState(1)
  // Before paint, so an expanded Advanced appears in the right columns right away.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const count = (w: number) => (w >= 940 ? 3 : w >= 620 ? 2 : 1)
    setN(count(el.clientWidth))
    const ro = new ResizeObserver(([e]) => setN(count(e.contentRect.width)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref])
  return n
}

// Gapless: split blocks to minimize the tallest column (brute force, <10 blocks), keeping order.
// CSS columns can't: they split the flow by height and leave gaps under columns.
function AdvancedColumns({ blocks }: { blocks: AdvBlock[] }) {
  const ref = useRef<HTMLDivElement>(null)
  const n = useColumnCount(ref)
  const [heights, setHeights] = useState<Record<string, number>>({})

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next: Record<string, number> = {}
      for (const node of el.querySelectorAll<HTMLElement>('[data-adv-block]')) next[node.dataset.advBlock!] = node.offsetHeight
      setHeights((prev) => (Object.keys(next).every((k) => prev[k] === next[k]) ? prev : next))
    }
    measure()
    const ro = new ResizeObserver(measure)
    for (const node of el.querySelectorAll('[data-adv-block]')) ro.observe(node)
    return () => ro.disconnect()
  }, [n, blocks.length])

  const sizes = blocks.map((b) => (heights[b.key] ?? b.weight * 44) + 12) // + gap between blocks
  // A block taller than a third leaves a gap under the others; try one column fewer.
  let cols = splitInto(blocks, sizes, n)
  if (n > 2 && cols.spread > SPREAD_MAX) {
    const fewer = splitInto(blocks, sizes, n - 1)
    if (fewer.spread < cols.spread) cols = fewer
  }
  return (
    <div ref={ref} className="grid items-start gap-3" style={{ gridTemplateColumns: `repeat(${cols.items.length}, minmax(0, 1fr))` }}>
      {cols.items.map((items, i) => (
        <div key={i} className="flex min-w-0 flex-col gap-3">
          {items.map((b) => (
            <div key={b.key} data-adv-block={b.key}>
              {b.node}
            </div>
          ))}
        </div>
      ))}
    </div>
  )
}

// Allowed column height spread, as a fraction of the tallest column.
const SPREAD_MAX = 0.12

function splitInto(blocks: AdvBlock[], sizes: number[], n: number): { items: AdvBlock[][]; spread: number } {
  const assign = bestSplit(sizes, n)
  const sums = Array<number>(n).fill(0)
  sizes.forEach((v, i) => (sums[assign[i]] += v))
  const max = Math.max(...sums)
  return {
    items: Array.from({ length: n }, (_, c) => blocks.filter((_, i) => assign[i] === c)),
    spread: max > 0 ? (max - Math.min(...sums)) / max : 0,
  }
}

// Minimize the tallest column, ties by smaller spread; columns numbered by their first block.
function bestSplit(sizes: number[], n: number): number[] {
  if (n <= 1 || sizes.length > 10) return sizes.map((_, i) => i % Math.max(1, n))
  let best: number[] = sizes.map(() => 0)
  let bestMax = Infinity
  let bestSpread = Infinity
  const cur: number[] = []
  const sum = Array<number>(n).fill(0)
  const walk = (i: number, used: number) => {
    if (i === sizes.length) {
      if (used < n) return
      const max = Math.max(...sum)
      const spread = max - Math.min(...sum)
      if (max < bestMax - 0.5 || (Math.abs(max - bestMax) <= 0.5 && spread < bestSpread)) {
        best = [...cur]
        bestMax = max
        bestSpread = spread
      }
      return
    }
    // A new column can only be the next index, so columns are never reordered.
    for (let c = 0; c < Math.min(used + 1, n); c++) {
      cur[i] = c
      sum[c] += sizes[i]
      if (sum[c] < bestMax + 0.5) walk(i + 1, Math.max(used, c + 1))
      sum[c] -= sizes[i]
    }
  }
  walk(0, 0)
  return best
}
