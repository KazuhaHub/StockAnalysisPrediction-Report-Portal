import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import AccessSummary, { type AccessView } from './AccessSummary'

const post = vi.hoisted(() => vi.fn())
vi.mock('../../api/client', () => ({ api: { post }, errText: () => 'err' }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }),
}))

const base = (): AccessView => ({
  username: 'reader', role: 'user', active: true,
  ou: { id: 1, name: 'Default', inherited: true },
  manage: false, edit_report: false,
  read: { scope: 'all', reason: 'unrestricted', restricted_by: { id: 0, name: '' },
    versions: [{ name: 'default', label: 'Internal', visibility: 'all' }, { name: 'client', label: 'Client', visibility: 'owner' }],
    grant_ou: { id: 0, name: '' } },
  run: { allowed: false, targets: null, quota: null },
  export: { allowed: false, unlimited: false, source_ou: { id: 0, name: '' } },
  apps: [
    { key: 'builtin:batch', kind: 'builtin', name: 'batch', open: true, source_ou: { id: 0, name: '' } },
    { key: 'builtin:quotes', kind: 'builtin', name: 'quotes', open: true, source_ou: { id: 0, name: '' } },
    { key: 'platform:x', kind: 'platform', name: 'Market monitor', open: false, source_ou: { id: 0, name: '' } },
  ],
})

describe('AccessSummary', () => {
  beforeEach(() => post.mockReset())

  it('previews the draft role and OU, and says an internal reader reads everything and runs nothing', async () => {
    post.mockResolvedValue(base())
    render(<AccessSummary username="reader" role="user" primaryGroup={undefined} />)
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/admin/users/access-preview',
      { username: 'reader', role: 'user', primary_group: 0 }))
    expect(await screen.findByText(/access\.readAllUnrestricted/)).toBeTruthy()
    expect(screen.getByText('Internal')).toBeTruthy()
    expect(screen.getByText('Client')).toBeTruthy()
    expect(screen.getByText('access.runNone')).toBeTruthy()
  })

  it('hides a built-in app the role cannot open and counts the closed ones', async () => {
    post.mockResolvedValue(base())
    render(<AccessSummary role="user" />)
    expect(await screen.findByText('nav.quotes')).toBeTruthy()
    // Batch needs run_batch, which a plain user lacks, even though the OU leaves it open.
    expect(screen.queryByText('nav.batch')).toBeNull()
    expect(screen.getByText(/access\.appsClosed:\{"count":1\}/)).toBeTruthy()
  })

  it('names the restricting OU, the grant source, and each version’s audience', async () => {
    const v = base()
    v.read = { scope: 'granted', reason: 'ou', restricted_by: { id: 7, name: 'Clients' },
      versions: [{ name: 'client', label: 'Client', visibility: 'owner' }], grant_source: 'ou', grant_ou: { id: 7, name: 'Clients' } }
    v.role = 'operator'
    v.run = { allowed: true, targets: [{ id: 3, name: 'Daily brief', surfaces: '' }], quota: { limit: 2, period: 'day' } }
    post.mockResolvedValue(v)
    render(<AccessSummary role="operator" primaryGroup={7} />)
    expect(await screen.findByText(/access\.restrictedByOU:\{"ou":"Clients"\}/)).toBeTruthy()
    expect(screen.getByText(/access\.grantFromOU:\{"ou":"Clients"\}/)).toBeTruthy()
    expect(screen.getByText(/versions\.visOwner/)).toBeTruthy()
    expect(screen.getByText(/Daily brief/)).toBeTruthy()
    expect(screen.getByText(/access\.quota/)).toBeTruthy()
  })

  it('says plainly when a restricted account is granted nothing', async () => {
    const v = base()
    v.read = { scope: 'granted', reason: 'ou', restricted_by: { id: 7, name: 'Clients' }, versions: [], grant_source: 'none', grant_ou: { id: 0, name: '' } }
    post.mockResolvedValue(v)
    render(<AccessSummary role="user" primaryGroup={7} />)
    expect(await screen.findByText('access.grantNone')).toBeTruthy()
  })
})
