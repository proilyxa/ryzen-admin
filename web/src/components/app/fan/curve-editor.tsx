import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { PlusIcon, Trash2Icon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { interpolate } from '@/lib/fan'
import { cn } from '@/lib/utils'
import type { Texts } from '@/app/texts'
import { NumberInput } from '../number-input'
import { addPoint, newPointId, parseNum, type CurveCheck, type CurvePoint } from './drafts'

const TEMP_MAX = 100

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v))

// The curve is non-decreasing; with bad neighbors fall back to 0–100.
function pctBounds(pts: CurvePoint[], i: number): [number, number] {
  const prev = i > 0 ? parseNum(pts[i - 1].p) : NaN
  const next = i < pts.length - 1 ? parseNum(pts[i + 1].p) : NaN
  const lo = Number.isFinite(prev) ? clamp(prev, 0, 100) : 0
  const hi = Number.isFinite(next) ? clamp(next, 0, 100) : 100
  return lo > hi ? [0, 100] : [lo, hi]
}

// Chart margins (px): % labels on the left, °C at the bottom.
const M = { l: 34, r: 12, t: 14, b: 26 }

// Custom SVG, not Recharts: dragging needs pointer capture and inverse coordinate mapping.
export function CurveChart({
  x,
  points,
  onChange,
  selected,
  onSelect,
  nowTemp,
  maxPoints,
  minPoints,
}: {
  x: Texts
  points: CurvePoint[]
  onChange: (pts: CurvePoint[]) => void
  selected: number | null
  onSelect: (id: number | null) => void
  nowTemp: number | null
  maxPoints: number
  minPoints: number
}) {
  const boxRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const [size, setSize] = useState({ w: 640, h: 280 })
  const drag = useRef<{ id: number; pointerId: number } | null>(null)
  const [dragging, setDragging] = useState<number | null>(null)
  const [hover, setHover] = useState<{ t: number; y: number } | null>(null)
  const touchTip = useRef(false)
  // Latest points for pointer handlers (between renders).
  const ptsRef = useRef(points)
  useLayoutEffect(() => {
    ptsRef.current = points
  }, [points])

  useLayoutEffect(() => {
    const el = boxRef.current
    if (!el) return
    const measure = () => {
      const w = Math.max(240, Math.round(el.clientWidth))
      setSize({ w, h: w < 480 ? 240 : 290 })
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  // touchmove preventDefault (non-passive listener) stops page scroll while dragging a point.
  useEffect(() => {
    const svg = svgRef.current
    if (!svg) return
    const stop = (e: TouchEvent) => {
      if (drag.current) e.preventDefault()
    }
    svg.addEventListener('touchmove', stop, { passive: false })
    return () => svg.removeEventListener('touchmove', stop)
  }, [])

  // A touch outside the chart hides a tooltip opened by touch.
  useEffect(() => {
    if (!hover || !touchTip.current) return
    const away = (e: PointerEvent) => {
      if (!svgRef.current?.contains(e.target as Node)) setHover(null)
    }
    document.addEventListener('pointerdown', away)
    return () => document.removeEventListener('pointerdown', away)
  }, [hover])

  const W = size.w - M.l - M.r
  const H = size.h - M.t - M.b
  const sx = (t: number) => M.l + (clamp(t, 0, TEMP_MAX) / TEMP_MAX) * W
  const sy = (p: number) => M.t + (1 - clamp(p, 0, 100) / 100) * H

  const parsed = points.map((pt) => ({ id: pt.id, t: parseNum(pt.t), p: parseNum(pt.p) }))
  const valid = parsed.filter((pt) => Number.isFinite(pt.t) && Number.isFinite(pt.p))

  const toData = (clientX: number, clientY: number) => {
    const r = svgRef.current!.getBoundingClientRect()
    const px = ((clientX - r.left) / r.width) * size.w
    const py = ((clientY - r.top) / r.height) * size.h
    return { t: ((px - M.l) / W) * TEMP_MAX, p: (1 - (py - M.t) / H) * 100 }
  }

  // Integers; the point stops at its neighbors, so the curve stays non-decreasing.
  const place = (id: number, t: number, p: number) => {
    const pts = ptsRef.current
    const i = pts.findIndex((pt) => pt.id === id)
    if (i < 0) return
    const prev = i > 0 ? parseNum(pts[i - 1].t) : NaN
    const next = i < pts.length - 1 ? parseNum(pts[i + 1].t) : NaN
    let lo = Number.isFinite(prev) ? prev + 1 : 0
    let hi = Number.isFinite(next) ? next - 1 : TEMP_MAX
    if (lo > hi) [lo, hi] = [0, TEMP_MAX]
    const nt = clamp(Math.round(t), lo, hi)
    const [plo, phi] = pctBounds(pts, i)
    const np = clamp(Math.round(p), plo, phi)
    if (String(nt) === pts[i].t && String(np) === pts[i].p) return
    const out = pts.slice()
    out[i] = { ...pts[i], t: String(nt), p: String(np) }
    ptsRef.current = out
    onChange(out)
  }

  const startDrag = (e: React.PointerEvent, id: number) => {
    if (e.button !== 0) return
    e.preventDefault()
    e.stopPropagation()
    svgRef.current?.setPointerCapture(e.pointerId)
    drag.current = { id, pointerId: e.pointerId }
    setDragging(id)
    onSelect(id)
  }
  const showTip = (e: React.PointerEvent) => {
    const r = svgRef.current!.getBoundingClientRect()
    const d = toData(e.clientX, e.clientY)
    const t = Math.round(d.t)
    if (t < 0 || t > TEMP_MAX) return setHover(null)
    setHover({ t, y: ((e.clientY - r.top) / r.height) * size.h })
  }
  const move = (e: React.PointerEvent) => {
    if (!drag.current && e.pointerType !== 'touch') showTip(e)
    if (!drag.current || drag.current.pointerId !== e.pointerId) return
    const d = toData(e.clientX, e.clientY)
    place(drag.current.id, d.t, d.p)
  }
  const end = (e: React.PointerEvent) => {
    if (!drag.current || drag.current.pointerId !== e.pointerId) return
    drag.current = null
    setDragging(null)
  }

  const addAt = (e: React.MouseEvent) => {
    if (points.length >= maxPoints) return
    const d = toData(e.clientX, e.clientY)
    const t = clamp(Math.round(d.t), 0, TEMP_MAX)
    const temps = parsed.map((pt) => pt.t)
    if (temps.some((v) => v === t)) return
    const idx = temps.findIndex((v) => Number.isFinite(v) && v > t)
    const at = idx < 0 ? points.length : idx
    const [plo, phi] = pctBounds([...points.slice(0, at), { id: 0, t: '', p: '' }, ...points.slice(at)], at)
    const p = clamp(Math.round(d.p), plo, phi)
    const pt = { id: newPointId(), t: String(t), p: String(p) }
    onChange([...points.slice(0, at), pt, ...points.slice(at)])
    onSelect(pt.id)
  }

  const onKey = (e: React.KeyboardEvent, id: number) => {
    const pt = parsed.find((q) => q.id === id)
    if (!pt) return
    const step = e.shiftKey ? 5 : 1
    let t = pt.t
    let p = pt.p
    switch (e.key) {
      case 'ArrowLeft':
        t -= step
        break
      case 'ArrowRight':
        t += step
        break
      case 'ArrowUp':
        p += step
        break
      case 'ArrowDown':
        p -= step
        break
      case 'Delete':
      case 'Backspace':
        e.preventDefault()
        if (points.length > minPoints) {
          onChange(points.filter((q) => q.id !== id))
          onSelect(null)
        }
        return
      default:
        return
    }
    e.preventDefault()
    if (Number.isFinite(t) && Number.isFinite(p)) place(id, t, p)
  }

  const line = valid.map((pt) => `${sx(pt.t)},${sy(pt.p)}`).join(' ')
  const first = valid[0]
  const last = valid[valid.length - 1]
  const xTicks = size.w < 480 ? [0, 20, 40, 60, 80, 100] : [0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100]
  const yTicks = [0, 20, 40, 60, 80, 100]
  const sorted = valid.every((pt, i) => i === 0 || pt.t > valid[i - 1].t)
  const curveNow =
    nowTemp !== null && sorted && valid.length
      ? interpolate(valid.map((pt) => ({ tempC: pt.t, pct: pt.p })), nowTemp)
      : null
  const fmt = (v: number, unit: 'temp' | 'pct') => x.withUnit(v, unit, 0)

  // Outside the points, the speed of the nearest end point, like the service.
  const dragPt = dragging !== null ? valid.find((pt) => pt.id === dragging) : undefined
  let tip: { t: number; p: number; y: number } | null = null
  if (dragPt) tip = { t: dragPt.t, p: dragPt.p, y: sy(dragPt.p) }
  else if (hover && sorted && valid.length) {
    tip = { t: hover.t, p: interpolate(valid.map((pt) => ({ tempC: pt.t, pct: pt.p })), hover.t), y: hover.y }
  }
  const tipText = tip ? `${fmt(Math.round(tip.t), 'temp')} → ${fmt(Math.round(tip.p), 'pct')}` : ''
  const tipW = Math.round(tipText.length * 7 + 18)
  const tipH = 24
  let tipX = 0
  let tipY = 0
  if (tip) {
    // Flip sides near the edges so the tooltip doesn't cover the cursor.
    tipX = sx(tip.t) + 14
    if (tipX + tipW > size.w - 2) tipX = sx(tip.t) - 14 - tipW
    tipX = clamp(tipX, 2, size.w - tipW - 2)
    tipY = tip.y - tipH - 14
    if (tipY < 2) tipY = tip.y + 18
    tipY = clamp(tipY, 2, size.h - tipH - 2)
  }

  return (
    <div ref={boxRef} className="w-full min-w-0">
      <svg
        ref={svgRef}
        width={size.w}
        height={size.h}
        viewBox={`0 0 ${size.w} ${size.h}`}
        role="group"
        aria-label={x.t('fan.curve.chart')}
        className={cn('block max-w-full select-none', dragging !== null && 'cursor-grabbing')}
        onPointerMove={move}
        onPointerUp={end}
        onPointerCancel={end}
        onLostPointerCapture={end}
        onPointerLeave={(e) => {
          if (e.pointerType !== 'touch' && !drag.current) setHover(null)
        }}
        onPointerDown={(e) => {
          if (e.target === svgRef.current) onSelect(null)
          if (e.pointerType !== 'touch' || drag.current) return
          const el = e.target as Element
          if (el.closest('[data-point]') || el.closest('[data-testid="curve-line"]')) return
          // Touch: tapping empty space shows the tooltip, a second tap hides it.
          touchTip.current = true
          if (hover) setHover(null)
          else showTip(e)
        }}
      >
        {yTicks.map((v) => (
          <g key={`y${v}`}>
            <line x1={M.l} x2={M.l + W} y1={sy(v)} y2={sy(v)} className="stroke-border" strokeDasharray={v === 0 ? undefined : '3 4'} />
            <text x={M.l - 6} y={sy(v)} dy="0.32em" textAnchor="end" className="fill-muted-foreground text-[11px] tabular-nums">
              {v}
            </text>
          </g>
        ))}
        {xTicks.map((v) => (
          <g key={`x${v}`}>
            <line x1={sx(v)} x2={sx(v)} y1={M.t} y2={M.t + H} className="stroke-border/70" strokeDasharray="3 4" />
            <text x={sx(v)} y={M.t + H + 16} textAnchor="middle" className="fill-muted-foreground text-[11px] tabular-nums">
              {v}
            </text>
          </g>
        ))}
        <text x={M.l + W} y={M.t + H + 16} dx={-2} textAnchor="end" className="sr-only">
          {x.t('fan.curve.axisTemp')}
        </text>

        {/* Speed is constant before the first point and after the last. */}
        {first ? (
          <>
            <line x1={M.l} x2={sx(first.t)} y1={sy(first.p)} y2={sy(first.p)} className="stroke-heat/60" strokeWidth={2} strokeDasharray="4 4" />
            <line x1={sx(last.t)} x2={M.l + W} y1={sy(last.p)} y2={sy(last.p)} className="stroke-heat/60" strokeWidth={2} strokeDasharray="4 4" />
          </>
        ) : null}
        <polyline points={line} fill="none" className="stroke-heat" strokeWidth={2.5} strokeLinejoin="round" strokeLinecap="round" />
        {/* Wide invisible stroke: the click area for adding a point. */}
        {points.length < maxPoints ? (
          <polyline
            points={line}
            fill="none"
            stroke="transparent"
            strokeWidth={18}
            strokeLinecap="round"
            className="cursor-copy"
            onClick={addAt}
            data-testid="curve-line"
          />
        ) : null}

        {nowTemp !== null && nowTemp >= 0 && nowTemp <= TEMP_MAX ? (
          <g aria-hidden="true">
            <line x1={sx(nowTemp)} x2={sx(nowTemp)} y1={M.t} y2={M.t + H} className="stroke-ok" strokeWidth={1.5} />
            <text
              x={sx(nowTemp)}
              y={M.t + H - 6}
              dx={nowTemp > 80 ? -4 : 4}
              textAnchor={nowTemp > 80 ? 'end' : 'start'}
              className="fill-ok-foreground text-[11px] font-medium tabular-nums"
            >
              {x.t('fan.curve.now', { v: x.withUnit(nowTemp, 'temp', 1) })}
            </text>
            {curveNow !== null ? <circle cx={sx(nowTemp)} cy={sy(curveNow)} r={4} className="fill-ok stroke-card" strokeWidth={2} /> : null}
          </g>
        ) : null}

        {valid.map((pt) => {
          const i = points.findIndex((q) => q.id === pt.id)
          const sel = selected === pt.id
          return (
            <g
              key={pt.id}
              role="button"
              tabIndex={0}
              aria-pressed={sel}
              aria-label={x.t('fan.curve.pointAria', { n: i + 1, t: pt.t, p: pt.p })}
              className="cursor-grab touch-none outline-none [&:focus-visible>circle.ring]:opacity-100"
              onPointerDown={(e) => startDrag(e, pt.id)}
              onKeyDown={(e) => onKey(e, pt.id)}
              onFocus={() => onSelect(pt.id)}
              data-point={i + 1}
            >
              <circle cx={sx(pt.t)} cy={sy(pt.p)} r={20} fill="transparent" />
              <circle className="ring opacity-0 fill-none stroke-ring" cx={sx(pt.t)} cy={sy(pt.p)} r={11} strokeWidth={3} />
              <circle
                cx={sx(pt.t)}
                cy={sy(pt.p)}
                r={sel ? 7.5 : 6}
                className={cn(sel ? 'fill-heat stroke-card' : 'fill-card stroke-heat')}
                strokeWidth={sel ? 2.5 : 2.5}
              />
              {sel ? (
                <text
                  x={sx(pt.t)}
                  y={sy(pt.p)}
                  dy={pt.p > 85 ? 22 : -14}
                  textAnchor={pt.t < 12 ? 'start' : pt.t > 88 ? 'end' : 'middle'}
                  className="fill-foreground text-[11px] font-semibold tabular-nums"
                >
                  {fmt(pt.t, 'temp')} → {fmt(pt.p, 'pct')}
                </text>
              ) : null}
            </g>
          )
        })}
        {tip ? (
          <g aria-hidden="true" pointerEvents="none">
            <line x1={sx(tip.t)} x2={sx(tip.t)} y1={M.t} y2={M.t + H} className="stroke-muted-foreground" strokeWidth={1} strokeDasharray="2 3" />
            <circle cx={sx(tip.t)} cy={sy(tip.p)} r={4.5} className="fill-heat stroke-card" strokeWidth={2} />
            <g transform={`translate(${tipX},${tipY})`}>
              <rect width={tipW} height={tipH} rx={6} className="fill-popover stroke-border" />
              <text x={tipW / 2} y={tipH / 2} dy="0.35em" textAnchor="middle" className="fill-popover-foreground text-[12px] font-semibold tabular-nums">
                {tipText}
              </text>
            </g>
          </g>
        ) : null}
      </svg>
      <div className="mt-1 flex flex-wrap justify-between gap-x-4 gap-y-1 text-xs text-muted-foreground">
        <span>↑ {x.t('fan.curve.axisPct')}</span>
        <span>{x.t('fan.curve.axisTemp')} →</span>
      </div>
    </div>
  )
}

export function CurveTable({
  x,
  points,
  onChange,
  selected,
  onSelect,
  check,
  minPoints,
}: {
  x: Texts
  points: CurvePoint[]
  onChange: (pts: CurvePoint[]) => void
  selected: number | null
  onSelect: (id: number | null) => void
  check: CurveCheck
  minPoints: number
}) {
  const set = (id: number, patch: Partial<CurvePoint>) => onChange(points.map((pt) => (pt.id === id ? { ...pt, ...patch } : pt)))
  return (
    <table className="w-full text-sm">
      <thead className="text-left text-xs text-muted-foreground">
        <tr>
          <th className="w-8 pb-1.5 font-medium">#</th>
          <th className="pb-1.5 font-medium">{x.t('fan.curve.temp')}</th>
          <th className="pb-1.5 pl-2 font-medium">{x.t('fan.curve.pct')}</th>
          <th className="w-9 pb-1.5" />
        </tr>
      </thead>
      <tbody>
        {points.map((pt, i) => {
          const err = check.rows[pt.id]
          const sel = selected === pt.id
          return (
            <tr key={pt.id} className={cn('align-top', sel && 'bg-heat/8')} onFocusCapture={() => onSelect(pt.id)}>
              <td className="py-1 pl-1 tabular-nums text-muted-foreground">
                <span className="flex h-8 items-center">{i + 1}</span>
              </td>
              <td className="py-1">
                <NumberInput
                  id={`fc-t-${pt.id}`}
                  aria-label={`${x.t('fan.curve.temp')} ${i + 1}`}
                  value={pt.t}
                  unit={x.unitOf('temp')}
                  invalid={!!err?.t}
                  message={err?.t}
                  onChange={(v) => set(pt.id, { t: v })}
                />
              </td>
              <td className="py-1 pl-2">
                <NumberInput
                  id={`fc-p-${pt.id}`}
                  aria-label={`${x.t('fan.curve.pct')} ${i + 1}`}
                  value={pt.p}
                  unit="%"
                  invalid={!!err?.p}
                  message={err?.p}
                  onChange={(v) => set(pt.id, { p: v })}
                />
              </td>
              <td className="py-1 pl-1 text-right">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  disabled={points.length <= minPoints}
                  aria-label={x.t('fan.curve.removeN', { n: i + 1 })}
                  title={x.t('fan.curve.remove')}
                  onClick={() => {
                    onChange(points.filter((q) => q.id !== pt.id))
                    if (sel) onSelect(null)
                  }}
                >
                  <Trash2Icon aria-hidden="true" />
                </Button>
              </td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}

export function AddPointButton({
  x,
  points,
  maxPoints,
  onAdd,
}: {
  x: Texts
  points: CurvePoint[]
  maxPoints: number
  onAdd: (pts: CurvePoint[], id: number) => void
}) {
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      disabled={points.length >= maxPoints}
      onClick={() => {
        const r = addPoint(points)
        if (r) onAdd(r.pts, r.id)
      }}
    >
      <PlusIcon aria-hidden="true" />
      {x.t('fan.curve.add')}
    </Button>
  )
}
