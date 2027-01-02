import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import UsersPage from './UsersPage'
import { mockNarrowViewport } from '../../test/narrow'

// Groups management used to live in a Drawer opened from a toolbar button; it is now
// the second sub-tab. Both tabs must render off a single load.
const listing = vi.hoisted(() => ({
  groups: [] as { id: number; name: string; is_default?: boolean; members: number; weight: number | null }[],
  users: [] as Record<string, unknown>[],
}))
const accessView = vi.hoisted(() => ({
  username: '', role: 'user', active: true, ou: { id: 1, name: 'Default', inherited: true }, manage: false, edit_report: false,
  read: { scope: 'all', reason: 'unrestricted', restricted_by: { id: 0, name: '' }, versions: [], grant_ou: { id: 0, name: '' } },
  run: { allowed: false, targets: null, quota: null },
  export: { allowed: false, unlimited: false, source_ou: { id: 0, name: '' } },
  apps: [],
}))
const post = vi.hoisted(() => vi.fn((url: string) => Promise.resolve(url === '/api/admin/users/access-preview' ? accessView : {})))
vi.mock('../../api/client', () => ({
  api: {
    get: (url: string) =>
      Promise.resolve(url === '/api/admin/users' ? { users: listing.users, roles: [], groups: listing.groups, me: 'root' } : { targets: [], granted: [] }),
    post,
    put: () => Promise.resolve({}),
    del: () => Promise.resolve({}),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }),
}))

