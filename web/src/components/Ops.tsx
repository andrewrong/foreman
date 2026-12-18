import { useState } from 'react'
import { postOp } from '@/lib/api'
import { useApi } from '@/lib/data'
import type { Wait } from '@/lib/types'

// The web console's write operations (D-507): answer, resume and cancel mirror
// `foreman answer`, `foreman resume` and `foreman cancel`. The server runs the
// same daemon logic and writes an audit row; a refusal comes back with a
// Chinese reason, shown as is.

interface Reply {
  ok?: boolean
  message?: string
  reason?: string
}

type Phase = { k: 'idle' } | { k: 'pending' } | { k: 'done'; msg: string } | { k: 'error'; msg: string }

function useOp() {
  const { refresh } = useApi()
  const [phase, setPhase] = useState<Phase>({ k: 'idle' })
  async function run(op: 'answer' | 'cancel' | 'resume', body: Record<string, unknown>) {
    setPhase({ k: 'pending' })
    try {
      const { status, env } = await postOp<Reply>(`/api/v1/ops/${op}`, body)
      const d = env.data
      if (status === 200 && d?.ok) {
        setPhase({ k: 'done', msg: d.message || '已完成' })
        refresh()
        return
      }
      setPhase({ k: 'error', msg: !env.daemon.up ? 'foremand 未运行，操作未执行' : d?.reason || env.error || '操作失败' })
    } catch {
      setPhase({ k: 'error', msg: '请求失败，操作可能未执行，请刷新后确认' })
    }
  }
  return { phase, run }
}

const BTN = 'rounded border border-line px-2 py-1 text-xs text-ink-2 hover:text-ink disabled:cursor-not-allowed disabled:opacity-60'

function Result({ phase }: { phase: Phase }) {
  if (phase.k === 'pending') return <span className="text-xs text-ink-3">处理中…</span>
  if (phase.k === 'done') return <span className="text-xs text-ok">{phase.msg}</span>
  if (phase.k === 'error') return <span role="alert" className="text-xs text-warn">{phase.msg}</span>
  return null
}

// AskActions answers an open ask: one button per option and an optional reason,
// which the next coder Run also sees as guidance.
export function AskActions({ ask }: { ask: Wait }) {
  const { phase, run } = useOp()
  const [reason, setReason] = useState('')
  const options = ask.options ?? []
  const busy = phase.k === 'pending' || phase.k === 'done'
  if (options.length === 0) return null
  return (
    <div className="flex flex-wrap items-center gap-2" aria-label={`回答 ${ask.ref ?? ''}`}>
      <input
        type="text"
        value={reason}
        onChange={(e) => setReason(e.target.value)}
        maxLength={500}
        placeholder="理由（可选）"
        aria-label="理由（可选）"
        disabled={busy}
        className="min-w-0 flex-1 rounded border border-line bg-surface px-2 py-1 text-xs"
      />
      {options.map((o) => (
        <button key={o.id} type="button" className={BTN} disabled={busy} title={o.effect} onClick={() => void run('answer', { ask: ask.ref, option: o.id, reason: reason.trim() || undefined })}>
          {o.label || o.id}
        </button>
      ))}
      <Result phase={phase} />
    </div>
  )
}

// ReqActions resumes a handed-off requirement and cancels a stuck one. Cancel is
// destructive: it asks first, and the server refuses it without confirm.
export function ReqActions({ id, resume, cancel }: { id: string; resume: boolean; cancel: boolean }) {
  const { phase, run } = useOp()
  const [reason, setReason] = useState('')
  const [confirming, setConfirming] = useState(false)
  const busy = phase.k === 'pending' || phase.k === 'done'
  if (!resume && !cancel) return null
  return (
    <div className="flex flex-wrap items-center gap-2" aria-label={`处理 ${id}`}>
      {resume && !confirming ? (
        <>
          <input
            type="text"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            maxLength={500}
            placeholder="继续的理由（可选）"
            aria-label="继续的理由（可选）"
            disabled={busy}
            className="min-w-0 flex-1 rounded border border-line bg-surface px-2 py-1 text-xs"
          />
          <button type="button" className={BTN} disabled={busy} onClick={() => void run('resume', { req: id, reason: reason.trim() || undefined })}>
            恢复
          </button>
        </>
      ) : null}
      {cancel && !confirming ? (
        <button type="button" className={BTN} disabled={busy} onClick={() => setConfirming(true)}>
          取消需求
        </button>
      ) : null}
      {confirming ? (
        <>
          <span className="text-xs text-fail">确认取消 {id}？取消后需求结束，不能撤销。</span>
          <button
            type="button"
            className={BTN}
            disabled={busy}
            onClick={() => {
              setConfirming(false)
              void run('cancel', { req: id, confirm: true })
            }}
          >
            确认取消
          </button>
          <button type="button" className={BTN} onClick={() => setConfirming(false)}>
            不取消
          </button>
        </>
      ) : null}
      <Result phase={phase} />
    </div>
  )
}
