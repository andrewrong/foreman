import { RefreshCw } from 'lucide-react'
import { useApi } from '@/lib/data'
import { ago } from '@/lib/overview'
import { stalestSync } from '@/lib/prs'
import { cn } from '@/lib/utils'

const STALE_MS = 10 * 60 * 1000

// SyncLine tells the owner how old the GitHub mirror is (the page never
// triggers GitHub itself). Silent until some project has synced.
export function SyncLine({ className }: { className?: string }) {
  const { prs, fetchedAt } = useApi()
  const at = stalestSync(prs.env?.data)
  const age = ago(at, fetchedAt)
  if (!at || !age) return null
  const stale = fetchedAt - Date.parse(at) > STALE_MS
  return (
    <p className={cn('flex items-center gap-1.5 text-xs', stale ? 'text-warn' : 'text-ink-3', className)}>
      <RefreshCw aria-hidden className="size-3 shrink-0" />
      <span>数据同步自 GitHub {age} · 后台缓存，非实时</span>
    </p>
  )
}