describe('UsersPage — accounts / groups sub-tabs', () => {
  it('keeps a pending OU edit until changing units is explicitly confirmed', async () => {
    listing.groups = [
      { id: 1, name: 'Default', is_default: true, members: 0, weight: 2 },
      { id: 7, name: 'Research Desk', members: 3, weight: null },
    ]
    render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter initialEntries={['/manage/users?tab=groups&ou=7']}><App><UsersPage /></App></MemoryRouter></ConfigProvider>)
    const name = await screen.findByDisplayValue('Research Desk')
    fireEvent.change(name, { target: { value: 'Draft desk' } })
    fireEvent.click(within(screen.getByRole('tree')).getByText('Default'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'manage.stay' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect((screen.getByDisplayValue('Draft desk') as HTMLInputElement).value).toBe('Draft desk')
    fireEvent.click(within(screen.getByRole('tree')).getByText('Default'))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'manage.leave' }))
    await waitFor(() => expect(screen.queryByDisplayValue('Draft desk')).toBeNull())
  })
  it('creates an ordinary OU beneath Default instead of creating another root', async () => {
    listing.groups = [{ id: 1, name: 'Default', is_default: true, members: 0, weight: 2 }]
    render(<MemoryRouter initialEntries={['/manage/users?tab=groups']}><App><UsersPage /></App></MemoryRouter>)
    fireEvent.click(await screen.findByText('ou.add'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'New team' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/admin/groups', expect.objectContaining({ parent_id: 1 })))
  })
  it('renders both sub-tabs', async () => {
    render(
      <MemoryRouter>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    expect(await screen.findByText('users.tabAccounts')).toBeTruthy()
    expect(await screen.findByText('users.tabGroups')).toBeTruthy()
  })

  it('offers an account-validity field in the add-user form', async () => {
    render(
      <MemoryRouter>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByText('users.add'))
    // The add/edit modal must carry the account expiry (有效期) control (ADR 0022 R4). Assert on the
    // form-only hint so it can't be satisfied by the same-labelled table column header.
    expect(await screen.findByText('users.expiresHint')).toBeTruthy()
  })

  // The dialog answers "what will this account be able to do" from its draft, before saving.
  it('previews the draft account’s effective access in the add-user form', async () => {
    render(
      <MemoryRouter>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByText('users.add'))
    expect(await screen.findByText('access.title')).toBeTruthy()
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/admin/users/access-preview', { role: 'user', primary_group: 0 }))
    expect(await screen.findByText('access.readAll')).toBeTruthy()
  })

  // The forecast access summary links straight to the OU editor, and to the unit it is about.
  it('opens on the groups tab, with the named unit selected, when linked there', async () => {
    listing.groups = [
      { id: 1, name: 'Default', is_default: true, members: 0, weight: 2 },
      { id: 7, name: 'Research Desk', members: 3, weight: null },
    ]
    render(
      <MemoryRouter initialEntries={['/manage/users?tab=groups&ou=7']}>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    expect(await screen.findByDisplayValue('Research Desk')).toBeTruthy()
    expect(screen.getByRole('tab', { name: 'users.tabGroups' }).getAttribute('aria-selected')).toBe('true')
  })

  it('falls back to the Default unit when the linked unit does not exist', async () => {
    listing.groups = [{ id: 1, name: 'Default', is_default: true, members: 0, weight: 2 }]
    render(
      <MemoryRouter initialEntries={['/manage/users?tab=groups&ou=999']}>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    expect(await screen.findByDisplayValue('Default')).toBeTruthy()
  })

  it('keeps the OU directory focused on structure instead of hosting feature policy editors', async () => {
    listing.groups = [{ id: 1, name: 'Default', is_default: true, members: 0, weight: 2 }]
    const { container } = render(
      <MemoryRouter initialEntries={['/manage/users?tab=groups']}>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    await screen.findByDisplayValue('Default')
    expect(container.querySelector('.rp-ou-console')).toBeTruthy()
    expect(container.querySelector('.rp-ou-policy-grid')).toBeNull()
    expect(container.querySelector('.rp-ou-global-settings')).toBeNull()
    expect(screen.queryByText('ou.sectionSecurity')).toBeNull()
    expect(screen.queryByText('users.urgentTitle')).toBeNull()
  })

  it('opens on the accounts tab when no tab is asked for', async () => {
    listing.groups = []
    render(
      <MemoryRouter>
        <App>
          <UsersPage />
        </App>
      </MemoryRouter>,
    )
    expect((await screen.findByRole('tab', { name: 'users.tabAccounts' })).getAttribute('aria-selected')).toBe('true')
  })
})

describe('UsersPage on a phone', () => {
  mockNarrowViewport()
  const open = (path: string) => render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter initialEntries={[path]}><App><UsersPage /></App></MemoryRouter></ConfigProvider>)
  const units = () => { listing.groups = [{ id: 1, name: 'Default', is_default: true, members: 0, weight: 2 }, { id: 7, name: 'Research Desk', members: 3, weight: null }] }

  it('folds the account filter tree and keeps one collapse control out of it', async () => {
    units()
    open('/manage/users')
    const toggle = await screen.findByRole('button', { name: /ou.title/ })
    expect(screen.queryByRole('tree')).toBeNull()
    fireEvent.click(toggle)
    expect(await screen.findByRole('tree')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'ou.collapse' })).toBeNull()
    fireEvent.click(within(screen.getByRole('tree')).getByText('Default'))
    await waitFor(() => expect(screen.queryByRole('tree')).toBeNull())
    expect(document.activeElement).toBe(toggle)
  })
  it('folds the OU directory tree after a pick', async () => {
    units()
    open('/manage/users?tab=groups&ou=7')
    await screen.findByDisplayValue('Research Desk')
    expect(screen.queryByRole('tree')).toBeNull()
    const toggle = screen.getByRole('button', { name: /Research Desk/ })
    fireEvent.click(toggle)
    expect(screen.queryByRole('button', { name: 'ou.collapse' })).toBeNull()
    fireEvent.click(within(await screen.findByRole('tree')).getByText('Default'))
    await waitFor(() => expect(screen.queryByDisplayValue('Research Desk')).toBeNull())
    expect(screen.queryByRole('tree')).toBeNull()
    const after = screen.getByRole('button', { name: /Default/ })
    expect(after.getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(after)
  })
})

// An account's page replaced the edit dialog; the list only leads to it.
describe('UsersPage — opening an account', () => {
  const Where = () => <span data-testid="where">{useLocation().pathname}</span>
  const open = () => render(
    <ConfigProvider theme={{ token: { motion: false } }}>
      <MemoryRouter initialEntries={['/manage/users']}>
        <App>
          <Where />
          <Routes><Route path="/manage/users" element={<UsersPage />} /></Routes>
        </App>
      </MemoryRouter>
    </ConfigProvider>,
  )
  const seed = () => {
    listing.groups = [{ id: 1, name: 'Default', is_default: true, members: 2, weight: 2 }]
    listing.users = [
      { username: 'alice', role: 'user', display_name: 'Alice Chen', email: 'a@example.com', active: true, primary_group: 0 },
      { username: 'bob', role: 'user', display_name: '', email: '', active: true, primary_group: 0 },
    ]
  }

  it('opens the account when its row is clicked', async () => {
    seed()
    open()
    fireEvent.click((await screen.findByText(/^@alice/)).closest('tr') as HTMLElement)
    expect(screen.getByTestId('where').textContent).toBe('/manage/users/alice')
  })

  it('opens the account from its edit button, and shows no edit dialog', async () => {
    seed()
    open()
    await screen.findByText(/^@alice/)
    fireEvent.click(screen.getAllByRole('button', { name: 'common.edit' })[1])
    expect(screen.getByTestId('where').textContent).toBe('/manage/users/bob')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('leaves the row alone when its own controls are used', async () => {
    seed()
    open()
    await screen.findByText(/^@alice/)
    fireEvent.click(screen.getAllByRole('checkbox')[1])
    expect(screen.getByTestId('where').textContent).toBe('/manage/users')
    fireEvent.click(screen.getAllByRole('button', { name: 'users.newPassword' })[0])
    expect(screen.getByTestId('where').textContent).toBe('/manage/users')
    expect(await screen.findByRole('dialog')).toBeTruthy()
  })

  // Moving several accounts to one OU is picked from the tree, then confirmed — not a flat menu.
  it('moves the selected accounts to a unit chosen from the tree', async () => {
    listing.groups = [
      { id: 1, name: 'Default', is_default: true, members: 2, weight: 2 },
      { id: 7, name: 'Research', members: 0, weight: null, parent_id: 1 } as never,
      { id: 8, name: 'Macro', members: 0, weight: null, parent_id: 7 } as never,
    ]
    listing.users = [{ username: 'alice', role: 'user', display_name: 'Alice Chen', email: 'a@example.com', active: true, primary_group: 0 }]
    open()
    await screen.findByText(/^@alice/)
    fireEvent.click(screen.getAllByRole('checkbox')[1])
    fireEvent.click(await screen.findByRole('button', { name: 'users.bulkSetGroup' }))
    const dialog = await screen.findByRole('dialog')
    expect((within(dialog).getByRole('button', { name: 'common.ok' }) as HTMLButtonElement).disabled).toBe(true)
    await userEvent.click(within(dialog).getByRole('combobox'))
    await waitFor(() => expect(document.querySelector('.ant-select-dropdown')).not.toBeNull())
    await userEvent.click(await within(document.querySelector('.ant-select-dropdown') as HTMLElement).findByText('Macro'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'common.ok' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/admin/users/bulk', { action: 'set_group', usernames: ['alice'], group_id: 8 }))
  })

  // The date and the tag do not fit side by side in the column's default width: the tag must drop to
  // its own line, never squeeze the date into one character per line.
  it('keeps an expired account’s date whole, with the tag free to wrap below it', async () => {
    seed()
    listing.users[0].expires_at = '2020-01-01'
    open()
    const date = await screen.findByText('2020-01-01')
    const cell = date.closest('.rp-user-expiry') as HTMLElement
    expect(within(cell).getByText('users.expired')).toBeTruthy()
    const css = readFileSync(resolve(process.cwd(), 'src/index.css'), 'utf8')
    expect(css).toMatch(/\.rp-user-expiry \{[^}]*flex-wrap: wrap/)
    expect(css).toMatch(/\.rp-user-expiry > \.ant-typography \{[^}]*white-space: nowrap/)
  })

  it('goes to the new account’s page after creating it', async () => {
    seed()
    open()
    fireEvent.click(await screen.findByText('users.add'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('users.username'), { target: { value: 'Carol' } })
    fireEvent.change(within(dialog).getByLabelText('users.password'), { target: { value: 'a-long-enough-password' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/admin/users', expect.objectContaining({ username: 'Carol' })))
    await waitFor(() => expect(screen.getByTestId('where').textContent).toBe('/manage/users/carol'))
  })
})
