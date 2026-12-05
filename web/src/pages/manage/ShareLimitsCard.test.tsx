import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import ShareLimitsCard from './ShareLimitsCard'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('../../api/client', () => ({ api, errText: String, ApiError: class extends Error {} }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: Record<string, unknown>) => (v ? `${key} ${JSON.stringify(v)}` : key) }) }))

const KEYS = ['share_open_per_ip_min', 'share_open_per_link_min', 'share_passcode_fail_max', 'share_passcode_lock_min', 'share_create_per_hour', 'share_live_cap', 'share_retention_days', 'share_max_lifetime_days']
const limits = Object.fromEntries(KEYS.map((k, i) => [k, 10 + i]))
const defaults = Object.fromEntries(KEYS.map((k, i) => [k, 20 + i]))
const ranges = Object.fromEntries(KEYS.map((k) => [k, [1, 500]]))

function mount() {
  const router = createMemoryRouter([{ path: '*', element: <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary><ShareLimitsCard /></AdminDraftBoundary></App></ConfigProvider> }], { initialEntries: ['/manage/shares'] })
  render(<RouterProvider router={router} />)
}
beforeEach(() => {
  api.get.mockReset().mockResolvedValue({ limits, defaults, ranges, no_limit: -1 })
  api.put.mockReset().mockResolvedValue({ limits, defaults, ranges, no_limit: -1, exceeding: 3 })
})

describe('the share limits', () => {
  it('is closed until opened, then shows all eight limits with their defaults and ranges', async () => {
    mount()
    const header = await screen.findByRole('button', { name: /share\.limits\.title/ })
    expect(header.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(header)
    for (const key of KEYS) expect(await screen.findByText(`share.limit.${key}`)).toBeTruthy()
    expect(screen.getAllByText(/share\.limits\.range \{"def":2\d,"lo":1,"hi":500\}/).length).toBe(8)
  })

  it('saves only when changed, and links to the links that now run past the ceiling', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /share\.limits\.title/ }))
    await screen.findByText('share.limit.share_live_cap')
    expect(screen.queryByRole('button', { name: 'common.save' })).toBeNull()
    fireEvent.click(screen.getByRole('checkbox', { name: 'share.limits.noLimit' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    expect(api.put.mock.calls[0][1].limits.share_max_lifetime_days).toBe(-1)
    expect(await screen.findByText(/share\.limits\.exceeding \{"count":3/)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'share.limits.exceedingNever' }).getAttribute('href')).toBe('/manage/shares?scope=global&no_expiry=1')
    expect(screen.getByRole('link', { name: 'share.limits.exceedingDated' }).getAttribute('href')).toMatch(/^\/manage\/shares\?scope=global&expires_from=\d{4}-\d{2}-\d{2}$/)
  })
})
