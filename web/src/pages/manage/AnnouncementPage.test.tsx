import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import AnnouncementPage from './AnnouncementPage'
import type { AdminAnnouncement } from '../../api/types'

const apiMock = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  patch: vi.fn(),
  del: vi.fn(),
}))

const forgetTagsMock = vi.hoisted(() => vi.fn())
const refreshFeedMock = vi.hoisted(() => vi.fn())

vi.mock('../../api/client', async (orig) => ({
  ...(await orig<typeof import('../../api/client')>()),
  api: apiMock,
  errText: (e: unknown) => String(e),
}))

vi.mock('../../lib/conditionalGet', () => ({
  forgetTags: forgetTagsMock,
  UNCHANGED: Symbol('unchanged'),
  getIfChanged: vi.fn(),
}))

// The shell's reader feed. The page has to make it reload after a change, not only drop its ETag:
// a dropped tag alone waits for the next 60-second poll.
vi.mock('../../announcements', async () => {
  const actual = await vi.importActual<typeof import('../../announcements')>('../../announcements')
  return {
    ...actual,
    useAnnouncements: () => ({ items: [], collapse: false, refresh: refreshFeedMock }),
  }
})

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o?.count ? `${k}:${o.count}` : k) }),
}))

function announcement(over: Partial<AdminAnnouncement> = {}): AdminAnnouncement {
  return {
    id: 1,
    level: 'warning',
    title: '维护窗口',
    content: '今晚 22:00 开始维护。',
    ord: 0,
    enabled: true,
    display: 'strip',
    stripDismissible: false,
    popupDismissible: true,
    scope: 'home',
    audience: 'all',
    grants: [],
    startsAt: '',
    endsAt: '',
    createdAt: '2026-08-01T00:00:00Z',
    createdBy: 'admin',
    updatedAt: '2026-08-01T00:00:00Z',
    ...over,
  }
}

// The recipient picker has its own tests; here it is a stub that shows what it was given and picks
// the OU named "East China" (test data below) when asked, so the page's wiring (value, mode, no Default OU) is what is tested.
vi.mock('../../components/RecipientPicker', () => ({
  default: ({ value = [], onChange, mode, allowDefaultOU }: { value?: string[]; onChange?: (v: string[]) => void; mode: string; allowDefaultOU?: boolean }) => (
    <div data-testid="recipient-picker" data-mode={mode} data-default={String(!!allowDefaultOU)}>
      <span data-testid="recipient-value">{value.join(',')}</span>
      <button type="button" onClick={() => onChange?.(['g:7'])}>pick-east</button>
    </div>
  ),
}))

const NAMES: Record<string, string> = { 'g:7': '华东', 'g:8': '外部客户 A' }
const route = (extra: Record<string, unknown> = {}) =>
  apiMock.get.mockImplementation(async (url: string) => {
    if (url.startsWith('/api/directory/search')) {
      return { ous: [{ id: 7, principal: 'g:7', name: '华东', isDefault: false, path: ['华东'] }], users: [], usersTruncated: false }
    }
    return { items: [announcement()], ...extra }
  })

function renderPage() {
  return render(
    <App>
      <AnnouncementPage />
    </App>,
  )
}

