import { useEffect, useRef } from 'react'
import { Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { asApiError } from '@/lib/api'
import { changesOf, type BenchRequest } from '@/lib/bench'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { useConfirm } from '../confirm'
import { BenchCharts } from './bench-chart'
import { BenchForm } from './bench-form'
import { BenchHistory } from './bench-history'
import { BenchSkeleton } from './bench-skeleton'
import { BenchProgress } from './bench-live'
import { BenchSummaryView } from './bench-summary'
import { useBenchTexts } from './bench-texts'
import { useBench } from './use-bench'

export default function BenchTab() {
  const { catalog, settings, status, presets } = useApp()
  const x = useTexts(catalog)
  const bx = useBenchTexts(x, presets)
  const confirm = useConfirm()
  const { view, start, stop, clearHistory } = useBench()
  const { running, run, samples, summary, history } = view

  const wasRunning = useRef<string | null>(null)
  useEffect(() => {
    if (running && run) {
      wasRunning.current = run.id
      return
    }
    const id = wasRunning.current
    if (!id || !summary || summary.id !== id) return
    wasRunning.current = null
    if (summary.stopReason === 'completed') toast.success(x.t('bench.toast.done'))
    else if (summary.stopReason === 'overheat') toast.warning(x.t('bench.toast.overheat'))
    else if (summary.stopReason === 'error') toast.error(x.t('bench.toast.error'))
  }, [running, run, summary, x])

  if (!view.loaded) {
    return <BenchSkeleton label={x.t('bench.loading')} />
  }

  const onStart = async (req: BenchRequest) => {
    try {
      await start(req)
      return true
    } catch (e) {
      toast.error(bx.errorText(asApiError(e)))
      return false
    }
  }
  const onStop = async () => {
    // Stopped manually: the summary is already on screen, no toast needed.
    wasRunning.current = null
    try {
      await stop()
    } catch (e) {
      toast.error(bx.errorText(asApiError(e)))
    }
  }
  const onClear = async () => {
    const ok = await confirm({
      title: x.t('bench.confirmClear.title'),
      text: x.t('bench.confirmClear.text', { n: history.length }),
      ok: x.t('bench.confirmClear.ok'),
      danger: true,
    })
    if (!ok) return
    try {
      await clearHistory()
      toast.success(x.t('bench.toast.cleared'))
    } catch (e) {
      toast.error(bx.errorText(asApiError(e)))
    }
  }

  // Limits step along change events, so a mid-run preset switch shows from that moment.
  const runChanges = run ? changesOf(run) : []
  const stopTempC = running && run ? run.stopTempC : (settings?.benchStopTempC ?? null)
  // After the run ends, show its chart only if the summary belongs to that same run.
  const showLastChart = !running && run && samples.length > 0 && summary?.id === run.id

  return (
    <div className="flex flex-col gap-6">
      <Card>
        <CardHeader>
          <CardTitle className="text-lg font-semibold">{x.t('bench.setup')}</CardTitle>
          <CardDescription className="max-w-prose text-pretty">{x.t('bench.setupHint')}</CardDescription>
        </CardHeader>
        <CardContent>
          <BenchForm
            x={x}
            running={running}
            stressNgAvailable={view.stressNgAvailable}
            stopTempC={stopTempC}
            fake={!!status?.fake}
            onStart={onStart}
            onStop={onStop}
          />
        </CardContent>
      </Card>

      {running && run ? (
        <Card aria-labelledby="bench-live-h">
          <CardHeader>
            <CardTitle id="bench-live-h" className="sr-only">
              {x.t('bench.running')}
            </CardTitle>
            <BenchProgress x={x} bx={bx} run={run} elapsedSec={view.elapsedSec} samples={samples} />
          </CardHeader>
          <CardContent>
            {samples.length ? (
              <BenchCharts
                x={x}
                bx={bx}
                samples={samples}
                durationSec={run.durationSec}
                changes={runChanges}
                stopTempC={stopTempC}
              />
            ) : (
              <p className="py-10 text-center text-sm text-muted-foreground">{x.t('bench.chart.waiting')}</p>
            )}
          </CardContent>
        </Card>
      ) : null}

      {!running && summary ? (
        <Card aria-labelledby="bench-sum-h">
          <CardHeader>
            <CardTitle id="bench-sum-h" className="text-lg font-semibold">
              {x.t('bench.summary')}
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-6">
            <BenchSummaryView x={x} bx={bx} s={summary} />
            {showLastChart && run ? (
              <BenchCharts x={x} bx={bx} samples={samples} durationSec={0} changes={runChanges} stopTempC={run.stopTempC} />
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      <Card aria-labelledby="bench-hist-h">
        <CardHeader>
          <CardTitle id="bench-hist-h" className="text-lg font-semibold">
            {x.t('bench.history')}
          </CardTitle>
          <CardDescription className="max-w-prose text-pretty">{x.t('bench.historyHint')}</CardDescription>
          {history.length ? (
            <CardAction>
              <Button variant="ghost" size="sm" onClick={onClear} className="text-muted-foreground hover:text-destructive">
                <Trash2Icon aria-hidden="true" />
                {x.t('bench.clear')}
              </Button>
            </CardAction>
          ) : null}
        </CardHeader>
        <CardContent>
          <BenchHistory x={x} bx={bx} items={history} />
        </CardContent>
      </Card>
    </div>
  )
}
