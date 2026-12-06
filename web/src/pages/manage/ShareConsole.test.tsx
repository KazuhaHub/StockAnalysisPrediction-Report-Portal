import { App, ConfigProvider } from 'antd'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import SharesPage from './SharesPage'
import ShareList from './ShareList'
import SharePolicyCard from './SharePolicyCard'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', async (original) => {
  const real = await original<typeof import('../../api/client')>()
  return { ...real, api, errText: (e: unknown) => String(e) }
})
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: unknown) => (v && typeof v === 'object' ? `${key} ${JSON.stringify(v)}` : key), i18n: { language: 'en-US' } }) }))

const BASE = { report_id: 10, created_at: '2026-11-01T00:00:00Z', revoked_at: null, has_passcode: true, locked: false, views: 2, last_opened_at: '2026-11-02T00:00:00Z', created_by: 'li', sharer: 'Li Wei', ou: { id: 1, name: 'Default' }, symbol: '600519', version_label: 'External' }
const LIVE = { ...BASE, id: 1, title: 'Alpha', expires_at: '2027-01-01T00:00:00Z', state: 'live' }
const ENDED = { ...BASE, id: 2, title: 'Beta', expires_at: '2026-11-10T00:00:00Z', state: 'expired' }
const REVOKED = { ...BASE, id: 3, title: 'Gamma', expires_at: null, revoked_at: '2026-11-05T00:00:00Z', state: 'revoked' }

const GROUPS = [
  { id: 1, name: 'Default', is_default: true, members: 3 },
  { id: 7, name: 'Research', parent_id: 1, members: 2 },
]
const entry = (id: number, name: string, allowed: boolean | null, effective: boolean, isDefault = false) => ({
  id, name, parent_id: isDefault ? 0 : 1, is_default: isDefault, live_links: 4,
  allowed: { own: allowed, effective, source_ou: allowed === null ? 1 : id, inherited: allowed === null, available: true },
  max_days: { own: null, effective: 30, source_ou: 1, inherited: true, available: true },
})

const LIMITS = Object.fromEntries(['share_open_per_ip_min', 'share_open_per_link_min', 'share_passcode_fail_max', 'share_passcode_lock_min', 'share_create_per_hour', 'share_live_cap', 'share_retention_days', 'share_max_lifetime_days'].map((k, i) => [k, 10 + i]))
let lists: Array<{ shares: unknown[]; total?: number }> = []
function serve(shares: unknown[] = [LIVE, ENDED, REVOKED]) {
  api.get.mockImplementation((url: string) => {
    if (url === '/api/admin/groups') return Promise.resolve({ groups: GROUPS })
    if (url === '/api/shares/policy') return Promise.resolve({ allowed: true, max_days: -1 })
    if (url === '/api/admin/shares/limits') return Promise.resolve({ limits: LIMITS, defaults: LIMITS, ranges: Object.fromEntries(Object.keys(LIMITS).map((k) => [k, [1, 500]])), no_limit: -1 })
    if (url === '/api/admin/shares/policy') return Promise.resolve({ ceiling: 365, groups: [entry(1, 'Default', true, true, true), entry(7, 'Research', true, true)] })
    if (url.startsWith('/api/admin/shares?')) { lists.push({ shares }); return Promise.resolve({ shares, total: shares.length, page: 1, page_size: 20 }) }
    return Promise.resolve({})
  })
}
const listCalls = () => api.get.mock.calls.map(([u]) => String(u)).filter((u) => u.startsWith('/api/admin/shares?'))
const lastList = () => new URLSearchParams(listCalls()[listCalls().length - 1].split('?')[1])

function mount(entryUrl: string, element: React.ReactNode = <ShareList />) {
  const router = createMemoryRouter([{ path: '*', element: <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary>{element}</AdminDraftBoundary></App></ConfigProvider> }], { initialEntries: [entryUrl] })
  render(<RouterProvider router={router} />)
  return router
}
const bar = () => within(document.querySelector('.rp-share-selection') as HTMLElement)
const rowBoxes = () => Array.from(document.querySelectorAll<HTMLInputElement>('tbody input[type="checkbox"]'))

// A desktop width: every min-width breakpoint matches. (The suite default matches none, i.e. a phone, which
// shows every column and so hides nothing.)
const phoneMatchMedia = window.matchMedia
const desktop = (query: string) => ({ matches: query.includes('min-width'), media: query, onchange: null,
  addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {}, dispatchEvent: () => false })
