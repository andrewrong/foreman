import { Empty, PageHead, Panel } from '@/components/parts'
import { Badge } from '@/components/ui/badge'
import { useEnvelope } from '@/lib/data'
import { cellFor, cellLabel, day, type ToolCell, type ToolLock, type ToolProject, type ToolVersionsData } from '@/lib/tools'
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
            <ul className="flex flex-col divide-y divide-line">
              {data.tools.map((t) => (
                <li key={t.tool} className="flex items-start justify-between gap-3 py-2">
                  <span className="mono text-xs text-ink-2">{t.tool}</span>
                  <Cell c={cellFor(p, t.tool)} />
                </li>
              ))}
            </ul>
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
                <Upgrade t={t} />
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {data.projects.map((p) => (
            <tr key={p.project} className="border-t border-line align-top">
              <th scope="row" className="px-3 py-[11px] text-left font-[600]">
                {p.project}
                {p.error || p.stale_note ? (
                  <span className="mt-1 block text-xs font-normal text-warn">{p.error || p.stale_note}</span>
                ) : null}
              </th>
              {data.tools.map((t) => (
                <td key={t.tool} className="px-3 py-[11px]">
                  <Cell c={cellFor(p, t.tool)} />
                </td>
              ))}
            </tr>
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
