import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { api, asApiError, type ApplyOutcome, type Preset } from '@/lib/api'
import { connectedFans, presetsFor, type FanChoice } from '@/lib/fan'
import { isFreqProfile, type FreqSetting } from '@/lib/freq'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { useApplyRunner, type Report } from './apply-report'
import { useConfirm } from './confirm'
import { SetFormView, useSetForm } from './set-form'
import { useConfirmHigh } from './use-confirm-high'
import { HelpBody, InfoTip } from './info-tip'
import { NumberInput } from './number-input'

// Fan select value meaning "no preset" (Select has no empty value).
const FAN_KEEP = '__keep'
const FAN_BIOS = '__bios'

const choiceValue = (c: FanChoice | undefined) => (!c ? FAN_KEEP : 'presetId' in c ? c.presetId : FAN_BIOS)
const valueChoice = (v: string): FanChoice | null => (v === FAN_KEEP ? null : v === FAN_BIOS ? { mode: 'bios' } : { presetId: v })

// Preset freq: an empty max frequency and "keep" mean the field is absent.
const FREQ_KEEP = '__keep'
interface FreqDraft {
  maxMHz: string
  boost: string // FREQ_KEEP | 'on' | 'off'
  profile: string // FREQ_KEEP | profile
}
const freqDraftOf = (f: FreqSetting | undefined): FreqDraft => ({
  maxMHz: f?.maxMHz !== undefined ? String(Math.round(f.maxMHz)) : '',
  boost: f?.boost === undefined ? FREQ_KEEP : f.boost ? 'on' : 'off',
  profile: f?.profile ?? FREQ_KEEP,
})

function runeLength(s: string) {
  return [...s].length
}

