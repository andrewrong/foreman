import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'
import type { ToolVersionsData } from '@/lib/tools'
import toolsBody from './support/toolversions.json'

const PATH = '/api/v1/tools/versions'

function mount(body: unknown) {
  const api = stubApi(richStatusUp, servicesUp, { [PATH]: body })
  mountApp(api, '/tools')
  return api
}

afterEach(() => vi.unstubAllGlobals())

describe('tool versions page', () => {
  it('shows each project cell with its Chinese state, and the locked and available versions', async () => {
    mount(toolsBody)
    const projects = await screen.findByRole('list', { name: '项目工具版本' })
    const alpha = within(projects).getByText('alpha').closest('li')!
    expect(within(alpha).getByText('一致')).toBeInTheDocument()
    expect(within(alpha).getByText('偏离')).toBeInTheDocument()
    expect(within(alpha).getByText('未锁定')).toBeInTheDocument()
    const beta = within(projects).getByText('beta').closest('li')!
    expect(within(beta).getByText(/不是精确版本号/)).toBeInTheDocument()
    const locks = screen.getByRole('list', { name: '锁定版本' })
    expect(within(locks).getByText('22.1.0')).toBeInTheDocument()
    expect(within(locks).getByText(/有新版/)).toHaveTextContent('22.2.0')
    expect(within(locks).getByText(/有新版/)).toHaveTextContent('2026-12-18 首次发现')
    expect(screen.getByText(/mise\.toml/)).toBeInTheDocument()
  })

  it('shows each tool\'s locked version with the day it was recorded, and when versions were last checked (D-572)', async () => {
    const body = structuredClone(toolsBody) as { data: ToolVersionsData }
    body.data.checked_at = '2026-12-21T09:30:00Z'
    mount(body)
    const locks = await screen.findByRole('list', { name: '锁定版本' })
    const go = within(locks).getByText('go').closest('li')!
    expect(go).toHaveTextContent('1.27.1')
    expect(go).toHaveTextContent('记录于 2026-12-01')
    expect(screen.getByText(/上次检测 2026-12-21 09:30/)).toBeInTheDocument()
  })

  it('says 上次检测 从未 before the first check', async () => {
    mount(toolsBody)
    await screen.findByRole('list', { name: '锁定版本' })
    expect(screen.getByText(/上次检测 从未/)).toBeInTheDocument()
  })

  it('on a phone lists only declared tools plus one line for the rest, and never hides a deviation, unlocked or unreadable cell', async () => {
    const body = structuredClone(toolsBody) as { data: ToolVersionsData }
    body.data.projects.push({
      project: 'delta',
      cells: body.data.tools.map((t) => ({ tool: t.tool, state: 'undeclared' })),
    })
    mount(body)
    const projects = await screen.findByRole('list', { name: '项目工具版本' })
    const alpha = within(projects).getByText('alpha').closest('li')!
    expect(within(alpha).queryByText('未声明')).not.toBeInTheDocument()
    expect(within(alpha).queryByText('pnpm')).not.toBeInTheDocument()
    expect(within(alpha).getByText('其余 1 个工具未声明')).toBeInTheDocument()
    expect(within(alpha).getByText('偏离')).toBeInTheDocument()
    expect(within(alpha).getByText('未锁定')).toBeInTheDocument()
    const gamma = within(projects).getByText('gamma').closest('li')!
    expect(within(gamma).getAllByText('读不到')).toHaveLength(4)
    expect(within(gamma).queryByText(/未声明/)).not.toBeInTheDocument()
    const delta = within(projects).getByText('delta').closest('li')!
    expect(within(delta).getByText('4 个工具都未声明')).toBeInTheDocument()
    expect(within(delta).queryByText('go')).not.toBeInTheDocument()
  })

  it('shows an unreadable project as 读不到 with its reason and never as 一致 or 未声明; stale data says so', async () => {
    mount(toolsBody)
    const projects = await screen.findByRole('list', { name: '项目工具版本' })
    const gamma = within(projects).getByText('gamma').closest('li')!
    expect(within(gamma).getAllByText('读不到')).toHaveLength(4)
    expect(within(gamma).queryByText('一致')).not.toBeInTheDocument()
    expect(within(gamma).queryByText('未声明')).not.toBeInTheDocument()
    expect(within(gamma).getByRole('alert')).toHaveTextContent('mirror is gone')
    const beta = within(projects).getByText('beta').closest('li')!
    expect(within(beta).getByText(/数据可能是旧的/)).toBeInTheDocument()
  })

  it('has no buttons that write', async () => {
    mount(toolsBody)
    await screen.findByRole('list', { name: '项目工具版本' })
    const main = screen.getAllByRole('main')[0]!
    expect(within(main).queryAllByRole('button')).toHaveLength(0)
  })

  it('says nothing is known when the endpoint fails, never an empty table', async () => {
    mount(new Error('boom'))
    expect(await screen.findByRole('alert')).toHaveTextContent('工具版本暂时读不到')
    expect(screen.queryByRole('list', { name: '项目工具版本' })).not.toBeInTheDocument()
  })

  it('shows a state it does not know as it came, never as 一致', async () => {
    const body = structuredClone(toolsBody)
    body.data.projects[0]!.cells[0]!.state = 'weird'
    mount(body)
    const projects = await screen.findByRole('list', { name: '项目工具版本' })
    const alpha = within(projects).getByText('alpha').closest('li')!
    expect(within(alpha).getByText('weird')).toBeInTheDocument()
  })
})
