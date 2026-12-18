import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TokensPage from './TokensPage'
import { ApiError } from '../../api/client'
import { findFailure } from '../../test/notifications'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', async (orig) => ({ ...(await orig<typeof import('../../api/client')>()), api, errText: () => 'Offline' }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o && typeof o === 'object' && !('defaultValue' in o) ? `${key}:${JSON.stringify(o)}` : key) }) }))

const res = (name: string, over: Record<string, unknown> = {}) => ({ name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over })
const SCOPES = {
  levels: ['read', 'write'],
  resources: [res('reports'), res('tracking'), res('predictions', { levels: ['read'], machine: 'read' }), res('runs', { machine: '' }), res('schedules', { machine: '' }), res('notifications', { levels: ['write'], machine: '' }), res('extensions', { machine: '' })],
  machine_presets: [
    { key: 'ingest', scopes: ['reports:write', 'tracking:write'] },
    { key: 'read_only', scopes: ['reports:read', 'tracking:read', 'predictions:read'] },
    { key: 'everything', scopes: ['reports:write', 'tracking:write', 'predictions:read'] },
  ],
  account: { level: 'account', enabled: true, grantable: [] },
}
const cell = (resource: string, level: string) => screen.getByLabelText(`scopes.resource.${resource} scopes.level.${level}`) as HTMLInputElement

beforeEach(() => {
  api.get.mockReset().mockImplementation((url: string) => Promise.resolve(url === '/api/scopes' ? SCOPES : { tokens: [
    { id: 1, name: 'Warehouse', prefix: 'abc', scope: 'custom', scopes: ['reports:write', 'tracking:write'], expires: '', lastUsed: '' },
    { id: 2, name: 'Dashboard', prefix: 'def', scope: 'query', scopes: null, expires: '', lastUsed: '' },
  ] }))
  api.post.mockReset().mockResolvedValue({ ok: true, token: 'rp_secret', scopes: [] })
  api.patch.mockReset().mockResolvedValue({ ok: true })
})
describe('Token directory', () => {
  it('searches names and scopes without creating or revealing a secret', async () => {
    render(<App><TokensPage /></App>)
    await screen.findByText('Warehouse')
    fireEvent.change(screen.getByLabelText('manage.listSearch'), { target: { value: 'query' } })
    expect(screen.queryByText('Warehouse')).toBeNull()
    expect(screen.getByText('Dashboard')).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
  })
  it('retries a failed directory request instead of presenting an empty list', async () => {
    const answer = api.get.getMockImplementation()!
    api.get.mockImplementation((url: string) => (url === '/api/admin/tokens' && api.get.mock.calls.filter((c) => c[0] === url).length === 1 ? Promise.reject(new Error('Offline')) : answer(url)))
    render(<App><TokensPage /></App>)
    fireEvent.click(await screen.findByRole('button', { name: /common.retry/ }))
    await screen.findByText('Warehouse')
  })
  it('shows a grant as compact tags, and a legacy token by the scopes its old scope maps to', async () => {
    render(<App><TokensPage /></App>)
    await screen.findByText('Warehouse')
    expect(screen.getByText('scopes.resource.reports·scopes.levelShort.write')).toBeTruthy()
    expect(screen.getByText('scopes.resource.tracking·scopes.levelShort.write')).toBeTruthy()
    // The legacy query token: read on reports, tracking and predictions.
    expect(screen.getByText('scopes.resource.predictions·scopes.levelShort.read')).toBeTruthy()
    expect(screen.queryByText('custom')).toBeNull()
  })
  it('tags a token that still has the legacy write-only limit, with a tooltip saying how it is lifted', async () => {
    const answer = api.get.getMockImplementation()!
    api.get.mockImplementation((url: string) => (url === '/api/admin/tokens'
      ? Promise.resolve({ tokens: [
        { id: 1, name: 'Warehouse', prefix: 'abc', scope: 'custom', scopes: ['reports:write', 'tracking:write'], expires: '', lastUsed: '' },
        { id: 3, name: 'Old ingest', prefix: 'ghi', scope: 'ingest', scopes: ['reports:write', 'tracking:write'], legacy_write_only: true, expires: '', lastUsed: '' },
      ] })
      : answer(url)))
    render(<App><TokensPage /></App>)
    await screen.findByText('Old ingest')
    // One tag, on the legacy token only.
    const tags = screen.getAllByText('scopes.legacyWriteOnly')
    expect(tags).toHaveLength(1)
    fireEvent.mouseEnter(tags[0])
    expect(await screen.findByText('scopes.legacyWriteOnlyHint')).toBeTruthy()
  })
})

