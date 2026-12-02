import { useEffect, useRef, useState } from 'react'
import { CheckIcon, RotateCcwIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { Slider } from '@/components/ui/slider'
import { Switch } from '@/components/ui/switch'
import { asApiError } from '@/lib/api'
import { applyFreq, resetFreq, type FreqProfile, type FreqSetting, type FreqState } from '@/lib/freq'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts, type Texts } from '@/app/texts'
import { useConfirm } from '../confirm'
import { HelpBody, InfoTip } from '../info-tip'
import { NumberInput } from '../number-input'

const FREQ_POLL_MS = 2000

interface Draft {
  maxMHz: string // MHz, as typed
  boost: boolean
  profile: FreqProfile | ''
}

// Fields the panel doesn't hold show the current values.
function draftOf(f: FreqState): Draft {
  const profile = f.setting.profile ?? (f.profile && f.profiles.includes(f.profile) ? f.profile : (f.profiles[0] ?? ''))
  return {
    maxMHz: String(Math.round(f.setting.maxMHz ?? f.ceilingMHz)),
    boost: f.setting.boost ?? f.boost ?? false,
    profile,
  }
}

const parseMHz = (s: string) => {
  const t = s.trim().replace(',', '.').replace(/\s/g, '')
  return t === '' ? NaN : Number(t)
}

// Rebuild the draft only when this changes, not on every poll.
const settingKey = (f: FreqState) => JSON.stringify([f.managed, f.setting.maxMHz, f.setting.boost, f.setting.profile])

