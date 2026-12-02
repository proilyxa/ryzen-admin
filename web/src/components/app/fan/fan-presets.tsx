import { useState } from 'react'
import { PencilIcon, SlidersHorizontalIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { asApiError } from '@/lib/api'
import { deleteFanPreset, renameFanPreset, setFanMode, type FanPreset, type FanView, type FansState } from '@/lib/fan'
import { cn } from '@/lib/utils'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { useConfirm } from '../confirm'
import { HelpBody, InfoTip } from '../info-tip'
import { NameDialog } from '../name-dialog'

// A preset loaded into the editor and then edited is marked "changed, not saved".
export function FanPresets({
  fan,
  presets,
  loadedId,
  loadedChanged,
  onLoad,
  onApplied,
}: {
  fan: FanView
  presets: FanPreset[]
  loadedId: string | null
  loadedChanged: boolean
  onLoad: (p: FanPreset) => void
  onApplied: (s: FansState) => void
}) {
  const { catalog, refreshFans } = useApp()
  const x = useTexts(catalog)
  const confirm = useConfirm()
  const [renaming, setRenaming] = useState<FanPreset | null>(null)
  if (!catalog) return null
  const fanName = x.fanName(fan, fan.id)

  const apply = async (p: FanPreset) => {
    const ok = await confirm({
      title: x.t('fan.presets.applyTitle', { name: p.name }),
      text: x.t('fan.presets.applyText', { fan: fanName }),
      items: [x.fanSummary(p)],
      ok: x.t('fan.presets.applyOk'),
    })
    if (!ok) return
    try {
      onApplied(await setFanMode(fan.id, { presetId: p.id }))
      toast.success(x.t('fan.applied', { fan: fanName, name: p.name }))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
  }

  const remove = async (p: FanPreset) => {
    const ok = await confirm({
      title: x.t('fan.presets.deleteTitle', { name: p.name }),
      text: x.t('fan.presets.deleteText'),
      ok: x.t('fan.presets.delete'),
      danger: true,
    })
    if (!ok) return
    try {
      await deleteFanPreset(p.id)
      await refreshFans()
      toast.success(x.t('fan.presets.deleted'))
    } catch (e) {
      toast.error(x.errorText(asApiError(e)))
    }
  }

  return (
    <section aria-labelledby="fan-presets-h" className="flex flex-col gap-3">
      <div className="flex items-center gap-1.5">
        <h2 id="fan-presets-h" className="text-lg font-semibold tracking-tight">
          {x.t('fan.presets.title')}
        </h2>
        <InfoTip name={x.t('fan.presets.title')}>
          <HelpBody title={x.t('fan.presets.title')} text={x.t('fan.presets.hint')} />
        </InfoTip>
      </div>
      {presets.length ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-[repeat(auto-fill,minmax(16rem,1fr))]">
          {presets.map((p) => {
            const active = fan.active.presetId === p.id
            const dirty = loadedChanged && loadedId === p.id
            return (
              <div
                key={p.id}
                className={cn(
                  'relative flex flex-col gap-2 rounded-xl bg-card p-4 ring-1 ring-foreground/10 transition-[box-shadow,background-color] hover:bg-muted/40',
                  active && 'ring-2 ring-heat',
                )}
              >
                <div className="flex min-w-0 items-start gap-2">
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <button
                      type="button"
                      disabled={!fan.available}
                      aria-pressed={active}
                      aria-label={x.t('fan.presets.applyNamed', { name: p.name })}
                      onClick={() => apply(p)}
                      className="truncate text-left text-base font-semibold outline-none after:absolute after:inset-0 after:rounded-xl after:content-[''] focus-visible:after:ring-3 focus-visible:after:ring-ring/50 disabled:cursor-not-allowed"
                    >
                      {p.name}
                    </button>
                    <span className="text-xs text-muted-foreground">{x.fanModeName(p.mode)}</span>
                  </div>
                  <div className="relative z-10 -mt-1 -mr-1 flex shrink-0 items-center">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`${x.t('fan.presets.toEditor')}: ${p.name}`}
                      title={x.t('fan.presets.toEditor')}
                      onClick={() => onLoad(p)}
                    >
                      <SlidersHorizontalIcon aria-hidden="true" />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`${x.t('fan.presets.rename')}: ${p.name}`}
                      title={x.t('fan.presets.rename')}
                      onClick={() => setRenaming(p)}
                    >
                      <PencilIcon aria-hidden="true" />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`${x.t('fan.presets.delete')}: ${p.name}`}
                      title={x.t('fan.presets.delete')}
                      onClick={() => remove(p)}
                      className="hover:text-destructive"
                    >
                      <Trash2Icon aria-hidden="true" />
                    </Button>
                  </div>
                </div>
                <p className="mt-auto text-sm text-pretty tabular-nums">{x.fanDetails(p)}</p>
                {active || dirty || p.fanId ? (
                  <div className="flex flex-wrap gap-1.5">
                    {active ? <Badge className="bg-heat text-heat-foreground">{x.t('fan.modes.active')}</Badge> : null}
                    {dirty ? (
                      <Badge variant="outline" className="border-warn/60 text-warn-foreground">
                        {x.t('fan.presets.dirty')}
                      </Badge>
                    ) : null}
                    {p.fanId ? (
                      <Badge variant="outline" className="max-w-full truncate">
                        {x.t('fan.presets.own', { fan: fanName })}
                      </Badge>
                    ) : null}
                  </div>
                ) : null}
              </div>
            )
          })}
        </div>
      ) : (
        <p className="text-sm text-muted-foreground">{x.t('fan.presets.empty')}</p>
      )}
      <NameDialog
        open={!!renaming}
        title={x.t('fan.presets.renameTitle')}
        text={x.t('fan.presets.renameText', { name: renaming?.name ?? '' })}
        nameMax={catalog.nameMax}
        initial={renaming?.name ?? ''}
        onClose={() => setRenaming(null)}
        onSubmit={async (name) => {
          if (!renaming) return null
          try {
            await renameFanPreset(renaming.id, name)
            await refreshFans()
            toast.success(x.t('fan.presets.renamed'))
            return null
          } catch (e) {
            return x.errorText(asApiError(e))
          }
        }}
      />
    </section>
  )
}
