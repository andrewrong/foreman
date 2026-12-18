import { Empty, Panel, Sec } from '@/components/parts'
import { useEnvelope } from '@/lib/data'
import { ago } from '@/lib/overview'

// The recent web write operations (D-507): read-only, newest first.
interface Row {
  ts?: string
  op?: string
  target?: string
  option?: string
  result?: string
  reason?: string
}

const OPS: Record<string, string> = { answer: '回答', cancel: '取消', resume: '恢复', 'sync-now': '立即同步' }
const RESULT: Record<string, string> = { allowed: '已执行', refused: '被拒绝' }

export function AuditList({ now }: { now: number }) {
  const { env, failure, loaded } = useEnvelope<{ rows?: Row[] }>('/api/v1/web-audit')
  const rows = env?.data?.rows
  return (
    <Sec name="最近的网页操作">
      {!loaded ? (
        <Empty>加载中…</Empty>
      ) : !rows ? (
        <Empty>无数据（{failure ?? env?.error ?? '审计记录暂时读不到'}）</Empty>
      ) : rows.length === 0 ? (
        <Empty>还没有网页操作</Empty>
      ) : (
        <Panel>
          <ul>
            {rows.map((r, i) => (
              <li key={`${r.ts}-${i}`} className="flex flex-wrap items-baseline gap-x-2 border-t border-line px-3.5 py-2 text-[13px] first:border-t-0">
                <span className="text-xs text-ink-3">{ago(r.ts, now)}</span>
                <span>{OPS[r.op ?? ''] ?? r.op}</span>
                <span className="mono">{r.target}</span>
                <span className={r.result === 'refused' ? 'text-warn' : 'text-ok'}>{RESULT[r.result ?? ''] ?? r.result}</span>
                {r.reason ? <span className="text-xs text-ink-3">{r.reason}</span> : null}
              </li>
            ))}
          </ul>
        </Panel>
      )}
    </Sec>
  )
}
