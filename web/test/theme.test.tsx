import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Shell, initTheme } from '../src/components/Shell'
import { ApiProvider } from '../src/lib/data'

// A controllable prefers-color-scheme: dark media query.
function stubSystem(dark: boolean) {
  const listeners = new Set<() => void>()
  const mq = {
    matches: dark,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }
  vi.stubGlobal('matchMedia', () => mq)
  return {
    set(v: boolean) {
      mq.matches = v
      act(() => listeners.forEach((f) => f()))
    },
    listeners,
  }
}

const theme = () => document.documentElement.getAttribute('data-theme')

function mount() {
  initTheme()
  // The shell reads nav counts from the API provider; the fetch never settles.
  vi.stubGlobal('fetch', () => new Promise(() => {}))
  render(
    <MemoryRouter>
      <ApiProvider>
        <Shell />
      </ApiProvider>
    </MemoryRouter>,
  )
  return screen.getAllByRole('button', { name: /^主题/ })[0]!
}

beforeEach(() => {
  localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
})
afterEach(() => vi.unstubAllGlobals())

describe('theme', () => {
  it('auto follows the system preference, including live changes', () => {
    const sys = stubSystem(false)
    mount()
    expect(theme()).toBe('light')
    sys.set(true)
    expect(theme()).toBe('dark')
    sys.set(false)
    expect(theme()).toBe('light')
  })

  it('light and dark ignore the system preference; auto resumes following it', async () => {
    const sys = stubSystem(true)
    const btn = mount()
    expect(theme()).toBe('dark')
    await userEvent.click(btn) // auto -> light
    expect(theme()).toBe('light')
    sys.set(false)
    sys.set(true)
    expect(theme()).toBe('light')
    expect(sys.listeners.size).toBe(0)
    await userEvent.click(btn) // light -> dark
    expect(theme()).toBe('dark')
    sys.set(false)
    expect(theme()).toBe('dark')
    await userEvent.click(btn) // dark -> auto
    expect(theme()).toBe('light')
    sys.set(true)
    expect(theme()).toBe('dark')
    expect(localStorage.getItem('theme')).toBe('auto')
  })

  it('restores a saved explicit choice at startup', () => {
    stubSystem(false)
    localStorage.setItem('theme', 'dark')
    mount()
    expect(theme()).toBe('dark')
  })
})