afterEach(() => { Object.defineProperty(window, 'matchMedia', { configurable: true, value: phoneMatchMedia }) })

beforeEach(() => {
  localStorage.clear()
  Object.values(api).forEach((m) => m.mockReset())
  lists = []
  serve()
  api.post.mockResolvedValue({ changed: 1, skipped: 0 })
})

describe('the share links list', () => {
  it('opens on the links in force', async () => {
    mount('/manage/shares')
    await screen.findByText('Alpha')
    expect(lastList().get('state')).toBe('live')
    expect(screen.getByRole('radio', { name: 'share.switch.live' }).hasAttribute('checked') || (screen.getByRole('radio', { name: 'share.switch.live' }) as HTMLInputElement).checked).toBe(true)
  })

  it('goes back to page one when a filter, the state, the search or the sort changes', async () => {
    const router = mount('/manage/shares?page=3&state=all')
    await screen.findByText('Alpha')
    expect(lastList().get('page')).toBe('3')
    fireEvent.click(screen.getByRole('radio', { name: 'share.switch.ended' }))
    await waitFor(() => expect(router.state.location.search).toContain('state=ended'))
    expect(router.state.location.search).not.toContain('page=')
    await waitFor(() => expect(lastList().get('page')).toBe('1'))
    expect(lastList().get('state')).toBe('ended')
  })

  it('searches after a pause, in the address, from page one', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const router = mount('/manage/shares?page=2')
      await screen.findByText('Alpha')
      fireEvent.change(screen.getByRole('textbox', { name: 'manage.listSearch' }), { target: { value: 'maotai' } })
      expect(router.state.location.search).not.toContain('q=')
      await act(async () => { await vi.advanceTimersByTimeAsync(400) })
      expect(router.state.location.search).toContain('q=maotai')
      expect(router.state.location.search).not.toContain('page=')
    } finally {
      vi.useRealTimers()
    }
  })

  it('reads the filters from the address and sends the list endpoint\'s own names', async () => {
    mount('/manage/shares?no_expiry=1&expires_from=2026-12-01&sharer=li&state=all')
    await screen.findByText('Alpha')
    const q = lastList()
    expect(q.get('no_expiry')).toBe('1')
    expect(q.get('expires_from')).toBe('2026-12-01')
    expect(q.get('sharer')).toBe('li')
    expect(q.get('state')).toBe('all')
  })

  it('asks for the unit chosen in the scope rail', async () => {
    mount('/manage/shares?scope=ou&ou=7', <ShareList ou={7} />)
    await screen.findByText('Alpha')
    expect(lastList().get('ou')).toBe('7')
  })

  it('names the five headline columns and nothing more in the row', async () => {
    Object.defineProperty(window, 'matchMedia', { configurable: true, value: desktop })
    mount('/manage/shares')
    await screen.findByText('Alpha')
    for (const title of ['share.col.report', 'share.col.sharer', 'share.col.state', 'share.col.expires', 'share.col.opened']) {
      expect(screen.getAllByText(title).length).toBeGreaterThan(0)
    }
    expect(screen.queryByText('share.col.passcode')).toBeNull()
  })

  it('shows Revoke and Edit for a live link, and never Delete', async () => {
    serve([LIVE])
    mount('/manage/shares')
    await screen.findByText('Alpha')
    expect(screen.getByRole('button', { name: 'share.revoke' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
    expect(await screen.findByText('share.edit')).toBeTruthy()
    expect(screen.queryByText('share.delete')).toBeNull()
  })

  it('gives an ended link a menu only: Extend for an expired one, and Delete', async () => {
    serve([ENDED])
    mount('/manage/shares?state=ended')
    await screen.findByText('Beta')
    expect(screen.queryByRole('button', { name: 'share.revoke' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
    expect(await screen.findByText('share.extend')).toBeTruthy()
    expect(screen.getByText('share.delete')).toBeTruthy()
    expect(screen.queryByText('share.edit')).toBeNull()
  })

  it('disables bulk Delete unless every selected link has ended', async () => {
    mount('/manage/shares?state=all')
    await screen.findByText('Alpha')
    const [live, ended, revoked] = rowBoxes()
    fireEvent.click(live)
    fireEvent.click(ended)
    await waitFor(() => expect(document.querySelector('.rp-share-selection')).toBeTruthy())
    expect((bar().getByRole('button', { name: 'share.delete' }) as HTMLButtonElement).disabled).toBe(true)
    expect((bar().getByRole('button', { name: 'share.revoke' }) as HTMLButtonElement).disabled).toBe(false)
    fireEvent.click(live)
    fireEvent.click(revoked)
    await waitFor(() => expect((bar().getByRole('button', { name: 'share.delete' }) as HTMLButtonElement).disabled).toBe(false))
    // Revoke has nothing left to do once only ended links are chosen.
    expect((bar().getByRole('button', { name: 'share.revoke' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('revokes the selected live links in bulk and says how many changed', async () => {
    mount('/manage/shares?state=all')
    await screen.findByText('Alpha')
    const [live, ended] = rowBoxes()
    fireEvent.click(live)
    fireEvent.click(ended)
    await waitFor(() => expect(document.querySelector('.rp-share-selection')).toBeTruthy())
    fireEvent.click(bar().getByRole('button', { name: 'share.revoke' }))
    fireEvent.click(await screen.findByRole('button', { name: 'share.revokeAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/shares/bulk', { action: 'revoke', ids: [1] }))
  })

  it('says there are no links yet, with how to turn sharing on, before anything is configured', async () => {
    serve([])
    mount('/manage/shares')
    expect(await screen.findByText('share.console.empty')).toBeTruthy()
  })

  it('says nothing matches, and offers the way back, when a filter empties the list', async () => {
    serve([])
    mount('/manage/shares?state=ended')
    expect(await screen.findByText('table.noMatches')).toBeTruthy()
  })

  it('opens a link\'s drawer from the address and shows its history, with a way into the audit log', async () => {
    api.get.mockImplementation((url: string) => {
      if (url === '/api/admin/shares/1') return Promise.resolve(LIVE)
      if (url === '/api/admin/shares/1/history') return Promise.resolve({ total: 1, timezone: 'UTC', items: [{ id: 5, at: '2026-11-01T00:00:00Z', actor: 'li', actor_ou: 1, action: 'share.create', target_type: 'share', target_id: '1', detail: '{}' }] })
      if (url === '/api/shares/policy') return Promise.resolve({ allowed: true, max_days: -1 })
      return Promise.resolve({ shares: [LIVE], total: 1, page: 1, page_size: 20 })
    })
    mount('/manage/shares?share=1')
    expect(await screen.findByText('audit.a.share.create')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'share.detail.openAudit' }).getAttribute('href')).toBe('/manage/audit?target_type=share&target_id=1')
    expect(screen.getByText('share.detail.noUrl')).toBeTruthy()
  })
})

describe('the Share links page', () => {
  // Two tabs over one scope rail: the links an administrator came for, and the policy and limits that
  // are tuned rarely. The rail's choice (Global or a unit) holds across both.
  const tabs = () => screen.getAllByRole('tab').map((tab) => tab.textContent)

  it('opens on the Links tab: the list, and no limits', async () => {
    mount('/manage/shares', <SharesPage />)
    await screen.findByText('Alpha')
    expect(tabs()).toEqual(['share.tab.links', 'share.tab.policy'])
    expect(screen.getByRole('tab', { name: 'share.tab.links' }).getAttribute('aria-selected')).toBe('true')
    expect(screen.queryByText('share.limits.title')).toBeNull()
  })

  it('shows the portal-wide limits, open, on the Policy tab in the Global view, and no list', async () => {
    const router = mount('/manage/shares', <SharesPage />)
    await screen.findByText('Alpha')
    fireEvent.click(screen.getByRole('tab', { name: 'share.tab.policy' }))
    await waitFor(() => expect(router.state.location.search).toContain('tab=policy'))
    expect(await screen.findByText('share.limits.title')).toBeTruthy()
    expect(screen.getAllByText(/share\.limits\.range/).length).toBe(8)
    expect(screen.queryByText('Alpha')).toBeNull()
  })

  it('shows a unit\'s policy on the Policy tab and its links on the Links tab', async () => {
    const router = mount('/manage/shares?scope=ou&ou=7&tab=policy', <SharesPage />)
    expect(await screen.findByRole('switch', { name: 'share.policy.allowed' })).toBeTruthy()
    expect(screen.queryByText('Alpha')).toBeNull()
    fireEvent.click(screen.getByRole('tab', { name: 'share.tab.links' }))
    await screen.findByText('Alpha')
    expect(lastList().get('ou')).toBe('7')
    expect(router.state.location.search).toContain('ou=7')
    expect(router.state.location.search).not.toContain('tab=')
  })

  it('keeps the list state in the address and stays on the Links tab when it changes', async () => {
    const router = mount('/manage/shares', <SharesPage />)
    await screen.findByText('Alpha')
    fireEvent.click(screen.getByRole('radio', { name: 'share.switch.all' }))
    await waitFor(() => expect(router.state.location.search).toContain('state=all'))
    expect(screen.getByRole('tab', { name: 'share.tab.links' }).getAttribute('aria-selected')).toBe('true')
    expect(screen.getByText('Alpha')).toBeTruthy()
  })
})

describe('a unit\'s sharing policy', () => {
  async function switchOff(put: () => Promise<unknown> = () => Promise.resolve({ revoked: 4 })) {
    api.put.mockImplementation(put)
    api.post.mockImplementation((url: string) => url.endsWith('/preview') ? Promise.resolve({ withdraws: 4, ceiling: 365, groups: [] }) : Promise.resolve({}))
    mount('/manage/shares?scope=ou&ou=7', <SharePolicyCard ou={7} />)
    fireEvent.click(await screen.findByRole('switch', { name: 'share.policy.allowed' }))
  }

  it('asks first when switching off would withdraw links, naming how many, with the revoke box on', async () => {
    api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/shares/policy'
      ? { ceiling: 365, groups: [entry(1, 'Default', true, true, true), entry(7, 'Research', true, true)] } : {}))
    await switchOff()
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    expect(await screen.findByText(/share\.policy\.withdrawBody \{"count":4\}/)).toBeTruthy()
    expect(api.post).toHaveBeenCalledWith('/api/admin/shares/policy/7/preview', { allowed: false })
    const box = screen.getByRole('checkbox', { name: /share\.policy\.revokeNow/ }) as HTMLInputElement
    expect(box.checked).toBe(true)
    // Nothing is saved until the confirmation is accepted.
    expect(api.put).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'share.policy.withdrawAction' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/shares/policy/7', { allowed: false, revoke: true }))
  })

  it('saves without revoking when the box is turned off', async () => {
    api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/shares/policy'
      ? { ceiling: 365, groups: [entry(1, 'Default', true, true, true), entry(7, 'Research', true, true)] } : {}))
    await switchOff()
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: /share\.policy\.revokeNow/ }))
    fireEvent.click(screen.getByRole('button', { name: 'share.policy.withdrawAction' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/shares/policy/7', { allowed: false }))
  })

  it('saves at once when nothing would be withdrawn', async () => {
    api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/shares/policy'
      ? { ceiling: 365, groups: [entry(1, 'Default', true, true, true), entry(7, 'Research', true, true)] } : {}))
    api.put.mockResolvedValue({ revoked: 0 })
    api.post.mockResolvedValue({ withdraws: 0, ceiling: 365, groups: [] })
    mount('/manage/shares?scope=ou&ou=7', <SharePolicyCard ou={7} />)
    fireEvent.click(await screen.findByRole('switch', { name: 'share.policy.allowed' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/shares/policy/7', { allowed: false }))
  })

  it('reloads and says so when another administrator changed a policy meanwhile', async () => {
    const { ApiError } = await import('../../api/client')
    api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/shares/policy'
      ? { ceiling: 365, groups: [entry(1, 'Default', true, true, true), entry(7, 'Research', true, true)] } : {}))
    await switchOff(() => Promise.reject(new ApiError(409, 'changed', 'policy_changed')))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    fireEvent.click(await screen.findByRole('button', { name: 'share.policy.withdrawAction' }))
    expect(await screen.findByText('err.policy_changed')).toBeTruthy()
    await waitFor(() => expect(api.get.mock.calls.filter(([u]) => u === '/api/admin/shares/policy').length).toBeGreaterThan(1))
  })

  it('cannot inherit on the default unit', async () => {
    api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/shares/policy'
      ? { ceiling: 365, groups: [entry(1, 'Default', true, true, true)] } : {}))
    mount('/manage/shares?scope=ou&ou=1', <SharePolicyCard ou={1} />)
    await screen.findByRole('switch', { name: 'share.policy.allowed' })
    expect(screen.queryByRole('button', { name: 'ou.inherit' })).toBeNull()
  })
})

const HISTORY = { total: 1, timezone: 'UTC', items: [{ id: 5, at: '2026-11-01T00:00:00Z', actor: 'li', actor_ou: 1, action: 'share.create', target_type: 'share', target_id: '1', detail: '{}' }] }
// The shared answers, plus the detail and history of link 1.
function serveDrawer(extra: (url: string) => Promise<unknown> | undefined = () => undefined) {
  serve([LIVE])
  const base = api.get.getMockImplementation() as (url: string) => Promise<unknown>
  api.get.mockImplementation((url: string) => {
    const own = extra(url)
    if (own) return own
    if (url === '/api/admin/shares/1') return Promise.resolve(LIVE)
    if (url === '/api/admin/shares/1/history') return Promise.resolve(HISTORY)
    return base(url)
  })
}
const drawerCalls = () => api.get.mock.calls.filter(([u]) => u === '/api/admin/shares/1').length

describe('review fixes: refresh after a change', () => {
  it('refreshes the open drawer after an edit is saved from it', async () => {
    api.patch.mockResolvedValue({})
    serveDrawer()
    mount('/manage/shares?share=1')
    await screen.findByText('audit.a.share.create')
    const before = drawerCalls()
    fireEvent.click(within(document.querySelector('.ant-drawer') as HTMLElement).getByRole('button', { name: 'share.more' }))
    fireEvent.click(await screen.findByText('share.edit'))
    fireEvent.click(await screen.findByRole('radio', { name: 'share.passcodeRemove' }))
    fireEvent.click(screen.getByRole('button', { name: 'share.editAction' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalled())
    await waitFor(() => expect(drawerCalls()).toBeGreaterThan(before))
  })

  it('reads the list afresh when returning to the Links tab after a unit\'s policy is saved', async () => {
    api.put.mockResolvedValue({ revoked: 0 })
    api.post.mockResolvedValue({ withdraws: 0, ceiling: 365, groups: [] })
    mount('/manage/shares?scope=ou&ou=7&tab=policy', <SharesPage />)
    fireEvent.click(await screen.findByRole('switch', { name: 'share.policy.allowed' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    const before = listCalls().length
    fireEvent.click(screen.getByRole('tab', { name: 'share.tab.links' }))
    await screen.findByText('Alpha')
    expect(listCalls().length).toBeGreaterThan(before)
  })
})

describe('review fixes: unsaved drafts and the list\'s own address', () => {
  it('asks before leaving an unsaved limits draft for the Links tab or another scope', async () => {
    const router = mount('/manage/shares?tab=policy', <SharesPage />)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'share.limits.noLimit' }))
    await screen.findByRole('button', { name: 'common.save' })
    fireEvent.click(screen.getByRole('tab', { name: 'share.tab.links' }))
    expect(await screen.findByRole('button', { name: 'manage.stay' })).toBeTruthy()
    expect(router.state.location.search).toContain('tab=policy')
    fireEvent.click(screen.getByRole('button', { name: 'manage.stay' }))
    await act(async () => { await router.navigate('/manage/shares?tab=policy&scope=ou&ou=7') })
    expect(await screen.findByRole('button', { name: 'manage.stay' })).toBeTruthy()
    expect(router.state.location.search).not.toContain('scope=ou')
  })

  it('drops the page and the open drawer when the unit changes, and keeps the rest of the list\'s state', async () => {
    serveDrawer()
    const router = mount('/manage/shares?scope=ou&ou=1&page=3&share=1&state=all', <SharesPage />)
    await screen.findAllByText('Alpha')
    fireEvent.click(within(await screen.findByRole('tree')).getByText('Research'))
    await waitFor(() => expect(router.state.location.search).toContain('ou=7'))
    const after = new URLSearchParams(router.state.location.search)
    expect(after.has('page')).toBe(false)
    expect(after.has('share')).toBe(false)
    expect(after.get('state')).toBe('all')
  })
})

describe('review fixes: the filters and the search', () => {
  it('names the sharer filter as a username and shows the login beside the display name', async () => {
    mount('/manage/shares?sharer=li')
    await screen.findByText('Alpha')
    expect(screen.getAllByText(/^li · Default/).length).toBeGreaterThan(0)
    fireEvent.click(screen.getByRole('button', { name: /audit\.filters/ }))
    expect(await screen.findByRole('textbox', { name: 'share.f.sharerLogin' })).toBeTruthy()
  })

  it('keeps a state change made during the search pause', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const router = mount('/manage/shares')
      await screen.findByText('Alpha')
      fireEvent.change(screen.getByRole('textbox', { name: 'manage.listSearch' }), { target: { value: 'maotai' } })
      fireEvent.click(screen.getByRole('radio', { name: 'share.switch.ended' }))
      await waitFor(() => expect(router.state.location.search).toContain('state=ended'))
      await act(async () => { await vi.advanceTimersByTimeAsync(400) })
      expect(router.state.location.search).toContain('q=maotai')
      expect(router.state.location.search).toContain('state=ended')
    } finally {
      vi.useRealTimers()
    }
  })

  it('takes only digits in the report id filter, and never sends a non-numeric one', async () => {
    mount('/manage/shares?report_id=abc')
    await screen.findByText('Alpha')
    expect(lastList().has('report_id')).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: /audit\.filters/ }))
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'audit.f.field' }))
    fireEvent.click(await screen.findByText('share.f.report'))
    const input = await screen.findByRole('textbox', { name: 'share.f.report' }) as HTMLInputElement
    fireEvent.change(input, { target: { value: 'a1b2' } })
    expect(input.value).toBe('12')
  })
})

