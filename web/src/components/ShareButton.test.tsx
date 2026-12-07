import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ShareButton from './ShareButton'
import { mockWideViewport } from '../test/wide'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), put: vi.fn(), del: vi.fn() }))
const gates = vi.hoisted(() => ({ admin: false }))
vi.mock('../api/client', () => ({ api, errText: String, ApiError: class extends Error {} }))
vi.mock('../auth', () => ({ useAuth: () => ({ admin: gates.admin }) }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: Record<string, unknown>) => (v ? `${key} ${JSON.stringify(v)}` : key), i18n: { language: 'en-US' } }) }))

function policy(p: { allowed: boolean; max_days: number }) {
  api.get.mockImplementation((url: string) => {
    if (url === '/api/shares/policy') return Promise.resolve(p)
    return Promise.resolve({ shares: [] })
  })
}
function mount() {
  render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><ShareButton reportId={9} /></App></ConfigProvider></MemoryRouter>)
}
const open = async () => fireEvent.click(await screen.findByRole('button', { name: /share\.button/ }))

beforeEach(() => {
  Object.values(api).forEach((m) => m.mockReset())
  gates.admin = false
  api.post.mockResolvedValue({ id: 5, token: 'tok-123', expires_at: '2026-12-31T00:00:00Z' })
})

