import { Route, Routes } from 'react-router'
import { Shell } from '@/components/Shell'
import { ApiProvider } from '@/lib/data'
import { Overview } from '@/pages/Overview'
import { Placeholder } from '@/pages/Placeholder'
import { ServicesPage } from '@/pages/Services'

export function App() {
  return (
    <ApiProvider>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Overview />} />
          <Route path="pipeline" element={<Placeholder title="流水线" />} />
          <Route path="prs" element={<Placeholder title="PR" />} />
          <Route path="services" element={<ServicesPage />} />
          <Route path="*" element={<Placeholder title="未找到" />} />
        </Route>
      </Routes>
    </ApiProvider>
  )
}