describe('review fixes: the drawer', () => {
  it('never shows one link\'s history under another\'s number', async () => {
    serveDrawer((url) => (url.startsWith('/api/admin/shares/2') ? new Promise(() => {}) : undefined))
    const router = mount('/manage/shares?share=1')
    await screen.findByText('audit.a.share.create')
    await act(async () => { await router.navigate('/manage/shares?share=2') })
    expect(screen.queryByText('audit.a.share.create')).toBeNull()
  })
})

describe('review fixes: Edit and Extend need the longest lifetime', () => {
  const menuItem = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'share.more' }))
    return (await screen.findByText('share.edit')).closest('li') as HTMLElement
  }
  it('keeps Edit disabled until the policy has answered', async () => {
    let answer: (v: unknown) => void = () => {}
    api.get.mockImplementation((url: string) => {
      if (url === '/api/shares/policy') return new Promise((r) => { answer = r })
      return Promise.resolve({ shares: [LIVE], total: 1, page: 1, page_size: 20 })
    })
    mount('/manage/shares')
    await screen.findByText('Alpha')
    const item = await menuItem()
    expect(item.getAttribute('aria-disabled')).toBe('true')
    await act(async () => { answer({ allowed: true, max_days: 30 }) })
    await waitFor(() => expect(item.getAttribute('aria-disabled')).not.toBe('true'))
  })

  it('says so, with a retry, when the policy cannot be read, instead of guessing a limit', async () => {
    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? Promise.reject(new Error('down'))
      : Promise.resolve({ shares: [LIVE], total: 1, page: 1, page_size: 20 }))
    mount('/manage/shares')
    await screen.findByText('Alpha')
    expect(await screen.findByText('share.limitUnknown')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'common.retry' })).toBeTruthy()
    expect((await menuItem()).getAttribute('aria-disabled')).toBe('true')
  })
})

