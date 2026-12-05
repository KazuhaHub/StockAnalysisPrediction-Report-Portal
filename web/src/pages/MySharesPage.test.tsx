import { App, ConfigProvider } from 'antd'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import MySharesPage from './MySharesPage'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), put: vi.fn(), del: vi.fn() }))
vi.mock('../api/client', () => ({ api, errText: String, ApiError: class extends Error {} }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: Record<string, unknown>) => (v ? `${key} ${JSON.stringify(v)}` : key), i18n: { language: 'en-US' } }) }))

const row = (id: number, title: string | undefined, state: string) => ({
  id, report_id: id, title, created_at: '2026-11-01T00:00:00Z', expires_at: '2027-01-01T00:00:00Z', revoked_at: null,
  has_passcode: false, locked: false, views: 0, last_opened_at: null, state,
})

function mount() {
  render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><MySharesPage /></App></ConfigProvider></MemoryRouter>)
}

beforeEach(() => {
  Object.values(api).forEach((m) => m.mockReset())
  api.get.mockImplementation((url: string) => url === '/api/shares/policy'
    ? Promise.resolve({ allowed: true, max_days: 30 })
    : Promise.resolve({ shares: [row(1, 'Alpha', 'live'), row(2, 'Beta', 'revoked'), row(3, undefined, 'withdrawn')] }))
})

describe('My shares', () => {
  it('opens on the live links, and a switch shows the ended ones', async () => {
    mount()
    await screen.findByText('Alpha')
    expect(screen.queryByText('Beta')).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: 'share.switch.ended' }))
    expect(await screen.findByText('Beta')).toBeTruthy()
    expect(screen.queryByText('Alpha')).toBeNull()
  })

  it('has Revoke and Edit but no Delete and no filter panel', async () => {
    mount()
    await screen.findByText('Alpha')
    expect(screen.getAllByRole('button', { name: 'share.revoke' }).length).toBeGreaterThan(0)
    fireEvent.click(screen.getAllByRole('button', { name: 'share.more' })[0])
    expect(await screen.findByText('share.edit')).toBeTruthy()
    expect(screen.queryByText('share.delete')).toBeNull()
    expect(screen.queryByRole('button', { name: /audit\.filters/ })).toBeNull()
  })

  it('labels the actions on a phone card, so Revoke gets a line of its own instead of the title\'s corner', async () => {
    // The card's top corner holds one icon (CardTable's unlabelled trailing column); Revoke and the
    // menu are wider than that and would cover the report title.
    mount()
    await screen.findByText('Alpha')
    const cell = screen.getAllByRole('button', { name: 'share.revoke' })[0].closest('td')
    expect(cell?.getAttribute('data-label')).toBe('table.actions')
  })

  it('names a link whose report the person can no longer read, without its title', async () => {
    mount()
    expect(await screen.findByText('share.reportUnavailable')).toBeTruthy()
  })

  it('revokes through the reader\'s own endpoint', async () => {
    api.post.mockResolvedValue({})
    mount()
    await screen.findByText('Alpha')
    fireEvent.click(screen.getAllByRole('button', { name: 'share.revoke' })[0])
    fireEvent.click(await screen.findByRole('button', { name: 'share.revokeAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/shares/1/revoke'))
  })

  it('keeps Edit disabled until the policy has answered, and says so when it cannot', async () => {
    let answer: (v: unknown) => void = () => {}
    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? new Promise((r) => { answer = r })
      : Promise.resolve({ shares: [row(1, 'Alpha', 'live')] }))
    const { unmount } = render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><MySharesPage /></App></ConfigProvider></MemoryRouter>)
    await screen.findByText('Alpha')
    fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
    const item = (await screen.findByText('share.edit')).closest('li') as HTMLElement
    expect(item.getAttribute('aria-disabled')).toBe('true')
    await act(async () => { answer({ allowed: true, max_days: 30 }) })
    await waitFor(() => expect(item.getAttribute('aria-disabled')).not.toBe('true'))
    unmount()

    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? Promise.reject(new Error('down'))
      : Promise.resolve({ shares: [row(1, 'Alpha', 'live')] }))
    mount()
    await screen.findByText('Alpha')
    expect(await screen.findByText('share.limitUnknown')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
    expect(((await screen.findByText('share.edit')).closest('li') as HTMLElement).getAttribute('aria-disabled')).toBe('true')
  })
})