describe('Creating a token', () => {
  const open = async () => {
    render(<App><TokensPage /></App>)
    await screen.findByText('Warehouse')
    fireEvent.click(screen.getByRole('button', { name: /common.add/ }))
    await screen.findByLabelText('scopes.resource.reports scopes.level.write')
  }
  it('starts on the Everything preset and sends the grid as a scopes list', async () => {
    await open()
    expect(cell('reports', 'write').checked).toBe(true)
    expect(cell('predictions', 'read').checked).toBe(true)
    fireEvent.change(screen.getByPlaceholderText('settings.tokenName'), { target: { value: 'etl' } })
    fireEvent.click(within(document.querySelector('.ant-modal') as HTMLElement).getByRole('button', { name: /common.add$/ }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/tokens', { name: 'etl', scopes: ['reports:write', 'tracking:write', 'predictions:read'], expires: '' }))
  })
  it('fills the grid from a preset button', async () => {
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'scopes.preset.read_only' }))
    expect(cell('reports', 'read').checked).toBe(true)
    expect(cell('reports', 'write').checked).toBe(false)
    expect(cell('tracking', 'read').checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'scopes.preset.ingest' }))
    expect(cell('reports', 'write').checked).toBe(true)
    expect(cell('predictions', 'none').checked).toBe(true)
  })
  it('does not offer what a machine token cannot hold', async () => {
    await open()
    expect(cell('runs', 'read').disabled).toBe(true)
    expect(cell('schedules', 'write').disabled).toBe(true)
  })
  it('sends the chosen cells, and refuses to submit an empty grid', async () => {
    await open()
    fireEvent.click(cell('reports', 'none'))
    fireEvent.click(cell('tracking', 'none'))
    fireEvent.click(cell('predictions', 'none'))
    fireEvent.click(within(document.querySelector('.ant-modal') as HTMLElement).getByRole('button', { name: /common.add$/ }))
    await screen.findByText('scopes.pickOne')
    expect(api.post).not.toHaveBeenCalled()
    fireEvent.click(cell('tracking', 'read'))
    fireEvent.click(within(document.querySelector('.ant-modal') as HTMLElement).getByRole('button', { name: /common.add$/ }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/tokens', { name: '', scopes: ['tracking:read'], expires: '' }))
  })
  it('names the scopes the server refused', async () => {
    api.post.mockRejectedValue(new ApiError(400, 'no', 'scope_not_allowed', { scopes: ['runs:write'] }))
    await open()
    fireEvent.click(within(document.querySelector('.ant-modal') as HTMLElement).getByRole('button', { name: /common.add$/ }))
    await findFailure('err.scope_not_allowed:{"scopes":"scopes.resource.runs·scopes.levelShort.write"}')
  })
})