describe('review fixes: columns and rows', () => {
  beforeEach(() => { Object.defineProperty(window, 'matchMedia', { configurable: true, value: desktop }) })

  it('offers Created and Passcode in the column menu, hidden until chosen', async () => {
    mount('/manage/shares')
    await screen.findByText('Alpha')
    expect(screen.queryByText('share.col.created')).toBeNull()
    expect(screen.queryByText('share.col.passcode')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'table.columnMenu' }))
    const created = await screen.findByRole('checkbox', { name: 'share.col.created' }) as HTMLInputElement
    expect(created.checked).toBe(false)
    expect((screen.getByRole('checkbox', { name: 'share.col.passcode' }) as HTMLInputElement).checked).toBe(false)
    fireEvent.click(created)
    await waitFor(() => expect(screen.getAllByText('share.col.created').length).toBeGreaterThan(1))
  })

  it('opens the drawer when a row is clicked, but not when its checkbox or a button is', async () => {
    const router = mount('/manage/shares')
    await screen.findByText('Alpha')
    fireEvent.click(rowBoxes()[0])
    fireEvent.click(screen.getAllByRole('button', { name: 'share.revoke' })[0])
    expect(router.state.location.search).not.toContain('share=')
    fireEvent.click(screen.getAllByText('Li Wei')[0])
    await waitFor(() => expect(router.state.location.search).toContain('share=1'))
  })
})
