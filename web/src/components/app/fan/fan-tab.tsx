import { useEffect, useRef, useState } from 'react'
import { BookmarkPlusIcon, Loader2Icon, PencilIcon, RotateCcwIcon, SaveIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Slider } from '@/components/ui/slider'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { asApiError } from '@/lib/api'
import {
  DEFAULT_CURVE,
  DEFAULT_FIXED_PCT,
  FAN_MODES,
  chipFromBios,
  configKey,
  createFanPreset,
  presetsFor,
  renameFan,
  sameConfig,
  setFanMode,
  updateFanPreset,
  type FanConfig,
  type FanMode,
  type FanSource,
  type FanView,
  type FansState,
} from '@/lib/fan'
import { readLocal, writeLocal } from '@/lib/storage'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts, type Texts } from '@/app/texts'
import { HelpBody, InfoTip } from '../info-tip'
import { NameDialog } from '../name-dialog'
import { NumberInput } from '../number-input'
import { ChipEditor } from './chip-editor'
import { AddPointButton, CurveChart, CurveTable } from './curve-editor'
import { checkChip, checkCurve, parseNum, toChipDraft, toCurvePoints, type ChipDraft, type CurvePoint } from './drafts'
import { FanNowCard } from './fan-now'
import { FanPresets } from './fan-presets'
import { FanTabSkeleton } from './fan-skeleton'

const SELECTED_KEY = 'ryzen-admin.fan'

// Drafts of all modes survive mode switches; base snapshots detect unsaved edits.
interface Drafts {
  mode: FanMode
  curve: CurvePoint[]
  source: FanSource
  chip: ChipDraft
  fixed: string
  base: Record<FanMode, string>
  loadedId: string | null
}

// This is what "changed?" compares.
function draftKey(d: Omit<Drafts, 'base' | 'loadedId'>, mode: FanMode): string {
  switch (mode) {
    case 'curve':
      return JSON.stringify([d.source, d.curve.map((pt) => [pt.t.trim(), pt.p.trim()])])
    case 'chip':
      return JSON.stringify([d.chip.start.trim(), d.chip.slope.trim(), ...d.chip.p.map((v) => v.trim())])
    case 'fixed':
      return d.fixed.trim()
    default:
      return ''
  }
}

const withBase = (d: Omit<Drafts, 'base'>): Drafts => ({
  ...d,
  base: Object.fromEntries(FAN_MODES.map((m) => [m, draftKey(d, m)])) as Record<FanMode, string>,
})

const isDirty = (d: Drafts, mode: FanMode) => draftKey(d, mode) !== d.base[mode]

// What the active mode lacks comes from the BIOS snapshot or defaults.
function draftsFrom(f: FanView): Drafts {
  const a = f.active
  return withBase({
    mode: a.mode,
    curve: toCurvePoints(a.curve?.length ? a.curve : DEFAULT_CURVE),
    source: a.source ?? f.source ?? 'tctl',
    chip: toChipDraft(a.chip ?? chipFromBios(f.bios)),
    fixed: String(a.fixedPct ?? DEFAULT_FIXED_PCT),
    loadedId: a.presetId || null,
  })
}

// Other modes are left alone.
function loadInto(d: Drafts, cfg: FanConfig, loadedId: string | null): Drafts {
  const next: Drafts = { ...d, mode: cfg.mode, loadedId }
  if (cfg.mode === 'curve' && cfg.curve?.length) {
    next.curve = toCurvePoints(cfg.curve)
    next.source = cfg.source ?? 'tctl'
  }
  if (cfg.mode === 'chip' && cfg.chip) next.chip = toChipDraft(cfg.chip)
  if (cfg.mode === 'fixed' && cfg.fixedPct !== undefined) next.fixed = String(cfg.fixedPct)
  next.base = { ...d.base, [cfg.mode]: draftKey(next, cfg.mode) }
  return next
}

const activeKey = (f: FanView) => `${f.active.presetId}|${configKey(f.active)}`

