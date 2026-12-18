import { App, ConfigProvider } from 'antd'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import McpPage from './McpPage'
import { findFailure } from '../../test/notifications'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', () => ({
  api,
  qs: (p: Record<string, unknown>) => {
    const sp = new URLSearchParams()
    for (const [k, v] of Object.entries(p)) if (v !== undefined && v !== null && v !== '') sp.set(k, String(v))
    const s = sp.toString()
    return s ? `?${s}` : ''
  },
  errText: () => 'Request failed',
  ApiError: class extends Error {},
}))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const res = <T,>(own: T | null, effective: T, source: number) => ({ own, effective, source_ou: source, inherited: own === null, available: true })
const tok = (over: Record<string, unknown>) => ({
  id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: { mcp: { level: 'read' } }, client_id: '', status: 'active',
  created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '', last_used_ip: '', revoked_at: '', revoked_by: '',
  ou: 7, ou_name: 'Research', ...over,
})
let settings: { enabled: boolean; path: string; public_url?: string; issuer?: string; issuer_insecure?: boolean }
let tokens: Record<string, unknown>[]
const tokenCalls = () => api.get.mock.calls.map(([u]) => String(u)).filter((u) => u.startsWith('/api/admin/mcp/tokens'))

function mount(path = '/manage/mcp') {
  const router = createMemoryRouter([{ path: '*', element: (
    <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary><McpPage /></AdminDraftBoundary></App></ConfigProvider>
  ) }], { initialEntries: [path] })
  render(<RouterProvider router={router} />)
  return router
}
const confirm = async (name: string) => {
  const popover = await waitFor(() => {
    const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
    if (!p) throw new Error('no confirmation open')
    return p as HTMLElement
  })
  fireEvent.click(within(popover).getByRole('button', { name }))
}

