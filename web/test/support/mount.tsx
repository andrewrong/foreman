import { render } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { vi } from 'vitest'
import { App } from '../../src/App'
import type { stubApi } from './fixtures'

// mountApp installs the stubbed fetch and renders the whole app at path.
export function mountApp(api: ReturnType<typeof stubApi>, path = '/') {
  vi.stubGlobal('fetch', vi.fn(api.fn))
  return render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )
}
