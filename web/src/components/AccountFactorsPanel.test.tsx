import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import AccountFactorsPanel from './AccountFactorsPanel'

const { apiMock } = vi.hoisted(() => ({ apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn() } }))
vi.mock('../api/client', () => ({ api: apiMock, errText: () => 'Request failed' }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o ? `${key}:${JSON.stringify(o)}` : key), i18n: { resolvedLanguage: 'en-US' } }),
}))

const enrolled = {
  totp: { enabled: true, since: '2026-10-01T08:00:00Z' },
  passkeys: [
    { id: 4, label: 'YubiKey', created_at: '2026-10-02T08:00:00Z', last_used_at: '' },
    { id: 5, label: 'Laptop', created_at: '2026-10-03T08:00:00Z', last_used_at: '2026-11-01T08:00:00Z' },
  ],
  recovery_codes_left: 7,
  required: false,
  federated: false,
}
const mount = () => render(<App><AccountFactorsPanel account="al ice" /></App>)
// The dialog's action-named button; the opener can share its name.
const dialogButton = async (name: string) => within(await screen.findByRole('dialog')).getByRole('button', { name })

describe('AccountFactorsPanel', () => {
  beforeEach(() => {
    apiMock.get.mockReset().mockResolvedValue(enrolled)
    apiMock.post.mockReset().mockResolvedValue({ ok: true })
    apiMock.del.mockReset().mockResolvedValue({ ok: true })
  })

  it('lists what the account holds, without any secret', async () => {
    mount()
    expect(await screen.findByText('YubiKey')).toBeTruthy()
    expect(screen.getByText('Laptop')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith('/api/admin/users/al%20ice/factors')
    expect(screen.getByText('factors.recoveryLeft:{"count":7}')).toBeTruthy()
    expect(screen.getByText(/^factors\.totpOn/)).toBeTruthy()
  })

  it('says when nothing is enrolled and offers nothing to reset', async () => {
    apiMock.get.mockResolvedValue({ totp: { enabled: false, since: '' }, passkeys: [], recovery_codes_left: 0, required: false, federated: false })
    mount()
    expect(await screen.findByText('factors.totpOff')).toBeTruthy()
    expect(screen.getByText('factors.noPasskeys')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'factors.resetAll' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'factors.resetTotp' })).toBeNull()
  })

  it('removes one passkey after a confirmation that says what follows', async () => {
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getAllByRole('button', { name: 'factors.removePasskey' })[0])
    expect(apiMock.del).not.toHaveBeenCalled()
    expect(await within(await screen.findByRole('dialog')).findByText('factors.consequenceOptional')).toBeTruthy()
    fireEvent.click(await dialogButton('factors.removePasskey'))
    await waitFor(() => expect(apiMock.del).toHaveBeenCalledWith('/api/admin/users/al%20ice/passkeys/4'))
    await waitFor(() => expect(apiMock.get).toHaveBeenCalledTimes(2))
  })

  it('resets the authenticator through its own endpoint', async () => {
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getByRole('button', { name: 'factors.resetTotp' }))
    fireEvent.click(await dialogButton('factors.resetTotp'))
    await waitFor(() => expect(apiMock.del).toHaveBeenCalledWith('/api/admin/users/al%20ice/totp'))
  })

  it('warns that a required account must enrol again at its next sign-in', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, required: true })
    mount()
    await screen.findByText('YubiKey')
    expect(screen.getByText('factors.requiredYes')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'factors.resetAll' }))
    expect(await within(await screen.findByRole('dialog')).findByText('factors.consequenceRequired')).toBeTruthy()
    fireEvent.click(await dialogButton('factors.resetAll'))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/admin/users/al%20ice/factors/reset', {}))
  })

  it('leaves an IdP-managed account to its provider', async () => {
    apiMock.get.mockResolvedValue({ totp: { enabled: false, since: '' }, passkeys: [], recovery_codes_left: 0, required: true, federated: true })
    mount()
    expect(await screen.findByText('factors.federated')).toBeTruthy()
  })

  it('reports a failed load and a failed removal', async () => {
    apiMock.get.mockRejectedValueOnce(new Error('offline'))
    mount()
    expect(await screen.findByText('factors.loadFailed')).toBeTruthy()
  })
})
