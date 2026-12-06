import { describe, it, expect, vi, beforeEach } from 'vitest'
import { MemoryRouter, useLocation } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, Grid } from 'antd'
import AuditPage, { readablePayload } from './AuditPage'
import { decodeFilter } from '../../lib/exportFilter'

const navigateSpy = vi.hoisted(() => vi.fn())
vi.mock('react-router', async (orig) => ({ ...(await orig<typeof import('react-router')>()), useNavigate: () => navigateSpy }))

// The log is only useful if a row can be read without cross-referencing anything: who, what, which
// object, when. Two of those need help — a machine caller has no username, and an OU id means
// nothing on screen.

const apiMock = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', () => ({
  api: apiMock,
  ApiError: class extends Error {},
  errText: (e: unknown) => String(e),
}))
// The values this fake bundle has been taught. Everything else falls back — which is the behaviour
// the enum rendering turns on, and which a stub that answered every lookup could not exercise.
const vocab = vi.hoisted(
  () => new Set(['audit.v.reason.bad_password', 'audit.v.field.primary_group', 'audit.t.batch_job']),
)
vi.mock('react-i18next', () => {
  // One `t`, handed back from one object, because that is what the real hook does.
  //
  // A fresh `t` per call made every render produce a new `load` callback on the page, so its effect
  // re-ran and re-fetched on EVERY render: the table never stopped spinning (antd sets
  // pointer-events: none on a spinning table), and clicking a row became a race. A laptop won it and
  // CI lost it, which is how this shipped red.
  //
  // A STRING second argument is i18next's default-value form, not interpolation: it is what comes
  // back when the bundle has no such key. Honouring the distinction is what makes the stub usable
  // for a renderer whose whole point is telling "known vocabulary" from "not taught yet".
  const t = (k: string, fb?: unknown) => (typeof fb === 'string' ? (vocab.has(k) ? k : fb) : k)
  const api = { t }
  return { useTranslation: () => api }
})

const RESP = {
  total: 2,
  actions: ['report.read', 'grant.change'],
  categories: [
    { key: 'auth', actions: ['auth.login', 'auth.login_failed'] },
    { key: 'accounts', actions: ['user.create', 'grant.change'] },
    { key: 'reports', actions: ['report.read', 'report.edit'] },
  ],
  ou_names: { '7': '客户A' },
  items: [
    { id: 2, at: '2026-08-01 09:00:00', actor: '', actor_ou: 0, action: 'report.read',
      target_type: 'report', target_id: '42', detail: '{"symbol":"600519"}' },
    { id: 1, at: '2026-08-01 08:00:00', actor: 'client@corp.example', actor_ou: 7,
      action: 'grant.change', target_type: 'version', target_id: '对外版',
      detail: '{"before":[],"after":["u:client@corp.example"]}' },
  ],
}

// Mirrors user-event's own precondition: an element is reachable only if neither it nor any
// ancestor switches pointer events off.
const reachable = (el: Element | null): boolean => {
  // A node that is no longer in the document is not reachable, and saying so is the whole point.
  // getComputedStyle on a detached node reports no pointer-events at all, so the loop below would
  // walk it and conclude "reachable" — which is exactly backwards, and exactly what happens to a
  // node captured before antd re-rendered the table.
  if (!el || !el.isConnected) return false
  for (let n: Element | null = el; n; n = n.parentElement) {
    if (getComputedStyle(n).pointerEvents === 'none') return false
  }
  return true
}

// The detail renders as parts, not as one string: an identifier and its value are separate elements
// so the value can carry the weight and the field name can be dimmed (see lib/auditDetail.ts). The
// reader sees one line, so the test reads the row back as one line.
const detailText = (container: HTMLElement) =>
  [...container.querySelectorAll('.rp-audit-detail')].map((d) => d.textContent).join('\n')

// Writes where the router is into a ref, so a test can read the address the page produced.
function LocationProbe({ out }: { out: { current: string } }) {
  const loc = useLocation()
  out.current = loc.pathname + loc.search
  return null
}
function Search() { return <span data-testid="search">{useLocation().search}</span> }

const mount = (initial = '/manage/audit') =>
  render(
    <MemoryRouter initialEntries={[initial]}>
      <Search />
      <App>
        <AuditPage />
      </App>
    </MemoryRouter>,
  )

// The record a row expands into, below it (Cloudflare's logs): a region named after the details.
const record = async (n = 0) => (await screen.findAllByRole('region', { name: 'audit.recordLabel' }))[n]

// Opens the Filters panel. With nothing applied it starts on one empty action row.
const openFilters = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(screen.getByRole('button', { name: /audit\.filters/ }))
  await screen.findByRole('button', { name: 'audit.apply' })
}
// The newest panel: a closed one can linger in jsdom, which never finishes the exit animation.
const panel = () => {
  const all = [...document.querySelectorAll('.rp-audit-filter-panel')]
  return all[all.length - 1] as HTMLElement
}
const applyButton = () => within(panel()).getByRole('button', { name: 'audit.apply' })
const outerClear = () => screen.getAllByRole('button', { name: 'audit.clearAll' }).find((b) => !b.closest('.ant-popover'))!
const lastUrl = () => {
  const calls = apiMock.get.mock.calls
  return String(calls[calls.length - 1]?.[0])
}

// jsdom's matchMedia never matches, so antd would report every breakpoint as absent and the page
// would render its phone layout under test. Say which one is being tested instead of inheriting it.
const screenWidth = (wide: boolean) =>
  vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: wide, lg: wide } as ReturnType<typeof Grid.useBreakpoint>)

