import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ShareRowActions from './ShareRowActions'
import { ABOVE_POPOVER_Z } from './EditShareModal'
import type { ShareRow } from '../api/shares'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), put: vi.fn(), del: vi.fn() }))
vi.mock('../api/client', () => {
  class ApiError extends Error {
    status: number
    code?: string
    data?: unknown
    constructor(status: number, message: string, code?: string, data?: unknown) {
      super(message)
      this.status = status
      this.code = code
      this.data = data
    }
  }
  return { api, ApiError, errText: (e: unknown) => String((e as Error).message) }
})
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en-US' } }) }))

const row = (over: Partial<Pick<ShareRow, 'id' | 'state' | 'has_passcode'>> = {}) => ({ id: 7, state: 'live' as const, has_passcode: true, ...over })

function mount(props: { admin?: boolean; compact?: boolean; row?: ReturnType<typeof row>; onHold?: (h: boolean) => void } = {}) {
  render(
    <ConfigProvider theme={{ token: { motion: false } }}>
      <App><ShareRowActions row={props.row ?? row()} admin={props.admin ?? false} compact={props.compact} onHold={props.onHold} onEdit={vi.fn()} onChanged={vi.fn()} /></App>
    </ConfigProvider>,
  )
}
const openMenu = () => fireEvent.click(screen.getByRole('button', { name: 'share.more' }))

beforeEach(() => {
  Object.values(api).forEach((m) => m.mockReset())
})

describe('viewing a link passcode', () => {
  it('is offered only for a link that has a passcode and has not been revoked', async () => {
    mount({ row: row({ has_passcode: false }) })
    openMenu()
    await screen.findByText('share.edit')
    expect(screen.queryByText('share.viewPasscode')).toBeNull()
  })

  it('is not offered for a revoked link', async () => {
    mount({ row: row({ state: 'revoked' }), compact: true })
    expect(screen.queryByRole('button', { name: 'share.more' })).toBeNull()
  })

  it('fetches only when asked, shows the value with a Copy button, and uses the reader route', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ compact: true })
    openMenu()
    expect(api.get).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    const field = (await screen.findByLabelText('share.passcode')) as HTMLInputElement
    expect(field.value).toBe('sesame-seed')
    expect(api.get).toHaveBeenCalledWith('/api/shares/7/passcode')
    expect(screen.getByRole('button', { name: 'share.copyPasscode' })).toBeTruthy()
  })

  it('uses the administrator route for the administrator', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ admin: true })
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    await screen.findByLabelText('share.passcode')
    expect(api.get).toHaveBeenCalledWith('/api/admin/shares/7/passcode')
  })

  it('says to set a new passcode when the link has none to show', async () => {
    const { ApiError } = await import('../api/client')
    api.get.mockRejectedValue(new ApiError(409, 'x', 'passcode_unrecoverable'))
    mount()
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    expect(await screen.findByText('share.passcodeUnrecoverable')).toBeTruthy()
    expect(screen.queryByLabelText('share.passcode')).toBeNull()
  })

  it('holds the popover open while its dialog is up and stacks the dialog above it', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    const onHold = vi.fn()
    mount({ compact: true, onHold })
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    await screen.findByLabelText('share.passcode')
    expect(onHold).toHaveBeenCalledWith(true)
    const wrap = document.querySelector('.rp-share-passcode-modal')?.closest('.ant-modal-root')
    expect(wrap).toBeTruthy()
    expect(getComputedStyle(wrap!.querySelector('.ant-modal-wrap') as HTMLElement).zIndex).toBe(String(ABOVE_POPOVER_Z))
    fireEvent.click(screen.getAllByRole('button', { name: 'common.close' })[0])
    await waitFor(() => expect(onHold).toHaveBeenLastCalledWith(false))
  })
})
