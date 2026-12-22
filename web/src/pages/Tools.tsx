import { Fragment } from 'react'
import { Empty, PageHead, Panel } from '@/components/parts'
import { Badge } from '@/components/ui/badge'
import { useEnvelope } from '@/lib/data'
import { cellFor, cellLabel, day, type ToolCell, type ToolLock, type ToolProject, minute, type ToolVersionsData } from '@/lib/tools'
import { useDesktop } from '@/lib/useDesktop'

const NOTE = 'mb-2 rounded-lg border border-warn-dot bg-warn-bg px-3 py-2 text-[13px] text-warn'

function Cell({ c }: { c: ToolCell }) {
  const l = cellLabel(c.state)
  return (
    <div className="flex flex-col items-start gap-1">
      <Badge variant={l.tone}>{l.text}</Badge>
      {c.declared ? <span className="mono text-xs text-ink-2 break-all">{c.declared}</span> : null}
      {c.detail ? <span className="text-xs text-ink-3">{c.detail}</span> : null}
    </div>
  )
}

function Upgrade({ t }: { t: ToolLock }) {
  if (!t.available) return null
  return (
    <span className="text-xs text-warn">
      有新版 <span className="mono">{t.available}</span>（{day(t.available_since)} 首次发现，未升级）
    </span>
  )
}

function Notes({ p }: { p: ToolProject }) {
  return (
    <>
      {p.error ? (
        <p role="alert" className="mb-2 rounded-lg border border-fail-dot bg-fail-bg px-3 py-2 text-[13px] text-fail">
          {p.error}
        </p>
      ) : null}
      {p.stale_note ? <p className={NOTE}>{p.stale_note}</p> : null}
    </>
  )
}

// DeclaredList is a phone card's tool list: every tool except the undeclared
// ones (deviating, unlocked and unreadable always stay), then one line for them.
function DeclaredList({ p, tools }: { p: ToolProject; tools: ToolLock[] }) {
  const shown = tools.filter((t) => cellFor(p, t.tool).state !== 'undeclared')
  const rest = tools.length - shown.length
  return (
    <>
      <ul className="flex flex-col divide-y divide-line">
        {shown.map((t) => (
          <li key={t.tool} className="flex items-start justify-between gap-3 py-2">
            <span className="mono text-xs text-ink-2">{t.tool}</span>
            <Cell c={cellFor(p, t.tool)} />
          </li>
        ))}
      </ul>
      {rest === 0 ? null : (
        <p className="mt-1 text-xs text-ink-3">{shown.length === 0 ? `${rest} 个工具都未声明` : `其余 ${rest} 个工具未声明`}</p>
      )}
    </>
  )
}

function Cards({ data }: { data: ToolVersionsData }) {
  return (
    <>
      <Panel className="mb-3 p-3">
        <h2 className="mb-2 text-[13px] font-[600]">锁定版本</h2>
        <ul aria-label="锁定版本" className="grid grid-cols-1 gap-2">
          {data.tools.map((t) => (
            <li key={t.tool} className="flex flex-col gap-0.5">
              <span className="flex items-baseline gap-2">
                <span className="mono text-xs text-ink-2">{t.tool}</span>
                <span className="mono text-[13px] font-[550]">{t.locked || '未锁定'}</span>
                {t.locked_at ? <span className="text-xs text-ink-3">记录于 {day(t.locked_at)}</span> : null}
              </span>
              <Upgrade t={t} />
            </li>
          ))}
        </ul>
      </Panel>
      <ul aria-label="项目工具版本" className="flex flex-col gap-2">
        {data.projects.map((p) => (
          <li key={p.project} className="rounded-xl border border-line bg-surface p-3">
            <p className="mb-2 text-[13.5px] font-[600]">{p.project}</p>
            <Notes p={p} />
            <DeclaredList p={p} tools={data.tools} />
          </li>
        ))}
      </ul>
    </>
  )
}

function Table({ data }: { data: ToolVersionsData }) {
  const th = 'px-3 py-2 text-left align-top text-xs font-[600] text-ink-3'
  return (
    <Panel className="overflow-x-auto">
      <table aria-label="项目工具版本" className="w-full border-collapse text-[13px]">
        <thead className="bg-surface-2">
          <tr>
            <th className={`${th} min-w-32`}>项目</th>
            {data.tools.map((t) => (
              <th key={t.tool} className={`${th} min-w-24`}>
                <span className="mono text-ink-2">{t.tool}</span>
                <span className="mono mt-0.5 block text-[13px] font-[550] text-ink">{t.locked || '未锁定'}</span>
                {t.locked_at ? <span className="block text-[11px] font-normal text-ink-3">记录于 {day(t.locked_at)}</span> : null}
                <Upgrade t={t} />
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {data.projects.map((p) => (
            <Fragment key={p.project}>
              <tr className="border-t border-line align-top">
                <th scope="row" className="px-3 py-[11px] text-left font-[600]">
                  {p.project}
                </th>
                {data.tools.map((t) => (
                  <td key={t.tool} className="px-3 py-[11px]">
                    <Cell c={cellFor(p, t.tool)} />
                  </td>
                ))}
              </tr>
              {p.error || p.stale_note ? (
                // One line across the table, not squeezed into the project column.
                <tr>
                  <td colSpan={data.tools.length + 1} className="px-3 pb-2 text-xs text-warn">
                    {p.project}：{p.error || p.stale_note}
                  </td>
                </tr>
              ) : null}
            </Fragment>
          ))}
        </tbody>
      </table>
    </Panel>
  )
}

export function Tools() {
  const { env, loaded } = useEnvelope<ToolVersionsData>('/api/v1/tools/versions')
  const desktop = useDesktop()
  const data = env?.data
  let body
  if (!loaded) {
    body = <p className="text-ink-3">加载中…</p>
  } else if (!data) {
    body = <Empty role="alert">工具版本暂时读不到，稍后会自动重试。</Empty>
  } else if (data.projects.length === 0) {
    body = <Empty>还没有项目</Empty>
  } else {
    body = (
      <>
        {data.warnings?.map((w) => (
          <p key={w} className={NOTE}>
            {w}
          </p>
        ))}
        <p className="mb-2 text-xs text-ink-3">上次检测 {minute(data.checked_at)}{data.checked_at ? '（UTC）' : ''}</p>
        {desktop ? <Table data={data} /> : <Cards data={data} />}
        <p className="mt-3 text-xs text-ink-3">
          只读。一致 = 声明的版本与锁定版本相同；偏离 = 不同，或写的是 1.27、latest 这类不精确的版本；读不到 = 没能读出这项声明，不代表一致或未声明。
        </p>
      </>
    )
  }
  return (
    <div>
      <PageHead title="工具版本" sub={data?.source ?? '各项目声明的工具版本与统一版本表对比'} />
      <div className="mt-4">{body}</div>
    </div>
  )
}
