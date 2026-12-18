import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter } from 'react-router'
import McpAccountAccessPanel from './McpAccountAccessPanel'
import { findFailure } from '../test/notifications'

const { apiMock } = vi.hoisted(() => ({ apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn() } }))
vi.mock('../api/client', () => ({ api: apiMock, errText: () => 'Request failed', ApiError: class extends Error {} }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const result = <T,>(own: T | null, effective: T, source: number) => ({ own, effective, source_ou: source, inherited: own === null, available: true })
const tree = { ceiling_days: 365, groups: [
  { id: 1, name: 'Default', parent_id: 0, is_default: true, access: result('off', 'off', 1), token_max_days: result(90, 90, 1), live_tokens: 0 },
  { id: 7, name: 'Research Desk', parent_id: 1, is_default: false, access: result('account', 'account', 7), token_max_days: result(null, 90, 1), live_tokens: 2 },
  { id: 8, name: 'Analysts', parent_id: 7, is_default: false, access: result(null, 'account', 7), token_max_days: result(null, 90, 1), live_tokens: 0 },
] }
const tok = (over: Record<string, unknown>) => ({
  id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: { mcp: { level: 'read' } }, client_id: '', status: 'active',
  created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '2026-12-05T10:00:00Z', last_used_ip: '198.51.100.9',
  revoked_at: '', revoked_by: '', ...over,
})
let own: Record<string, unknown>
const mount = () => render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpAccountAccessPanel account="alice" /></App></ConfigProvider></MemoryRouter>)
const confirm = async (name: string) => {
  const popover = await waitFor(() => {
    const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
    if (!p) throw new Error('no confirmation open')
    return p as HTMLElement
  })
  fireEvent.click(within(popover).getByRole('button', { name }))
}

describe('McpAccountAccessPanel', () => {
  beforeEach(() => {
    own = { username: 'alice', enabled: true, policy: { access: 'account', max_days: 90, ou: 8 }, tokens: [tok({ id: 1 }), tok({ id: 2, name: 'old', status: 'revoked', revoked_at: '2026-12-02T00:00:00Z', revoked_by: 'alice' })] }
    apiMock.get.mockReset().mockImplementation((url: string) => Promise.resolve(url === '/api/admin/mcp/policy' ? tree : own))
    apiMock.post.mockReset().mockResolvedValue({ ok: true, revoked: 1 })
    apiMock.del.mockReset().mockResolvedValue({ ok: true })
  })

  it('shows the effective level and the unit it is inherited from, with the token list', async () => {
    mount()
    expect(await screen.findByText('mcp.level.account')).toBeTruthy()
    // The account sits in Analysts, which sets nothing; the level is Research Desk's.
    const source = screen.getByRole('link', { name: /mcp.user.source:.*Research Desk/ })
    expect(source.getAttribute('href')).toBe('/manage/mcp?scope=ou&ou=7')
    expect(screen.getByText('laptop')).toBeTruthy()
    expect(screen.getByText('old')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens')
  })

  it('shows the sign-in methods the account\'s unit allows, and a suspended token with its status', async () => {
    own.policy = { access: 'account', max_days: 90, auth_methods: 'oauth', ou: 8 }
    own.tokens = [tok({ id: 1, status: 'suspended', effective: {} })]
    mount()
    expect(await screen.findByText('mcp.authMethods.oauth')).toBeTruthy()
    expect(screen.getByText('mcp.status.suspended')).toBeTruthy()
    // A suspended token can still be revoked.
    expect(screen.getByRole('button', { name: 'mcp.revoke laptop' })).toBeTruthy()
  })

  it('never offers to create a token and never shows a value', async () => {
    mount()
    await screen.findByText('laptop')
    expect(screen.queryByRole('button', { name: 'mcp.me.create' })).toBeNull()
    expect(document.body.textContent).not.toMatch(/rpm_[A-Za-z0-9]{20,}/)
    expect(screen.getAllByText('rpm_ab12…').length).toBe(2)
  })

  it('revokes one token through the account\'s admin endpoint, after confirmation', async () => {
    mount()
    await screen.findByText('laptop')
    fireEvent.click(screen.getByRole('button', { name: 'mcp.revoke laptop' }))
    expect(apiMock.del).not.toHaveBeenCalled()
    await confirm('mcp.revokeAction')
    await waitFor(() => expect(apiMock.del).toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens/1'))
    await waitFor(() => expect(apiMock.get.mock.calls.filter(([u]) => String(u).endsWith('/mcp/tokens')).length).toBe(2))
    // A token that already ended has nothing left to revoke.
    expect(screen.queryByRole('button', { name: 'mcp.revoke old' })).toBeNull()
  })

  it('revokes every token of the account at once', async () => {
    mount()
    await screen.findByText('laptop')
    fireEvent.click(screen.getByRole('button', { name: 'mcp.user.revokeAll' }))
    await confirm('mcp.user.revokeAllAction')
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/admin/users/alice/mcp/tokens/revoke', {}))
  })

  it('disables revoke-all when nothing is live', async () => {
    own.tokens = [tok({ id: 2, status: 'revoked' })]
    mount()
    await screen.findByText('laptop')
    expect((screen.getByRole('button', { name: 'mcp.user.revokeAll' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('shows the MCP and API levels apart, and says when the API switch is off', async () => {
    own.api_enabled = false
    own.policy = { access: 'read', api_access: 'account', max_days: 90, ou: 8 }
    mount()
    expect(await screen.findByText('mcp.user.mcpLevel')).toBeTruthy()
    expect(screen.getByText('mcp.user.apiLevel')).toBeTruthy()
    const row = (label: string) => screen.getByText(label).closest('tr, .ant-descriptions-row, .ant-descriptions-item')?.textContent ?? ''
    expect(row('mcp.user.mcpLevel')).toContain('mcp.level.read')
    expect(row('mcp.user.apiLevel')).toContain('mcp.level.account')
    expect(screen.getByText('mcp.user.apiPortalOff')).toBeTruthy()
    expect(screen.queryByText('mcp.user.portalOff')).toBeNull()
  })

  it('says when the whole portal has MCP off, and still lists the tokens', async () => {
    own.enabled = false
    mount()
    expect(await screen.findByText('mcp.user.portalOff')).toBeTruthy()
    expect(screen.getByText('laptop')).toBeTruthy()
  })

  it('still shows the level when the unit tree could not be read', async () => {
    apiMock.get.mockImplementation((url: string) => (url === '/api/admin/mcp/policy' ? Promise.reject(new Error('x')) : Promise.resolve(own)))
    mount()
    expect(await screen.findByText('mcp.level.account')).toBeTruthy()
    expect(screen.queryByRole('link', { name: /mcp.user.source/ })).toBeNull()
  })

  it('says so, with a retry, when the tokens cannot be read', async () => {
    apiMock.get.mockImplementation((url: string) => (url === '/api/admin/mcp/policy' ? Promise.resolve(tree) : Promise.reject(new Error('boom'))))
    mount()
    expect(await screen.findByText('mcp.loadFailed')).toBeTruthy()
    apiMock.get.mockImplementation((url: string) => Promise.resolve(url === '/api/admin/mcp/policy' ? tree : own))
    fireEvent.click(screen.getByRole('button', { name: /common.retry/ }))
    expect(await screen.findByText('laptop')).toBeTruthy()
  })

  it('reports a failed revoke and keeps the list', async () => {
    apiMock.del.mockRejectedValue(new Error('offline'))
    mount()
    await screen.findByText('laptop')
    fireEvent.click(screen.getByRole('button', { name: 'mcp.revoke laptop' }))
    await confirm('mcp.revokeAction')
    expect(await findFailure('Request failed')).toBeTruthy()
    expect(screen.getByText('laptop')).toBeTruthy()
  })
})