export function FanTab() {
  const { catalog, fans, setFans, refreshFans, status, refreshStatus } = useApp()
  const x = useTexts(catalog)
  const [drafts, setDrafts] = useState<Record<string, Drafts>>({})
  const [selId, setSelId] = useState<string | null>(() => readLocal(SELECTED_KEY))
  const [point, setPoint] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [naming, setNaming] = useState(false)
  const [renaming, setRenaming] = useState(false)
  // Mode switched elsewhere with unsaved edits here: don't wipe them, offer to fill in.
  const [pending, setPending] = useState<Record<string, boolean>>({})
  const seen = useRef<Record<string, string>>({})

  // Reload: they may have changed in another tab.
  useEffect(() => {
    void refreshFans()
  }, [refreshFans])

  // Follow the active mode, unless that mode has unsaved edits.
  useEffect(() => {
    if (!fans) return
    const nextPending: Record<string, boolean> = {}
    let changed = false
    const next = { ...drafts }
    for (const f of fans.fans) {
      const key = activeKey(f)
      const prev = seen.current[f.id]
      seen.current[f.id] = key
      const d = next[f.id]
      if (!d) {
        next[f.id] = draftsFrom(f)
        changed = true
        continue
      }
      if (prev === key) continue
      const m = f.active.mode
      const fromActive = loadInto(d, f.active, f.active.presetId || null)
      if (draftKey(d, m) === draftKey(fromActive, m)) {
        // This is exactly what the editor holds (applied from here): keep the preset being edited.
        next[f.id] = { ...fromActive, loadedId: f.active.presetId || d.loadedId }
      } else if (!isDirty(d, m)) {
        next[f.id] = fromActive
      } else {
        next[f.id] = { ...d, mode: m }
        nextPending[f.id] = true
      }
      changed = true
    }
    if (changed) setDrafts(next)
    if (Object.keys(nextPending).length) setPending((p) => ({ ...p, ...nextPending }))
    // drafts is intentionally not a dependency: reconcile only when new modes arrive
  }, [fans])

  const list = fans?.fans ?? []
  const fan = list.find((f) => f.id === selId) ?? list.find((f) => f.connected) ?? list[0] ?? null
  const d = fan ? drafts[fan.id] : undefined

  if (!catalog || !fans) return <FanTabSkeleton />
  if (!fan) {
    return (
      <Card size="sm" className="gap-1 border-dashed px-4 py-3.5 text-sm">
        <p className="font-semibold">{x.t('fan.unavailable.title')}</p>
        <p className="text-muted-foreground">{x.t('fan.unavailable.text')}</p>
      </Card>
    )
  }
  if (!d) return <FanTabSkeleton />

  const st = status?.fans?.find((f) => f.id === fan.id) ?? fan
  const fanName = x.fanName(fan, fan.id)
  const usable = fan.available
  const activeMode = fan.active.mode
  const presets = presetsFor(fans.presets, fan.id)
  const loaded = d.loadedId ? (fans.presets.find((p) => p.id === d.loadedId) ?? null) : null
  const curveCheck = checkCurve(x, d.curve, fans.curvePointsMin, fans.curvePointsMax)
  const chipCheck = checkChip(x, d.chip)
  const fixedNum = parseNum(d.fixed)
  const fixedErr = !Number.isFinite(fixedNum) || fixedNum < 0 || fixedNum > 100 ? x.t('fan.fixed.err', { min: 0 }) : null

  const config = (): FanConfig | null => {
    switch (d.mode) {
      case 'chip':
        return chipCheck.chip ? { mode: 'chip', chip: chipCheck.chip } : null
      case 'curve':
        return curveCheck.curve ? { mode: 'curve', curve: curveCheck.curve, source: d.source } : null
      case 'fixed':
        return fixedErr ? null : { mode: 'fixed', fixedPct: fixedNum }
      default:
        return { mode: 'bios' }
    }
  }
  const cfgNow = config()
  const loadedChanged = !!loaded && loaded.mode === d.mode && !!cfgNow && !sameConfig(cfgNow, loaded)

  const setD = (patch: Partial<Drafts>) => setDrafts((all) => ({ ...all, [fan.id]: { ...all[fan.id], ...patch } }))
  const selectFan = (id: string) => {
    setSelId(id)
    writeLocal(SELECTED_KEY, id)
    setPoint(null)
  }
  const afterState = (s: FansState) => {
    setFans(s)
    void refreshStatus()
  }

  const apply = async () => {
    if (busy) return
    const cfg = config()
    if (!cfg) {
      toast.warning(x.t('toast.fixFields'))
      return
    }
    setBusy(true)
    try {
      afterState(await setFanMode(fan.id, cfg))
      setPending((p) => ({ ...p, [fan.id]: false }))
      toast.success(x.t('fan.applied', { fan: fanName, name: x.fanModeName(cfg.mode) }))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    } finally {
      setBusy(false)
    }
  }

  const saveToLoaded = async () => {
    const cfg = config()
    if (!loaded || !cfg || busy) return
    setBusy(true)
    try {
      await updateFanPreset(loaded.id, cfg)
      setDrafts((all) => {
        const cur = all[fan.id]
        return { ...all, [fan.id]: { ...cur, base: { ...cur.base, [cur.mode]: draftKey(cur, cur.mode) } } }
      })
      await refreshFans()
      void refreshStatus()
      toast.success(x.t('fan.presets.updated', { name: loaded.name }))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    } finally {
      setBusy(false)
    }
  }

  const load = (cfg: FanConfig, loadedId: string | null) => {
    setDrafts((all) => ({ ...all, [fan.id]: loadInto(all[fan.id], cfg, loadedId) }))
    setPending((p) => ({ ...p, [fan.id]: false }))
    setPoint(null)
  }
  const loadActive = () => load(fan.active, fan.active.presetId || null)
  const activePreset = fan.active.presetId ? fans.presets.find((p) => p.id === fan.active.presetId) : undefined
  const activeName = activePreset?.name ?? x.fanModeName(activeMode)

  return (
    <div className="flex flex-col gap-6">
      <FanSwitcher x={x} fans={list} statusFans={status?.fans} selected={fan.id} onSelect={selectFan} onRename={() => setRenaming(true)} />

      {!fan.connected ? <p className="-mt-3 text-sm text-muted-foreground">{x.t('fan.disconnected')}</p> : null}

      <section aria-labelledby="fan-now-h" className="grid gap-x-6 gap-y-3 lg:grid-cols-[18rem_minmax(0,1fr)]">
        <div className="flex flex-col gap-3">
          <h2 id="fan-now-h" className="text-lg font-semibold tracking-tight">
            {x.t('fan.now.title')}
          </h2>
          <FanNowCard x={x} st={st} presets={fans.presets} showTemp />
        </div>

        <div className="flex min-w-0 flex-col gap-3">
          <h2 className="text-lg font-semibold tracking-tight">{x.t('fan.modes.title')}</h2>
          <div role="group" aria-label={x.t('fan.modes.title')} className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {FAN_MODES.map((m) => {
              const editing = d.mode === m
              const isActive = activeMode === m
              const off = m === 'chip' && !fan.chipCurve
              const name = x.fanModeName(m)
              return (
                <div
                  key={m}
                  className={cn(
                    'relative flex min-w-0 flex-col gap-1 rounded-xl bg-card px-3.5 py-3 ring-1 ring-foreground/10 transition-[box-shadow,background-color] hover:bg-muted/40',
                    editing && 'ring-2 ring-primary',
                    off && 'opacity-60',
                  )}
                >
                  <div className="flex min-w-0 items-center gap-1.5">
                    <button
                      type="button"
                      aria-pressed={editing}
                      disabled={off}
                      onClick={() => {
                        setD({ mode: m })
                        setPoint(null)
                      }}
                      className="min-w-0 truncate text-left text-sm font-semibold outline-none after:absolute after:inset-0 after:rounded-xl after:content-[''] focus-visible:after:ring-3 focus-visible:after:ring-ring/50 disabled:cursor-not-allowed"
                    >
                      {name}
                    </button>
                    <span className="relative z-10 ml-auto inline-flex">
                      <InfoTip name={name}>
                        <HelpBody title={name} text={x.t(`fan.help.${m}`)} note={off ? x.t('fan.chip.unsupported') : undefined} />
                      </InfoTip>
                    </span>
                  </div>
                  <span className="text-xs text-muted-foreground">{x.t(`fan.modeDesc.${m}`)}</span>
                  {/* Space for the badge is reserved so cards don't change height. */}
                  <div className="mt-auto h-5 pt-1">
                    {isActive ? <Badge className="bg-heat text-heat-foreground">{x.t('fan.modes.active')}</Badge> : null}
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      </section>

      {pending[fan.id] ? (
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-sm">
          <span>{x.t('fan.follow.dirty', { name: activeName })}</span>
          <span aria-hidden="true" className="text-muted-foreground">
            ·
          </span>
          <Button type="button" variant="link" size="sm" className="h-auto p-0" onClick={loadActive}>
            {x.t('fan.follow.fill', { name: activeName })}
          </Button>
        </p>
      ) : null}

      <section id="fan-editor" aria-label={x.fanModeName(d.mode)} className="scroll-mt-20">
        <Card className="gap-0 py-0">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-3 sm:px-5">
            <h3 className="text-base font-semibold">{x.fanModeName(d.mode)}</h3>
            <span className="text-sm text-muted-foreground">{x.t(`fan.modeDesc.${d.mode}`)}</span>
            {activeMode === d.mode ? (
              <Badge variant="outline" className="border-heat/60 text-heat">
                {x.t('fan.modes.active')}
              </Badge>
            ) : null}
            {loaded && loaded.mode === d.mode ? (
              <span className="ml-auto truncate text-sm text-muted-foreground">
                «{loaded.name}»{loadedChanged ? ` · ${x.t('fan.presets.dirty')}` : ''}
              </span>
            ) : null}
          </div>
          <div className="px-4 py-4 sm:px-5">
            {d.mode === 'bios' ? <BiosView x={x} fan={fan} /> : null}
            {d.mode === 'chip' ? (
              fan.chipCurve ? (
                <ChipEditor x={x} draft={d.chip} onChange={(chip) => setD({ chip })} bios={fan.bios} check={chipCheck} />
              ) : (
                <p className="text-sm text-muted-foreground">{x.t('fan.chip.unsupported')}</p>
              )
            ) : null}
            {d.mode === 'curve' ? (
              <CurveEditorBlock
                x={x}
                fans={fans}
                d={d}
                set={setD}
                selected={point}
                setSelected={setPoint}
                check={curveCheck}
                nowTemp={
                  d.source === 'tctl'
                    ? (status?.live.tctlC ?? null)
                    : st.source === d.source
                      ? st.tempC
                      : null
                }
              />
            ) : null}
            {d.mode === 'fixed' ? <FixedEditor x={x} value={d.fixed} onChange={(fixed) => setD({ fixed })} err={fixedErr} /> : null}
          </div>
          <div className="flex flex-wrap items-center gap-2 border-t px-4 py-3 sm:px-5">
            <Button type="button" onClick={apply} disabled={busy || !usable || !cfgNow}>
              {busy ? <Loader2Icon className="animate-spin motion-reduce:animate-none" aria-hidden="true" /> : null}
              {busy ? x.t('fan.applying') : x.t('fan.apply')}
            </Button>
            {loadedChanged && loaded ? (
              <Button type="button" variant="outline" onClick={saveToLoaded} disabled={busy} className="max-w-full">
                <SaveIcon aria-hidden="true" />
                <span className="truncate">{x.t('fan.saveTo', { name: loaded.name })}</span>
              </Button>
            ) : null}
            <Button type="button" variant="outline" onClick={() => (cfgNow ? setNaming(true) : toast.warning(x.t('toast.fixFields')))} disabled={!cfgNow}>
              <BookmarkPlusIcon aria-hidden="true" />
              {x.t('fan.saveAsPreset')}
            </Button>
            <Button type="button" variant="ghost" onClick={loadActive}>
              <RotateCcwIcon aria-hidden="true" />
              {x.t('fan.reset')}
            </Button>
          </div>
        </Card>
      </section>

      <FanPresets
        fan={fan}
        presets={presets}
        loadedId={d.loadedId}
        loadedChanged={loadedChanged}
        onLoad={(p) => load(p, p.id)}
        onApplied={afterState}
      />

      <SavePresetDialog
        x={x}
        open={naming}
        fanName={fanName}
        summary={cfgNow ? x.fanSummary(cfgNow) : '—'}
        nameMax={catalog.nameMax}
        onClose={() => setNaming(false)}
        onSubmit={async (name, own) => {
          const cfg = config()
          if (!cfg) return x.t('toast.fixFields')
          try {
            const p = await createFanPreset(name, own ? fan.id : '', cfg)
            await refreshFans()
            setDrafts((all) => {
              const cur = all[fan.id]
              return { ...all, [fan.id]: { ...cur, loadedId: p.id, base: { ...cur.base, [cur.mode]: draftKey(cur, cur.mode) } } }
            })
            toast.success(x.t('fan.presets.created', { name: p.name }))
            return null
          } catch (e) {
            return x.errorText(asApiError(e))
          }
        }}
      />

      <NameDialog
        open={renaming}
        title={x.t('fan.renameTitle')}
        text={x.t('fan.renameText', { def: x.t('fan.defaultName', { n: fan.channel }) })}
        nameMax={catalog.nameMax}
        minLength={0}
        initial={fan.name}
        onClose={() => setRenaming(false)}
        onSubmit={async (name) => {
          try {
            setFans(await renameFan(fan.id, name))
            void refreshStatus()
            toast.success(x.t('fan.renamed'))
            return null
          } catch (e) {
            return x.errorText(asApiError(e))
          }
        }}
      />
    </div>
  )
}

function FanSwitcher({
  x,
  fans,
  statusFans,
  selected,
  onSelect,
  onRename,
}: {
  x: Texts
  fans: FanView[]
  statusFans: { id: string; rpm: number | null }[] | undefined
  selected: string
  onSelect: (id: string) => void
  onRename: () => void
}) {
  const cur = fans.find((f) => f.id === selected)
  return (
    <div className="flex flex-wrap items-center gap-2">
      <div role="group" aria-label={x.t('fan.switcher')} className="flex min-w-0 flex-wrap gap-2">
        {fans.map((f) => {
          const on = f.id === selected
          const rpm = statusFans?.find((s) => s.id === f.id)?.rpm ?? f.rpm
          return (
            <button
              key={f.id}
              type="button"
              aria-pressed={on}
              onClick={() => onSelect(f.id)}
              className={cn(
                'flex min-w-0 flex-col items-start rounded-lg px-3 py-1.5 text-left ring-1 ring-foreground/10 transition-[box-shadow,background-color] outline-none hover:bg-muted/50 focus-visible:ring-3 focus-visible:ring-ring/50',
                on ? 'bg-card ring-2 ring-primary' : 'bg-transparent',
                !f.connected && 'text-muted-foreground',
              )}
            >
              <span className="max-w-[12rem] truncate text-sm font-semibold">{x.fanName(f, f.id)}</span>
              <span className="text-xs whitespace-nowrap tabular-nums text-muted-foreground">
                {f.connected ? x.withUnit(rpm, 'rpm', 0) : x.t('fan.notConnected')}
              </span>
            </button>
          )
        })}
      </div>
      {cur ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={`${x.t('fan.rename')}: ${x.fanName(cur, cur.id)}`}
          title={x.t('fan.rename')}
          onClick={onRename}
        >
          <PencilIcon aria-hidden="true" />
        </Button>
      ) : null}
    </div>
  )
}

function BiosView({ x, fan }: { x: Texts; fan: FanView }) {
  const b = fan.bios
  if (!b) return <p className="text-sm text-muted-foreground">{x.t('fan.bios.none')}</p>
  const rows = [
    [x.t('fan.chip.start'), `${b.start} PWM`],
    [x.t('fan.chip.slope'), String(b.slope)],
    [x.t('fan.chip.p1'), x.withUnit(b.point1TempC, 'temp', 0)],
    [x.t('fan.chip.p2'), x.withUnit(b.point2TempC, 'temp', 0)],
    [x.t('fan.chip.p3'), x.withUnit(b.point3TempC, 'temp', 0)],
  ]
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm">
        {x.t('fan.bios.text')} <span className="text-muted-foreground">{x.t('fan.bios.taken', { time: x.fmtTime(b.at) ?? '—' })}</span>
      </p>
      <dl className="grid grid-cols-2 gap-2 sm:grid-cols-5">
        {rows.map(([k, v]) => (
          <div key={k} className="flex min-w-0 flex-col gap-0.5 rounded-lg bg-muted/50 px-3 py-2">
            <dt className="truncate text-xs text-muted-foreground">{k}</dt>
            <dd className="font-semibold whitespace-nowrap tabular-nums">{v}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

function CurveEditorBlock({
  x,
  fans,
  d,
  set,
  selected,
  setSelected,
  check,
  nowTemp,
}: {
  x: Texts
  fans: FansState
  d: Drafts
  set: (p: Partial<Drafts>) => void
  selected: number | null
  setSelected: (id: number | null) => void
  check: ReturnType<typeof checkCurve>
  nowTemp: number | null
}) {
  const pts = d.curve
  const selIdx = pts.findIndex((pt) => pt.id === selected)
  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_19rem]">
      <div className="flex min-w-0 flex-col gap-3">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <div className="flex items-center gap-2">
            <label htmlFor="fan-source" className="text-sm font-medium">
              {x.t('fan.sensor')}
            </label>
            <Select value={d.source} onValueChange={(v) => set({ source: v as FanSource })}>
              <SelectTrigger id="fan-source" size="sm" className="w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper">
                {fans.sources.map((src) => (
                  <SelectItem key={src} value={src}>
                    {x.t(`fan.source.${src}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <InfoTip name={x.t('fan.sensor')}>
              <HelpBody title={x.t('fan.sensor')} text={x.t('fan.help.sensor')} />
            </InfoTip>
          </div>
          <span className="ml-auto inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <span className="tabular-nums">{x.t('fan.curve.count', { n: pts.length, max: fans.curvePointsMax })}</span>
            <span aria-hidden="true">·</span>
            {x.t('fan.curve.hintTitle')}
            <InfoTip name={x.t('fan.curve.hintTitle')}>
              <HelpBody title={x.t('fan.curve.hintTitle')} text={x.t('fan.curve.hint')} />
            </InfoTip>
          </span>
        </div>
        <CurveChart
          x={x}
          points={pts}
          onChange={(curve) => set({ curve })}
          selected={selected}
          onSelect={setSelected}
          nowTemp={nowTemp}
          maxPoints={fans.curvePointsMax}
          minPoints={fans.curvePointsMin}
        />
      </div>
      <div className="flex min-w-0 flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <AddPointButton
            x={x}
            points={pts}
            maxPoints={fans.curvePointsMax}
            onAdd={(curve, id) => {
              set({ curve })
              setSelected(id)
            }}
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={selIdx < 0 || pts.length <= fans.curvePointsMin}
            onClick={() => {
              set({ curve: pts.filter((pt) => pt.id !== selected) })
              setSelected(null)
            }}
          >
            <Trash2Icon aria-hidden="true" />
            {selIdx < 0 ? x.t('fan.curve.remove') : x.t('fan.curve.removeN', { n: selIdx + 1 })}
          </Button>
        </div>
        <CurveTable
          x={x}
          points={pts}
          onChange={(curve) => set({ curve })}
          selected={selected}
          onSelect={setSelected}
          check={check}
          minPoints={fans.curvePointsMin}
        />
        {check.general.length ? (
          <p role="alert" className="text-sm text-destructive">
            {check.general.join(' ')}
          </p>
        ) : null}
      </div>
    </div>
  )
}

function FixedEditor({ x, value, onChange, err }: { x: Texts; value: string; onChange: (v: string) => void; err: string | null }) {
  const v = parseNum(value)
  const ok = Number.isFinite(v) && v >= 0 && v <= 100
  return (
    <div className="flex max-w-xl flex-col gap-3">
      <div className="flex items-end gap-4">
        <div className="flex w-28 flex-col gap-1.5">
          <label htmlFor="fan-fixed" className="text-sm font-medium">
            {x.t('fan.fixed.label')}
          </label>
          <NumberInput id="fan-fixed" value={value} unit="%" invalid={!!err} onChange={onChange} className="[&_input]:h-9" />
        </div>
        <div className="flex-1 pb-3">
          <Slider
            aria-label={x.t('fan.fixed.label')}
            min={0}
            max={100}
            step={1}
            value={[ok ? v : 0]}
            onValueChange={(vals) => onChange(String(vals[0]))}
          />
        </div>
      </div>
      {err ? (
        <p role="alert" className="text-sm text-destructive">
          {err}
        </p>
      ) : null}
    </div>
  )
}

function SavePresetDialog({
  x,
  open,
  fanName,
  summary,
  nameMax,
  onClose,
  onSubmit,
}: {
  x: Texts
  open: boolean
  fanName: string
  summary: string
  nameMax: number
  onClose: () => void
  onSubmit: (name: string, own: boolean) => Promise<string | null>
}) {
  const [scope, setScope] = useState<'fan' | 'all'>('fan')
  return (
    <NameDialog
      open={open}
      title={x.t('fan.presets.saveTitle')}
      text={x.t('fan.presets.saveText', { summary })}
      nameMax={nameMax}
      onClose={onClose}
      onSubmit={(name) => onSubmit(name, scope === 'fan')}
    >
      <div className="flex flex-col gap-1.5">
        <span id="fan-scope-label" className="text-sm font-medium">
          {x.t('fan.presets.scope')}
        </span>
        <ToggleGroup
          type="single"
          variant="outline"
          value={scope}
          onValueChange={(v) => v && setScope(v as 'fan' | 'all')}
          aria-labelledby="fan-scope-label"
          className="w-full"
        >
          <ToggleGroupItem value="fan" className="min-w-0 flex-1">
            <span className="truncate">{x.t('fan.presets.scopeFan', { fan: fanName })}</span>
          </ToggleGroupItem>
          <ToggleGroupItem value="all" className="flex-1">
            {x.t('fan.presets.scopeAll')}
          </ToggleGroupItem>
        </ToggleGroup>
      </div>
    </NameDialog>
  )
}