describe('McpPage', () => {
  beforeEach(() => {
    settings = { enabled: false, path: '/mcp' }
    tokens = [tok({ id: 1 }), tok({ id: 2, username: 'bob', name: 'cursor', status: 'revoked', ou_name: 'Default', ou: 1 })]
    api.get.mockReset().mockImplementation((url: string) => {
      if (url === '/api/admin/groups') return Promise.resolve({ groups: [{ id: 1, name: 'Default', is_default: true, members: 2 }, { id: 7, name: 'Research', parent_id: 1, members: 1 }] })
      if (url === '/api/admin/mcp/settings') return Promise.resolve(settings)
      if (url === '/api/admin/mcp/policy') return Promise.resolve({ ceiling_days: 365, groups: [
        { id: 1, name: 'Default', parent_id: 0, is_default: true, access: res('off', 'off', 1), token_max_days: res(90, 90, 1), live_tokens: 1 },
        { id: 7, name: 'Research', parent_id: 1, is_default: false, access: res('read', 'read', 7), token_max_days: res(null, 90, 1), live_tokens: 1 },
      ] })
      if (url.startsWith('/api/admin/mcp/tokens')) return Promise.resolve({ tokens, total: tokens.length })
      return Promise.resolve({})
    })
    api.put.mockReset().mockImplementation((_u: string, body: { enabled: boolean }) => Promise.resolve({ enabled: body.enabled, path: '/mcp' }))
    api.del.mockReset().mockResolvedValue({ ok: true })
  })

  describe('portal-wide', () => {
    it('shows the switch, the absolute address with a copy button, and every account token', async () => {
      mount()
      const address = (await screen.findByDisplayValue(`${window.location.origin}/mcp`)) as HTMLInputElement
      expect(address.readOnly).toBe(true)
      expect(screen.getByRole('button', { name: 'common.copy' })).toBeTruthy()
      expect(screen.getByRole('switch', { name: 'mcp.page.enabled' }).getAttribute('aria-checked')).toBe('false')
      expect(await screen.findByText('laptop')).toBeTruthy()
      expect(screen.getByText('cursor')).toBeTruthy()
      // Holder and unit are in the list; a value never is.
      expect(screen.getByRole('link', { name: 'alice' }).getAttribute('href')).toBe('/manage/users/alice')
      expect(screen.getAllByText('Research').length).toBeGreaterThan(0)
      expect(document.body.textContent).not.toMatch(/rpm_[A-Za-z0-9]{20,}/)
    })

    it('builds the address from the public URL when one is set, and says so', async () => {
      settings = { enabled: false, path: '/mcp', public_url: 'https://portal.example.com' }
      mount()
      expect(await screen.findByDisplayValue('https://portal.example.com/mcp')).toBeTruthy()
      expect(screen.getByText(/mcp.page.endpointFromPublicUrl/)).toBeTruthy()
      expect(screen.queryByText(/mcp.page.endpointFromOrigin/)).toBeNull()
    })

    it('falls back to the address in use when no public URL is set, and says so', async () => {
      mount()
      expect(await screen.findByDisplayValue(`${window.location.origin}/mcp`)).toBeTruthy()
      expect(screen.getByText(/mcp.page.endpointFromOrigin/)).toBeTruthy()
    })

    it('warns the administrator to set the public URL when apps would be sent to a plain http address', async () => {
      settings = { enabled: true, path: '/mcp', issuer: 'http://portal.example.com', issuer_insecure: true }
      mount()
      expect(await screen.findByText(/mcp.page.insecureIssuer/)).toBeTruthy()
    })

    it('says nothing when the address apps are sent to is secure', async () => {
      settings = { enabled: true, path: '/mcp', public_url: 'https://portal.example.com', issuer: 'https://portal.example.com', issuer_insecure: false }
      mount()
      expect(await screen.findByDisplayValue('https://portal.example.com/mcp')).toBeTruthy()
      expect(screen.queryByText(/mcp.page.insecureIssuer/)).toBeNull()
    })

    it('keeps the filters and the page in the address, and reads them back from it', async () => {
      const router = mount()
      await screen.findByText('laptop')
      fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.col.kind' }))
      fireEvent.click(await screen.findByTitle('mcp.kind.oauth'))
      fireEvent.click(screen.getByRole('checkbox', { name: 'mcp.page.activeOnly' }))
      await waitFor(() => expect(router.state.location.search).toContain('kind=oauth'))
      expect(router.state.location.search).toContain('active=1')
      fireEvent.change(screen.getByRole('textbox', { name: 'mcp.page.filterAccount' }), { target: { value: 'ali' } })
      await waitFor(() => expect(new URLSearchParams(router.state.location.search).get('q')).toBe('ali'))
      cleanup()
      api.get.mockClear()
      mount('/manage/mcp?q=bob&kind=personal&use=never&unit=7&active=1&page=2')
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('account=bob') && u.includes('kind=personal') && u.includes('never_used=1') && u.includes('ou=7') && u.includes('active=1') && u.includes('offset=20'))).toBe(true))
      expect((screen.getByRole('textbox', { name: 'mcp.page.filterAccount' }) as HTMLInputElement).value).toBe('bob')
    })

    it('does not ask the server on every keystroke of the search', async () => {
      mount()
      await screen.findByText('laptop')
      const before = tokenCalls().length
      const box = screen.getByRole('textbox', { name: 'mcp.page.filterAccount' })
      fireEvent.change(box, { target: { value: 'a' } })
      fireEvent.change(box, { target: { value: 'al' } })
      fireEvent.change(box, { target: { value: 'ali' } })
      expect(tokenCalls().length).toBe(before)
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('account=ali'))).toBe(true))
      expect(tokenCalls().some((u) => u.includes('account=al&') || u.endsWith('account=al'))).toBe(false)
    })

    it('turns MCP on with one save and no confirmation', async () => {
      mount()
      fireEvent.click(await screen.findByRole('switch', { name: 'mcp.page.enabled' }))
      fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/settings', { enabled: true }))
      expect(document.querySelector('.ant-modal-confirm')).toBeNull()
    })

    it('asks before turning MCP off, naming what stops', async () => {
      settings.enabled = true
      mount()
      fireEvent.click(await screen.findByRole('switch', { name: 'mcp.page.enabled' }))
      fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
      expect(await screen.findByText('mcp.page.offConsequence')).toBeTruthy()
      expect(api.put).not.toHaveBeenCalled()
      fireEvent.click(screen.getByRole('button', { name: 'mcp.page.offAction' }))
      await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/settings', { enabled: false }))
    })

    it('filters by account, unit, kind and last use on the server', async () => {
      mount()
      await screen.findByText('laptop')
      fireEvent.change(screen.getByRole('textbox', { name: 'mcp.page.filterAccount' }), { target: { value: 'ali' } })
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('account=ali'))).toBe(true))
      fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.col.ou' }))
      fireEvent.click(await screen.findByTitle('Research'))
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('account=ali') && u.includes('ou=7'))).toBe(true))
      fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.col.kind' }))
      fireEvent.click(await screen.findByTitle('mcp.kind.oauth'))
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('kind=oauth'))).toBe(true))
      fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.col.lastUsed' }))
      fireEvent.click(await screen.findByTitle('mcp.page.useNever'))
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('never_used=1'))).toBe(true))
      fireEvent.click(screen.getByRole('checkbox', { name: 'mcp.page.activeOnly' }))
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('active=1'))).toBe(true))
    })

    it('sends "not used for N days" as a cut-off date', async () => {
      mount()
      await screen.findByText('laptop')
      fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.col.lastUsed' }))
      fireEvent.click(await screen.findByTitle('mcp.page.use30'))
      await waitFor(() => expect(tokenCalls().some((u) => /last_used_before=\d{4}-\d{2}-\d{2}T/.test(decodeURIComponent(u)))).toBe(true))
    })

    it('says the filters are why the list is empty, and clears them', async () => {
      mount()
      await screen.findByText('laptop')
      tokens = []
      fireEvent.click(screen.getByRole('checkbox', { name: 'mcp.page.activeOnly' }))
      expect(await screen.findByText('table.noMatches')).toBeTruthy()
      tokens = [tok({ id: 1 })]
      fireEvent.click(screen.getByRole('button', { name: 'table.clearFilters' }))
      expect(await screen.findByText('laptop')).toBeTruthy()
    })

    it('revokes a token through its holder\'s admin endpoint and reloads the list', async () => {
      mount()
      await screen.findByText('laptop')
      const before = tokenCalls().length
      fireEvent.click(screen.getByRole('button', { name: 'mcp.revoke laptop' }))
      await confirm('mcp.revokeAction')
      await waitFor(() => expect(api.del).toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens/1'))
      await waitFor(() => expect(tokenCalls().length).toBeGreaterThan(before))
      // Already ended: nothing to revoke.
      expect(screen.queryByRole('button', { name: 'mcp.revoke cursor' })).toBeNull()
    })

    it('reports a failed revoke', async () => {
      api.del.mockRejectedValue(new Error('offline'))
      mount()
      await screen.findByText('laptop')
      fireEvent.click(screen.getByRole('button', { name: 'mcp.revoke laptop' }))
      await confirm('mcp.revokeAction')
      expect(await findFailure('Request failed')).toBeTruthy()
    })
  })

  describe('in a unit', () => {
    it('shows that unit\'s policy and only the tokens of the unit and below', async () => {
      mount('/manage/mcp?scope=ou&ou=7')
      expect(await screen.findByText('mcp.policy.title')).toBeTruthy()
      expect(screen.queryByRole('switch', { name: 'mcp.page.enabled' })).toBeNull()
      await waitFor(() => expect(tokenCalls().some((u) => u.includes('ou=7'))).toBe(true))
      // The unit is the rail's choice: no unit filter in the list.
      expect(screen.queryByRole('combobox', { name: 'mcp.col.ou' })).toBeNull()
    })
  })
})
