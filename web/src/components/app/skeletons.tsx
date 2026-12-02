import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'

// Skeletons match the real tabs' blocks and heights so the page doesn't jump on load.
export function ControlSkeleton() {
  return (
    <div className="flex flex-col gap-8" aria-busy="true">
      <div className="flex flex-col gap-3">
        <Skeleton className="h-7 w-28" />
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
          {[0, 1, 2, 3, 4].map((i) => (
            <Skeleton key={i} className="h-[10.5rem] rounded-xl max-lg:last:col-span-2" />
          ))}
        </div>
        <Skeleton className="h-5 w-72" />
      </div>
      <div className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-2">
          <Skeleton className="h-7 w-28" />
          <Skeleton className="h-9 w-48" />
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-[7.75rem] rounded-xl" />
          ))}
        </div>
        <Skeleton className="h-9 w-44" />
      </div>
      <div className="flex flex-col gap-3">
        <Skeleton className="h-7 w-36" />
        <Card className="gap-5 px-4 py-4 sm:px-5">
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="flex flex-col gap-1.5">
                <Skeleton className="h-4 w-24" />
                <Skeleton className="h-9 w-full" />
              </div>
            ))}
          </div>
          <Skeleton className="h-10 w-full sm:w-80" />
        </Card>
      </div>
    </div>
  )
}

export function PlainSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true">
      {[0, 1].map((i) => (
        <Card key={i} className="gap-4 px-4 py-5 sm:px-6">
          <Skeleton className="h-6 w-48" />
          <Skeleton className="h-4 w-full max-w-md" />
          <Skeleton className="h-24 w-full" />
        </Card>
      ))}
    </div>
  )
}