export function FreqTab() {
  const { catalog, freq, setFreq, refreshFreq } = useApp()
  const x = useTexts(catalog)
  const confirm = useConfirm()
  const [draft, setDraft] = useState<Draft | null>(() => (freq?.available ? draftOf(freq) : null))
  const [busy, setBusy] = useState<'apply' | 'reset' | null>(null)
  const [err, setErr] = useState('')
  const seen = useRef<string | null>(freq ? settingKey(freq) : null)

  useEffect(() => {
    const id = setInterval(() => {
      if (!document.hidden) void refreshFreq()
    }, FREQ_POLL_MS)
    void refreshFreq()
    return () => clearInterval(id)
  }, [refreshFreq])

  useEffect(() => {
    if (!freq?.available) return
    const k = settingKey(freq)
    if (k !== seen.current || !draft) {
      seen.current = k
      setDraft(draftOf(freq))
      setErr('')
    }
  }, [freq, draft])

  if (!freq) return <FreqSkeleton />
  if (!freq.available || !draft) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-semibold">{x.t('freq.title')}</CardTitle>
          <CardDescription className="max-w-prose text-pretty">{x.t('freq.unavailable')}</CardDescription>
        </CardHeader>
      </Card>
    )
  }

  const lo = Math.ceil(freq.minMHz)
  const hi = Math.floor(freq.maxMHz)
  const mhz = parseMHz(draft.maxMHz)
  const mhzOk = Number.isFinite(mhz) && mhz >= freq.minMHz - 0.5 && mhz <= freq.maxMHz + 0.5
  const set = (p: Partial<Draft>) => {
    setDraft((d) => (d ? { ...d, ...p } : d))
    setErr('')
  }

  const onApply = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (!mhzOk) {
      setErr(x.t('err.range', { min: lo, max: hi, unit: x.unitOf('freq') }))
      document.getElementById('freq-max')?.focus()
      return
    }
    const body: FreqSetting = { maxMHz: Math.abs(mhz - freq.maxMHz) < 0.5 ? freq.maxMHz : mhz }
    if (freq.boost !== null) body.boost = draft.boost
    if (draft.profile) body.profile = draft.profile
    setBusy('apply')
    try {
      const out = await applyFreq(body)
      setFreq(out)
      toast.success(x.t('freq.toast.applied'))
    } catch (e2) {
      const ae = asApiError(e2)
      const fe = ae.code === 'validation' ? ae.body.fields?.find((f) => f.field === 'maxMHz') : undefined
      if (fe) setErr(x.fieldErrText(fe))
      else toast.error(x.errorText(ae))
    } finally {
      setBusy(null)
    }
  }

  const onReset = async () => {
    if (busy) return
    const d = freq.defaults
    const ok = await confirm({
      title: x.t('freq.resetConfirm.title'),
      text: d ? x.t('freq.resetConfirm.text', { v: x.freqText(d) }) : x.t('freq.resetConfirm.noSnap'),
      ok: x.t('freq.resetConfirm.ok'),
    })
    if (!ok) return
    setBusy('reset')
    try {
      const out = await resetFreq()
      setFreq(out)
      toast.success(x.t('freq.toast.reset'))
    } catch (e2) {
      toast.error(x.errorText(asApiError(e2)))
      void refreshFreq()
    } finally {
      setBusy(null)
    }
  }

  const actual: FreqSetting = { maxMHz: freq.ceilingMHz, ...(freq.boost !== null ? { boost: freq.boost } : {}) }
  const actualProfile = freq.profile ? x.profileName(freq.profile) : x.t('freq.profileOther', { v: `${freq.governor}/${freq.epp}` })
  const mismatch = freq.mismatch.map((k) => x.fieldLabel(k)).join(', ')

  return (
    <div className="flex flex-col gap-6">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <CardTitle className="text-lg font-semibold">{x.t('freq.title')}</CardTitle>
            <span className="inline-flex items-center gap-1.5">
              <Badge variant="outline" className={cn(freq.managed ? 'border-heat/60 text-heat' : 'text-muted-foreground')}>
                {x.t(freq.managed ? 'freq.managed' : 'freq.unmanaged')}
              </Badge>
              <InfoTip name={x.t('freq.title')}>
                <HelpBody title={x.t(freq.managed ? 'freq.managed' : 'freq.unmanaged')} text={x.t('freq.help.state')} />
              </InfoTip>
            </span>
          </div>
          <CardDescription className="max-w-prose text-pretty">{x.t('freq.intro')}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-6">
          <div className="flex flex-col gap-1">
            <div className="flex items-center gap-1.5 text-sm text-muted-foreground">
              {x.t('freq.now')}
              <InfoTip name={x.t('freq.now')}>
                <HelpBody title={x.t('freq.now')} text={x.t('freq.help.now')} />
              </InfoTip>
            </div>
            <p className="text-3xl leading-none font-semibold tracking-tight tabular-nums" aria-live="off">
              {x.ghz(freq.curMHz)}
            </p>
            <p className="text-sm text-pretty text-muted-foreground tabular-nums">
              {x.t('freq.nowCeiling', { v: x.ghz(freq.ceilingMHz) })}
              {actual.boost !== undefined ? ` · ${x.t(actual.boost ? 'freq.boostOn' : 'freq.boostOff')}` : ''} · {actualProfile}
            </p>
          </div>

          <form id="freq-form" onSubmit={onApply} noValidate className="flex flex-col gap-6">
            <div className="grid gap-x-10 gap-y-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="flex min-h-5 items-center gap-1.5">
                  <label htmlFor="freq-max" className="text-sm font-medium">
                    {x.t('freq.ceiling')}
                  </label>
                  <InfoTip name={x.t('freq.ceiling')}>
                    <HelpBody title={x.t('freq.ceiling')} text={x.t('freq.help.ceiling')} meta={[x.t('freq.help.ceilingRange', { min: lo, max: hi })]} />
                  </InfoTip>
                  <span className="ml-auto text-sm text-muted-foreground tabular-nums">{mhzOk ? x.ghz(mhz) : '—'}</span>
                </div>
                <div className="flex items-center gap-4">
                  <div className="w-32 shrink-0">
                    <NumberInput
                      id="freq-max"
                      value={draft.maxMHz}
                      unit={x.unitOf('freq')}
                      integer
                      invalid={!!err}
                      onChange={(v) => set({ maxMHz: v })}
                      className="[&_input]:h-9"
                    />
                  </div>
                  <Slider
                    aria-label={x.t('freq.ceiling')}
                    min={lo}
                    max={hi}
                    step={1}
                    value={[mhzOk ? Math.min(hi, Math.max(lo, mhz)) : hi]}
                    onValueChange={(vals) => set({ maxMHz: String(vals[0]) })}
                    className="min-w-0 flex-1"
                  />
                </div>
                <div className="flex items-center justify-between text-xs text-muted-foreground tabular-nums">
                  <span>{x.ghz(lo)}</span>
                  <button
                    type="button"
                    className="rounded-sm underline-offset-2 hover:text-foreground hover:underline focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:outline-none"
                    onClick={() => set({ maxMHz: String(hi) })}
                  >
                    {x.t('freq.max')} {x.ghz(freq.maxMHz)}
                  </button>
                </div>
                {err ? (
                  <p role="alert" className="text-xs text-destructive">
                    {err}
                  </p>
                ) : null}
              </div>

              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="flex min-h-5 items-center gap-1.5">
                  <label htmlFor="freq-boost" className="text-sm font-medium">
                    {x.t('freq.boost')}
                  </label>
                  <InfoTip name={x.t('freq.boost')}>
                    <HelpBody title={x.t('freq.boost')} text={x.t('freq.help.boost')} />
                  </InfoTip>
                </div>
                {freq.boost === null ? (
                  <p className="text-sm text-muted-foreground">{x.t('freq.noBoost')}</p>
                ) : (
                  <div className="flex h-9 items-center gap-3">
                    <Switch id="freq-boost" checked={draft.boost} onCheckedChange={(v) => set({ boost: v })} />
                    <span className="text-sm">{x.t(draft.boost ? 'freq.on' : 'freq.off')}</span>
                  </div>
                )}
              </div>
            </div>

            <ProfilePicker x={x} profiles={freq.profiles} value={draft.profile} actual={freq.profile} onChange={(p) => set({ profile: p })} />

            <p className="max-w-prose text-xs text-pretty text-muted-foreground">{x.t('freq.limitsNote')}</p>
            {mismatch ? (
              <p role="status" className="text-sm text-warn-foreground">
                {x.t('freq.mismatch', { list: mismatch })}
              </p>
            ) : null}

            <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
              <Button type="submit" size="lg" disabled={busy !== null} className="w-full sm:w-auto">
                <CheckIcon aria-hidden="true" />
                {busy === 'apply' ? x.t('freq.applying') : x.t('freq.apply')}
              </Button>
              <Button type="button" size="lg" variant="outline" disabled={busy !== null} onClick={onReset} className="w-full sm:w-auto">
                <RotateCcwIcon aria-hidden="true" />
                {x.t('freq.reset')}
              </Button>
            </div>
            <p className="text-xs text-pretty text-muted-foreground tabular-nums">
              {freq.defaults
                ? x.t('freq.defaults', { v: x.freqText(freq.defaults), time: x.fmtTime(freq.defaults.at) ?? '—' })
                : x.t('freq.defaultsNone')}
            </p>
          </form>
        </CardContent>
      </Card>
    </div>
  )
}