describe('AuditPage', () => {
  beforeEach(() => {
    apiMock.get.mockReset()
    navigateSpy.mockReset()
    apiMock.get.mockResolvedValue(RESP)
    screenWidth(true)
  })

  it('seeds the action filter from the URL so incident links open filtered', async () => {
    mount('/manage/audit?action=predictions.store_failed')
    await waitFor(() =>
      expect(
        apiMock.get.mock.calls.some(([u]) => String(u).includes('action=predictions.store_failed')),
      ).toBe(true),
    )
  })

  it('seeds a target filter from the URL, so a share link\'s history opens filtered to it', async () => {
    mount('/manage/audit?target_type=share&target_id=42')
    await waitFor(() => {
      const url = apiMock.get.mock.calls.map(([u]) => String(u)).find((u) => u.includes('target_type=share'))
      expect(url).toBeTruthy()
      expect(url).toContain('target_id=42')
    })
  })

  it('scopes the log to one account from the URL, with a chip to widen it again', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?account=alice')
    await waitFor(() => expect(apiMock.get.mock.calls.some(([u]) => String(u).includes('account=alice'))).toBe(true))
    // The Export page's filters cannot carry the scope, so Export is off while it is on.
    expect((screen.getByRole('button', { name: /audit\.export/ }) as HTMLButtonElement).disabled).toBe(true)
    // The scope stays in the address, so a reload or a shared link keeps it, and widening it clears it.
    expect(screen.getByTestId('search').textContent).toBe('?account=alice')
    apiMock.get.mockClear()
    await user.click(await screen.findByLabelText('Close'))
    await waitFor(() => expect(apiMock.get).toHaveBeenCalled())
    expect(apiMock.get.mock.calls.every(([u]) => !String(u).includes('account='))).toBe(true)
    expect(screen.getByTestId('search').textContent).toBe('')
  })

  it('seeds every filter an account hand-over carries, and sends them with the account scope', async () => {
    const from = '2026-12-01T00:00:00.000Z'
    const to = '2026-12-02T00:00:00.000Z'
    mount(`/manage/audit?account=alice&q=x&actor=root&ip=9.9.9.9&not_ip=1.2.3.4&from=${from}&to=${to}&source=people`)
    await waitFor(() => expect(lastUrl()).toContain('account=alice'))
    const qs = new URLSearchParams(lastUrl().split('?')[1])
    expect([qs.get('account'), qs.get('q'), qs.get('actor'), qs.get('ip'), qs.get('not_ip'), qs.get('from'), qs.get('to'), qs.get('source')])
      .toEqual(['alice', 'x', 'root', '9.9.9.9', '1.2.3.4', from, to, 'people'])
  })

  it('reads a preset range from the address, and opens a link that names rows on all time otherwise', async () => {
    mount('/manage/audit?account=alice&range=7d')
    await waitFor(() => expect(lastUrl()).toContain('account=alice'))
    const week = new URLSearchParams(lastUrl().split('?')[1]).get('from')!
    expect(Date.now() - new Date(week).getTime()).toBeLessThan(8 * 86400_000)
    expect(Date.now() - new Date(week).getTime()).toBeGreaterThan(6 * 86400_000)
    apiMock.get.mockClear()
    mount('/manage/audit?actor=root')
    await waitFor(() => expect(lastUrl()).toContain('actor=root'))
    expect(new URLSearchParams(lastUrl().split('?')[1]).get('from')).toBeNull()
    expect(new URLSearchParams(lastUrl().split('?')[1]).get('source')).toBe('all')
  })

  it('says why Export is off while an account scope is on', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?account=alice')
    await user.hover(screen.getByRole('button', { name: /audit\.export/ }).parentElement as HTMLElement)
    expect(await screen.findByText('audit.exportAccountScope')).toBeTruthy()
  })

  it('links a share link\'s row to that link\'s drawer in the console', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [{ id: 9, at: '2026-08-01 09:00:00', actor: 'li', actor_ou: 0, action: 'share.revoke', target_type: 'share', target_id: '42', detail: '{}' }],
      total: 1,
    })
    mount()
    const link = await screen.findByRole('link', { name: /42/ })
    expect(link.getAttribute('href')).toBe('/manage/shares?share=42')
  })

  // Like the Workspace audit log: a category first, then an event within it. A category alone filters
  // to all of its events, and the event list narrows to the category picked.
  it('filters by category, and narrows the event list to it', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await user.click(screen.getByRole('combobox', { name: 'audit.category' }))
    await user.click(await screen.findByTitle('reports'))
    await waitFor(() =>
      expect(apiMock.get.mock.calls.some(([u]) => String(u).includes('category=reports'))).toBe(true),
    )
    await openFilters(user)
    await user.click(screen.getByRole('combobox', { name: 'audit.action' }))
    await screen.findByTitle('report.edit')
    const options = [...document.querySelectorAll('.rp-audit-action-popup .ant-select-item-option')].map((o) => o.getAttribute('title'))
    expect(options).toEqual(['report.read', 'report.edit'])
  })

  it('groups every event under its category while no category is picked', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(screen.getByRole('combobox', { name: 'audit.action' }))
    await screen.findByTitle('auth.login')
    const groups = [...document.querySelectorAll('.rp-audit-action-popup .ant-select-item-group')].map((g) => g.textContent)
    expect(groups).toEqual(['auth', 'accounts', 'reports'])
  })

  it('picks the category of an event chosen without one', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(screen.getByRole('combobox', { name: 'audit.action' }))
    await user.click(await screen.findByTitle('auth.login_failed'))
    await user.click(applyButton())
    await waitFor(() =>
      expect(
        apiMock.get.mock.calls.some(([u]) => String(u).includes('category=auth') && String(u).includes('action=auth.login_failed')),
      ).toBe(true),
    )
  })

  it('seeds the category from the URL', async () => {
    mount('/manage/audit?category=auth')
    await waitFor(() =>
      expect(apiMock.get.mock.calls.some(([u]) => String(u).includes('category=auth'))).toBe(true),
    )
  })

  it('hands a category without an event to Export as all of its events', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?category=auth')
    await screen.findByText('客户A')
    await user.click(screen.getByRole('button', { name: /audit\.export/ }))
    const to = new URL(navigateSpy.mock.calls[0][0] as string, 'http://x')
    expect(decodeFilter(to.searchParams.get('f') ?? '')).toEqual({
      op: 'and',
      items: [{ field: 'action', operator: 'in', values: ['auth.login', 'auth.login_failed'] }],
    })
  })

  it('drops a category the server does not offer instead of showing an empty log', async () => {
    mount('/manage/audit?category=retired')
    await screen.findByText('客户A')
    await waitFor(() => {
      const calls = apiMock.get.mock.calls
      const last = String(calls[calls.length - 1]?.[0])
      expect(last).not.toContain('category=')
    })
  })

  it('does not hand Export a filter wider than the page while the category is unresolved', async () => {
    let answer: (v: unknown) => void = () => {}
    apiMock.get.mockReturnValueOnce(new Promise((r) => (answer = r)))
    mount('/manage/audit?category=auth')
    const button = await screen.findByRole('button', { name: /audit\.export/ })
    expect(button.hasAttribute('disabled')).toBe(true)
    answer(RESP)
    await screen.findByText('客户A')
    expect(screen.getByRole('button', { name: /audit\.export/ }).hasAttribute('disabled')).toBe(false)
  })

  it('labels a category this build has no word for by its key', async () => {
    apiMock.get.mockResolvedValue({ ...RESP, categories: [...RESP.categories, { key: 'billing', actions: ['bill.pay'] }] })
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await user.click(screen.getByRole('combobox', { name: 'audit.category' }))
    expect(await screen.findByTitle('billing')).toBeTruthy()
  })

  // The source switch: what people did, what the system wrote itself, or both. It lives in the
  // address (?source=) and is sent as its own parameter, so it composes with an actor filter the
  // admin types instead of fighting over actor / not_actor.
  describe('source switch', () => {
    const sourceOf = (u: string) => new URL(u, 'http://x').searchParams.get('source')
    const checked = (name: string) => (screen.getByRole('radio', { name }) as HTMLInputElement).checked
    const choose = async (user: ReturnType<typeof userEvent.setup>, name: string) =>
      user.click((await screen.findByRole('radio', { name })).closest('label')!)

    it('opens on people, with no source in the address', async () => {
      mount()
      await screen.findByText('客户A')
      expect(sourceOf(lastUrl())).toBe('people')
      expect(checked('audit.source.people')).toBe(true)
    })

    it('shows no counts: the list answers one total, and a count per source would be a query per load', async () => {
      mount()
      await screen.findByText('客户A')
      const strip = screen.getByRole('radio', { name: 'audit.source.system' }).closest('.ant-segmented')!
      expect(strip.textContent).not.toMatch(/\d/)
    })

    it('reads ?source=system from the address', async () => {
      mount('/manage/audit?source=system')
      await waitFor(() => expect(apiMock.get).toHaveBeenCalled())
      expect(sourceOf(lastUrl())).toBe('system')
      expect(checked('audit.source.system')).toBe(true)
    })

    it('switches the list and writes the choice to the address', async () => {
      const user = userEvent.setup()
      const at = { current: '' }
      render(
        <MemoryRouter initialEntries={['/manage/audit']}>
          <App>
            <AuditPage />
            <LocationProbe out={at} />
          </App>
        </MemoryRouter>,
      )
      await screen.findByText('客户A')
      await choose(user, 'audit.source.system')
      await waitFor(() => expect(sourceOf(lastUrl())).toBe('system'))
      expect(at.current).toContain('source=system')
      await choose(user, 'audit.source.all')
      await waitFor(() => expect(sourceOf(lastUrl())).toBe('all'))
      expect(at.current).toContain('source=all')
      // The default leaves the address clean.
      await choose(user, 'audit.source.people')
      await waitFor(() => expect(sourceOf(lastUrl())).toBe('people'))
      expect(at.current).not.toContain('source')
    })

    it('goes back to page one when the source changes', async () => {
      const user = userEvent.setup()
      apiMock.get.mockResolvedValue({ ...RESP, total: 120 })
      mount()
      await screen.findByText('客户A')
      await user.click(screen.getByRole('button', { name: 'Next Page' }))
      await waitFor(() => expect(lastUrl()).toContain('offset=50'))
      await choose(user, 'audit.source.all')
      await waitFor(() => expect(lastUrl()).toContain('offset=0'))
    })

    // Deep links elsewhere in the app (a share link's history, an incident's event) must show the
    // rows they point at, and those may be rows the system wrote.
    it('opens a deep link on all sources', async () => {
      mount('/manage/audit?target_type=share&target_id=42')
      await waitFor(() => expect(apiMock.get).toHaveBeenCalled())
      expect(sourceOf(lastUrl())).toBe('all')
      expect(checked('audit.source.all')).toBe(true)
    })

    it('lets a deep link be narrowed to people, and keeps that choice in the address', async () => {
      const user = userEvent.setup()
      const at = { current: '' }
      render(
        <MemoryRouter initialEntries={['/manage/audit?action=auth.login']}>
          <App>
            <AuditPage />
            <LocationProbe out={at} />
          </App>
        </MemoryRouter>,
      )
      await screen.findByText('客户A')
      await choose(user, 'audit.source.people')
      await waitFor(() => expect(sourceOf(lastUrl())).toBe('people'))
      expect(at.current).toContain('source=people')
      expect(at.current).toContain('action=auth.login')
    })

    it('hands Export the active switch', async () => {
      const user = userEvent.setup()
      mount()
      await screen.findByText('客户A')
      await user.click(screen.getByRole('button', { name: /audit\.export/ }))
      let to = new URL(navigateSpy.mock.calls[0][0] as string, 'http://x')
      expect(decodeFilter(to.searchParams.get('f') ?? '')?.items).toContainEqual({ field: 'actor', operator: 'is_not', values: ['system'] })
      navigateSpy.mockReset()
      await choose(user, 'audit.source.system')
      await user.click(screen.getByRole('button', { name: /audit\.export/ }))
      to = new URL(navigateSpy.mock.calls[0][0] as string, 'http://x')
      expect(decodeFilter(to.searchParams.get('f') ?? '')?.items).toContainEqual({ field: 'actor', operator: 'is', values: ['system'] })
    })

    // An empty People view may be empty only because the matching rows are the system's.
    describe('empty state', () => {
      const EMPTY = { ...RESP, total: 0, items: [] }

      it('on People, hints at the system rows and offers All', async () => {
        const user = userEvent.setup()
        const at = { current: '' }
        apiMock.get.mockResolvedValue(EMPTY)
        render(
          <MemoryRouter initialEntries={['/manage/audit']}>
            <App>
              <AuditPage />
              <LocationProbe out={at} />
            </App>
          </MemoryRouter>,
        )
        expect(await screen.findByText('audit.source.emptyHint')).toBeTruthy()
        await user.click(screen.getByRole('button', { name: 'audit.source.showAll' }))
        await waitFor(() => expect(sourceOf(lastUrl())).toBe('all'))
        expect(at.current).toContain('source=all')
        expect(screen.queryByText('audit.source.emptyHint')).toBeNull()
      })

      it.each(['all', 'system'])('stays quiet on %s', async (source) => {
        apiMock.get.mockResolvedValue(EMPTY)
        mount(`/manage/audit?source=${source}`)
        // The answer has landed once the total line shows.
        await screen.findByText('audit.total')
        expect(screen.queryByText('audit.source.emptyHint')).toBeNull()
      })

      it('stays quiet while rows are shown', async () => {
        mount()
        await screen.findByText('客户A')
        expect(screen.queryByText('audit.source.emptyHint')).toBeNull()
      })

      it('shows on the phone layout too', async () => {
        const real = window.matchMedia
        screenWidth(false)
        apiMock.get.mockResolvedValue(EMPTY)
        try {
          mount()
          expect(await screen.findByText('audit.source.emptyHint')).toBeTruthy()
        } finally {
          Object.defineProperty(window, 'matchMedia', { configurable: true, value: real })
        }
      })
    })

    it('folds to a select on a phone', async () => {
      const real = window.matchMedia
      Object.defineProperty(window, 'matchMedia', {
        configurable: true,
        value: (query: string) => ({
          matches: query.includes('max-width: 767px'),
          media: query,
          addEventListener: () => {},
          removeEventListener: () => {},
          addListener: () => {},
          removeListener: () => {},
        }),
      })
      try {
        mount()
        await screen.findByText('客户A')
        expect(screen.queryByRole('radio', { name: 'audit.source.system' })).toBeNull()
        expect(screen.getByRole('combobox', { name: 'audit.source.label' })).toBeTruthy()
      } finally {
        Object.defineProperty(window, 'matchMedia', { configurable: true, value: real })
      }
    })
  })

  // Like Workspace, the log opens on the last seven days; the range is sent as an instant, read
  // back from now, so the window does not depend on the reader's or the server's zone.
  it('opens on the last seven days, sent as an instant', async () => {
    mount()
    await screen.findByText('客户A')
    const from = new URL(String(apiMock.get.mock.calls[0][0]), 'http://x').searchParams.get('from')
    const expected = new Date()
    expected.setDate(expected.getDate() - 7)
    expect(Math.abs(expected.getTime() - Date.parse(from ?? ''))).toBeLessThan(60_000)
    expect(screen.getByRole('button', { name: 'audit.range.aria' }).textContent).toContain('audit.range.7d')
  })

  // A link from an incident points at specific events, which may be older than a week.
  it('opens a link that arrives with filters on all time', async () => {
    mount('/manage/audit?category=auth')
    await waitFor(() => expect(apiMock.get).toHaveBeenCalled())
    expect(String(apiMock.get.mock.calls[0][0])).not.toContain('from=')
  })

  it('switches the range to a preset, or to all time', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await user.click(screen.getByRole('button', { name: 'audit.range.aria' }))
    await user.click(await screen.findByRole('button', { name: 'audit.range.24h' }))
    await waitFor(() => {
      const from = new URL(lastUrl(), 'http://x').searchParams.get('from')
      expect(Math.abs(Date.now() - 86_400_000 - Date.parse(from ?? ''))).toBeLessThan(60_000)
    })
    await user.click(screen.getByRole('button', { name: 'audit.range.aria' }))
    const all = await screen.findAllByRole('button', { name: 'audit.range.all' })
    await user.click(all[all.length - 1])
    await waitFor(() => expect(lastUrl()).not.toContain('from='))
  })

  it('adds a condition in the panel, and sends nothing until it is applied', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(within(panel()).getByRole('combobox', { name: 'audit.f.field' }))
    await user.click(await screen.findByTitle('audit.actor'))
    const calls = apiMock.get.mock.calls.length
    await user.type(within(panel()).getByPlaceholderText('audit.actor'), 'admin')
    expect(apiMock.get.mock.calls.length).toBe(calls)
    await user.click(applyButton())
    await waitFor(() => expect(lastUrl()).toContain('actor=admin'))
    expect(screen.getByRole('button', { name: /audit\.filters/ }).textContent).toContain('1')
  })

  it('sends is not as a negated condition', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(within(panel()).getByRole('button', { name: /audit\.addFilter/ }))
    const rows = within(panel()).getAllByRole('group')
    await user.click(within(rows[1]).getByRole('combobox', { name: 'audit.f.op' }))
    await user.click(await screen.findByTitle('audit.op.isNot'))
    await user.type(within(rows[1]).getByPlaceholderText('audit.actor'), 'admin{Enter}')
    await waitFor(() => expect(lastUrl()).toContain('not_actor=admin'))
    // The empty action row is dropped rather than sent.
    expect(lastUrl()).not.toMatch(/[?&]action=/)
  })

  it('throws away an edit that was not applied', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?action=grant.change')
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(within(panel()).getByRole('button', { name: 'audit.removeFilter' }))
    await user.keyboard('{Escape}')
    await openFilters(user)
    expect(within(panel()).getAllByRole('group')).toHaveLength(1)
  })

  it('does not ask again when nothing changed', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?action=grant.change')
    await screen.findByText('客户A')
    const calls = apiMock.get.mock.calls.length
    await openFilters(user)
    await user.click(applyButton())
    await new Promise((r) => setTimeout(r, 50))
    expect(apiMock.get.mock.calls.length).toBe(calls)
  })

  it('removes a condition from the panel', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?action=grant.change')
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(within(panel()).getByRole('button', { name: 'audit.removeFilter' }))
    await user.click(applyButton())
    await waitFor(() => expect(lastUrl()).not.toContain('action='))
  })

  it('clears every condition but keeps the category', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?category=auth&action=auth.login')
    await screen.findByText('客户A')
    await user.click(outerClear())
    await waitFor(() => {
      expect(lastUrl()).toContain('category=auth')
      expect(lastUrl()).not.toContain('action=')
    })
  })

  it('turns an address clicked in a row into an IP condition', async () => {
    const user = userEvent.setup()
    apiMock.get.mockResolvedValue({ ...RESP, items: [{ ...RESP.items[1], ip: '10.1.2.3' }] })
    mount()
    await user.click(await screen.findByText('10.1.2.3'))
    await waitFor(() => expect(lastUrl()).toContain('ip=10.1.2.3'))
    expect(screen.getByRole('button', { name: /audit\.filters/ }).textContent).toContain('1')
  })

  it('hands Export the negated conditions and the range', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByText('客户A')
    await openFilters(user)
    await user.click(within(panel()).getByRole('combobox', { name: 'audit.f.field' }))
    await user.click(await screen.findByTitle('audit.actor'))
    await user.click(within(panel()).getByRole('combobox', { name: 'audit.f.op' }))
    await user.click(await screen.findByTitle('audit.op.isNot'))
    await user.type(within(panel()).getByPlaceholderText('audit.actor'), 'admin{Enter}')
    await waitFor(() => expect(lastUrl()).toContain('not_actor=admin'))
    await user.click(screen.getByRole('button', { name: /audit\.export/ }))
    const to = new URL(navigateSpy.mock.calls[0][0] as string, 'http://x')
    const items = decodeFilter(to.searchParams.get('f') ?? '')?.items ?? []
    expect(items).toContainEqual({ field: 'actor', operator: 'is_not', values: ['admin'] })
    // A preset is handed over closed, as between, so Export keeps exactly the rows on the page.
    expect(items.some((i) => 'field' in i && i.field === 'at' && i.operator === 'between')).toBe(true)
  })

  // Export is where an investigation ends: the page hands over what it is filtered to, so the admin
  // does not rebuild it. The URL carries the tree, which is what the Export page restores.
  it('links to Export with the current filters as a filter tree', async () => {
    const user = userEvent.setup()
    mount('/manage/audit?action=grant.change')
    await screen.findByText('客户A')
    await user.click(screen.getByRole('button', { name: /audit\.export/ }))
    expect(navigateSpy).toHaveBeenCalledTimes(1)
    const to = new URL(navigateSpy.mock.calls[0][0] as string, 'http://x')
    expect(to.pathname).toBe('/manage/exports')
    expect(to.searchParams.get('source')).toBe('audit')
    expect(decodeFilter(to.searchParams.get('f') ?? '')).toEqual({
      op: 'and',
      items: [{ field: 'action', operator: 'in', values: ['grant.change'] }],
    })
  })

  it('names the OU the actor was in, rather than showing a bare id', async () => {
    mount()
    expect(await screen.findByText('客户A')).toBeTruthy()
  })

  // An empty actor means two different things and the column used to say "API token" for both. A
  // refused sign-in has no actor AT ALL: nobody authenticated, and the attempted account — the name
  // somebody scanning for attacks is looking for — is in the target column.
  it('names the attempted account on a refused sign-in, rather than claiming a token', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: '', actor_ou: 0, action: 'auth.login_failed',
          target_type: 'user', target_id: 'attacker', detail: '{"reason":"bad_password"}' },
        { id: 2, at: '2026-08-01 07:00:00', actor: '', actor_ou: 0, action: 'auth.lockout',
          target_type: 'user', target_id: 'victim', detail: '{"scope":"login"}' },
      ],
    })
    const { container } = mount()
    await screen.findAllByText(/attacker/) // once as the object, once as the actor
    // Counted rather than located: the account appears once as the OBJECT and once as the ACTOR,
    // and the machine label appears nowhere. Before this the account appeared once and every refused
    // row claimed a token.
    const table = container.querySelector('table')!
    const text = table.textContent ?? ''
    expect(text.match(/attacker/g)).toHaveLength(2)
    expect(text.match(/victim/g)).toHaveLength(2)
    expect(text).not.toContain('audit.machine')
  })

  it('says a machine acted instead of leaving the actor blank', async () => {
    mount()
    // An empty cell reads as a bug; "(API token)" reads as a fact.
    expect(await screen.findByText('audit.machine')).toBeTruthy()
  })

  it('shows the object and the detail, so a line is readable on its own', async () => {
    const { container } = mount()
    expect(await screen.findByText(/对外版/)).toBeTruthy()
    expect(screen.getByText('600519')).toBeTruthy()
    // A grant change carries both sides — the current state cannot answer "when did they gain it".
    // Rendered as a change rather than as two fields, so the empty side is what a "+" means.
    expect(detailText(container)).toContain('audit.diff.added audit.t.user client@corp.example')
  })

  it('summarizes the client in the log and keeps raw evidence in the admin detail', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [{
        id: 3, at: '2026-08-01 10:00:00', actor: 'alice', actor_ou: 0, action: 'auth.login',
        target_type: 'user', target_id: 'alice', ip: '198.51.100.7',
        detail: '{"method":"password","client":{"browser":"Chrome","browser_version":"128","os":"macOS","device":"Mac","device_type":"desktop","user_agent":"raw browser evidence","client_hints":{"Sec-CH-UA-Mobile":"?0"}}}',
      }],
    })
    mount()
    expect(await screen.findByText('Chrome 128 · macOS · Mac')).toBeTruthy()
    expect(screen.queryByText(/raw browser evidence/)).toBeNull()

    await waitFor(() => expect(reachable(screen.getAllByTitle('audit.details')[0])).toBe(true))
    await userEvent.click(screen.getAllByTitle('audit.details')[0])
    const open = await record()
    expect(within(open).getByText(/audit\.userAgent: raw browser evidence/)).toBeTruthy()
    expect(within(open).getByText(/audit\.clientHints:/)).toBeTruthy()
  })

  // The pair arrives alphabetically ("after" first) because the server stores it in a map. Rendered
  // as a change, the order it was written in stops mattering and the membership is explicit.
  it('marks what a change added and what it removed', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: 'admin', actor_ou: 0, action: 'grant.change',
          target_type: 'group', target_id: '12',
          detail: '{"after":["u:b@corp.example","u:c@corp.example"],"before":["u:a@corp.example"]}' },
      ],
    })
    const { container } = mount()
    await screen.findByText('group 12')
    // One line: every member named with its kind, under a word that says which way it moved. The
    // t() stub returns the key, so what shows is the wording the renderer chose.
    const text = detailText(container)
    expect(text).toBe(
      'audit.diff.added audit.t.user b@corp.example、audit.t.user c@corp.example' +
        ' · audit.diff.removed audit.t.user a@corp.example',
    )
    // The fields the pair replaced must not also print.
    expect(text).not.toContain('before')
    expect(text).not.toContain('after')
  })

  // A value from a closed vocabulary the server defines is a word, not a field: it is worth
  // translating, and it is part of the sentence rather than a parameter hanging off it.
  it('renders a value from a closed vocabulary as a word, not as a field', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: '', actor_ou: 0, action: 'auth.login_failed',
          target_type: 'user', target_id: 'alice', detail: '{"reason":"bad_password"}' },
      ],
    })
    const { container } = mount()
    // Twice, since the attempted account is now both the object and the actor.
    await screen.findAllByText(/alice/)
    // The t() stub returns the key, so what shows is the vocabulary key the renderer chose — which
    // is the part under test. The field it replaced is gone.
    const column = detailText(container)
    expect(column).toContain('audit.v.reason.bad_password')
    expect(column).not.toContain('reason=')
  })

  // A change whose sides are not lists has no membership to report, so it is the two values under
  // the field that named them. The label is part of the same line — which is why testing the group
  // list for emptiness swallowed both values and left a bare field label.
  it('shows both values of a change that is not a list', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      ou_names: { '2': 'Default', '9': 'ext-demo' },
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: 'admin', actor_ou: 0, action: 'user.change',
          target_type: 'user', target_id: 'extuser',
          detail: '{"field":"primary_group","from":2,"to":9}' },
      ],
    })
    const { container } = mount()
    await screen.findByText('user extuser') // the object column; its kind word is not in the fake bundle
    // The ids are OU ids, so they are resolved the same way the actor column resolves one.
    expect(detailText(container)).toBe('audit.v.field.primary_group Default → ext-demo')
  })

  // A row that says what happened shows just that. Everything the submission carried — its inputs,
  // its priority, whether it asked for urgent — is behind the full-record button, because a page of
  // rows holding every parameter of every run reads as one wall of key=value.
  it('keeps a run’s parameters out of the column and in the record', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: 'admin', actor_ou: 0, action: 'run.submit',
          target_type: 'batch_job', target_id: '782',
          detail: '{"target":"Deep Research","priority":"30","retries":2,"inputs":"query=x"}' },
      ],
    })
    const { container } = mount()
    await screen.findByText('audit.t.batch_job 782')
    expect(detailText(container)).toContain('audit.d.run')
    expect(detailText(container)).not.toContain('priority')
    expect(detailText(container)).not.toContain('query=x')

    // Same reachability wait as the row below, for the same reason: the table is blurred until it
    // stops loading, and holding the node from before the wait is the other half of the race.
    await waitFor(() => expect(reachable(screen.getAllByTitle('audit.details')[0])).toBe(true))
    await userEvent.click(screen.getAllByTitle('audit.details')[0])
    const full = detailText(await record())
    expect(full).toContain('priority 30')
    expect(full).toContain('retries 2')
    expect(full).toContain('inputs query=x')
  })

  // The target column used to read "version <name>" only because target_type happened to be spelled
  // the same in English. It is our own closed vocabulary, so it gets a name.
  it('names the kind of object a row acted on rather than printing its raw type', async () => {
    apiMock.get.mockResolvedValue({
      ...RESP,
      items: [
        { id: 1, at: '2026-08-01 08:00:00', actor: 'admin', actor_ou: 0, action: 'run.submit',
          target_type: 'batch_job', target_id: '782', detail: '{}' },
      ],
    })
    mount()
    expect(await screen.findByText('audit.t.batch_job 782')).toBeTruthy()
  })

  // The detail column is a sentence now, which is what somebody scanning the log wants. Somebody
  // investigating wants the opposite: every field exactly as stored, including the ones the
  // sentence leaves out for being uninformative. One click, not a second page.
  // Expanded in place rather than in a dialog, so two records can be read side by side and the list
  // stays where it was.
  it('expands rows in place, several at once, and folds them again', async () => {
    mount()
    await waitFor(() => expect(reachable(screen.getAllByTitle('audit.details')[1])).toBe(true))
    await userEvent.click(screen.getAllByTitle('audit.details')[0])
    await userEvent.click(screen.getAllByTitle('audit.details')[1])
    expect(await screen.findAllByRole('region', { name: 'audit.recordLabel' })).toHaveLength(2)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getAllByTitle('audit.details')[0].getAttribute('aria-expanded')).toBe('true')
    await userEvent.click(screen.getAllByTitle('audit.details')[0])
    await waitFor(() => expect(screen.getAllByRole('region', { name: 'audit.recordLabel' })).toHaveLength(1))
  })

  // The expand control leads the row, as in Cloudflare's and Workspace's logs, rather than trailing
  // after the last column where it read as a stray glyph.
  it('puts the expand control at the start of the row', async () => {
    const { container } = mount()
    await screen.findByText('客户A')
    const first = container.querySelector('.ant-table-tbody tr.ant-table-row td')
    expect(first?.querySelector('[title="audit.details"]')).not.toBeNull()
  })

  it('filters by an address clicked in a row without expanding it', async () => {
    apiMock.get.mockResolvedValue({ ...RESP, items: [{ ...RESP.items[1], ip: '10.1.2.3' }] })
    mount()
    await waitFor(() => expect(reachable(screen.getByText('10.1.2.3'))).toBe(true))
    await userEvent.click(screen.getByText('10.1.2.3'))
    await waitFor(() => expect(lastUrl()).toContain('ip=10.1.2.3'))
    expect(screen.queryByRole('region', { name: 'audit.recordLabel' })).toBeNull()
  })

  it('expands from a click anywhere on the row, and stays open while its record is used', async () => {
    const { container } = mount()
    await waitFor(() => expect(reachable(container.querySelectorAll('.ant-table-tbody tr.ant-table-row td')[2])).toBe(true))
    await userEvent.click(container.querySelectorAll('.ant-table-tbody tr.ant-table-row td')[2])
    const open = await record()
    await userEvent.click(within(open).getByRole('button', { name: /audit\.raw/ }))
    expect(screen.getAllByRole('region', { name: 'audit.recordLabel' })).toHaveLength(1)
  })

  it('opens a row in full, with the stored payload', async () => {
    mount()
    await screen.findAllByTitle('audit.details')
    // A row appearing is not the same as a row being clickable: while the table is loading antd
    // blurs it with pointer-events: none, and user-event refuses to click through that. Waiting
    // for the button to be genuinely reachable is what a person does, and it is what this test
    // failed to do on a loaded CI runner while passing on an idle laptop.
    //
    // Re-queried inside the wait, and again for the click, rather than held from before it. Holding
    // one was the remaining half of the same flake: the wait is satisfied the moment the table
    // re-renders and replaces the node, because a DETACHED node reports no pointer-events and so
    // looks reachable — and the click then lands on a node that is no longer in the page. Under load
    // the re-render is likelier, which is why this failed where it did.
    await waitFor(() => expect(reachable(screen.getAllByTitle('audit.details')[1])).toBe(true))
    await userEvent.click(screen.getAllByTitle('audit.details')[1]) // the grant change: a payload worth reading

    const dialog = await record()
    // The stored payload is folded until asked for, then shown as written, indented for reading.
    expect(within(dialog).queryByText(/u:client@corp\.example"\]/)).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: /audit\.raw/ }))
    expect(within(dialog).getByText((_, el) => el?.tagName === 'PRE' && el.textContent === JSON.stringify({ before: [], after: ['u:client@corp.example'] }, null, 2))).toBeTruthy()
    // Everything the row carries, not just its detail — an investigation needs the actor, the
    // address and the object together, in one place.
    // Exact, because the payload below also mentions the account: this asserts the actor FIELD,
    // resolved OU and all, not merely that the name appears somewhere in the dialog.
    expect(within(dialog).getByText('client@corp.example · 客户A')).toBeTruthy()
    expect(within(dialog).getByText('version 对外版')).toBeTruthy()
  })

  // A phone cannot hold the six columns, and antd's answer is to squeeze them until a Chinese
  // sentence wraps one character per line. Below md the rows are cards instead: no table at all,
  // and the card itself is what opens the full record — there is no room for a button column.
  describe('on a phone', () => {
    beforeEach(() => screenWidth(false))

    it('renders rows as cards rather than as a squeezed table', async () => {
      const { container } = mount()
      await screen.findByText(/对外版/)
      expect(container.querySelector('table')).toBeNull()
      expect(container.querySelectorAll('.rp-audit-row').length).toBe(2)
      // Same facts as the table row, so nothing is lost by dropping the columns.
      expect(screen.getByText('客户A')).toBeTruthy()
      expect(detailText(container)).toContain('audit.diff.added audit.t.user client@corp.example')
    })

    it('opens the full record when a card is tapped', async () => {
      const { container } = mount()
      await screen.findByText(/对外版/)
      // The same race the wide layout documents above, which this test was left out of: the rows sit
      // inside antd's Spin, a card appearing is not a card being tappable, and the node has to be
      // re-queried inside the wait AND for the click — a detached node reports no pointer-events and
      // so looks reachable. This is the one that failed on a loaded runner.
      await waitFor(() => expect(reachable(container.querySelectorAll('.rp-audit-row')[1])).toBe(true))
      await userEvent.click(container.querySelectorAll('.rp-audit-row')[1] as Element)
      const open = await record()
      expect(open.closest('.rp-audit-row')).toBe(container.querySelectorAll('.rp-audit-row')[1])
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    it('opens from the keyboard on the card', async () => {
      const { container } = mount()
      await screen.findByText(/对外版/)
      const head = container.querySelectorAll('.rp-audit-row')[1] as HTMLElement
      head.focus()
      await userEvent.keyboard('{Enter}')
      expect(head.getAttribute('aria-expanded')).toBe('true')
      expect(await record()).toBeTruthy()
    })

    // The card already shows the time, the actor, the address, the action, the object and the
    // sentence; its record adds only what the card does not, so one open card is not a screenful.
    it('adds only what the card does not already show', async () => {
      const { container } = mount()
      await screen.findByText(/对外版/)
      await waitFor(() => expect(reachable(container.querySelectorAll('.rp-audit-row')[1])).toBe(true))
      await userEvent.click(container.querySelectorAll('.rp-audit-row')[1] as Element)
      const open = await record()
      const labels = [...open.querySelectorAll('dt')].map((d) => d.textContent)
      expect(labels).not.toContain('audit.at')
      expect(labels).not.toContain('audit.target')
      expect(labels).not.toContain('audit.ipFilter')
      // The OU and the action's code are not on the card.
      expect(labels).toContain('audit.f.ou')
      expect(within(open).getByText('grant.change')).toBeTruthy()
    })

    // Beside its button a panel wider than the window is cut off at one edge, so a narrow screen
    // opens it as a sheet across the whole width instead.
    it('opens the filter panel and the range as sheets', async () => {
      const user = userEvent.setup()
      mount()
      await screen.findByText(/对外版/)
      await user.click(screen.getByRole('button', { name: /audit\.filters/ }))
      const sheet = await screen.findByRole('dialog')
      expect(sheet.closest('.ant-drawer')).not.toBeNull()
      expect(within(sheet).getByRole('button', { name: 'audit.apply' })).toBeTruthy()
      await user.click(within(sheet).getByRole('button', { name: /close/i }))
      await user.click(screen.getByRole('button', { name: 'audit.range.aria' }))
      const sheets = await screen.findAllByRole('dialog')
      const range = sheets[sheets.length - 1]
      expect(range.closest('.ant-drawer')).not.toBeNull()
      expect(within(range).getByRole('button', { name: 'audit.range.30d' })).toBeTruthy()
    })

    // The toolbar wraps rather than folding away, so nothing that narrows the list is hidden.
    it('keeps the category, filters and range in reach', async () => {
      mount()
      await screen.findByText(/对外版/)
      expect(screen.getByRole('combobox', { name: 'audit.category' })).toBeTruthy()
      expect(screen.getByRole('button', { name: /audit\.filters/ })).toBeTruthy()
      expect(screen.getByRole('button', { name: 'audit.range.aria' })).toBeTruthy()
    })
  })

  // Export acts on the results, so it sits with them, not with the filters; the column menu lives in
  // the table's own header.
  it('puts the count and Export above the results, the column menu in the header', async () => {
    mount()
    await screen.findByText('客户A')
    const bar = document.querySelector('.rp-audit-results') as HTMLElement
    expect(within(bar).getByText('audit.total')).toBeTruthy()
    expect(within(bar).getByRole('button', { name: /audit\.export/ })).toBeTruthy()
    expect(within(bar).queryByRole('button', { name: /table\.columnMenu/ })).toBeNull()
    expect(within(document.querySelector('.ant-table-thead') as HTMLElement).getByRole('button', { name: /table\.columnMenu/ })).toBeTruthy()
    expect(document.querySelector('.ant-card-extra')).toBeNull()
  })

  it('asks the server for a page, not the whole table', async () => {
    mount()
    await waitFor(() => expect(apiMock.get).toHaveBeenCalled())
    expect(String(apiMock.get.mock.calls[0][0])).toContain('limit=50')
    // Exactly once, and this is load-bearing rather than tidiness. A mock that handed back a fresh
    // `t` on every call made the page's effect re-run and re-fetch on every render: ten calls in
    // 400ms and climbing, the table spinning the whole time (antd sets pointer-events: none on a
    // spinning table), and every click on a row a race. A laptop won that race; CI lost it.
    await new Promise((r) => setTimeout(r, 400))
    expect(apiMock.get.mock.calls.length).toBe(1)
  })
})

describe('token identity', () => {
  it.each([true, false])('shows the saved token note (desktop=%s)', async (wide) => {
    screenWidth(wide)
    apiMock.get.mockResolvedValue({ ...RESP, items: [{ ...RESP.items[0], detail: '{"token_name":"Dify production"}' }] })
    mount()
    expect(await screen.findByText('Dify production')).toBeTruthy()
    expect(screen.queryByText('audit.machine')).toBeNull()
  })
})

// The panel shows what was stored. Re-serialised JSON can reorder integer-like keys, round big numbers
// and rewrite escapes, so it is indented only when that would change nothing but whitespace.
describe('readablePayload', () => {
  it('indents JSON whose layout is the only thing that changes', () => {
    expect(readablePayload('{"a":1,"b":["x y"]}')).toBe('{\n  "a": 1,\n  "b": [\n    "x y"\n  ]\n}')
  })

  it('shows anything else exactly as stored', () => {
    for (const raw of ['{"10":1,"2":2}', '{"n":12345678901234567890}', '{"e":"\\u00e9"}', 'not json', '{"a":1,"a":2}']) {
      expect(readablePayload(raw)).toBe(raw)
    }
  })
})
