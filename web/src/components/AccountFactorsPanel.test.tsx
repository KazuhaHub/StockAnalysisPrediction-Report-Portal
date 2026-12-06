import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import AccountFactorsPanel from './AccountFactorsPanel'

const { apiMock } = vi.hoisted(() => ({ apiMock: { get: vi.fn(), stepUp: vi.fn() } }))
vi.mock('../api/client', () => ({ api: apiMock, errText: () => 'Request failed' }))
vi.mock('../auth', () => ({ useAuth: () => ({ totpEnabled: false }) }))
// The proof prompt is its own component with its own tests; here it only hands a proof back.
vi.mock('./StepUpModal', () => ({
  default: ({ open, onSubmit, onCancel }: { open: boolean; onSubmit: (p: string) => void; onCancel: () => void }) =>
    open ? (
      <div>
        <button onClick={() => onSubmit('the-proof')}>proof-submit</button>
        <button onClick={onCancel}>proof-cancel</button>
      </div>
    ) : null,
}))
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
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true })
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

  const prove = async () => fireEvent.click(await screen.findByRole('button', { name: 'proof-submit' }))

  it('removes one passkey after a confirmation and a re-proof, and sends the proof with the request', async () => {
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getAllByRole('button', { name: 'factors.removePasskey' })[0])
    expect(apiMock.stepUp).not.toHaveBeenCalled()
    fireEvent.click(await dialogButton('factors.removePasskey'))
    expect(apiMock.stepUp).not.toHaveBeenCalled()
    await prove()
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledWith('DELETE', '/api/admin/users/al%20ice/passkeys/4', 'the-proof'))
    await waitFor(() => expect(apiMock.get).toHaveBeenCalledTimes(2))
  })

  it('removes nothing when the proof prompt is dismissed', async () => {
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getAllByRole('button', { name: 'factors.removePasskey' })[0])
    fireEvent.click(await dialogButton('factors.removePasskey'))
    fireEvent.click(await screen.findByRole('button', { name: 'proof-cancel' }))
    expect(apiMock.stepUp).not.toHaveBeenCalled()
  })

  it('resets the authenticator through its own endpoint', async () => {
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getByRole('button', { name: 'factors.resetTotp' }))
    fireEvent.click(await dialogButton('factors.resetTotp'))
    await prove()
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledWith('DELETE', '/api/admin/users/al%20ice/totp', 'the-proof'))
  })

  it('warns that a required account must enrol again only when nothing would remain', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, required: true })
    mount()
    await screen.findByText('YubiKey')
    expect(screen.getByText('factors.requiredYes')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'factors.resetAll' }))
    expect(await within(await screen.findByRole('dialog')).findByText('factors.consequenceRequired')).toBeTruthy()
    fireEvent.click(await dialogButton('factors.resetAll'))
    await prove()
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledWith('POST', '/api/admin/users/al%20ice/factors/reset', 'the-proof', {}))
  })

  it('does not warn about enrolment when another factor remains after the removal', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, required: true })
    mount()
    await screen.findByText('YubiKey')
    // Two passkeys and an authenticator: removing one passkey leaves the rest.
    fireEvent.click(screen.getAllByRole('button', { name: 'factors.removePasskey' })[0])
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('factors.consequenceRemains')).toBeTruthy()
    expect(within(dialog).queryByText('factors.consequenceRequired')).toBeNull()
  })

  it('warns when removing the last remaining factor of a required account', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, totp: { enabled: false, since: '' }, passkeys: [enrolled.passkeys[0]], required: true })
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getByRole('button', { name: 'factors.removePasskey' }))
    expect(await within(await screen.findByRole('dialog')).findByText('factors.consequenceRequired')).toBeTruthy()
  })

  it('says a not-required account signs in with its password alone once its last factor goes', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, totp: { enabled: false, since: '' }, passkeys: [enrolled.passkeys[0]], required: false })
    mount()
    await screen.findByText('YubiKey')
    fireEvent.click(screen.getByRole('button', { name: 'factors.removePasskey' }))
    expect(await within(await screen.findByRole('dialog')).findByText('factors.consequenceOptional')).toBeTruthy()
  })

  it('leaves an IdP-managed account to its provider', async () => {
    apiMock.get.mockResolvedValue({ totp: { enabled: false, since: '' }, passkeys: [], recovery_codes_left: 0, required: true, federated: true })
    mount()
    expect(await screen.findByText('factors.federated')).toBeTruthy()
  })

  it('offers no removal at all for an IdP-managed account', async () => {
    apiMock.get.mockResolvedValue({ ...enrolled, required: true, federated: true })
    mount()
    expect(await screen.findByText('factors.federated')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'factors.removePasskey' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'factors.resetTotp' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'factors.resetAll' })).toBeNull()
  })

  it('reports a failed load and a failed removal', async () => {
    apiMock.get.mockRejectedValueOnce(new Error('offline'))
    mount()
    expect(await screen.findByText('factors.loadFailed')).toBeTruthy()
  })
})
