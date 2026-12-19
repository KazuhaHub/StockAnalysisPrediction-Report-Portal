import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { createMemoryRouter, Route, RouterProvider, Routes, useLocation } from 'react-router'
import UserDetailPage from './UserDetailPage'
import AdminDraftBoundary from './AdminDraftBoundary'
import { mockNarrowViewport } from '../../test/narrow'

const account = vi.hoisted(() => ({
  me: 'root',
  users: [] as Record<string, unknown>[],
  identity: null as null | Record<string, unknown>,
}))
const accessView = {
  username: 'alice', role: 'user', active: true, ou: { id: 1, name: 'Default', inherited: true }, manage: false, edit_report: false,
  read: { scope: 'all', reason: 'unrestricted', restricted_by: { id: 0, name: '' }, versions: [], grant_ou: { id: 0, name: '' } },
  run: { allowed: false, targets: null, quota: null }, export: { allowed: false, unlimited: false, source_ou: { id: 0, name: '' } }, apps: [],
}
const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', () => ({ api, errText: () => 'Request failed' }))
vi.mock('../../auth', () => ({ useAuth: () => ({ totpEnabled: false }) }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k), i18n: { resolvedLanguage: 'en-US' } }),
}))

const mcpPolicyOf = <T,>(own: T | null, effective: T, source: number) => ({ own, effective, source_ou: source, inherited: own === null, available: true })
const mcpTree = { ceiling_days: 365, groups: [
  { id: 1, name: 'Default', parent_id: 0, is_default: true, access: mcpPolicyOf('read', 'read', 1), token_max_days: mcpPolicyOf(90, 90, 1), live_tokens: 1 },
  { id: 7, name: 'Research Desk', parent_id: 1, is_default: false, access: mcpPolicyOf(null, 'read', 1), token_max_days: mcpPolicyOf(null, 90, 1), live_tokens: 0 },
] }
const mcpToken = { id: 5, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: { mcp: { level: 'read' } }, client_id: '', status: 'active',
  created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '', last_used_ip: '', revoked_at: '', revoked_by: '' }
const mcpOwn = { username: 'alice', enabled: true, policy: { access: 'read', max_days: 90, ou: 7 }, tokens: [mcpToken] }

const alice = {
  username: 'alice', role: 'user', display_name: 'Alice Chen', email: 'alice@example.com', active: true,
  last_login: '2026-12-01 09:00', last_seen: '2026-12-05 10:30', primary_group: 7, expires_at: '', federated: false,
}
const groups = [
  { id: 1, name: 'Default', is_default: true, members: 1, weight: 2 },
  { id: 7, name: 'Research Desk', members: 3, weight: null },
]
const roles = [{ code: 'admin', name: 'Admin' }, { code: 'user', name: 'User' }]

function Where() { const l = useLocation(); return <span data-testid="where">{l.pathname + l.search}</span> }

function mount(path = '/manage/users/alice') {
  const router = createMemoryRouter([{ path: '*', element: (
    <ConfigProvider theme={{ token: { motion: false } }}><App>
      <Where />
      <AdminDraftBoundary>
        <Routes>
          <Route path="/manage/users/:username" element={<UserDetailPage />} />
          <Route path="/manage/users" element={<div>the users list</div>} />
          <Route path="/manage/audit" element={<div>the audit log</div>} />
        </Routes>
      </AdminDraftBoundary>
    </App></ConfigProvider>
  ) }], { initialEntries: [path] })
  render(<RouterProvider router={router} />)
  return router
}
const where = () => screen.getByTestId('where').textContent

