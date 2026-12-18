import { Link } from 'react-router'
import { Empty, Panel, Sec } from '@/components/parts'
import type { StatusData } from '@/lib/types'
import { fmtTokens } from '@/lib/usage'

// UsageCard is the overview's token card (D-504; the quota moved to the grid's
// 模型额度 card, D-513). It reads only what foremand's status already carries;
// without tokens it is not drawn at all.
export function UsageCard({ data }: { data: StatusData | null }) {
  const t = data?.tokens
  if (!t) return null
  const top = t.top ?? []
  return (
    <Sec name="用量" aside={`今日 ${t.today_runs} 次运行`}>
      <Panel className="p-3.5">
        <div>
          <p className="text-[13px] text-ink-2">
            今日 <b className="num font-[650] text-ink">{fmtTokens(t.today_tokens)}</b> tokens
          </p>
          {top.length ? (
            <ul className="mt-1.5">
              {top.map((r) => (
                <li key={r.req_id}>
                  <Link to={`/pipeline/${encodeURIComponent(r.req_id)}`} className="flex min-h-9 items-center gap-2 rounded-lg px-1.5 text-[13px] hover:bg-surface-2">
                    <span className="mono shrink-0">{r.req_id}</span>
                    <span className="min-w-0 flex-1 truncate text-ink-3">{r.title}</span>
                    <span className="num shrink-0 text-ink-2">{fmtTokens(r.tokens)}</span>
                  </Link>
                </li>
              ))}
            </ul>
          ) : (
            <Empty>今天还没有 token 记录</Empty>
          )}
        </div>
      </Panel>
    </Sec>
  )
}
