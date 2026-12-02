import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import type { DictKey } from '@/lib/dict'
import { useApp } from '@/app/store'
import { useTexts } from '@/app/texts'
import { HelpBody, InfoTip } from './info-tip'

// What the CPU had before the first apply in this host boot.
export function FactoryCard() {
  const { catalog, status } = useApp()
  const x = useTexts(catalog)
  if (!catalog) return null
  const factory = status?.factory ?? null
  const rows = factory ? catalog.defs.filter((d) => factory.values[d.key] !== undefined) : []
  const title = x.t('factory.title')

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5 text-lg font-semibold">
          {title}
          <InfoTip name={title}>
            <HelpBody title={title} text={x.t('factory.help')} />
          </InfoTip>
        </CardTitle>
        <CardDescription className="max-w-prose">
          {x.t('factory.hint')}
          {factory ? (
            <>
              {' '}
              <span className="tabular-nums">{x.t('factory.read', { time: x.fmtTime(factory.at) ?? '—' })}</span>
            </>
          ) : null}
        </CardDescription>
      </CardHeader>
      <CardContent className="px-0 sm:px-4">
        {!factory || rows.length === 0 ? (
          <p className="mx-4 rounded-lg border border-dashed px-4 py-5 text-center text-sm text-muted-foreground sm:mx-0">
            {x.t('factory.missing')}
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="pl-4 sm:pl-2">{x.t('factory.param')}</TableHead>
                <TableHead className="pr-4 text-right sm:pr-2">{x.t('factory.value')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((def) => (
                <TableRow key={def.key} className="hover:bg-transparent">
                  <TableCell className="pl-4 whitespace-normal sm:pl-2">
                    <span className="font-medium" translate="no">
                      {x.paramName(def.key)}
                    </span>{' '}
                    <span className="text-xs text-muted-foreground">{x.t(('pd.' + def.key) as DictKey)}</span>
                  </TableCell>
                  <TableCell className="pr-4 text-right font-semibold tabular-nums sm:pr-2">
                    {x.withUnit(factory.values[def.key], def.group, 2)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  )
}