describe('the Share button', () => {
  it('is not offered when the policy does not allow sharing', async () => {
    policy({ allowed: false, max_days: 30 })
    mount()
    await waitFor(() => expect(api.get).toHaveBeenCalledWith('/api/shares/policy'))
    expect(screen.queryByRole('button', { name: /share\.button/ })).toBeNull()
  })

  it('offers Never only when there is no limit', async () => {
    policy({ allowed: true, max_days: 30 })
    mount()
    await open()
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'share.lifetime.label' }))
    expect(await screen.findAllByText(/share\.lifetime\.days/)).toBeTruthy()
    expect(screen.queryByText('share.lifetime.never')).toBeNull()
  })

  it('offers Never when the maximum is -1', async () => {
    policy({ allowed: true, max_days: -1 })
    mount()
    await open()
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'share.lifetime.label' }))
    expect((await screen.findAllByText('share.lifetime.never')).length).toBeGreaterThan(0)
  })

  it('shows the link once, with the sentence that it cannot be shown again, and never again after Done', async () => {
    policy({ allowed: true, max_days: 30 })
    mount()
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'share.create' }))
    const url = (await screen.findByLabelText('share.created.url')) as HTMLInputElement
    expect(url.value).toBe(`${window.location.origin}/s#tok-123`)
    expect(screen.getByText('share.created.once')).toBeTruthy()
    // The request carried the report, a lifetime and the generated passcode.
    const body = api.post.mock.calls[0][1]
    expect(api.post.mock.calls[0][0]).toBe('/api/shares')
    expect(body.report_id).toBe(9)
    expect(body.days).toBe(7)
    expect(typeof body.passcode).toBe('string')
    expect(body.passcode).toHaveLength(10)
    // Creating another starts a fresh form and the old address is gone.
    fireEvent.click(screen.getByRole('button', { name: 'share.created.another' }))
    await screen.findByRole('button', { name: 'share.create' })
    expect(screen.queryByDisplayValue(/tok-123/)).toBeNull()
  })

  it('sends no passcode when the person chooses none', async () => {
    policy({ allowed: true, max_days: 30 })
    mount()
    await open()
    fireEvent.click(await screen.findByLabelText('share.passcodeNone'))
    fireEvent.click(screen.getByRole('button', { name: 'share.create' }))
    await screen.findByLabelText('share.created.url')
    expect('passcode' in api.post.mock.calls[0][1]).toBe(false)
  })

  it('lists the caller\'s links for this report with their state', async () => {
    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? Promise.resolve({ allowed: true, max_days: 30 })
      : Promise.resolve({ shares: [{ id: 1, report_id: 9, created_at: '2026-11-01T00:00:00Z', expires_at: '2027-01-01T00:00:00Z', revoked_at: null, has_passcode: true, locked: true, views: 3, last_opened_at: null, state: 'live' }] }))
    mount()
    await open()
    expect(await screen.findByText('share.state.live')).toBeTruthy()
    expect(screen.getByLabelText('share.locked')).toBeTruthy()
    expect(api.get).toHaveBeenCalledWith('/api/shares?report_id=9')
    // In the popover Revoke sits in the menu, so the link keeps to one line in a narrow panel.
    expect(screen.queryByRole('button', { name: 'share.revoke' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
    fireEvent.click(await screen.findByText('share.revoke'))
    fireEvent.click(await screen.findByRole('button', { name: 'share.revokeAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/shares/1/revoke'))
  })

  it('shows an administrator everyone\'s links for the report, with a way into the console', async () => {
    gates.admin = true
    policy({ allowed: true, max_days: -1 })
    mount()
    await open()
    const manage = await screen.findByRole('link', { name: 'share.links.manageAll' })
    expect(manage.getAttribute('href')).toBe('/manage/shares?report_id=9&state=all')
    expect(api.get.mock.calls.some(([u]) => String(u).startsWith('/api/admin/shares?report_id=9'))).toBe(true)
  })

  it('words an ended link as ended, not as "expires" in the past', async () => {
    const base = { report_id: 9, created_at: '2026-11-01T00:00:00Z', has_passcode: false, locked: false, views: 0, last_opened_at: null }
    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? Promise.resolve({ allowed: true, max_days: 30 })
      : Promise.resolve({ shares: [
          { ...base, id: 1, expires_at: '2026-11-10T00:00:00Z', revoked_at: null, state: 'expired' },
          { ...base, id: 2, expires_at: '2027-01-01T00:00:00Z', revoked_at: '2026-11-05T00:00:00Z', state: 'revoked' },
        ] }))
    mount()
    await open()
    expect(await screen.findByText(/share\.expiredAgo/)).toBeTruthy()
    expect(screen.getByText(/share\.revokedAgo/)).toBeTruthy()
    expect(screen.queryByText(/share\.expiresIn/)).toBeNull()
  })

  it('shows the whole link, wrapping, and says which value it copied', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    policy({ allowed: true, max_days: 30 })
    mount()
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'share.create' }))
    // A one-line input scrolls to the end of a long address and hides its start; the link wraps instead.
    const url = await screen.findByLabelText('share.created.url')
    expect(url.tagName).toBe('TEXTAREA')
    fireEvent.click(screen.getByRole('button', { name: 'share.copyPasscode' }))
    expect(await screen.findByText('share.copiedPasscode')).toBeTruthy()
    expect(writeText).toHaveBeenCalledWith(api.post.mock.calls[0][1].passcode)
    fireEvent.click(screen.getByRole('button', { name: 'share.copyLink' }))
    expect(await screen.findByText('share.copied')).toBeTruthy()
    expect(writeText).toHaveBeenLastCalledWith(`${window.location.origin}/s#tok-123`)
  })

  it('stacks the edit dialog above the popover it was opened from', async () => {
    api.get.mockImplementation((url: string) => url === '/api/shares/policy'
      ? Promise.resolve({ allowed: true, max_days: 30 })
      : Promise.resolve({ shares: [{ id: 1, report_id: 9, created_at: '2026-11-01T00:00:00Z', expires_at: '2027-01-01T00:00:00Z', revoked_at: null, has_passcode: true, locked: false, views: 0, last_opened_at: null, state: 'live' }] }))
    mount()
    await open()
    fireEvent.click(await screen.findByRole('button', { name: 'share.more' }))
    fireEvent.click(await screen.findByText('share.edit'))
    await screen.findByText('share.editTitle')
    // antd draws a popover at z-index 1030 and a modal at 1000, so the dialog opened from the popover sat
    // under it with its OK button covered. The dialog must sit above every popup layer of the page.
    const wrap = document.querySelector('.ant-modal-wrap') as HTMLElement
    expect(Number(wrap.style.zIndex)).toBeGreaterThan(1030)
  })

  describe('on a desktop, where it is a popover', () => {
    mockWideViewport()
    it('keeps the popover, and a link just created, through a revoke confirmation', async () => {
      const live = { id: 1, report_id: 9, created_at: '2026-11-01T00:00:00Z', expires_at: '2027-01-01T00:00:00Z', revoked_at: null, has_passcode: false, locked: false, views: 0, last_opened_at: null, state: 'live' }
      api.get.mockImplementation((url: string) => url === '/api/shares/policy'
        ? Promise.resolve({ allowed: true, max_days: 30 })
        : Promise.resolve({ shares: [live] }))
      api.post.mockImplementation((url: string) => url === '/api/shares'
        ? Promise.resolve({ id: 5, token: 'tok-123', expires_at: '2026-12-31T00:00:00Z' })
        : Promise.resolve({}))
      mount()
      await open()
      fireEvent.click(await screen.findByRole('button', { name: 'share.create' }))
      await screen.findByLabelText('share.created.url')
      for (const button of ['common.cancel', 'share.revokeAction']) {
        fireEvent.click(screen.getByRole('button', { name: 'share.more' }))
        fireEvent.click(await screen.findByText('share.revoke'))
        const press = await screen.findByRole('button', { name: button })
        // The confirmation stacks above the popover (z-index 1030), like the edit dialog.
        expect(Number((press.closest('.ant-modal-wrap') as HTMLElement).style.zIndex)).toBeGreaterThan(1030)
        // The popover closes on a window mousedown outside it; the confirmation is outside it.
        fireEvent.mouseDown(press)
        fireEvent.click(press)
        await waitFor(() => expect(screen.queryByRole('button', { name: button })).toBeNull())
        expect(screen.getByLabelText('share.created.url')).toBeTruthy()
      }
      await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/shares/1/revoke'))
    })
  })
})