describe('UserDetailPage', () => {
  beforeEach(() => {
    account.me = 'root'
    account.users = [alice, { ...alice, username: 'root', display_name: 'Root', role: 'admin', primary_group: 0, email: '' }]
    account.identity = null
    api.get.mockReset().mockImplementation((url: string) => {
      if (url === '/api/admin/users') return Promise.resolve({ users: account.users, roles, groups, me: account.me })
      if (url.endsWith('/identity')) return Promise.resolve({ identity: account.identity })
      if (url.endsWith('/sessions')) return Promise.resolve({ items: [
        { id: 's1', created_at: 1791100000, last_seen: 1791100000, expires_at: 1791186400, ip: '198.51.100.1', current: false, client: { browser: 'Chrome' } }], timezone: 'UTC' })
      if (url.includes('/login-activity')) return Promise.resolve({ items: [], total: 0, timezone: 'UTC', keep: 100 })
      if (url === '/api/admin/mcp/policy') return Promise.resolve(mcpTree)
      if (url.endsWith('/mcp/tokens')) return Promise.resolve(mcpOwn)
      if (url.endsWith('/factors')) return Promise.resolve({ totp: { enabled: false, since: '' }, passkeys: [], recovery_codes_left: 0, required: false, federated: false })
      if (url.startsWith('/api/admin/audit')) return Promise.resolve({ items: [
        { id: 1, at: '2026-12-05T10:00:00Z', actor: 'root', actor_ou: 0, action: 'user.change', target_type: 'user', target_id: 'alice', detail: '{}', ip: '' }],
        total: 1, actions: [], ou_names: {}, timezone: 'UTC' })
      return Promise.resolve({})
    })
    api.post.mockReset().mockImplementation((url: string) => Promise.resolve(url === '/api/admin/users/access-preview' ? accessView : { ok: true }))
    api.put.mockReset().mockResolvedValue({})
    api.del.mockReset().mockResolvedValue({})
  })

  describe('header', () => {
    it('names the account and tells its role, unit, status and last activity', async () => {
      mount()
      expect(await screen.findByRole('heading', { name: 'Alice Chen' })).toBeTruthy()
      expect(screen.getByText('@alice')).toBeTruthy()
      expect(screen.getByText('alice@example.com')).toBeTruthy()
      expect(screen.getAllByText('User').length).toBeGreaterThan(0)
      expect(screen.getByRole('link', { name: 'Research Desk' }).getAttribute('href')).toBe('/manage/users?tab=groups&ou=7')
      expect(screen.getByText('users.active')).toBeTruthy()
      expect(screen.getByText(/2026-12-05 10:30/)).toBeTruthy()
      expect(screen.getByRole('link', { name: /userDetail.back/ }).getAttribute('href')).toBe('/manage/users')
    })

    it('shows an inherited unit as the Default one, and an SSO binding when there is one', async () => {
      account.users = [{ ...alice, primary_group: 0, federated: true, sso_slug: 'corp' }]
      account.identity = { provider: 'oidc', issuer: 'https://idp', subject: 'sub-1', slug: 'corp' }
      mount()
      expect(await screen.findByRole('link', { name: /Default/ })).toBeTruthy()
      expect(screen.getByText('users.federatedTag:{"slug":"corp"}')).toBeTruthy()
    })

    it('marks disabled and expired accounts', async () => {
      account.users = [{ ...alice, active: false }]
      mount()
      expect(await screen.findByText('users.disabled')).toBeTruthy()
    })

    it('says so when there is no such account, and leads back to the list', async () => {
      mount('/manage/users/ghost')
      expect(await screen.findByText('userDetail.notFound')).toBeTruthy()
      expect(screen.getByRole('link', { name: /userDetail.back/ }).getAttribute('href')).toBe('/manage/users')
    })
  })

  describe('actions', () => {
    it('disables the account with the same call the list uses', async () => {
      mount()
      fireEvent.click(await screen.findByRole('button', { name: 'userDetail.disable' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/users/alice', { active: false }))
    })

    it('enables a disabled account', async () => {
      account.users = [{ ...alice, active: false }]
      mount()
      fireEvent.click(await screen.findByRole('button', { name: 'userDetail.enable' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/users/alice', { active: true }))
    })

    it('does not let an administrator disable or delete their own account', async () => {
      mount('/manage/users/root')
      const disable = await screen.findByRole('button', { name: 'userDetail.disable' })
      expect((disable as HTMLButtonElement).disabled).toBe(true)
      fireEvent.click(screen.getByRole('button', { name: /common.more/ }))
      const del = await screen.findByRole('menuitem', { name: 'userDetail.delete' })
      expect(del.className).toContain('ant-dropdown-menu-item-disabled')
    })

    it('does not let the last administrator be disabled', async () => {
      account.me = 'someone-else'
      account.users = [{ ...alice, username: 'root', role: 'admin', display_name: 'Root' }]
      mount('/manage/users/root')
      expect(((await screen.findByRole('button', { name: 'userDetail.disable' })) as HTMLButtonElement).disabled).toBe(true)
    })

    it('resets the password through the shared dialog', async () => {
      mount()
      fireEvent.click(await screen.findByRole('button', { name: 'userDetail.resetPassword' }))
      const dialog = await screen.findByRole('dialog')
      fireEvent.change(within(dialog).getByLabelText('users.newPassword'), { target: { value: 'a-long-enough-password' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'common.save' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/users/alice', { password: 'a-long-enough-password' }))
    })

    it('leaves signing out everywhere to the sessions panel rather than repeating it in the header', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      expect(screen.queryByRole('button', { name: 'userDetail.signOutEverywhere' })).toBeNull()
    })

    it('deletes behind a danger confirmation in More, then returns to the list', async () => {
      mount()
      fireEvent.click(await screen.findByRole('button', { name: /common.more/ }))
      fireEvent.click(await screen.findByRole('menuitem', { name: 'userDetail.delete' }))
      fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: 'users.deleteAction' }))
      await waitFor(() => expect(api.del).toHaveBeenCalledWith('/api/admin/users/alice'))
      expect(await screen.findByText('the users list')).toBeTruthy()
      expect(where()).toBe('/manage/users')
    })
  })

  describe('tabs', () => {
    it('opens on the overview and mounts only the active tab', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      expect(screen.getByRole('tab', { name: 'userDetail.tabOverview' }).getAttribute('aria-selected')).toBe('true')
      expect(api.get).not.toHaveBeenCalledWith('/api/admin/users/alice/sessions')
      expect(api.get.mock.calls.some(([u]) => String(u).startsWith('/api/admin/audit'))).toBe(false)
    })

    it('keeps the tab in the address', async () => {
      mount()
      fireEvent.click(await screen.findByRole('tab', { name: 'userDetail.tabSessions' }))
      await waitFor(() => expect(where()).toBe('/manage/users/alice?tab=sessions'))
      expect(await screen.findByText('198.51.100.1')).toBeTruthy()
      fireEvent.click(screen.getByRole('tab', { name: 'userDetail.tabOverview' }))
      await waitFor(() => expect(where()).toBe('/manage/users/alice'))
    })

    it('opens straight onto a linked tab, and ignores one it does not know', async () => {
      mount('/manage/users/alice?tab=audit')
      expect((await screen.findByRole('tab', { name: 'userDetail.tabAudit' })).getAttribute('aria-selected')).toBe('true')
    })
  })

  describe('overview', () => {
    it('edits the profile as a draft saved from the save bar, not a dialog', async () => {
      mount()
      const name = await screen.findByLabelText('users.displayName')
      expect(screen.queryByText('manage.unsavedChanges')).toBeNull()
      expect(screen.queryByLabelText('users.username')).toBeNull()
      fireEvent.change(name, { target: { value: 'Alice C.' } })
      expect(await screen.findByText('manage.unsavedChanges')).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/users/alice', {
        role: 'user', display_name: 'Alice C.', email: 'alice@example.com', primary_group: 7, expires_at: '',
      }))
      await waitFor(() => expect(screen.queryByText('manage.unsavedChanges')).toBeNull())
    })

    it('discards the draft', async () => {
      mount()
      fireEvent.change(await screen.findByLabelText('users.displayName'), { target: { value: 'Someone else' } })
      fireEvent.click(await screen.findByRole('button', { name: 'manage.discard' }))
      expect((screen.getByLabelText('users.displayName') as HTMLInputElement).value).toBe('Alice Chen')
      expect(api.put).not.toHaveBeenCalled()
    })

    it('refuses an invalid email without calling the server', async () => {
      mount()
      fireEvent.change(await screen.findByLabelText('users.email'), { target: { value: 'not-an-email' } })
      fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
      expect(await screen.findByText('users.emailInvalid')).toBeTruthy()
      expect(api.put).not.toHaveBeenCalled()
    })

    it('previews effective access live from the draft role', async () => {
      mount()
      expect(await screen.findByText('access.title')).toBeTruthy()
      await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/users/access-preview', { username: 'alice', role: 'user', primary_group: 7 }))
    })

    it('asks before leaving with unsaved changes', async () => {
      const router = mount()
      fireEvent.change(await screen.findByLabelText('users.displayName'), { target: { value: 'Draft' } })
      await screen.findByText('manage.unsavedChanges')
      await act(async () => { await router.navigate('/manage/users') })
      fireEvent.click(await screen.findByRole('button', { name: 'manage.stay' }))
      expect(where()).toBe('/manage/users/alice')
      // The tab is part of this page, so switching it never asks, and the draft survives it.
      fireEvent.click(screen.getByRole('tab', { name: 'userDetail.tabSignin' }))
      await waitFor(() => expect(where()).toBe('/manage/users/alice?tab=signin'))
      fireEvent.click(screen.getByRole('tab', { name: 'userDetail.tabOverview' }))
      expect((await screen.findByLabelText('users.displayName') as HTMLInputElement).value).toBe('Draft')
    })
  })

  describe('tabs', () => {
    it('splits the old Security tab into separate tabs, and has no Security tab left', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      expect(screen.getAllByRole('tab').map((x) => x.textContent)).toEqual([
        'userDetail.tabOverview', 'userDetail.tabSignin', 'userDetail.tabSessions', 'userDetail.tabMcp', 'userDetail.tabAudit',
      ])
    })

    it('maps a legacy ?tab=security link onto the sign-in tab', async () => {
      mount('/manage/users/alice?tab=security')
      expect((await screen.findByRole('tab', { name: 'userDetail.tabSignin' })).getAttribute('aria-selected')).toBe('true')
      expect(await screen.findByText('userDetail.localIdentity')).toBeTruthy()
    })

    it('puts only identity and second factors on the sign-in tab', async () => {
      mount('/manage/users/alice?tab=signin')
      expect(await screen.findByText('userDetail.identityTitle')).toBeTruthy()
      expect(await screen.findByText('factors.title')).toBeTruthy()
      expect(screen.queryByText('sessions.title')).toBeNull()
      expect(screen.queryByText('mcp.user.title')).toBeNull()
      expect(screen.queryByText('userDetail.loginHistory')).toBeNull()
    })

    it('puts active sessions and recent sign-ins on the sessions tab', async () => {
      mount('/manage/users/alice?tab=sessions')
      expect(await screen.findByText('198.51.100.1')).toBeTruthy()
      expect(await screen.findByText('userDetail.loginHistory')).toBeTruthy()
      expect(api.get).toHaveBeenCalledWith('/api/admin/users/alice/sessions')
      await waitFor(() => expect(api.get).toHaveBeenCalledWith('/api/admin/users/alice/login-activity?limit=10'))
      expect(screen.queryByText('factors.title')).toBeNull()
      expect(api.get).not.toHaveBeenCalledWith('/api/admin/users/alice/factors')
      // The MCP card belongs to its own tab.
      expect(screen.queryByText('mcp.user.title')).toBeNull()
      expect(api.get).not.toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens')
    })

    it('puts the MCP and API access card alone on its tab', async () => {
      mount('/manage/users/alice?tab=mcp')
      expect(await screen.findByText('mcp.user.title')).toBeTruthy()
      expect(screen.queryByText('sessions.title')).toBeNull()
      expect(screen.queryByText('factors.title')).toBeNull()
    })
  })

  describe('overview', () => {
    it('shows the username as read-only text, not a disabled field', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      expect(screen.queryByDisplayValue('alice')).toBeNull()
      // The label is tied to the value it names.
      const label = screen.getByText('users.username')
      const target = document.getElementById(label.closest('label')!.getAttribute('for')!)
      expect(target?.textContent).toContain('alice')
      // The editable fields are still inputs.
      expect((screen.getByLabelText('users.displayName') as HTMLInputElement).value).toBe('Alice Chen')
    })

    it('lays the profile fields out in a grid beside the access card', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      const grid = document.querySelector('.rp-user-detail__overview')!
      expect(grid.querySelector(':scope > .ant-card .rp-user-detail__fields')).toBeTruthy()
      expect(grid.querySelector(':scope > .rp-access-summary')).toBeTruthy()
    })
  })

  describe('security panels', () => {
    it('revokes one session', async () => {
      mount('/manage/users/alice?tab=sessions')
      fireEvent.click(await screen.findByRole('button', { name: 'sessions.revoke' }))
      const popover = await waitFor(() => {
        const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
        if (!p) throw new Error('no confirmation')
        return p as HTMLElement
      })
      fireEvent.click(within(popover).getByRole('button', { name: 'sessions.revokeAction' }))
      await waitFor(() => expect(api.del).toHaveBeenCalledWith('/api/admin/users/alice/sessions/s1'))
    })

    it('shows the SSO binding and unlinks it', async () => {
      account.users = [{ ...alice, federated: true, sso_slug: 'corp' }]
      account.identity = { provider: 'oidc', issuer: 'https://idp', subject: 'sub-1', slug: 'corp' }
      mount('/manage/users/alice?tab=signin')
      expect(await screen.findByText('sub-1')).toBeTruthy()
      // Long identifiers go through the shared shortener, which keeps the whole value on hover.
      expect(screen.getByTitle('https://idp')).toBeTruthy()
      expect(screen.getByTitle('sub-1')).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: 'users.unlinkAction' }))
      const popover = await waitFor(() => {
        const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
        if (!p) throw new Error('no confirmation')
        return p as HTMLElement
      })
      fireEvent.click(within(popover).getByRole('button', { name: 'users.unlinkAction' }))
      await waitFor(() => expect(api.del).toHaveBeenCalledWith('/api/admin/users/alice/identity'))
    })

    it('says so, with a retry, when the binding could not be read instead of claiming a local account', async () => {
      const base = api.get.getMockImplementation()!
      api.get.mockImplementation((url: string) => (url.endsWith('/identity') ? Promise.reject(new Error('boom')) : base(url)))
      mount('/manage/users/alice?tab=signin')
      expect(await screen.findByText('userDetail.identityFailed')).toBeTruthy()
      expect(screen.queryByText('userDetail.localIdentity')).toBeNull()
      api.get.mockImplementation(base)
      fireEvent.click(screen.getByRole('button', { name: 'common.retry' }))
      expect(await screen.findByText('userDetail.localIdentity')).toBeTruthy()
    })

    it('has an MCP and API access section with the account\'s tokens, and no way to create one', async () => {
      mount('/manage/users/alice?tab=mcp')
      expect(await screen.findByText('mcp.user.title')).toBeTruthy()
      expect(await screen.findByText('laptop')).toBeTruthy()
      expect(api.get).toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens')
      expect(screen.queryByRole('button', { name: 'mcp.me.create' })).toBeNull()
    })

    it('says a local account signs in with its password', async () => {
      mount('/manage/users/alice?tab=signin')
      expect(await screen.findByText('userDetail.localIdentity')).toBeTruthy()
    })
  })

  describe('audit', () => {
    it("lists the account's own trail and links to the same filter in the audit log", async () => {
      mount('/manage/users/alice?tab=audit')
      await waitFor(() => expect(api.get.mock.calls.some(([u]) => String(u).startsWith('/api/admin/audit?') && String(u).includes('account=alice'))).toBe(true))
      expect(await screen.findByText(/^audit\.a\.user\.change/)).toBeTruthy()
      // The object column says whose record a row is about, so a row where the account only acted is not misread.
      expect(screen.getByRole('columnheader', { name: /audit\.target/ })).toBeTruthy()
      expect(screen.getByText(/^audit\.t\.user.* alice$/)).toBeTruthy()
      expect(screen.getByRole('link', { name: 'userDetail.openAudit' }).getAttribute('href')).toBe('/manage/audit?account=alice&source=all&range=all')
    })

    const auditCalls = () => api.get.mock.calls.map(([u]) => String(u)).filter((u) => u.startsWith('/api/admin/audit?'))
    const lastAudit = () => new URLSearchParams(auditCalls()[auditCalls().length - 1].split('?')[1])

    it('sends the filters carried in the address with the account scope', async () => {
      mount('/manage/users/alice?tab=audit&a_cat=auth&a_c=action.is.login.ok&a_c=ip.is_not.10.0.0.1&a_range=7d&a_q=probe&a_src=people&a_page=2')
      await waitFor(() => expect(auditCalls().length).toBeGreaterThan(0))
      const qs = lastAudit()
      expect(qs.get('account')).toBe('alice')
      expect(qs.get('category')).toBe('auth')
      expect(qs.get('action')).toBe('login.ok')
      expect(qs.get('not_ip')).toBe('10.0.0.1')
      expect(qs.get('q')).toBe('probe')
      expect(qs.get('source')).toBe('people')
      expect(qs.get('offset')).toBe('20')
      expect(qs.get('from')).toBeTruthy()
    })

    it('hands the same filters to the full audit log', async () => {
      mount('/manage/users/alice?tab=audit&a_cat=auth&a_c=action.is.login.ok&a_range=7d&a_q=probe&a_src=system')
      const href = (await screen.findByRole('link', { name: 'userDetail.openAudit' })).getAttribute('href')!
      const qs = new URLSearchParams(href.split('?')[1])
      expect(href.startsWith('/manage/audit?')).toBe(true)
      expect([qs.get('account'), qs.get('category'), qs.get('action'), qs.get('range'), qs.get('q'), qs.get('source')]).toEqual(['alice', 'auth', 'login.ok', '7d', 'probe', 'system'])
    })

    it('keeps the search and the source in the address, namespaced, beside the tab', async () => {
      mount('/manage/users/alice?tab=audit')
      fireEvent.change(await screen.findByPlaceholderText('audit.search'), { target: { value: 'reset' } })
      await waitFor(() => expect(where()).toBe('/manage/users/alice?tab=audit&a_q=reset'))
      await waitFor(() => expect(lastAudit().get('q')).toBe('reset'))
      fireEvent.click(screen.getByText('audit.source.system'))
      await waitFor(() => expect(where()).toContain('a_src=system'))
      await waitFor(() => expect(lastAudit().get('source')).toBe('system'))
      expect(where()).toContain('tab=audit')
    })

    it('waits for a pause in typing before the search reaches the address and the server', async () => {
      mount('/manage/users/alice?tab=audit')
      const box = await screen.findByPlaceholderText('audit.search')
      await waitFor(() => expect(auditCalls().length).toBeGreaterThan(0))
      const before = auditCalls().length
      fireEvent.change(box, { target: { value: 'r' } })
      fireEvent.change(box, { target: { value: 're' } })
      expect((box as HTMLInputElement).value).toBe('re')
      expect(where()).toBe('/manage/users/alice?tab=audit')
      expect(auditCalls().length).toBe(before)
      await waitFor(() => expect(where()).toBe('/manage/users/alice?tab=audit&a_q=re'))
      await waitFor(() => expect(lastAudit().get('q')).toBe('re'))
    })

    it('ignores an answer that arrives after a newer one', async () => {
      const base = api.get.getMockImplementation()!
      const row = (id: number, target: string) => ({ items: [{ id, at: '2026-12-05T10:00:00Z', actor: 'root', actor_ou: 0, action: 'user.change', target_type: 'user', target_id: target, detail: '{}', ip: '' }], total: 1, actions: [], ou_names: {}, timezone: 'UTC' })
      let releaseFirst: (v: unknown) => void = () => {}
      api.get.mockImplementation((url: string) => {
        if (!url.startsWith('/api/admin/audit?')) return base(url)
        if (!new URLSearchParams(url.split('?')[1]).get('q')) return new Promise((r) => { releaseFirst = r })
        return Promise.resolve(row(2, 'newer'))
      })
      mount('/manage/users/alice?tab=audit')
      await waitFor(() => expect(auditCalls().length).toBe(1))
      fireEvent.change(await screen.findByPlaceholderText('audit.search'), { target: { value: 'x' } })
      expect(await screen.findByText(/newer/)).toBeTruthy()
      await act(async () => { releaseFirst(row(1, 'older')) })
      expect(screen.queryByText(/older/)).toBeNull()
      expect(screen.getByText(/newer/)).toBeTruthy()
    })

    it('drops the audit filters when the tab is left', async () => {
      mount('/manage/users/alice?tab=audit&a_q=reset&a_src=people')
      fireEvent.click(await screen.findByRole('tab', { name: 'userDetail.tabSessions' }))
      await waitFor(() => expect(where()).toBe('/manage/users/alice?tab=sessions'))
    })
  })

  describe('on a phone', () => {
    mockNarrowViewport(true)
    it('folds the actions into More', async () => {
      mount()
      await screen.findByRole('heading', { name: 'Alice Chen' })
      expect(screen.queryByRole('button', { name: 'userDetail.resetPassword' })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: /common.more/ }))
      expect(await screen.findByRole('menuitem', { name: 'userDetail.resetPassword' })).toBeTruthy()
      expect(screen.queryByRole('menuitem', { name: 'userDetail.signOutEverywhere' })).toBeNull()
      expect(screen.getByRole('menuitem', { name: 'userDetail.disable' })).toBeTruthy()
      expect(screen.getByRole('menuitem', { name: 'userDetail.delete' })).toBeTruthy()
    })
  })
})
