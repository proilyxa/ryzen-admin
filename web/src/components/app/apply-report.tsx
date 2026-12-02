import { useCallback } from 'react'
import { CircleAlertIcon, CircleCheckIcon, Loader2Icon, TriangleAlertIcon } from 'lucide-react'
import { api, asApiError, type ApplyOutcome, type LimitSet, type Status } from '@/lib/api'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { failedLines, useTexts } from '@/app/texts'

export interface Report {
  kind: 'pending' | 'ok' | 'warn' | 'error'
  lines: string[]
  details?: string[] // ryzenadj refusal lines verbatim
}

export function ApplyReport({ report, className }: { report: Report | null; className?: string }) {
  // The region is always live (aria-live), even when empty; otherwise screen readers miss the first message.
  return (
    <div aria-live="polite" className={cn(report ? '' : 'sr-only', className)}>
      {report ? (
        <div
          className={cn(
            'flex gap-2.5 rounded-lg border px-3 py-2.5 text-sm',
            report.kind === 'pending' && 'border-border bg-muted/50 text-muted-foreground',
            report.kind === 'ok' && 'border-ok/30 bg-ok/8 text-foreground',
            report.kind === 'warn' && 'border-warn/40 bg-warn/10 text-foreground',
            report.kind === 'error' && 'border-destructive/40 bg-destructive/8 text-foreground',
          )}
        >
          {report.kind === 'pending' ? (
            <Loader2Icon className="mt-0.5 size-4 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden="true" />
          ) : report.kind === 'ok' ? (
            <CircleCheckIcon className="mt-0.5 size-4 shrink-0 text-ok-foreground" aria-hidden="true" />
          ) : report.kind === 'warn' ? (
            <TriangleAlertIcon className="mt-0.5 size-4 shrink-0 text-warn-foreground" aria-hidden="true" />
          ) : (
            <CircleAlertIcon className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
          )}
          <div className="flex min-w-0 flex-col gap-1">
            {report.lines.map((l, i) => (
              <p key={i} className={cn('break-words text-pretty', i === 0 && 'font-medium')}>
                {l}
              </p>
            ))}
            {report.details?.length ? (
              <pre className="mt-1 max-h-40 overflow-auto rounded-md bg-muted px-2 py-1.5 font-mono text-xs whitespace-pre-wrap">
                {report.details.join('\n')}
              </pre>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}

// request performs the call; set is what's being applied (for reading back).
export function useApplyRunner() {
  const { catalog, setStatus, applying, setApplying } = useApp()
  const x = useTexts(catalog)

  return useCallback(
    async (opts: {
      label: string
      set: LimitSet | null
      request: () => Promise<ApplyOutcome>
      onReport: (r: Report | null) => void
    }): Promise<boolean> => {
      if (applying) return false
      setApplying(true)
      opts.onReport({ kind: 'pending', lines: [x.t('report.applying', { name: opts.label })] })
      let out: ApplyOutcome
      try {
        out = await opts.request()
      } catch (e) {
        const err = asApiError(e)
        setApplying(false)
        if (err.code === 'needs_confirm' || err.code === 'validation') {
          // The caller handles these responses (confirmation, field errors).
          opts.onReport(null)
          throw err
        }
        opts.onReport({ kind: 'error', lines: [x.t('report.failed', { error: x.errorText(err) })] })
        return false
      }
      // Read back what actually stuck: fetch fresh status instead of waiting for the poll.
      let status: Status | null = null
      let readErr = ''
      try {
        status = await api<Status>('GET', '/api/status')
        setStatus(status)
      } catch (e) {
        readErr = x.errorText(asApiError(e))
      }
      setApplying(false)
      opts.onReport(describe(x, (catalog?.defs ?? []).map((d) => d.key), opts.label, opts.set, out, status, readErr))
      return true
    },
    [applying, setApplying, setStatus, x, catalog],
  )
}

function describe(
  x: ReturnType<typeof useTexts>,
  order: string[],
  label: string,
  set: LimitSet | null,
  out: ApplyOutcome,
  status: Status | null,
  readErr: string,
): Report {
  const failed = Object.entries(out.failed ?? {})
  const mism = out.mismatch ?? []
  const lines: string[] = []
  let details: string[] | undefined
  let kind: Report['kind'] = 'ok'
  const actual = status?.actual ?? {}
  const desired = status?.desired?.values ?? set?.values ?? {}

  if (failed.length) {
    kind = 'warn'
    lines.push(
      x.t('report.partial', {
        name: label,
        list: failed
          .map(([k, text]) => (k === 'unknown' ? x.t('failed.unknown', { n: failedLines(text).length }) : x.paramName(k)))
          .join(', '),
      }),
    )
    details = failed.flatMap(([, text]) => failedLines(text))
  }
  if (mism.length) {
    kind = 'warn'
    lines.push(
      x.t('report.mismatch', {
        list: mism.map((k) => `${x.paramName(k)} (${x.t('now.mismatch', { want: valueText(x, k, desired[k]), got: valueText(x, k, actual[k]) })})`).join(', '),
      }),
    )
  }
  if (!failed.length && !mism.length) lines.push(x.t('report.ok', { name: label }))
  // Firmware clamping isn't an error: the report stays calm and just says what's set.
  const caps = out.capped ?? {}
  const capped = order.filter((k) => caps[k] !== undefined)
  if (capped.length) {
    lines.push(
      x.t('report.capped', {
        list: capped
          .map((k) =>
            x.t('report.cappedItem', {
              name: x.paramName(k),
              got: valueText(x, k, caps[k]),
              want: valueText(x, k, set?.values[k] ?? desired[k]),
            }),
          )
          .join(', '),
      }),
    )
  }

  if (!status || !status.available) {
    if (kind === 'ok') kind = 'warn'
    lines.push(x.t('report.readFailed', { error: status?.error || readErr || x.t('err.internal') }))
  } else if (set) {
    // Catalog order, not object key order.
    const keys = order.filter((k) => k in set.values && actual[k] !== undefined)
    if (keys.length) {
      lines.push(x.t('report.read', { list: keys.map((k) => `${x.paramName(k)} ${valueText(x, k, actual[k])}`).join(', ') }))
    } else if (Object.keys(set.values).length) {
      lines.push(x.t('report.notReadable'))
    }
  }
  return { kind, lines, details }
}

export function valueText(x: ReturnType<typeof useTexts>, key: string, v: number | undefined): string {
  const group = x.groupOf(key)
  return group ? x.withUnit(v, group) : x.num(v)
}
