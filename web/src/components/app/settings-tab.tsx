import { useEffect, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { api, asApiError, type FieldError, type Group, type Settings } from '@/lib/api'
import type { DictKey } from '@/lib/dict'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { FactoryCard } from './factory-card'
import { FirmwareCapsCard } from './firmware-caps'
import { HelpBody, InfoTip } from './info-tip'
import { NumberInput } from './number-input'

// Bounds the server enforces (core): reconcile interval and benchmark auto-stop.
const RECONCILE_MIN = 1 // no upper bound
const BENCH_STOP_MIN = 60
const BENCH_STOP_MAX = 105

interface Draft {
  reconcileEnabled: boolean
  reconcileSec: string
  warnPowerW: string
  benchStopTempC: string
  groups: Record<string, { min: string; max: string }>
}

function toDraft(s: Settings, groups: Group[]): Draft {
  return {
    reconcileEnabled: s.reconcileEnabled,
    reconcileSec: String(s.reconcileSec),
    warnPowerW: String(s.bounds.warnPowerW),
    benchStopTempC: String(s.benchStopTempC),
    groups: Object.fromEntries(
      groups.map((g) => {
        const r = s.bounds.groups[g]
        return [g, { min: r ? String(r.min) : '', max: r ? String(r.max) : '' }]
      }),
    ),
  }
}

function parseNum(raw: string): number {
  const s = raw.trim().replace(',', '.').replace(/[\u2212\u2013]/g, '-')
  return s === '' ? NaN : Number(s)
}

export function SettingsTab() {
  const { catalog, settings, setSettings } = useApp()
  const { setLang } = useI18n()
  const x = useTexts(catalog)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [errors, setErrors] = useState<Record<string, FieldError>>({})
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (settings && catalog && !draft) setDraft(toDraft(settings, catalog.groups))
  }, [settings, catalog, draft])

  if (!catalog || !settings || !draft) {
    return <p className="py-10 text-center text-sm text-muted-foreground">{x.t('loading')}</p>
  }

  const pristine = toDraft(settings, catalog.groups)
  const dirty = JSON.stringify(pristine) !== JSON.stringify(draft)

  const changeLang = async (next: string) => {
    if (next !== 'ru' && next !== 'en') return
    if (next === settings.lang) return
    try {
      const saved = await api<Settings>('PUT', '/api/settings', { ...settings, lang: next })
      setSettings({ ...settings, lang: saved.lang })
      setLang(saved.lang)
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    if (saving) return
    const errs: Record<string, FieldError> = {}
    const ranges: Record<string, { min: number; max: number }> = {}
    for (const g of catalog.groups) {
      const min = parseNum(draft.groups[g].min)
      const max = parseNum(draft.groups[g].max)
      if (!Number.isFinite(min) || !Number.isFinite(max)) errs[g] = { field: g, code: 'nan' }
      ranges[g] = { min, max }
    }
    const warn = parseNum(draft.warnPowerW)
    if (!Number.isFinite(warn)) errs.warnPowerW = { field: 'warnPowerW', code: 'nan' }
    const sec = parseNum(draft.reconcileSec)
    if (!Number.isFinite(sec)) errs.reconcileSec = { field: 'reconcileSec', code: 'nan' }
    else if (!Number.isInteger(sec)) errs.reconcileSec = { field: 'reconcileSec', code: 'int' }
    else if (sec < RECONCILE_MIN) errs.reconcileSec = { field: 'reconcileSec', code: 'out_of_range', min: RECONCILE_MIN }
    const stop = parseNum(draft.benchStopTempC)
    if (!Number.isFinite(stop)) errs.benchStopTempC = { field: 'benchStopTempC', code: 'nan' }
    else if (!Number.isInteger(stop)) errs.benchStopTempC = { field: 'benchStopTempC', code: 'int' }
    setErrors(errs)
    if (Object.keys(errs).length) {
      toast.warning(x.t('toast.fixFields'))
      return
    }
    setSaving(true)
    try {
      const saved = await api<Settings>('PUT', '/api/settings', {
        lang: settings.lang,
        bounds: { groups: ranges, warnPowerW: warn },
        reconcileEnabled: draft.reconcileEnabled,
        reconcileSec: sec,
        benchStopTempC: stop,
      })
      setSettings(saved)
      setDraft(toDraft(saved, catalog.groups))
      toast.success(x.t('toast.settings'))
    } catch (err) {
      const e2 = asApiError(err)
      if (e2.code === 'validation') {
        const map: Record<string, FieldError> = {}
        for (const fe of e2.body.fields ?? []) map[fe.field] = fe
        setErrors(map)
        const known = new Set<string>([...catalog.groups, 'warnPowerW', 'reconcileSec', 'benchStopTempC'])
        const unknown = (e2.body.fields ?? []).filter((fe) => !known.has(fe.field))
        toast.warning(unknown.length ? x.errorText(e2) : x.t('toast.fixFields'))
      } else toast.error(x.errorText(e2))
    } finally {
      setSaving(false)
    }
  }

  const revert = () => {
    setDraft(pristine)
    setErrors({})
  }

  const set = (patch: Partial<Draft>) => setDraft({ ...draft, ...patch })
  const setGroup = (g: string, side: 'min' | 'max', v: string) => {
    setDraft({ ...draft, groups: { ...draft.groups, [g]: { ...draft.groups[g], [side]: v } } })
    if (errors[g]) setErrors(({ [g]: _drop, ...rest }) => rest)
  }
  const msg = (field: string) => (errors[field] ? x.fieldErrText(errors[field]) : null)

  return (
    <form onSubmit={save} noValidate className="flex flex-col gap-6">
      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-semibold">{x.t('settings.general')}</CardTitle>
        </CardHeader>
        <CardContent className="grid gap-x-10 gap-y-6 md:grid-cols-3">
          <div className="flex flex-col gap-5">
            <SettingRow
              id="s-lang"
              label={x.t('settings.lang')}
              help={<HelpBody title={x.t('settings.lang')} text={x.t('help.lang')} />}
            >
              <Select value={settings.lang} onValueChange={changeLang}>
                <SelectTrigger id="s-lang" className="h-9 w-full sm:w-48">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent position="popper">
                  <SelectItem value="ru">Русский</SelectItem>
                  <SelectItem value="en">English</SelectItem>
                </SelectContent>
              </Select>
            </SettingRow>
          </div>
          <div className="flex flex-col gap-5">
            <SettingRow
              id="s-reconcile"
              label={x.t('settings.reconcile')}
              help={<HelpBody title={x.t('settings.reconcile')} text={x.t('help.reconcile')} />}
            >
              <div className="flex h-9 items-center">
                <Switch
                  id="s-reconcile"
                  checked={draft.reconcileEnabled}
                  onCheckedChange={(v) => set({ reconcileEnabled: v })}
                />
              </div>
            </SettingRow>

            <SettingRow
              id="s-interval"
              label={x.t('settings.interval')}
              help={
                <HelpBody
                  title={x.t('settings.interval')}
                  text={x.t('help.interval', { min: RECONCILE_MIN })}
                />
              }
            >
              <div className="flex flex-col sm:w-48">
                <NumberInput
                  id="s-interval"
                  integer
                  value={draft.reconcileSec}
                  unit={x.unitOf('time')}
                  invalid={!!errors.reconcileSec}
                  message={msg('reconcileSec')}
                  onChange={(v) => set({ reconcileSec: v })}
                  className="[&_input]:h-9"
                />
              </div>
            </SettingRow>
          </div>
          <div className="flex flex-col gap-5">
            <SettingRow
              id="s-warn"
              label={x.t('settings.warn')}
              help={
                <HelpBody
                  title={x.t('settings.warn')}
                  text={x.t('help.warn', { max: x.withUnit(catalog.ceiling.power, 'power', 0) })}
                />
              }
            >
              <div className="flex flex-col sm:w-48">
                <NumberInput
                  id="s-warn"
                  value={draft.warnPowerW}
                  unit={x.unitOf('power')}
                  invalid={!!errors.warnPowerW}
                  message={msg('warnPowerW')}
                  note={x.t('settings.warnNote')}
                  onChange={(v) => set({ warnPowerW: v })}
                  className="[&_input]:h-9"
                />
              </div>
            </SettingRow>

            <SettingRow
              id="s-bench-stop"
              label={x.t('settings.benchStop')}
              help={
                <HelpBody
                  title={x.t('settings.benchStop')}
                  text={x.t('help.benchStop', { min: BENCH_STOP_MIN, max: BENCH_STOP_MAX })}
                />
              }
            >
              <div className="flex flex-col sm:w-48">
                <NumberInput
                  id="s-bench-stop"
                  integer
                  value={draft.benchStopTempC}
                  unit={x.unitOf('temp')}
                  invalid={!!errors.benchStopTempC}
                  message={msg('benchStopTempC')}
                  onChange={(v) => set({ benchStopTempC: v })}
                  className="[&_input]:h-9"
                />
              </div>
            </SettingRow>
          </div>
        </CardContent>
      </Card>

      <FactoryCard />

      <FirmwareCapsCard />

      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-semibold">{x.t('settings.bounds')}</CardTitle>
          <CardDescription className="max-w-prose">{x.t('settings.boundsHint')}</CardDescription>
        </CardHeader>
        <CardContent className="px-0 sm:px-4">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="pl-4 sm:pl-2">{x.t('settings.group')}</TableHead>
                <TableHead>{x.t('settings.min')}</TableHead>
                <TableHead className="pr-4 sm:pr-2">{x.t('settings.max')}</TableHead>
                <TableHead className="hidden pr-2 text-right sm:table-cell">{x.t('settings.ceiling')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {catalog.groups.map((g) => {
                const gname = x.t(('group.' + g) as DictKey)
                const unit = x.unitOf(g)
                // Undervolt is bounded on both sides: −50…0.
                const floor = catalog.floor[g]
                const ceil = floor !== undefined ? `${x.offset(floor)}…${x.offset(catalog.ceiling[g])}` : x.withUnit(catalog.ceiling[g], g, 0)
                const err = msg(g)
                return (
                  <TableRow key={g} className="hover:bg-transparent">
                    <TableCell className="pl-4 align-top sm:pl-2">
                      <div className="flex h-8 items-center gap-1.5 font-medium">
                        {gname}
                        <InfoTip name={gname}>
                          <HelpBody title={gname} text={x.t('help.bounds', { group: gname, ceil })} />
                        </InfoTip>
                      </div>
                      <div className="text-xs text-muted-foreground tabular-nums sm:hidden">
                        {x.t('settings.ceiling')} {ceil}
                      </div>
                    </TableCell>
                    <TableCell className="w-28 align-top sm:w-36">
                      <NumberInput
                        id={`b-${g}-min`}
                        aria-label={`${gname}: ${x.t('settings.min')}`}
                        value={draft.groups[g].min}
                        unit={unit}
                        signed={floor !== undefined}
                        invalid={!!errors[g]}
                        onChange={(v) => setGroup(g, 'min', v)}
                      />
                    </TableCell>
                    <TableCell className="w-28 pr-4 align-top sm:w-36 sm:pr-2">
                      <NumberInput
                        id={`b-${g}-max`}
                        aria-label={`${gname}: ${x.t('settings.max')}`}
                        value={draft.groups[g].max}
                        unit={unit}
                        signed={floor !== undefined}
                        invalid={!!errors[g]}
                        onChange={(v) => setGroup(g, 'max', v)}
                      />
                      {err ? (
                        <p role="alert" className="mt-1 text-xs whitespace-normal text-destructive">
                          {err}
                        </p>
                      ) : null}
                    </TableCell>
                    <TableCell className="hidden pr-2 text-right align-top tabular-nums text-muted-foreground sm:table-cell">
                      <div className="flex h-8 items-center justify-end">{ceil}</div>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <div className="sticky bottom-0 z-10 -mx-4 flex flex-wrap items-center gap-3 border-t bg-background/95 px-4 py-3 backdrop-blur supports-backdrop-filter:bg-background/80 sm:mx-0 sm:rounded-xl sm:border">
        <Button type="submit" size="lg" disabled={saving}>
          {saving ? x.t('settings.saving') : x.t('settings.save')}
        </Button>
        <Button type="button" size="lg" variant="ghost" onClick={revert} disabled={!dirty || saving}>
          {x.t('settings.revert')}
        </Button>
        <span className={cn('text-xs text-muted-foreground', !dirty && 'invisible')}>{x.t('settings.dirty')}</span>
      </div>
    </form>
  )
}

function SettingRow({ id, label, help, children }: { id: string; label: string; help: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex min-h-5 items-center gap-1.5">
        <label htmlFor={id} className="text-sm font-medium">
          {label}
        </label>
        <InfoTip name={label}>{help}</InfoTip>
      </div>
      {children}
    </div>
  )
}
