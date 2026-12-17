import { Route, Routes } from 'react-router'
import { Shell } from '@/components/Shell'
import { ApiProvider } from '@/lib/data'
import { Overview } from '@/pages/Overview'
import { Placeholder } from '@/pages/Placeholder'
import { PRs } from '@/pages/PRs'

export function App() {
  return (
    <ApiProvider>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Overview />} />
          <Route path="pipeline" element={<Placeholder title="流水线" />} />
          <Route path="prs" element={<PRs />} />
          <Route path="services" element={<Placeholder title="服务" />} />
          <Route path="*" element={<Placeholder title="未找到" />} />
        </Route>
      </Routes>
    </ApiProvider>
  )
}