function ProfilePicker({
  x,
  profiles,
  value,
  actual,
  onChange,
}: {
  x: Texts
  profiles: FreqProfile[]
  value: FreqProfile | ''
  actual: FreqProfile | ''
  onChange: (p: FreqProfile) => void
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex min-h-5 items-center gap-1.5">
        <span id="freq-profile-label" className="text-sm font-medium">
          {x.t('freq.profile')}
        </span>
        <InfoTip name={x.t('freq.profile')}>
          <HelpBody title={x.t('freq.profile')} text={x.t('freq.help.profile')} />
        </InfoTip>
      </div>
      <div role="radiogroup" aria-labelledby="freq-profile-label" className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {profiles.map((p) => {
          const on = value === p
          return (
            <button
              key={p}
              type="button"
              role="radio"
              aria-checked={on}
              onClick={() => onChange(p)}
              className={cn(
                'flex min-w-0 flex-col items-start gap-0.5 rounded-xl bg-card px-3.5 py-3 text-left ring-1 ring-foreground/10 transition-[box-shadow,background-color] outline-none hover:bg-muted/40 focus-visible:ring-3 focus-visible:ring-ring/50',
                on && 'ring-2 ring-primary',
              )}
            >
              <span className="w-full text-[0.8125rem] font-semibold break-words hyphens-auto sm:text-sm">{x.profileName(p)}</span>
              <span className="text-xs text-muted-foreground">
                {x.t(`freq.profileDesc.${p}`)}
                {actual === p ? <span className="text-heat"> · {x.t('freq.now').toLowerCase()}</span> : null}
              </span>
            </button>
          )
        })}
      </div>
    </div>
  )
}

function FreqSkeleton() {
  return (
    <div className="flex flex-col gap-4 rounded-xl p-6 ring-1 ring-foreground/10">
      <Skeleton className="h-6 w-48" />
      <Skeleton className="h-4 w-full max-w-prose" />
      <Skeleton className="h-10 w-40" />
      <Skeleton className="h-24 w-full" />
    </div>
  )
}
