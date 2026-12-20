import { Route, Routes } from 'react-router'
import { Shell } from '@/components/Shell'
import { ApiProvider } from '@/lib/data'
import { Overview } from '@/pages/Overview'
import { Pipeline } from '@/pages/Pipeline'
import { Placeholder } from '@/pages/Placeholder'
import { PRs } from '@/pages/PRs'
import { ServiceDetail, ServicesPage } from '@/pages/Services'
import { Tools } from '@/pages/Tools'
import { Requirement } from '@/pages/Requirement'

export function App() {
  return (
    <ApiProvider>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Overview />} />
          <Route path="pipeline" element={<Pipeline />} />
          <Route path="pipeline/:id" element={<Requirement />} />
          <Route path="prs" element={<PRs />} />
          <Route path="tools" element={<Tools />} />
          <Route path="services" element={<ServicesPage />} />
          <Route path="services/:name" element={<ServiceDetail />} />
          <Route path="*" element={<Placeholder title="未找到" />} />
        </Route>
      </Routes>
    </ApiProvider>
  )
}
