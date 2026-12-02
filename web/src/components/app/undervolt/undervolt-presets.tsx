import { useRef, useState } from 'react'
import { BadgeCheckIcon, DownloadIcon, PencilIcon, Trash2Icon, UploadIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { asApiError } from '@/lib/api'
import {
  applyUvPreset,
  deleteUvPreset,
  importUvPresets,
  renameUvPreset,
  sameOffsets,
  UV_EXPORT_URL,
  type Offsets,
  type UndervoltPreset,
} from '@/lib/undervolt'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import type { Texts } from '@/app/texts'
import { useConfirm } from '../confirm'
import { NameDialog } from '../name-dialog'

export function UndervoltPresets({ x, onLoad, busy }: { x: Texts; onLoad: (o: Offsets) => void; busy: boolean }) {
  const { catalog, undervolt, setUndervolt, refreshUndervolt } = useApp()
  const confirm = useConfirm()
  const [renaming, setRenaming] = useState<UndervoltPreset | null>(null)
  const [pending, setPending] = useState<string | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const presets = undervolt?.presets ?? []
  const date = (iso: string | null) => (x.fmtTime(iso) ?? '').split(',')[0]

  // savedCrash values get Apply again's danger dialog; unverified ones get Apply and save's.
  const unverifiedNote = (p: UndervoltPreset) => {
    const notes: string[] = []
    if (sameOffsets(p, undervolt?.lastCrash) && !sameOffsets(p, undervolt?.savedCrash))
      notes.push(x.t('uv.apply.crashedLast', { time: x.fmtTime(undervolt?.lastCrash?.at ?? null) ?? '—' }))
    if (!p.verifiedAt) notes.push(x.t('uv.apply.notVerified'))
    return notes.length ? notes.join(' ') : undefined
  }
  const confirmApply = (p: UndervoltPreset) =>
    sameOffsets(p, undervolt?.savedCrash)
      ? confirm({
          title: x.t('uv.savedCrash.confirm.title', { values: x.uvValues(p) }),
          text: x.t('uv.presets.crashConfirmText', { name: p.name }),
          note: unverifiedNote(p),
          ok: x.t('uv.savedCrash.reapply'),
          danger: true,
        })
      : confirm({
          title: x.t('uv.presets.applyTitle', { name: p.name, values: x.uvValues(p) }),
          text: x.t('uv.apply.text'),
          note: unverifiedNote(p),
          ok: x.t('uv.apply.ok'),
          danger: true,
        })

  const apply = async (p: UndervoltPreset) => {
    let confirmed = false
    if (!p.verifiedAt || sameOffsets(p, undervolt?.savedCrash) || sameOffsets(p, undervolt?.lastCrash)) {
      if (!(await confirmApply(p))) return
      confirmed = true
    }
    setPending(p.id)
    try {
      let out
      try {
        out = await applyUvPreset(p.id, confirmed)
      } catch (e) {
        // Page state is stale and the server knows these values crashed.
        if (confirmed || asApiError(e).code !== 'needs_confirm') throw e
        if (!(await confirmApply(p))) return
        out = await applyUvPreset(p.id, true)
      }
      setUndervolt(out.undervolt)
      const failed = Object.values(out.failed ?? {})
      if (failed.length) toast.error(x.t('uv.failed', { text: failed.join('; ') }))
      else toast.success(x.t('uv.presets.applied', { name: p.name }))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
      void refreshUndervolt()
    } finally {
      setPending(null)
    }
  }

  const remove = async (p: UndervoltPreset) => {
    const ok = await confirm({
      title: x.t('uv.presets.deleteTitle', { name: p.name }),
      text: x.t('uv.presets.deleteText'),
      ok: x.t('uv.presets.delete'),
      danger: true,
    })
    if (!ok) return
    try {
      await deleteUvPreset(p.id)
      toast.success(x.t('uv.presets.deleted'))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
    void refreshUndervolt()
  }

  const load = (p: UndervoltPreset) => {
    onLoad(p)
    toast.info(x.t('uv.presets.loaded', { name: p.name }))
    document.getElementById('uv-coall')?.focus()
  }

  const onFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = '' // so the same file can be picked again
    if (!file) return
    try {
      const { added } = await importUvPresets(await file.text())
      toast.success(x.t('uv.presets.imported', { n: added }))
    } catch (err) {
      toast.error(x.errorText(asApiError(err)))
    }
    void refreshUndervolt()
  }

  return (
    <Card aria-labelledby="uv-presets-h">
      <CardHeader>
        <CardTitle id="uv-presets-h" className="text-lg font-semibold">
          {x.t('uv.presets')}
        </CardTitle>
        <CardDescription className="max-w-prose text-pretty">{x.t('uv.presets.hint')}</CardDescription>
        <div className="-ml-2.5 flex flex-wrap gap-1">
          <Button asChild variant="ghost" size="sm" className={cn(!presets.length && 'pointer-events-none opacity-50')}>
            <a href={UV_EXPORT_URL} download="ryzen-admin-undervolt.json" aria-disabled={!presets.length || undefined}>
              <DownloadIcon aria-hidden="true" />
              {x.t('uv.presets.export')}
            </a>
          </Button>
          <Button variant="ghost" size="sm" onClick={() => fileRef.current?.click()}>
            <UploadIcon aria-hidden="true" />
            {x.t('uv.presets.import')}
          </Button>
          <input ref={fileRef} type="file" accept="application/json,.json" className="hidden" onChange={onFile} />
        </div>
      </CardHeader>
      <CardContent>
        {!presets.length ? (
          <p className="text-sm text-muted-foreground">{x.t('uv.presets.empty')}</p>
        ) : (
          <ul className="flex flex-col divide-y">
            {presets.map((p) => {
              const isSaved = sameOffsets(p, undervolt?.saved)
              return (
                <li key={p.id} className="flex flex-col gap-2 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-center sm:gap-4">
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                      <span className="truncate font-semibold">{p.name}</span>
                      {p.verifiedAt ? (
                        <Badge variant="outline" className="border-ok/50 bg-ok/10 text-ok-foreground">
                          <BadgeCheckIcon aria-hidden="true" />
                          {x.t('uv.presets.verified', { date: date(p.verifiedAt) })}
                        </Badge>
                      ) : (
                        <Badge variant="outline" className="text-muted-foreground">
                          {x.t('uv.presets.unverified')}
                        </Badge>
                      )}
                      {isSaved ? <Badge className="bg-heat text-heat-foreground">{x.t('uv.presets.saved')}</Badge> : null}
                    </div>
                    <span className="text-sm text-muted-foreground tabular-nums">{x.uvValues(p)}</span>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button variant="outline" size="sm" onClick={() => load(p)} disabled={busy} aria-label={x.t('uv.presets.loadNamed', { name: p.name })}>
                      {x.t('uv.presets.load')}
                    </Button>
                    <Button
                      size="sm"
                      onClick={() => apply(p)}
                      disabled={busy || pending !== null}
                      aria-label={x.t('uv.presets.applyNamed', { name: p.name })}
                    >
                      {x.t('uv.presets.apply')}
                    </Button>
                    <Button variant="ghost" size="icon-sm" onClick={() => setRenaming(p)} aria-label={x.t('uv.presets.renameNamed', { name: p.name })} title={x.t('uv.presets.rename')}>
                      <PencilIcon aria-hidden="true" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      onClick={() => remove(p)}
                      aria-label={x.t('uv.presets.deleteNamed', { name: p.name })}
                      title={x.t('uv.presets.delete')}
                      className="text-muted-foreground hover:text-destructive"
                    >
                      <Trash2Icon aria-hidden="true" />
                    </Button>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </CardContent>
      <NameDialog
        open={!!renaming}
        title={x.t('uv.presets.renameTitle')}
        text={renaming ? x.t('uv.presets.renameText', { name: renaming.name }) : ''}
        nameMax={catalog?.nameMax ?? 40}
        initial={renaming?.name ?? ''}
        onClose={() => setRenaming(null)}
        onSubmit={async (name) => {
          if (!renaming) return null
          try {
            await renameUvPreset(renaming.id, name)
            toast.success(x.t('uv.presets.renamed'))
            void refreshUndervolt()
            return null
          } catch (e) {
            return x.errorText(asApiError(e))
          }
        }}
      />
    </Card>
  )
}
