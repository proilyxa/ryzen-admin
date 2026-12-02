import { lazy, Suspense, useEffect, useState } from 'react'
import { CpuIcon, FanIcon, GaugeIcon, MonitorIcon, MoonIcon, SettingsIcon, SlidersHorizontalIcon, SunIcon, ZapIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Toaster } from '@/components/ui/sonner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { TooltipProvider } from '@/components/ui/tooltip'
import { ConfirmProvider } from '@/components/app/confirm'
import { ManualSection } from '@/components/app/manual-section'
import { NowSection } from '@/components/app/now-section'
import { PresetsSection } from '@/components/app/presets-section'
import { SettingsTab } from '@/components/app/settings-tab'
import { FIRMWARE_CAPS_ID } from '@/components/app/firmware-caps'
import { UndervoltTab } from '@/components/app/undervolt/undervolt-tab'
import { BenchSkeleton } from '@/components/app/bench/bench-skeleton'
import { FanTabSkeleton } from '@/components/app/fan/fan-skeleton'
import { ControlSkeleton, PlainSkeleton } from '@/components/app/skeletons'
import { asApiError } from '@/lib/api'
import { dismissCrash, reapplyUndervolt, resetUndervolt } from '@/lib/undervolt'
import { useConfirm } from '@/components/app/confirm'
import { I18nProvider } from '@/lib/i18n'
import { useTheme } from '@/lib/theme'
import { cn } from '@/lib/utils'
import { AppProvider, useApp } from '@/app/store'
import { useTexts } from '@/app/texts'

// Recharts lives in its own chunk, prefetched after load so the first open doesn't wait.
const loadBenchTab = () => import('@/components/app/bench/bench-tab')
const BenchTab = lazy(loadBenchTab)
const loadFanTab = () => import('@/components/app/fan/fan-tab')
const FanTab = lazy(() => loadFanTab().then((m) => ({ default: m.FanTab })))
const loadFreqTab = () => import('@/components/app/freq/freq-tab')
const FreqTab = lazy(() => loadFreqTab().then((m) => ({ default: m.FreqTab })))

const TAB_CLS = 'gap-1 px-0.5 text-[0.75rem] sm:gap-1.5 sm:px-3 sm:text-sm'

const TABS = ['control', 'bench', 'undervolt', 'freq', 'fan', 'settings'] as const
type Tab = (typeof TABS)[number]

