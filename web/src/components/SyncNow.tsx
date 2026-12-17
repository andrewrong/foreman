import { useEffect, useRef, useState } from 'react'
import { postOp } from '@/lib/api'
import { useApi } from '@/lib/data'

const OP = '/api/v1/ops/sync-now'
const POLL_MS = 3_000
const GIVE_UP_MS = 90_000

interface Reply {
  allowed?: boolean
  reason?: string
  retry_after_seconds?: number
}

type Phase =
  | { k: 'idle'; note?: string }
  | { k: 'pending'; before: string; since: number }
  | { k: 'done' }
  | { k: 'wait'; until: number; reason: string }
  | { k: 'error'; msg: string }

// SyncNow asks foremand (never GitHub) to refresh its mirror at once. It stays
// pending until the mirror's sync times move, then shows the refreshed time on
// the line next to it; a refusal shows the reason and counts the wait down.
export function SyncNow() {
  const { prs, refresh } = useApi()
  const sig = (prs.env?.data?.projects ?? []).map((p) => p.last_synced_at ?? '').join()
  const [raw, setPhase] = useState<Phase>({ k: 'idle' })
  const [now, setNow] = useState(() => Date.now())
  const polled = useRef(0)
  // Completion, give-up and countdown expiry are derived at render time.
  const phase: Phase =
    raw.k === 'pending' && sig !== raw.before
      ? { k: 'done' }
      : raw.k === 'pending' && now - raw.since >= GIVE_UP_MS
        ? { k: 'idle', note: '已请求同步，数据稍后更新' }
        : raw.k === 'wait' && now >= raw.until
          ? { k: 'idle' }
          : raw
  const busy = phase.k === 'pending' || phase.k === 'wait'

  useEffect(() => {
    if (!busy) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [busy])

  useEffect(() => {
    if (phase.k === 'pending' && now - polled.current >= POLL_MS) {
      polled.current = now
      refresh()
    }
  }, [phase.k, now, refresh])

  async function click() {
    const at = Date.now()
    setNow(at)
    polled.current = at
    setPhase({ k: 'pending', before: sig, since: at })
    try {
      const { status, env } = await postOp<Reply>(OP)
      const d = env.data
      if (status === 200 && d?.allowed) return
      if (status === 429 && d) {
        const secs = Math.max(1, d.retry_after_seconds ?? 1)
        setPhase({ k: 'wait', until: Date.now() + secs * 1000, reason: d.reason || `请 ${secs} 秒后再试` })
        setNow(Date.now())
        return
      }
      setPhase({ k: 'error', msg: !env.daemon.up ? 'foremand 未运行，无法同步' : '同步请求失败' })
    } catch {
      setPhase({ k: 'error', msg: '同步请求失败' })
    }
  }

  const left = phase.k === 'wait' ? Math.max(1, Math.ceil((phase.until - now) / 1000)) : 0
  const label = phase.k === 'pending' ? '同步中…' : phase.k === 'wait' ? `${left} 秒后可再同步` : '立即同步'
  return (
    <>
      <button
        type="button"
        onClick={() => void click()}
        disabled={busy}
        className="rounded border border-line px-1.5 py-0.5 text-ink-2 hover:text-ink disabled:cursor-not-allowed disabled:opacity-60"
      >
        {label}
      </button>
      {phase.k === 'wait' ? <span>{phase.reason}</span> : null}
      {phase.k === 'done' ? <span>已同步</span> : null}
      {phase.k === 'idle' && phase.note ? <span>{phase.note}</span> : null}
      {phase.k === 'error' ? <span role="alert" className="text-warn">{phase.msg}</span> : null}
    </>
  )
}