describe('Editing a token', () => {
  const rows = (extra: Record<string, unknown>[] = []) => {
    const answer = api.get.getMockImplementation()!
    api.get.mockImplementation((url: string) => (url === '/api/admin/tokens'
      ? Promise.resolve({ tokens: [
        { id: 1, name: 'Warehouse', prefix: 'abc', scope: 'custom', scopes: ['reports:write', 'tracking:write'], expires: '2099-01-02 23:59:59', lastUsed: '' },
        ...extra,
      ] })
      : answer(url)))
  }
  const modal = () => document.querySelector('.ant-modal') as HTMLElement
  const edit = async (name: string) => {
    render(<App><TokensPage /></App>)
    await screen.findByText(name)
    fireEvent.click(within(screen.getByText(name).closest('tr') as HTMLElement).getByRole('button', { name: 'common.edit' }))
    await within(modal()).findByText('tokens.editTitle')
  }
  it('opens the create dialog prefilled with the token, and saves only through PATCH', async () => {
    rows()
    await edit('Warehouse')
    expect((screen.getByPlaceholderText('settings.tokenName') as HTMLInputElement).value).toBe('Warehouse')
    expect(cell('reports', 'write').checked).toBe(true)
    expect(cell('tracking', 'write').checked).toBe(true)
    expect(cell('predictions', 'none').checked).toBe(true)
    // The kind switch belongs to creating; an existing token keeps its kind.
    expect(within(modal()).queryByText('tokens.kind.grant')).toBeNull()
    fireEvent.click(cell('predictions', 'read'))
    fireEvent.change(screen.getByPlaceholderText('settings.tokenName'), { target: { value: 'Warehouse 2' } })
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/1', { name: 'Warehouse 2', scopes: ['reports:write', 'tracking:write', 'predictions:read'] }))
    expect(api.post).not.toHaveBeenCalled()
  })
  it('refuses an empty grant when editing, as when creating', async () => {
    rows()
    await edit('Warehouse')
    fireEvent.click(cell('reports', 'none'))
    fireEvent.click(cell('tracking', 'none'))
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await screen.findByText('scopes.pickOne')
    expect(api.patch).not.toHaveBeenCalled()
  })
  const legacy = { id: 3, name: 'Old ingest', prefix: 'ghi', scope: 'ingest', scopes: ['reports:write', 'tracking:write'], legacy_write_only: true, expires: '2027-01-01 09:00:00', lastUsed: '' }
  it('keeps a legacy write-only token legacy on a rename or an expiry change', async () => {
    rows([legacy])
    await edit('Old ingest')
    expect(within(modal()).getByText('tokens.legacyRegrant')).toBeTruthy()
    fireEvent.change(screen.getByPlaceholderText('settings.tokenName'), { target: { value: 'Old ingest 2' } })
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest 2' }))
    expect(api.patch.mock.calls[0][1]).not.toHaveProperty('scopes')
  })
  it('re-grants a legacy write-only token only when the grant box is ticked, with what the dialog shows', async () => {
    rows([legacy])
    await edit('Old ingest')
    const box = within(modal()).getByRole('checkbox', { name: 'tokens.legacyRegrantAction' }) as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest', scopes: ['reports:write', 'tracking:write'] }))
  })
  it('re-grants a legacy write-only token when its grid is changed', async () => {
    rows([legacy])
    await edit('Old ingest')
    fireEvent.click(cell('predictions', 'read'))
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest', scopes: ['reports:write', 'tracking:write', 'predictions:read'] }))
  })
  it('sends the expiry only when it was changed, so a stored time of day is never truncated', async () => {
    rows([legacy])
    await edit('Old ingest')
    fireEvent.change(screen.getByPlaceholderText('settings.tokenName'), { target: { value: 'Renamed' } })
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalled())
    expect(api.patch.mock.calls[0][1]).not.toHaveProperty('expires')
  })
  it('sends an empty expiry when it was cleared', async () => {
    rows([legacy])
    await edit('Old ingest')
    const picker = modal().querySelector('.ant-picker input') as HTMLInputElement
    fireEvent.mouseDown(picker)
    fireEvent.change(picker, { target: { value: '' } })
    fireEvent.keyDown(picker, { key: 'Enter' })
    fireEvent.click(modal().querySelector('.ant-picker-clear') as HTMLElement)
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest', expires: '' }))
  })
  it('sends no scopes for a token with a grant, unless its grid was touched', async () => {
    rows()
    await edit('Warehouse')
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/1', { name: 'Warehouse' }))
  })
  it('edits only the name and expiry of a notification publisher token', async () => {
    rows([{ id: 4, name: 'Publisher', prefix: 'jkl', scope: 'notify:crm', scopes: [], expires: '', lastUsed: '' }])
    await edit('Publisher')
    expect(within(modal()).getByText('tokens.notifyGrantFixed')).toBeTruthy()
    expect(screen.queryByLabelText('scopes.resource.reports scopes.level.write')).toBeNull()
    fireEvent.click(within(modal()).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/4', { name: 'Publisher' }))
  })
})

describe('Regenerating a key', () => {
  const regenerate = async () => {
    render(<App><TokensPage /></App>)
    const row = (await screen.findByText('Warehouse')).closest('tr') as HTMLElement
    fireEvent.click(within(row).getByRole('button', { name: 'tokens.regenerate' }))
  }
  it('asks first, saying the old key stops at once, and changes nothing until confirmed', async () => {
    await regenerate()
    await screen.findByText('tokens.regenerateConfirm')
    expect(screen.getByText('tokens.regenerateDescription')).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
  })
  it('shows the new key once, with copy, like a created token', async () => {
    api.post.mockResolvedValue({ ok: true, token: 'rp_fresh_key' })
    await regenerate()
    fireEvent.click(await screen.findByRole('button', { name: 'tokens.regenerateAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/tokens/1/rotate'))
    expect((await screen.findAllByText('tokens.regenerated')).length).toBeGreaterThan(0)
    expect((screen.getByDisplayValue('rp_fresh_key') as HTMLInputElement).readOnly).toBe(true)
    expect(screen.getByRole('button', { name: /common.copy/ })).toBeTruthy()
    expect(screen.getByText('settings.tokenCreatedHint')).toBeTruthy()
  })
  it('reports a refused rotation instead of showing a key', async () => {
    api.post.mockRejectedValue(new ApiError(500, 'could not rotate token'))
    await regenerate()
    fireEvent.click(await screen.findByRole('button', { name: 'tokens.regenerateAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalled())
    expect(screen.queryByText('tokens.regenerated')).toBeNull()
  })
})
