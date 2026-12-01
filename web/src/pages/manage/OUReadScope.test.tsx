import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import OUReadScope from './OUReadScope'

const get = vi.hoisted(() => vi.fn())
vi.mock('../../api/client', () => ({ api: { get } }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }),
}))

const listing = {
  versions: [
    { name: 'default', label: 'Internal', visibility: 'all' },
    { name: 'client', label: 'Client', visibility: 'owner' },
  ],
  groups: [{ principal: 'g:1', name: 'Default' }, { principal: 'g:2', name: 'Clients' }, { principal: 'g:3', name: 'Acme' }],
  ou_effective: { 1: { versions: [], source_ou: 0 }, 2: { versions: ['client'], source_ou: 2 }, 3: { versions: ['client'], source_ou: 2 } },
}

describe('OUReadScope', () => {
  beforeEach(() => get.mockReset().mockResolvedValue(listing))

  it('says an unrestricted unit reads every report, without listing grants that do not apply to it', async () => {
    render(<OUReadScope ouId={1} restricted={false} />)
    expect(await screen.findByText('ou.readAllNow')).toBeTruthy()
    expect(screen.queryByText('Client')).toBeNull()
  })

  it('lists the inherited versions with their audience and names the unit they come from', async () => {
    render(<OUReadScope ouId={3} restricted />)
    expect(await screen.findByText('Client')).toBeTruthy()
    expect(screen.getByText(/versions\.visOwner/)).toBeTruthy()
    expect(screen.getByText(/ou\.readVersionsFrom:\{"ou":"Clients"\}/)).toBeTruthy()
  })

  it('says the unit’s own grant is its own', async () => {
    render(<OUReadScope ouId={2} restricted />)
    expect(await screen.findByText(/ou\.readVersionsOwn/)).toBeTruthy()
  })

  it('warns when a restricted unit is granted nothing', async () => {
    get.mockResolvedValue({ ...listing, ou_effective: { 2: { versions: [], source_ou: 0 } } })
    render(<OUReadScope ouId={2} restricted />)
    expect(await screen.findByText('ou.readVersionsNone')).toBeTruthy()
  })
})