describe('AnnouncementPage', () => {
  beforeEach(() => {
    for (const fn of Object.values(apiMock)) fn.mockReset()
    forgetTagsMock.mockReset()
    refreshFeedMock.mockReset()
    refreshFeedMock.mockResolvedValue(undefined)
    route()
    apiMock.post.mockImplementation(async (url: string, body: { principals?: string[] }) =>
      url === '/api/directory/resolve'
        ? { items: (body.principals ?? []).map((p) => ({ principal: p, kind: 'group', name: NAMES[p] ?? p, display: NAMES[p] ?? p, path: [], restricted: false, missing: !NAMES[p] })) }
        : { ok: true, id: 9 },
    )
    apiMock.put.mockResolvedValue({ ok: true })
    apiMock.patch.mockResolvedValue({ ok: true })
    apiMock.del.mockResolvedValue({ ok: true })
  })

  it('lists the announcements from the new endpoint', async () => {
    renderPage()
    expect(apiMock.get).toHaveBeenCalledWith('/api/admin/announcements')
    expect(await screen.findByText('维护窗口')).toBeTruthy()
    expect(screen.getByText('announcementAdmin.status.live')).toBeTruthy()
  })

  it('shows an empty state rather than a settings form when there is nothing', async () => {
    route({ items: [] })
    renderPage()
    expect(await screen.findByText('announcementAdmin.empty')).toBeTruthy()
  })

  it('creates an announcement from the drawer, with a live preview', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    const title = await screen.findByPlaceholderText('settings.announcementTitlePlaceholder')
    await user.type(title, '节点已恢复')
    expect(document.querySelector('.rp-announce-item')).not.toBeNull() // preview follows the form

    await user.click(screen.getByRole('button', { name: /common\.save/ }))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
    expect(apiMock.post.mock.calls[0][0]).toBe('/api/admin/announcements')
    expect(apiMock.post.mock.calls[0][1]).toMatchObject({ title: '节点已恢复', enabled: true, display: 'strip' })
  })

  // Variables are rendered in the preview and the list exactly as a reader would see them, with
  // the full IANA zone; the stored text stays the template.
  it('renders variables in the live preview and saves the template verbatim', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    const body = await screen.findByPlaceholderText('settings.announcementContentPlaceholder')
    // user.type treats "{" as a key descriptor; paste puts the braces in literally.
    await user.click(body)
    await user.paste('Down at {{time:2026-11-20T14:00Z|Asia/Shanghai}}')
    await waitFor(() =>
      expect(document.querySelector('.rp-announce-item')?.textContent).toContain('2026-11-20 22:00 (Asia/Shanghai)'),
    )

    await user.click(screen.getByRole('button', { name: /common\.save/ }))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
    expect(apiMock.post.mock.calls[0][1]).toMatchObject({ content: 'Down at {{time:2026-11-20T14:00Z|Asia/Shanghai}}' })
  })

  it('refuses to save a variable a reader could not render, naming the token', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    await user.click(await screen.findByPlaceholderText('settings.announcementContentPlaceholder'))
    await user.paste('at {{time:tomorrow}}')
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    expect(await screen.findByText('announcementAdmin.badVariable')).toBeTruthy()
    expect(apiMock.post).not.toHaveBeenCalled()
  })

  it('inserts a variable at the cursor from the insert menu', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    const body = (await screen.findByPlaceholderText('settings.announcementContentPlaceholder')) as HTMLTextAreaElement
    await user.click(body)
    await user.paste('Welcome to ')
    await user.click(screen.getByRole('button', { name: /announcementVars\.insert/ }))
    await user.click(await screen.findByText('announcementVars.site'))
    await waitFor(() => expect(body.value).toBe('Welcome to {{site}}'))
  })

  // The display mode is a three-way choice now, not a popup boolean: popup-only row that never
  // appears in the band is a state the boolean could not express.
  it('saves the chosen display mode', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    await user.type(await screen.findByPlaceholderText('settings.announcementTitlePlaceholder'), '仅弹窗')
    await user.click(await screen.findByText('announcementAdmin.display.popup'))
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
    expect(apiMock.post.mock.calls[0][1]).toMatchObject({ title: '仅弹窗', display: 'popup' })
  })

  // Optimistic concurrency: without the token a second admin's save silently reverts the first.
  it('sends the loaded updatedAt when editing so a stale save can be refused', async () => {
    const user = userEvent.setup()
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
    const title = await screen.findByPlaceholderText('settings.announcementTitlePlaceholder')
    await user.clear(title)
    await user.type(title, '改过的标题')
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.put).toHaveBeenCalledTimes(1))
    expect(apiMock.put.mock.calls[0][0]).toBe('/api/admin/announcements/1')
    expect(apiMock.put.mock.calls[0][1]).toMatchObject({
      title: '改过的标题',
      updatedAt: '2026-08-01T00:00:00Z',
    })
  })

  // A whole-row PUT here would write back the title and body this page loaded minutes ago.
  it('flips the row switch with a PATCH of that one field', async () => {
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('switch', { name: 'announcementAdmin.enabled' }))
    await waitFor(() => expect(apiMock.patch).toHaveBeenCalledTimes(1))
    expect(apiMock.patch).toHaveBeenCalledWith('/api/admin/announcements/1', { enabled: false })
    expect(apiMock.put).not.toHaveBeenCalled()
  })

  // Every popup switch fires now: one dialog offers all of them, so there is no "only the first
  // one pops" caveat to label.
  it('tags every popup announcement as popping up', async () => {
    apiMock.get.mockResolvedValue({
      items: [
        announcement({ id: 1, title: '第一条', display: 'both' }),
        announcement({ id: 2, title: '第二条', display: 'both' }),
      ],
    })
    renderPage()

    await screen.findByText('第二条')
    const tags = screen.getAllByText('announcementAdmin.popupTag')
    expect(tags).toHaveLength(2)
  })

  it('nudges about an enabled announcement with no end date that has been up for weeks', async () => {
    const old = new Date(Date.now() - 40 * 86400000).toISOString()
    apiMock.get.mockResolvedValue({ items: [announcement({ updatedAt: old })] })
    renderPage()
    expect(await screen.findByText(/announcementAdmin\.stale:\d+/)).toBeTruthy()
  })

  it('reports a scheduled announcement as not yet started', async () => {
    const future = new Date(Date.now() + 86400000).toISOString()
    apiMock.get.mockResolvedValue({ items: [announcement({ startsAt: future })] })
    renderPage()
    expect(await screen.findByText('announcementAdmin.status.scheduled')).toBeTruthy()
  })

  // The expiry sweep switches an announcement off once its end time passes and keeps the window, so
  // a switched-off row with a past end is one that ran, not an unpublished draft.
  it('reports a switched-off announcement whose window has passed as ended, not as a draft', async () => {
    const past = new Date(Date.now() - 3600000).toISOString()
    apiMock.get.mockResolvedValue({ items: [announcement({ enabled: false, endsAt: past })] })
    renderPage()
    expect(await screen.findByText('announcementAdmin.status.ended')).toBeTruthy()
    expect(screen.queryByText('announcementAdmin.status.draft')).toBeNull()
  })

  // The server clears the spent window (and bumps updated_at) when the switch re-enables an ended
  // row, so the page reloads it rather than guessing with the browser's clock.
  it('reloads an ended announcement after the switch re-enables it', async () => {
    const user = userEvent.setup()
    const past = new Date(Date.now() - 3600000).toISOString()
    apiMock.get.mockResolvedValueOnce({ items: [announcement({ enabled: false, endsAt: past })] })
    apiMock.get.mockResolvedValue({ items: [announcement({ enabled: true, updatedAt: '2026-12-10T00:00:00Z' })] })
    renderPage()

    await user.click(await screen.findByRole('switch', { name: 'announcementAdmin.enabled' }))
    await waitFor(() => expect(apiMock.patch).toHaveBeenCalledWith('/api/admin/announcements/1', { enabled: true }))
    expect(await screen.findByText('announcementAdmin.status.live')).toBeTruthy()
  })

  // Either end of the window stands alone: a start with no end, or an end with no start, saves as
  // exactly that rather than being dropped or paired with an invented other end.
  it.each([
    ['only a start', { startsAt: '2027-01-01T00:00:00.000Z', endsAt: '' }],
    ['only an end', { startsAt: '', endsAt: '2027-01-01T00:00:00.000Z' }],
  ])('keeps a window with %s', async (_, win) => {
    const user = userEvent.setup()
    apiMock.get.mockResolvedValue({ items: [announcement(win)] })
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
    await screen.findByRole('dialog')
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.put).toHaveBeenCalledTimes(1))
    expect(apiMock.put.mock.calls[0][1]).toMatchObject(win)
  })

  // Saving it on with the old window would have the sweep switch it straight off again; the server
  // refuses that too, but the form says so before the round trip, next to the field to fix.
  it('refuses to save an enabled announcement whose window has already ended', async () => {
    const user = userEvent.setup()
    const past = new Date(Date.now() - 3600000).toISOString()
    apiMock.get.mockResolvedValue({ items: [announcement({ enabled: false, endsAt: past })] })
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
    const drawer = await screen.findByRole('dialog')
    await user.click(within(drawer).getByRole('switch', { name: /announcementAdmin\.enabled/ }))
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    expect(await screen.findByText('announcementAdmin.windowEnded')).toBeTruthy()
    expect(apiMock.put).not.toHaveBeenCalled()
  })

  it('drops the reader feed’s cached ETag after a change so the admin’s own shell updates now', async () => {
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('switch', { name: 'announcementAdmin.enabled' }))
    await waitFor(() => expect(forgetTagsMock).toHaveBeenCalledWith('/api/announcements'))
    await waitFor(() => expect(refreshFeedMock).toHaveBeenCalled())
  })

  // The path in the production report. Without the reload, the admin's own shell kept the payload
  // that still allowed closing for up to a minute, so the band they went back to check still had
  // its close button — and closing it then stored a dismissal.
  it('reloads the shell’s feed after saving "readers can close it" off', async () => {
    apiMock.get.mockResolvedValue({ items: [announcement({ stripDismissible: true })] })
    const user = userEvent.setup()
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
    const sw = await screen.findByRole('switch', { name: 'announcementAdmin.stripDismissible' })
    expect(sw.getAttribute('aria-checked')).toBe('true')
    await user.click(sw)
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.put).toHaveBeenCalledTimes(1))
    expect(apiMock.put.mock.calls[0][1]).toMatchObject({ stripDismissible: false })
    await waitFor(() => expect(refreshFeedMock).toHaveBeenCalled())
    expect(forgetTagsMock).toHaveBeenCalledWith('/api/announcements')
  })

  // Two switches, one per surface, and only the one that applies is shown. Asking an operator
  // whether readers may close a band that the announcement never draws is a question with no answer.
  describe('the "readers can close it" switches', () => {
    const STRIP = 'announcementAdmin.stripDismissible'
    const POPUP = 'announcementAdmin.popupDismissible'

    async function openNew() {
      route({ items: [] })
      const user = userEvent.setup()
      renderPage()
      await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
      await screen.findByPlaceholderText('settings.announcementTitlePlaceholder')
      return user
    }

    it('shows only the band switch when the announcement is shown as a band', async () => {
      await openNew()
      expect(screen.getByRole('switch', { name: STRIP })).toBeTruthy()
      expect(screen.queryByRole('switch', { name: POPUP })).toBeNull()
    })

    it('shows only the popup switch when the announcement is shown as a popup', async () => {
      const user = await openNew()
      await user.click(await screen.findByText('announcementAdmin.display.popup'))
      expect(screen.getByRole('switch', { name: POPUP })).toBeTruthy()
      expect(screen.queryByRole('switch', { name: STRIP })).toBeNull()
    })

    it('shows both switches when the announcement is shown as band and popup', async () => {
      const user = await openNew()
      await user.click(await screen.findByText('announcementAdmin.display.both'))
      expect(screen.getByRole('switch', { name: STRIP })).toBeTruthy()
      expect(screen.getByRole('switch', { name: POPUP })).toBeTruthy()
    })

    it('starts a new announcement with the band locked and the popup dismissible', async () => {
      const user = await openNew()
      await user.type(await screen.findByPlaceholderText('settings.announcementTitlePlaceholder'), '新公告')
      await user.click(screen.getByRole('button', { name: /common\.save/ }))

      await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
      expect(apiMock.post.mock.calls[0][1]).toMatchObject({ stripDismissible: false, popupDismissible: true })
    })

    // A save must never drop a value just because its switch is not on screen: the hidden one is
    // kept in the form and goes out with the rest.
    it('sends both values on save, including the one whose switch is hidden', async () => {
      apiMock.get.mockResolvedValue({
        items: [announcement({ display: 'strip', stripDismissible: true, popupDismissible: false })],
      })
      const user = userEvent.setup()
      const { container } = renderPage()
      await screen.findByText('维护窗口')

      await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
      const strip = await screen.findByRole('switch', { name: STRIP })
      expect(strip.getAttribute('aria-checked')).toBe('true')
      expect(screen.queryByRole('switch', { name: POPUP })).toBeNull()
      await user.click(screen.getByRole('button', { name: /common\.save/ }))

      await waitFor(() => expect(apiMock.put).toHaveBeenCalledTimes(1))
      expect(apiMock.put.mock.calls[0][1]).toMatchObject({ stripDismissible: true, popupDismissible: false })
    })

    it('sends the popup switch the operator flipped', async () => {
      const user = await openNew()
      await user.click(await screen.findByText('announcementAdmin.display.popup'))
      await user.click(screen.getByRole('switch', { name: POPUP }))
      await user.type(await screen.findByPlaceholderText('settings.announcementTitlePlaceholder'), '弹窗')
      await user.click(screen.getByRole('button', { name: /common\.save/ }))

      await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
      expect(apiMock.post.mock.calls[0][1]).toMatchObject({ popupDismissible: false, stripDismissible: false })
    })
  })

  it('names the audience on a targeted row', async () => {
    apiMock.get.mockResolvedValue({
      items: [announcement({ audience: 'grant', grants: ['g:7'] })],
    })
    renderPage()
    // The group's NAME, not the principal string an operator has never seen.
    expect(await screen.findByText('华东')).toBeTruthy()
  })

  it('reveals the recipient picker only for a targeted announcement, and sends what was picked', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    await screen.findByPlaceholderText('settings.announcementTitlePlaceholder')
    expect(screen.queryByTestId('recipient-picker')).toBeNull()

    await user.click(screen.getByText('announcementAdmin.audience.grant'))
    // Union: choosing an OU includes its sub-units. The Default OU is not offered: the "everyone"
    // option already says it, and the server refuses it as a grant.
    const picker = await screen.findByTestId('recipient-picker')
    expect(picker.getAttribute('data-mode')).toBe('union')
    expect(picker.getAttribute('data-default')).toBe('false')
    await user.click(screen.getByRole('button', { name: 'pick-east' }))
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.post).toHaveBeenCalledTimes(1))
    expect(apiMock.post.mock.calls[0][1]).toMatchObject({ audience: 'grant', grants: ['g:7'] })
  })

  it('asks for at least one recipient on a targeted announcement', async () => {
    route({ items: [] })
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: /announcementAdmin\.add/ }))
    await user.click(screen.getByText('announcementAdmin.audience.grant'))
    await user.click(screen.getByRole('button', { name: /common\.save/ }))
    expect(await screen.findByText('announcementAdmin.grantsRequired')).toBeTruthy()
    expect(apiMock.post).not.toHaveBeenCalled()
  })

  it('clears the recipients when an announcement goes back to everyone', async () => {
    apiMock.get.mockResolvedValue({
      items: [announcement({ audience: 'grant', grants: ['g:7'] })],
    })
    const user = userEvent.setup()
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    await user.click(container.querySelector('.anticon-edit')!.closest('button')!)
    await screen.findByPlaceholderText('settings.announcementTitlePlaceholder')
    await user.click(screen.getByText('announcementAdmin.audience.all'))
    await user.click(screen.getByRole('button', { name: /common\.save/ }))

    await waitFor(() => expect(apiMock.put).toHaveBeenCalledTimes(1))
    expect(apiMock.put.mock.calls[0][1]).toMatchObject({ audience: 'all', grants: [] })
  })

  // The admin does not receive their own targeted announcements, so this control is the only thing
  // standing between "addressed correctly" and "addressed to nobody".
  it('previews what a recipient would actually see', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByText('维护窗口')

    const inner = apiMock.get.getMockImplementation()!
    apiMock.get.mockImplementation(async (url: string) =>
      url.startsWith('/api/admin/announcements/preview') ? { items: [{ id: 1, level: 'warning', title: '华东停电', content: '' }] } : inner(url),
    )
    await user.type(within(screen.getByText('announcementAdmin.previewAs').closest('.ant-select') as HTMLElement).getByRole('combobox'), '华东')
    await user.click(await screen.findByTitle('华东'))

    await waitFor(() =>
      expect(apiMock.get).toHaveBeenCalledWith('/api/admin/announcements/preview?principal=g%3A7'),
    )
    expect(await screen.findByText('华东停电')).toBeTruthy()
  })

  it('says so plainly when a recipient would see nothing', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByText('维护窗口')

    const inner = apiMock.get.getMockImplementation()!
    apiMock.get.mockImplementation(async (url: string) => (url.startsWith('/api/admin/announcements/preview') ? { items: [] } : inner(url)))
    await user.type(within(screen.getByText('announcementAdmin.previewAs').closest('.ant-select') as HTMLElement).getByRole('combobox'), '华东')
    await user.click(await screen.findByTitle('华东'))

    expect(await screen.findByText('announcementAdmin.previewEmpty')).toBeTruthy()
  })

  // The save path refuses to CREATE a targeted announcement with no recipients, but deleting the
  // group it named produces the same state afterwards. Nothing else would say so.
  it('flags an announcement whose recipients have all gone away', async () => {
    apiMock.get.mockResolvedValue({
      items: [announcement({ audience: 'grant', grants: [] })],
    })
    renderPage()
    expect(await screen.findByText('announcementAdmin.status.unreachable')).toBeTruthy()
    expect(screen.queryByText('announcementAdmin.status.live')).toBeNull()
  })

  it('does not flag one that is merely switched off', async () => {
    apiMock.get.mockResolvedValue({
      items: [announcement({ enabled: false, audience: 'grant', grants: [] })],
    })
    renderPage()
    expect(await screen.findByText('announcementAdmin.status.draft')).toBeTruthy()
  })

  // Saving is never refused on count — a refusal at the moment somebody most needs to broadcast
  // does not stop readers ignoring a crowded band. The console says so instead.
  it('warns once too many announcements are live at the same time', async () => {
    const many = Array.from({ length: 6 }, (_, i) => announcement({ id: i + 1, title: `第 ${i} 条` }))
    apiMock.get.mockResolvedValue({ items: many })
    renderPage()
    expect(await screen.findByText('announcementAdmin.crowded:6')).toBeTruthy()
  })

  it('counts what readers face, not the draft pile', async () => {
    const items = [
      ...Array.from({ length: 3 }, (_, i) => announcement({ id: i + 1, title: `生效 ${i}` })),
      ...Array.from({ length: 8 }, (_, i) => announcement({ id: 100 + i, title: `草稿 ${i}`, enabled: false })),
    ]
    apiMock.get.mockResolvedValue({ items })
    renderPage()
    await screen.findByText('生效 0')
    expect(screen.queryByText(/announcementAdmin\.crowded/)).toBeNull()
  })

  // The page-level half of the guard in dnd.test.tsx: SortableWrapper owns the container now, but
  // a future edit could still interpose a spacing wrapper inside it, and the symptom — rows that
  // will not drag — is silent. Two rows is the case that was reported.
  it('keeps every draggable row a sibling, so the rows can actually be dragged', async () => {
    apiMock.get.mockResolvedValue({
      items: [announcement({ id: 1, title: '第一条' }), announcement({ id: 2, title: '第二条' })],
    })
    const { container } = renderPage()
    await screen.findByText('第二条')

    const rows = Array.from(container.querySelectorAll('[data-sortable-id]'))
    expect(rows.map((r) => r.getAttribute('data-sortable-id'))).toEqual(['1', '2'])
    expect(new Set(rows.map((r) => r.parentElement)).size).toBe(1)
  })

  it('deletes through the row action', async () => {
    const user = userEvent.setup()
    const { container } = renderPage()
    await screen.findByText('维护窗口')

    const del = container.querySelector('.ant-btn-dangerous') as HTMLElement
    await user.click(del)
    const confirm = await screen.findByRole('tooltip')
    await user.click(within(confirm).getByRole('button', { name: 'announcementAdmin.deleteAction' }))
    await waitFor(() => expect(apiMock.del).toHaveBeenCalledWith('/api/admin/announcements/1'))
  })
})
