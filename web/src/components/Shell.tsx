import { GitBranch, GitPullRequest, LayoutDashboard, Monitor, Moon, Server, Sun } from 'lucide-react'
import { useState, type ComponentType } from 'react'
import { NavLink, Outlet } from 'react-router'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

const NAV: { to: string; label: string; icon: ComponentType<{ className?: string }> }[] = [
  { to: '/', label: '概览', icon: LayoutDashboard },
  { to: '/pipeline', label: '流水线', icon: GitBranch },
  { to: '/prs', label: 'PR', icon: GitPullRequest },
  { to: '/services', label: '服务', icon: Server },
]

type Theme = 'auto' | 'light' | 'dark'
const NEXT: Record<Theme, Theme> = { auto: 'light', light: 'dark', dark: 'auto' }
const THEME_ICON = { auto: Monitor, light: Sun, dark: Moon }
const THEME_LABEL = { auto: '跟随系统', light: '浅色', dark: '深色' }

let stopFollowing: (() => void) | null = null

// applyTheme always leaves data-theme at light or dark, so the stylesheet has
// one dark definition. "auto" resolves from the system and tracks its changes.
function applyTheme(t: Theme) {
  const root = document.documentElement
  stopFollowing?.()
  stopFollowing = null
  if (t !== 'auto') {
    root.setAttribute('data-theme', t)
    return
  }
  const mq = typeof window.matchMedia === 'function' ? window.matchMedia('(prefers-color-scheme: dark)') : null
  const sync = () => root.setAttribute('data-theme', mq?.matches ? 'dark' : 'light')
  sync()
  mq?.addEventListener('change', sync)
  stopFollowing = () => mq?.removeEventListener('change', sync)
}

function ThemeToggle() {
  const [theme, setTheme] = useState<Theme>(() => {
    const saved = localStorage.getItem('theme')
    return saved === 'light' || saved === 'dark' ? saved : 'auto'
  })
  const Icon = THEME_ICON[theme]
  return (
    <Button
      variant="ghost"
      size="icon"
      aria-label={`主题：${THEME_LABEL[theme]}`}
      onClick={() => {
        const n = NEXT[theme]
        applyTheme(n)
        localStorage.setItem('theme', n)
        setTheme(n)
      }}
    >
      <Icon className="size-4" />
    </Button>
  )
}

export function initTheme() {
  const saved = localStorage.getItem('theme')
  applyTheme(saved === 'light' || saved === 'dark' ? saved : 'auto')
}

// Shell is the app frame: sidebar from md up, fixed bottom tab bar below it.
export function Shell() {
  return (
    <div className="flex min-h-dvh flex-col md:flex-row">
      <aside className="hidden w-52 shrink-0 flex-col gap-1 border-r border-line bg-surface p-3 md:flex">
        <div className="px-2 pb-3 pt-1 text-base font-semibold tracking-tight">foreman</div>
        <nav aria-label="主导航" className="flex flex-col gap-1">
          {NAV.map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              end={to === '/'}
              className={({ isActive }) =>
                cn('flex items-center gap-2 rounded-lg px-2 py-2 text-sm text-ink-2 hover:bg-surface-2', isActive && 'bg-surface-2 font-semibold text-ink')
              }
            >
              <Icon className="size-4" />
              {label}
            </NavLink>
          ))}
        </nav>
        <div className="mt-auto">
          <ThemeToggle />
        </div>
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex items-center justify-between border-b border-line bg-surface px-4 py-2 md:hidden">
          <span className="font-semibold">foreman</span>
          <ThemeToggle />
        </header>
        <main className="flex-1 p-4 pb-24 md:p-6 md:pb-6">
          <Outlet />
        </main>
        <nav aria-label="底部导航" className="fixed inset-x-0 bottom-0 grid grid-cols-4 border-t border-line bg-surface pb-[env(safe-area-inset-bottom)] md:hidden">
          {NAV.map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              end={to === '/'}
              className={({ isActive }) => cn('flex min-h-14 flex-col items-center justify-center gap-0.5 text-[11px] text-ink-3', isActive && 'font-semibold text-ink')}
            >
              <Icon className="size-5" />
              {label}
            </NavLink>
          ))}
        </nav>
      </div>
    </div>
  )
}