export function PresetEditor({
  preset,
  onClose,
  onReport,
  onChanged,
}: {
  preset: Preset | null
  onClose: () => void
  onReport: (r: Report | null) => void
  onChanged: (p: Preset) => void
}) {
  const { catalog, bounds, status, loadPresets, refreshStatus, fans, freq } = useApp()
  const x = useTexts(catalog)
  const form = useSetForm(catalog, bounds)
  const confirm = useConfirm()
  const confirmHigh = useConfirmHigh()
  const run = useApplyRunner()
  const [name, setName] = useState('')
  const [nameErr, setNameErr] = useState('')
  // Per-fan choice: id -> keep | BIOS mode | fan preset id.
  const [fanSel, setFanSel] = useState<Record<string, string>>({})
  const [freqSel, setFreqSel] = useState<FreqDraft>(freqDraftOf(undefined))
  const [freqErr, setFreqErr] = useState('')
  const [busy, setBusy] = useState(false)
  const open = !!preset
  const presetId = preset?.id

  // Fill the form on open only, so status polling doesn't reset edits.
  useEffect(() => {
    if (!preset) return
    form.fill(preset.set)
    setName(preset.builtin ? '' : preset.name)
    setNameErr('')
    setFanSel(Object.fromEntries(Object.entries(preset.fans ?? {}).map(([id, c]) => [id, choiceValue(c)])))
    setFreqSel(freqDraftOf(preset.freq))
    setFreqErr('')
  }, [presetId])

  if (!catalog) return null
  const active = !!preset && status?.active.kind === 'preset' && status.active.presetId === preset.id
  const pname = preset ? x.presetName(preset) : ''

  // Editing the active preset doesn't apply it, so apply explicitly; the report goes under presets.
  const afterChange = async (p: Preset, doneText: string) => {
    await loadPresets()
    if (active) {
      await run({
        label: x.presetName(p),
        set: p.set,
        request: () => api<ApplyOutcome>('POST', '/api/apply', { presetId: p.id }),
        onReport,
      }).catch(() => undefined)
    } else toast.success(doneText)
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!preset || busy) return
    setNameErr('')
    let newName: string | undefined
    if (!preset.builtin) {
      newName = name.trim()
      const n = runeLength(newName)
      if (n < 1 || n > catalog.nameMax) {
        setNameErr(x.t('err.name', { min: 1, max: catalog.nameMax }))
        document.getElementById('preset-name')?.focus()
        return
      }
    }
    const r = form.read()
    if (!r.ok) return
    if (!Object.keys(r.set.values).length && !r.set.perfMode) {
      toast.warning(x.t('toast.emptySet'))
      return
    }
    setFreqErr('')
    const freqBody: FreqSetting = {}
    const mt = freqSel.maxMHz.trim().replace(',', '.')
    if (mt !== '') {
      const v = Number(mt)
      const f = freq?.available ? freq : null
      if (!Number.isFinite(v) || (f && (v < f.minMHz - 0.5 || v > f.maxMHz + 0.5))) {
        setFreqErr(f ? x.t('err.range', { min: Math.ceil(f.minMHz), max: Math.floor(f.maxMHz), unit: x.unitOf('freq') }) : x.t('err.number'))
        document.getElementById('preset-freq-max')?.focus()
        return
      }
      freqBody.maxMHz = f && Math.abs(v - f.maxMHz) < 0.5 ? f.maxMHz : v
    }
    if (freqSel.boost !== FREQ_KEEP) freqBody.boost = freqSel.boost === 'on'
    if (isFreqProfile(freqSel.profile)) freqBody.profile = freqSel.profile
    if (r.warns.length && !(await confirmHigh(r.warns, r.set, 'save'))) return
    setBusy(true)
    try {
      // Whole map: "keep" means the channel is absent from the map.
      const fanMap: Record<string, FanChoice> = {}
      for (const [id, v] of Object.entries(fanSel)) {
        const c = valueChoice(v)
        if (c) fanMap[id] = c
      }
      // Send freq only if the machine supports it (otherwise the preset keeps what it had).
      const withFreq = freq?.available ? { freq: freqBody } : {}
      const body = preset.builtin ? { set: r.set, fans: fanMap, ...withFreq } : { name: newName, set: r.set, fans: fanMap, ...withFreq }
      const saved = await api<Preset>('PUT', `/api/presets/${encodeURIComponent(preset.id)}`, body)
      onClose()
      await afterChange(saved, x.t('toast.saved'))
    } catch (err) {
      const e2 = asApiError(err)
      if (e2.code === 'validation') {
        const rest = form.showServerErrors(e2.body.fields)
        const nameFe = rest.find((fe) => fe.field === 'name')
        if (nameFe) setNameErr(x.fieldErrText(nameFe))
        if (rest.some((fe) => fe.field !== 'name')) toast.error(x.errorText(e2))
      } else if (e2.code === 'name_taken' || e2.code === 'builtin') {
        setNameErr(x.errorText(e2))
      } else toast.error(x.errorText(e2))
    } finally {
      setBusy(false)
    }
  }

  const reset = async () => {
    if (!preset?.builtin) return
    const ok = await confirm({
      title: x.t('confirm.reset.title'),
      text: x.t('confirm.reset.text', { name: pname }),
      ok: x.t('confirm.reset.ok'),
    })
    if (!ok) return
    try {
      const p = await api<Preset>('POST', `/api/presets/${encodeURIComponent(preset.id)}/reset`, {})
      form.fill(p.set)
      onChanged(p)
      await afterChange(p, x.t('toast.reset'))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
  }

  const remove = async () => {
    if (!preset || preset.builtin) return
    let text = x.t('confirm.delete.text', { name: pname })
    if (active) text += ' ' + x.t('confirm.delete.active')
    const ok = await confirm({ title: x.t('confirm.delete.title'), text, ok: x.t('confirm.delete.ok'), danger: true })
    if (!ok) return
    try {
      await api('DELETE', `/api/presets/${encodeURIComponent(preset.id)}`)
      onClose()
      toast.success(x.t('toast.deleted'))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
    await loadPresets()
    await refreshStatus()
  }

  // The editor shows connected fans only; a choice for an unconnected one (from the preset) is kept as is.
  const editorFans = connectedFans(fans?.fans)

  const freqOn = freq?.available ? freq : null
  const notes = preset ? [x.t(preset.builtin ? 'editor.builtinNote' : 'editor.customNote')] : []
  if (active) notes.push(x.t('editor.activeNote'))

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        closeLabel={x.t('common.close')}
        className="flex max-h-[calc(100dvh-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl"
      >
        <form onSubmit={save} noValidate className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="border-b px-5 pt-5 pb-4">
            <DialogTitle className="pr-8 text-lg">{x.t('editor.title', { name: pname })}</DialogTitle>
            <DialogDescription className="text-pretty">{notes.join(' ')}</DialogDescription>
          </DialogHeader>
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4">
            {preset && !preset.builtin ? (
              <div className="mb-5 flex max-w-sm flex-col gap-1.5">
                <Label htmlFor="preset-name">{x.t('editor.name')}</Label>
                <Input
                  id="preset-name"
                  name="preset-name"
                  autoComplete="off"
                  maxLength={catalog.nameMax}
                  value={name}
                  aria-invalid={nameErr ? true : undefined}
                  aria-describedby={nameErr ? 'preset-name-msg' : undefined}
                  onChange={(e) => setName(e.target.value)}
                  className="h-9"
                />
                {nameErr ? (
                  <p id="preset-name-msg" role="alert" className="text-xs text-destructive">
                    {nameErr}
                  </p>
                ) : null}
              </div>
            ) : null}
            <SetFormView form={form} catalog={catalog} idPrefix="e" />
            {editorFans.length ? (
              <fieldset className="mt-6 border-t pt-5">
                <legend className="sr-only">{x.t('fan.link.label')}</legend>
                <div className="mb-2 flex items-center gap-1.5">
                  <span className="text-sm font-medium">{x.t('fan.link.label')}</span>
                  <InfoTip name={x.t('fan.link.label')}>
                    <HelpBody title={x.t('fan.link.label')} text={x.t('fan.link.help')} />
                  </InfoTip>
                </div>
                <div className="grid gap-x-6 gap-y-3 sm:grid-cols-2">
                  {editorFans.map((f) => {
                    const v = fanSel[f.id] ?? FAN_KEEP
                    const opts = presetsFor(fans?.presets ?? [], f.id)
                    const name = x.fanName(f, f.id)
                    return (
                      <div key={f.id} className="flex min-w-0 flex-col gap-1.5">
                        <Label htmlFor={`preset-fan-${f.id}`} className="truncate">
                          {name}
                        </Label>
                        <Select value={v} onValueChange={(nv) => setFanSel((s) => ({ ...s, [f.id]: nv }))}>
                          <SelectTrigger id={`preset-fan-${f.id}`} className="h-9 w-full">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent position="popper">
                            <SelectItem value={FAN_KEEP}>{x.t('fan.link.none')}</SelectItem>
                            <SelectItem value={FAN_BIOS}>{x.fanModeName('bios')}</SelectItem>
                            {opts.map((fp) => (
                              <SelectItem key={fp.id} value={fp.id}>
                                {x.fanPresetLabel(fp)}
                              </SelectItem>
                            ))}
                            {/* Preset gone from the list (deleted in another tab): still show the value. */}
                            {v !== FAN_KEEP && v !== FAN_BIOS && !opts.some((fp) => fp.id === v) ? <SelectItem value={v}>{v}</SelectItem> : null}
                          </SelectContent>
                        </Select>
                      </div>
                    )
                  })}
                </div>
              </fieldset>
            ) : null}
            {freqOn ? (
              <fieldset className="mt-6 border-t pt-5">
                <legend className="sr-only">{x.t('freq.link.label')}</legend>
                <div className="mb-2 flex items-center gap-1.5">
                  <span className="text-sm font-medium">{x.t('freq.link.label')}</span>
                  <InfoTip name={x.t('freq.link.label')}>
                    <HelpBody title={x.t('freq.link.label')} text={x.t('freq.link.help')} note={x.t('freq.limitsNote')} />
                  </InfoTip>
                </div>
                <div className="grid gap-x-6 gap-y-3 sm:grid-cols-3">
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <Label htmlFor="preset-freq-max">{x.t('freq.ceiling')}</Label>
                    <NumberInput
                      id="preset-freq-max"
                      value={freqSel.maxMHz}
                      unit={x.unitOf('freq')}
                      integer
                      placeholder={x.t('freq.link.keep')}
                      invalid={!!freqErr}
                      message={freqErr || null}
                      note={x.t('freq.link.ceilingHint', { min: Math.ceil(freqOn.minMHz), max: Math.floor(freqOn.maxMHz) })}
                      onChange={(v) => {
                        setFreqSel((s) => ({ ...s, maxMHz: v }))
                        setFreqErr('')
                      }}
                      className="[&_input]:h-9"
                    />
                  </div>
                  {freqOn.boost !== null ? (
                    <div className="flex min-w-0 flex-col gap-1.5">
                      <Label htmlFor="preset-freq-boost">{x.t('freq.boost')}</Label>
                      <Select value={freqSel.boost} onValueChange={(v) => setFreqSel((s) => ({ ...s, boost: v }))}>
                        <SelectTrigger id="preset-freq-boost" className="h-9 w-full">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent position="popper">
                          <SelectItem value={FREQ_KEEP}>{x.t('freq.link.keep')}</SelectItem>
                          <SelectItem value="on">{x.t('freq.on')}</SelectItem>
                          <SelectItem value="off">{x.t('freq.off')}</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                  ) : null}
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <Label htmlFor="preset-freq-profile">{x.t('freq.profile')}</Label>
                    <Select value={freqSel.profile} onValueChange={(v) => setFreqSel((s) => ({ ...s, profile: v }))}>
                      <SelectTrigger id="preset-freq-profile" className="h-9 w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent position="popper">
                        <SelectItem value={FREQ_KEEP}>{x.t('freq.link.keep')}</SelectItem>
                        {freqOn.profiles.map((pr) => (
                          <SelectItem key={pr} value={pr}>
                            {x.profileName(pr)}
                          </SelectItem>
                        ))}
                        {/* A preset profile this machine doesn't support is still shown. */}
                        {freqSel.profile !== FREQ_KEEP && !freqOn.profiles.includes(freqSel.profile as never) ? (
                          <SelectItem value={freqSel.profile}>{x.profileName(freqSel.profile)}</SelectItem>
                        ) : null}
                      </SelectContent>
                    </Select>
                  </div>
                </div>
              </fieldset>
            ) : null}
          </div>
          <DialogFooter className="mx-0 mb-0 flex-wrap gap-2 sm:justify-between">
            <div className="flex flex-col-reverse gap-2 sm:flex-row">
              {preset?.builtin ? (
                <Button type="button" variant="outline" onClick={reset}>
                  {x.t('editor.reset')}
                </Button>
              ) : (
                <Button type="button" variant="destructive-solid" onClick={remove}>
                  {x.t('editor.delete')}
                </Button>
              )}
            </div>
            <div className="flex flex-col-reverse gap-2 sm:flex-row">
              <Button type="button" variant="outline" onClick={onClose}>
                {x.t('common.cancel')}
              </Button>
              <Button type="submit" disabled={busy}>
                {busy ? x.t('common.saving') : x.t('common.save')}
              </Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
