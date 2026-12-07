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

function mount(props: { admin?: boolean; compact?: boolean; row?: ReturnType<typeof row>; onHold?: (h: boolean) => void; onChanged?: () => void } = {}) {
  return render(
    <ConfigProvider theme={{ token: { motion: false } }}>
      <App><ShareRowActions row={props.row ?? row()} admin={props.admin ?? false} compact={props.compact} onHold={props.onHold} onEdit={vi.fn()} onChanged={props.onChanged ?? vi.fn()} /></App>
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

  it('is not offered for a withdrawn link', async () => {
    mount({ row: row({ state: 'withdrawn' }) })
    openMenu()
    await screen.findByText('share.edit')
    expect(screen.queryByText('share.viewPasscode')).toBeNull()
  })

  it('lays the value out as a labelled row with Copy, without the deprecated input addon', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ compact: true })
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    await screen.findByLabelText('share.passcode')
    expect(document.querySelector('.rp-share-passcode-modal .rp-share-created__head')).toBeTruthy()
    expect(document.querySelector('.rp-share-passcode-modal .rp-share-created__value')).toBeTruthy()
    expect(document.querySelector('.rp-share-passcode-modal .ant-input-group-addon')).toBeNull()
  })

  it('fetches once for one opening, however often it re-renders', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    const { rerender } = mount({ compact: true })
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    await screen.findByLabelText('share.passcode')
    // The mocked translation hook returns a new t on every render, as a language switch does.
    rerender(
      <ConfigProvider theme={{ token: { motion: false } }}>
        <App><ShareRowActions row={row()} admin={false} compact onEdit={vi.fn()} onChanged={vi.fn()} /></App>
      </ConfigProvider>,
    )
    await screen.findByLabelText('share.passcode')
    expect(api.get).toHaveBeenCalledTimes(1)
  })

  it('lets go of the popover when the row unmounts while the dialog is open', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    const onHold = vi.fn()
    const { unmount } = mount({ compact: true, onHold })
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
    await screen.findByLabelText('share.passcode')
    expect(onHold).toHaveBeenLastCalledWith(true)
    unmount()
    expect(onHold).toHaveBeenLastCalledWith(false)
  })
})

describe("choosing a passcode of one's own from the viewer", () => {
  const view = async () => {
    openMenu()
    fireEvent.click(await screen.findByText('share.viewPasscode'))
  }

  it('changes a live link\'s passcode to one the person types, and shows it afterwards', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    api.patch.mockResolvedValue({})
    const onChanged = vi.fn()
    mount({ compact: true, onChanged })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    fireEvent.click(screen.getByRole('button', { name: 'share.passcodeChange' }))
    const input = screen.getByRole('textbox', { name: 'share.passcode' }) as HTMLInputElement
    expect(input.readOnly).toBe(false)
    fireEvent.change(input, { target: { value: 'my-own-code' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/shares/7', { passcode: 'my-own-code' }))
    // Back to the read-only value, now the new one; the list behind learns of the change.
    const shown = (await screen.findByDisplayValue('my-own-code')) as HTMLInputElement
    expect(shown.readOnly).toBe(true)
    expect(onChanged).toHaveBeenCalled()
  })

  it('will not save a passcode outside the length rule, and uses the administrator route', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ compact: true, admin: true })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    fireEvent.click(screen.getByRole('button', { name: 'share.passcodeChange' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'abc' } })
    expect((screen.getByRole('button', { name: 'common.save' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'abcdef' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/shares/7', { passcode: 'abcdef' }))
  })

  it('offers to set one straight away when the old passcode cannot be shown', async () => {
    const { ApiError } = await import('../api/client') as unknown as { ApiError: new (s: number, m: string, c?: string) => Error }
    api.get.mockRejectedValue(new ApiError(409, 'gone', 'passcode_unrecoverable'))
    api.patch.mockResolvedValue({})
    mount({ compact: true })
    await view()
    fireEvent.click(await screen.findByRole('button', { name: 'share.passcodeSetNew' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'fresh-pass' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/shares/7', { passcode: 'fresh-pass' }))
    expect(await screen.findByDisplayValue('fresh-pass')).toBeTruthy()
  })

  it('does not offer a change for an expired link, whose passcode extending does not touch', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ row: row({ state: 'expired' }) })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    expect(screen.queryByRole('button', { name: 'share.passcodeChange' })).toBeNull()
  })

  it('keeps the draft and tells the list nothing when the save fails', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    api.patch.mockRejectedValue(new Error('boom'))
    const onChanged = vi.fn()
    mount({ compact: true, onChanged })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    fireEvent.click(screen.getByRole('button', { name: 'share.passcodeChange' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'my-own-code' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalled())
    const input = (await screen.findByRole('textbox', { name: 'share.passcode' })) as HTMLInputElement
    expect(input.readOnly).toBe(false)
    expect(input.value).toBe('my-own-code')
    expect(onChanged).not.toHaveBeenCalled()
  })

  it('does not save an unchanged passcode, and Cancel goes back to the old value', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ compact: true })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    fireEvent.click(screen.getByRole('button', { name: 'share.passcodeChange' }))
    expect((screen.getByRole('button', { name: 'common.save' }) as HTMLButtonElement).disabled).toBe(true)
    // Editing starts in the field, so a keyboard user can type at once.
    expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'share.passcode' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'other-code' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
    const shown = (await screen.findByDisplayValue('sesame-seed')) as HTMLInputElement
    expect(shown.readOnly).toBe(true)
    expect(api.patch).not.toHaveBeenCalled()
  })

  it('refuses a passcode that starts or ends with a space, which is lost when it is pasted on', async () => {
    api.get.mockResolvedValue({ passcode: 'sesame-seed' })
    mount({ compact: true })
    await view()
    await screen.findByDisplayValue('sesame-seed')
    fireEvent.click(screen.getByRole('button', { name: 'share.passcodeChange' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'share.passcode' }), { target: { value: 'my-own-code ' } })
    expect((screen.getByRole('button', { name: 'common.save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('on an expired link whose passcode is gone, says to extend first rather than offering a set it cannot do', async () => {
    const { ApiError } = await import('../api/client') as unknown as { ApiError: new (s: number, m: string, c?: string) => Error }
    api.get.mockRejectedValue(new ApiError(409, 'gone', 'passcode_unrecoverable'))
    mount({ row: row({ state: 'expired' }) })
    await view()
    expect(await screen.findByText('share.passcodeUnrecoverableExpired')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'share.passcodeSetNew' })).toBeNull()
  })
})
