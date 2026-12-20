import { GitBranch, GitPullRequest, LayoutDashboard, Monitor, Moon, Server, Sun, Wrench } from 'lucide-react'
import { useState, type ComponentType } from 'react'
import { NavLink, Outlet } from 'react-router'
import { Pip } from '@/components/parts'
import { QuotaMeter } from '@/components/QuotaMeter'
import { Button } from '@/components/ui/button'
import { navCounts } from '@/lib/attention'
import { useApi } from '@/lib/data'
import { cn } from '@/lib/utils'

type NavKey = 'overview' | 'services' | 'pipeline' | 'prs' | 'tools'
const NAV: {
  key: NavKey
  to: string
  label: string
  icon: ComponentType<{ className?: string }>
}[] = [
  { key: 'overview', to: '/', label: '总览', icon: LayoutDashboard },
  { key: 'services', to: '/services', label: '服务', icon: Server },
  { key: 'pipeline', to: '/pipeline', label: '流水线', icon: GitBranch },
  { key: 'prs', to: '/prs', label: '项目 PR', icon: GitPullRequest },
  { key: 'tools', to: '/tools', label: '工具版本', icon: Wrench },
]

type Theme = 'auto' | 'light' | 'dark'
const NEXT: Record<Theme, Theme> = {
  auto: 'light',
  light: 'dark',
  dark: 'auto',
}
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

function savedTheme(): Theme {
  const saved = localStorage.getItem('theme')
  return saved === 'light' || saved === 'dark' ? saved : 'auto'
}

function ThemeToggle() {
  const [theme, setTheme] = useState<Theme>(savedTheme)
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
  applyTheme(savedTheme())
}

// SideFoot is the sidebar's bottom: the model quota card and the daemon line.
function SideFoot() {
  const { status, fetchedAt } = useApi()
  const env = status.env
  const online = env?.daemon.up === true
  return (
    <div className="mt-auto flex flex-col gap-2">
      {env?.data ? (
        <section aria-label="侧栏模型额度" className="rounded-xl border border-line bg-surface-2 p-3">
          <h2 className="mb-2 text-xs font-[600] text-ink-3">模型额度</h2>
          <QuotaMeter d={env.data} now={fetchedAt} />
        </section>
      ) : null}
      <div className="flex items-center justify-between px-1">
        <span className="text-xs text-ink-3">{env ? `foremand ${env.build} · ${online ? '在线' : '离线'}` : 'foremand · 未连接'}</span>
        <ThemeToggle />
      </div>
    </div>
  )
}

// Shell is the app frame: sidebar from 880px up, topbar plus a tab bar below.
export function Shell() {
  const { status, services, prs } = useApi()
  const counts = navCounts({
    status: status.env?.data ?? null,
    services: services.env?.data ?? null,
    prs: prs.env?.data ?? null,
  })
  const pip = (k: NavKey, bar: boolean) => {
    if (k === 'services') return <Pip n={counts.services} bar={bar} />
    if (k === 'pipeline') return <Pip n={counts.pipeline} wait bar={bar} />
    if (k === 'prs') return <Pip n={counts.prs} bar={bar} />
    return null
  }
  return (
    <div className="flex min-h-dvh flex-col min-[880px]:flex-row">
      <aside className="sticky top-0 hidden h-dvh w-56 shrink-0 flex-col gap-1 border-r border-line bg-surface px-3 py-4 min-[880px]:flex">
        <div className="flex items-center gap-2.5 px-2 pb-4 pt-1">
          <span aria-hidden className="grid size-6 place-items-center rounded-[7px] bg-brand text-[13px] font-bold text-on-brand">
            f
          </span>
          <span className="text-[15px] font-[680] tracking-tight">foreman</span>
        </div>
        <nav aria-label="主导航" className="flex flex-col gap-0.5">
          {NAV.map(({ key, to, label, icon: Icon }) => (
            <NavLink key={to} to={to} end={to === '/'} className={({ isActive }) => cn('flex h-[38px] items-center gap-2.5 rounded-[9px] px-2.5 text-sm text-ink-2 hover:bg-surface-2', isActive && 'bg-surface-2 font-[650] text-ink')}>
              <Icon className="size-[17px]" />
              {label}
              {pip(key, false)}
            </NavLink>
          ))}
        </nav>
        <SideFoot />
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-10 flex h-12 items-center justify-between border-b border-line bg-surface px-4 min-[880px]:hidden">
          <span className="text-base font-[650]">foreman</span>
          <ThemeToggle />
        </header>
        <main className="flex-1 px-4 pb-24 pt-4 min-[880px]:px-8 min-[880px]:pb-8 min-[880px]:pt-[26px]">
          <div className="mx-auto w-full max-w-[1120px]">
            <Outlet />
          </div>
        </main>
        <nav aria-label="底部导航" className="fixed inset-x-0 bottom-0 z-10 grid grid-cols-5 border-t border-line bg-surface pb-[env(safe-area-inset-bottom)] min-[880px]:hidden">
          {NAV.map(({ key, to, label, icon: Icon }) => (
            <NavLink key={to} to={to} end={to === '/'} className={({ isActive }) => cn('relative flex min-h-14 flex-col items-center justify-center gap-0.5 text-[11px] text-ink-3', isActive && 'font-[650] text-ink')}>
              <Icon className="size-[22px]" />
              {label}
              {pip(key, true)}
            </NavLink>
          ))}
        </nav>
      </div>
    </div>
  )
}
