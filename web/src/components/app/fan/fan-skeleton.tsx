import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'

export function FanTabSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true">
      <div className="flex flex-wrap gap-2">
        <Skeleton className="h-[3.25rem] w-32 rounded-lg" />
        <Skeleton className="h-[3.25rem] w-32 rounded-lg" />
      </div>
      <div className="grid gap-x-6 gap-y-3 lg:grid-cols-[18rem_minmax(0,1fr)]">
        <div className="flex flex-col gap-3">
          <Skeleton className="h-7 w-24" />
          <Skeleton className="h-40 w-full rounded-xl" />
        </div>
        <div className="flex flex-col gap-3">
          <Skeleton className="h-7 w-24" />
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-[5.25rem] rounded-xl" />
            ))}
          </div>
        </div>
      </div>
      <Card className="gap-0 py-0">
        <div className="border-b px-4 py-3 sm:px-5">
          <Skeleton className="h-6 w-48" />
        </div>
        <div className="px-4 py-4 sm:px-5">
          <Skeleton className="h-64 w-full" />
        </div>
        <div className="border-t px-4 py-3 sm:px-5">
          <Skeleton className="h-8 w-64" />
        </div>
      </Card>
      <div className="flex flex-col gap-3">
        <Skeleton className="h-7 w-56" />
        <Skeleton className="h-5 w-full max-w-md" />
      </div>
    </div>
  )
}