function tabFromHash(): Tab {
  const h = location.hash.replace(/^#/, '')
  return (TABS as readonly string[]).includes(h) ? (h as Tab) : 'control'
}

function useHashTab(): [Tab, (t: string) => void] {
  const [tab, setTab] = useState<Tab>(tabFromHash)
  useEffect(() => {
    const on = () => setTab(tabFromHash())
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  const select = (t: string) => {
    if (!(TABS as readonly string[]).includes(t)) return
    history.replaceState(null, '', `#${t}`)
    setTab(t as Tab)
  }
  return [tab, select]
}

export default function App() {
  return (
    <I18nProvider>
      <TooltipProvider delayDuration={200}>
        <AppProvider>
          <ConfirmProvider>
            <Shell />
          </ConfirmProvider>
        </AppProvider>
      </TooltipProvider>
    </I18nProvider>
  )
}

function Shell() {
  const { catalog, status, online, booted } = useApp()
  const x = useTexts(catalog)
  const theme = useTheme()
  const [tab, setTab] = useHashTab()

  useEffect(() => {
    if (catalog) {
      void loadBenchTab().catch(() => {})
      void loadFanTab().catch(() => {})
      void loadFreqTab().catch(() => {})
    }
  }, [catalog])

  const ThemeIcon = theme.mode === 'auto' ? MonitorIcon : theme.mode === 'light' ? SunIcon : MoonIcon
  const conn = !online ? 'lost' : !status ? 'wait' : status.available ? 'live' : 'noAdjuster'
  const connText = x.t(conn === 'lost' ? 'conn.lost' : conn === 'wait' ? 'conn.wait' : conn === 'live' ? 'conn.live' : 'conn.noAdjuster')

  return (
    <Tabs value={tab} onValueChange={setTab} className="min-h-dvh gap-0">
      {/* The hash holds the tab, so the skip link moves focus instead of changing the URL. */}
      <a
        href="#main"
        onClick={(e) => {
          e.preventDefault()
          document.getElementById('main')?.focus()
        }}
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-background focus:px-3 focus:py-2 focus:ring-2 focus:ring-ring"
      >
        {x.t('skip')}
      </a>
      <header className="sticky top-0 z-40 border-b bg-background/90 backdrop-blur supports-backdrop-filter:bg-background/75">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2.5 sm:px-6">
          {/* Fixed width: the demo badge and CPU family arriving with status don't shift the tabs. */}
          <div className="flex min-w-0 items-center gap-2.5 sm:w-60 sm:shrink-0 md:w-[22rem]">
            <img src="/favicon.svg" alt="" width={24} height={24} className="size-6 shrink-0" />
            <span className="text-base font-semibold tracking-tight" translate="no">
              Ryzen Admin
            </span>
            <span
              role="img"
              aria-label={connText}
              title={connText}
              className={cn(
                'size-2 shrink-0 rounded-full transition-colors',
                conn === 'live' && 'bg-ok shadow-[0_0_0_3px] shadow-ok/20',
                conn === 'wait' && 'bg-muted-foreground/40',
                conn === 'noAdjuster' && 'bg-warn',
                conn === 'lost' && 'bg-destructive',
              )}
            />
            {status?.fake ? (
              <Badge variant="outline" className="border-warn/50 text-warn-foreground">
                {x.t('demo')}
              </Badge>
            ) : null}
            {status?.family ? (
              <span className="hidden min-w-0 truncate text-sm text-muted-foreground md:inline" translate="no">
                {status.family}
              </span>
            ) : null}
          </div>
          <div className="ml-auto flex items-center gap-2 sm:order-last">
            <Button
              variant="ghost"
              size="icon"
              onClick={theme.cycle}
              aria-label={x.t(`theme.${theme.mode}`)}
              title={x.t(`theme.${theme.mode}`)}
            >
              <ThemeIcon aria-hidden="true" />
            </Button>
          </div>
          {/* On phones icons are hidden (Fan/Settings show only icons): the only way it fits in 390 px. */}
          <TabsList className="order-last h-9! w-full sm:order-none sm:w-auto">
            <TabsTrigger value="control" className={TAB_CLS}>
              <SlidersHorizontalIcon aria-hidden="true" className="max-sm:hidden" />
              {x.t('tab.control')}
            </TabsTrigger>
            <TabsTrigger value="bench" className={TAB_CLS}>
              <GaugeIcon aria-hidden="true" className="max-sm:hidden" />
              {x.t('tab.bench')}
            </TabsTrigger>
            <TabsTrigger value="undervolt" className={TAB_CLS}>
              <ZapIcon aria-hidden="true" className="max-sm:hidden" />
              {x.t('tab.undervolt')}
            </TabsTrigger>
            <TabsTrigger value="freq" className={TAB_CLS}>
              <CpuIcon aria-hidden="true" className="max-sm:hidden" />
              {x.t('tab.freq')}
            </TabsTrigger>
            <TabsTrigger value="fan" className={cn(TAB_CLS, 'max-sm:flex-none max-sm:px-2')} title={x.t('tab.fan')}>
              <FanIcon aria-hidden="true" />
              <span className="max-sm:sr-only">{x.t('tab.fan')}</span>
            </TabsTrigger>
            <TabsTrigger value="settings" className={cn(TAB_CLS, 'max-sm:flex-none max-sm:px-2')} title={x.t('tab.settings')}>
              <SettingsIcon aria-hidden="true" />
              <span className="max-sm:sr-only">{x.t('tab.settings')}</span>
            </TabsTrigger>
          </TabsList>
        </div>
      </header>

      {/* min-h-dvh keeps the footer below the fold until the tabs render (booted), so nothing jumps. */}
      <main id="main" tabIndex={-1} className="mx-auto min-h-dvh w-full max-w-6xl flex-1 px-4 pt-5 pb-10 outline-none sm:px-6">
        {booted ? <Banners onOpenCaps={() => openCaps(setTab)} /> : null}
        <TabsContent value="control" className="flex flex-col gap-8">
          {booted ? (
            <>
              <NowSection />
              <PresetsSection />
              <ManualSection />
            </>
          ) : (
            <ControlSkeleton />
          )}
        </TabsContent>
        <TabsContent value="bench">
          {booted ? (
            <Suspense fallback={<BenchSkeleton label={x.t('bench.loading')} />}>
              <BenchTab />
            </Suspense>
          ) : (
            <BenchSkeleton label={x.t('loading')} />
          )}
        </TabsContent>
        <TabsContent value="undervolt">{booted ? <UndervoltTab /> : <PlainSkeleton />}</TabsContent>
        <TabsContent value="freq">
          {booted ? (
            <Suspense fallback={<PlainSkeleton />}>
              <FreqTab />
            </Suspense>
          ) : (
            <PlainSkeleton />
          )}
        </TabsContent>
        <TabsContent value="fan">
          {booted ? (
            <Suspense fallback={<FanTabSkeleton />}>
              <FanTab />
            </Suspense>
          ) : (
            <FanTabSkeleton />
          )}
        </TabsContent>
        <TabsContent value="settings">{booted ? <SettingsTab /> : <PlainSkeleton />}</TabsContent>
      </main>

      <footer className="mx-auto w-full max-w-6xl px-4 pb-8 text-xs text-muted-foreground sm:px-6">{x.t('footer.lan')}</footer>
      <Toaster theme={theme.dark ? 'dark' : 'light'} position="bottom-right" />
    </Tabs>
  )
}

// Settings mounts on the next frame, so the caps section is looked up over several frames.
function openCaps(setTab: (t: string) => void) {
  setTab('settings')
  let tries = 0
  const find = () => {
    const el = document.getElementById(FIRMWARE_CAPS_ID)
    if (el) {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' })
      el.querySelector<HTMLElement>('button')?.focus({ preventScroll: true })
    } else if (++tries < 30) requestAnimationFrame(find)
  }
  requestAnimationFrame(find)
}

function Banners({ onOpenCaps }: { onOpenCaps: () => void }) {
  const { catalog, status, online, undervolt, setUndervolt } = useApp()
  const x = useTexts(catalog)
  const confirm = useConfirm()
  const items: React.ReactNode[] = []
  const savedCrash = undervolt?.savedCrash
  if (savedCrash) {
    const values = x.uvValues(savedCrash)
    const reapply = async () => {
      const ok = await confirm({
        title: x.t('uv.savedCrash.confirm.title', { values }),
        text: x.t('uv.savedCrash.confirm.text'),
        ok: x.t('uv.savedCrash.reapply'),
        danger: true,
      })
      if (!ok) return
      try {
        const out = await reapplyUndervolt()
        setUndervolt(out.undervolt)
        toast.success(x.t('uv.savedCrash.toast'))
      } catch (e) {
        toast.error(x.errorText(asApiError(e)))
      }
    }
    const reset = async () => {
      const ok = await confirm({
        title: x.t('uv.resetConfirm.title'),
        text: x.t('uv.resetConfirm.text'),
        ok: x.t('uv.resetConfirm.ok'),
        danger: true,
      })
      if (!ok) return
      try {
        const out = await resetUndervolt()
        setUndervolt(out.undervolt)
        toast.success(x.t('uv.toast.reset'))
      } catch (e) {
        toast.error(x.errorText(asApiError(e)))
      }
    }
    items.push(
      <div key="uv-saved-crash" role="alert" className="flex flex-col gap-2 rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm sm:flex-row sm:items-start sm:gap-4">
        <div className="flex-1">
          <p className="font-semibold">{x.t('uv.savedCrash.title')}</p>
          <p className="mt-0.5 text-pretty">{x.t('uv.savedCrash.text', { values, time: x.fmtTime(savedCrash.at) ?? '—' })}</p>
        </div>
        <div className="flex flex-wrap gap-2 self-start">
          <Button variant="outline" size="sm" onClick={reset}>
            {x.t('uv.reset')}
          </Button>
          <Button variant="ghost" size="sm" onClick={reapply}>
            {x.t('uv.savedCrash.reapply')}
          </Button>
        </div>
      </div>,
    )
  }
  const crash = undervolt?.lastCrash
  if (crash) {
    const params = { values: x.uvValues(crash), time: x.fmtTime(crash.at) ?? '—' }
    items.push(
      <div key="uv-crash" role="alert" className="flex flex-col gap-2 rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm sm:flex-row sm:items-start sm:gap-4">
        <div className="flex-1">
          <p className="font-semibold">{x.t('uv.crash.title')}</p>
          <p className="mt-0.5 text-pretty">
            {x.t(crash.source === 'apply' ? 'uv.crash.textApply' : crash.verified ? 'uv.crash.textVerified' : 'uv.crash.text', params)}
          </p>
        </div>
        <Button
          variant="outline"
          size="sm"
          className="self-start"
          onClick={async () => {
            try {
              setUndervolt(await dismissCrash())
            } catch (e) {
              toast.error(x.errorText(asApiError(e)))
            }
          }}
        >
          {x.t('uv.crash.dismiss')}
        </Button>
      </div>,
    )
  }
  if (!online) {
    items.push(
      <div key="off" role="alert" className="rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm font-medium">
        {x.t('conn.lost')}
      </div>,
    )
  }
  if (status && !status.available) {
    items.push(
      <div key="adj" role="alert" className="rounded-lg border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm">
        <p className="font-semibold">{x.t('banner.adjuster.title')}</p>
        <p className="mt-0.5">{x.t('banner.adjuster.text')}</p>
        {status.error ? (
          <pre className="mt-2 max-h-40 overflow-auto rounded-md bg-background/60 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap">
            {status.error}
          </pre>
        ) : null}
      </div>,
    )
  }
  // Reconcile keeps resending these, so the banner clears itself once the value sticks.
  const notAccepted = status?.notAccepted ?? []
  if (notAccepted.length) {
    items.push(
      <div key="notAccepted" role="status" className="flex flex-col gap-2 rounded-lg border border-warn/50 bg-warn/10 px-4 py-3 text-sm sm:flex-row sm:items-start sm:gap-4">
        <div className="min-w-0 flex-1">
          <p className="font-semibold">{x.t('banner.notAccepted.title')}</p>
          <ul className="mt-1 flex flex-col gap-0.5">
            {notAccepted.map((na) => {
              const g = x.groupOf(na.key) ?? ''
              const since = x.fmtTime(na.since)
              const freqVal = (v: number, text?: string) =>
                na.key === 'freq.maxMHz'
                  ? x.ghz(v)
                  : na.key === 'freq.boost'
                    ? x.t(v ? 'freq.on' : 'freq.off')
                    : x.profileName(text)
              const isFreq = na.key.startsWith('freq.')
              return (
                <li key={na.key} className="text-pretty">
                  <span className="font-medium">
                    {x.t('banner.notAccepted.item', {
                      name: x.paramName(na.key),
                      want: isFreq ? freqVal(na.requested, na.requestedText) : x.withUnit(na.requested, g),
                      got: isFreq ? freqVal(na.actual, na.actualText) : x.withUnit(na.actual, g),
                    })}
                  </span>
                  {since ? <span className="text-muted-foreground"> · {x.t('banner.notAccepted.since', { time: since })}</span> : null}
                </li>
              )
            })}
          </ul>
          <p className="mt-1.5 max-w-prose text-pretty text-muted-foreground">{x.t('banner.notAccepted.text')}</p>
        </div>
        <Button variant="outline" size="sm" className="self-start" onClick={onOpenCaps}>
          {x.t('banner.notAccepted.caps')}
        </Button>
      </div>,
    )
  }
  // Fans existed before but hwmon doesn't list them: DKMS didn't rebuild it87 for the new kernel.
  if (status?.fanDriverMissing) {
    items.push(
      <div key="fan-driver" role="alert" className="rounded-lg border border-warn/50 bg-warn/10 px-4 py-3 text-sm">
        <p className="font-semibold">{x.t('fan.driverMissing.title')}</p>
        <p className="mt-0.5 text-pretty">{x.t('fan.driverMissing.text')}</p>
      </div>,
    )
  }
  // Fan fell back to the chip (unreadable temperature or rejected speed) until the service restores the mode.
  for (const f of status?.fans ?? []) {
    const fb = f.available ? f.fallback : undefined
    if (!fb) continue
    items.push(
      <div key={`fan-fallback-${f.id}`} role="alert" className="rounded-lg border border-warn/50 bg-warn/10 px-4 py-3 text-sm">
        <p className="font-semibold">{x.t('fan.fallback.title', { fan: x.fanName(f, f.id) })}</p>
        <p className="mt-0.5 text-pretty">
          {x.t(fb.reason === 'write_failed' ? 'fan.fallback.write_failed' : 'fan.fallback.temp_unavailable', {
            time: x.fmtTime(fb.since) ?? '—',
          })}
        </p>
      </div>,
    )
  }
  return items.length ? <div className="mb-5 flex flex-col gap-2">{items}</div> : null
}
