import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { beforeEach, expect, it, vi } from 'vitest'
import AdminOverviewPage from './AdminOverviewPage'
import { defaultDashboardBlocks, type DashboardBlock, type DashboardLayout } from './dashboardLayout'
import { DASHBOARD_LAYOUT_CACHE_KEY, readCachedDashboardBlocks } from './dashboardLayoutCache'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('../../api/client', () => ({ api, errText: (e: unknown) => String(e) }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

const custom: DashboardBlock[] = [
  { id: 'queue', width: 6, visible: true, display: 'bar' },
  { id: 'trend', width: 3, visible: true, chart: { type: 'column', range: 30, interval: 'week', showValues: true, cumulative: false, topN: 5 } },
]
let resolveLayout: (layout: DashboardLayout) => void
const blockIDs = () => Array.from(document.querySelectorAll('[data-dashboard-block]')).map((element) => (element as HTMLElement).dataset.dashboardBlock)

beforeEach(() => {
  localStorage.clear()
  api.get.mockReset(); api.put.mockReset()
  api.get.mockImplementation((url: string) => {
    if (url.endsWith('/dashboard/layout')) return new Promise((resolve) => { resolveLayout = resolve })
    if (url.endsWith('/queue')) return Promise.resolve({ running_rows: 3 })
    if (url.endsWith('/reports/overview')) return Promise.resolve({ total: 1, today: 0, recent: 1, days: [], kinds: [] })
    return Promise.resolve({ mode: '0' })
  })
})

const cache = (blocks: DashboardBlock[]) => localStorage.setItem(DASHBOARD_LAYOUT_CACHE_KEY, JSON.stringify({ blocks }))
const customize = () => screen.getByRole('button', { name: /manage.dashboard.customize/ })

it('renders the cached layout blocks, not the defaults, while the layout is pending', () => {
  cache(custom)
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  expect(blockIDs()).toEqual(['queue', 'trend'])
  expect(document.querySelector('[data-dashboard-block="queue"]')?.className).toContain('rp-dashboard-width-6')
  expect(document.querySelector('.rp-dashboard-pending')).toBeNull()
  expect(customize().hasAttribute('disabled')).toBe(true)
})

it('renders one neutral placeholder, not the default blocks, when nothing is cached', () => {
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  expect(blockIDs()).toEqual([])
  expect(document.querySelectorAll('.rp-dashboard-pending')).toHaveLength(1)
  expect(document.querySelector('.rp-dashboard-pending [aria-busy]')).toBeTruthy()
  expect(customize().hasAttribute('disabled')).toBe(true)
})

it('replaces the cache and the placeholder with the server answer', async () => {
  cache(custom)
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  const served: DashboardLayout = { blocks: [{ id: 'forecast', width: 2, visible: true }, { id: 'shortcuts', width: 6, visible: true }], revision: 'r2' }
  await act(async () => { resolveLayout(served) })
  await waitFor(() => expect(blockIDs()).toEqual(['forecast', 'shortcuts']))
  expect(readCachedDashboardBlocks()).toEqual(served.blocks)
  expect(customize().hasAttribute('disabled')).toBe(false)
})

it('stores the first answer for the next visit', async () => {
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  await act(async () => { resolveLayout({ blocks: custom, revision: 'r1' }) })
  await waitFor(() => expect(blockIDs()).toEqual(['queue', 'trend']))
  expect(readCachedDashboardBlocks()).toEqual(custom)
})

it('updates the cache when the layout is saved', async () => {
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  await act(async () => { resolveLayout({ blocks: defaultDashboardBlocks(), revision: 'r1' }) })
  await waitFor(() => expect(customize().hasAttribute('disabled')).toBe(false))
  api.put.mockImplementation((_url: string, next: DashboardLayout) => Promise.resolve({ ...next, revision: 'r2' }))
  fireEvent.click(customize())
  fireEvent.click(document.querySelector('[data-dashboard-block="queue"] button[aria-label="manage.dashboard.removeBlock"]') as HTMLElement)
  fireEvent.click(screen.getByRole('button', { name: 'manage.dashboard.saveGlobal' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  await waitFor(() => expect(readCachedDashboardBlocks()?.find((block) => block.id === 'queue')?.visible).toBe(false))
})

it.each([
  ['not json', '{nope'],
  ['wrong type', JSON.stringify([1, 2])],
  ['unknown width', JSON.stringify({ blocks: [{ id: 'queue', width: 5, visible: true }] })],
  ['missing visible', JSON.stringify({ blocks: [{ id: 'queue', width: 2 }] })],
  ['empty list', JSON.stringify({ blocks: [] })],
])('ignores malformed cache data (%s)', (_name, raw) => {
  localStorage.setItem(DASHBOARD_LAYOUT_CACHE_KEY, raw)
  expect(readCachedDashboardBlocks()).toBeNull()
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  expect(blockIDs()).toEqual([])
  expect(document.querySelectorAll('.rp-dashboard-pending')).toHaveLength(1)
})

it('survives storage that throws', async () => {
  const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked') })
  const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('full') })
  try {
    render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
    await act(async () => { resolveLayout({ blocks: custom, revision: 'r1' }) })
    await waitFor(() => expect(blockIDs()).toEqual(['queue', 'trend']))
  } finally { get.mockRestore(); set.mockRestore() }
})

it('does not show the cached shape as live data when the layout fails to load', async () => {
  cache(custom)
  api.get.mockImplementation((url: string) => url.endsWith('/dashboard/layout') ? Promise.reject(new Error('Unavailable')) : Promise.resolve({}))
  render(<MemoryRouter><AdminOverviewPage /></MemoryRouter>)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(blockIDs()).toEqual([])
  expect(document.querySelector('.rp-dashboard-pending')).toBeNull()
  expect(customize().hasAttribute('disabled')).toBe(true)
})
