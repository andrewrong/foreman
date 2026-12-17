import { TriangleAlert } from 'lucide-react'
import { useApi } from '@/lib/data'

// Banner is the offline state. It reads the envelopes, never infers: a missing
// answer is "unreachable", daemon.up=false is "foremand offline".
export function Banner() {
  const { status, services, loaded } = useApi()
  if (!loaded) return null
  let text: string | null = null
  if (!status.env && !services.env) {
    text = `无法连接控制台后端，以下均为未知。${status.failure ?? ''}`
  } else if (status.env && !status.env.daemon.up) {
    text = 'foremand 离线：需求与待办无数据；服务来自 keeper 文件快照。'
  } else if (!status.env) {
    text = `无法读取 /api/v1/status：${status.failure ?? ''}`
  } else if (status.env.error) {
    text = `foremand 返回错误：${status.env.error}`
  }
  if (!text) return null
  return (
    <div role="alert" className="mb-4 flex items-start gap-2 rounded-lg border border-fail-dot bg-fail-bg px-3 py-2 text-sm text-fail">
      <TriangleAlert className="mt-0.5 size-4 shrink-0" />
      <span>{text}</span>
    </div>
  )
}
