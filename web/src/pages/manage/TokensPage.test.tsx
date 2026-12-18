import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { MemoryRouter, useLocation } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TokensPage from './TokensPage'
import { ApiError } from '../../api/client'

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
    render(<App><MemoryRouter><TokensPage /></MemoryRouter></App>)
    await screen.findByText('Warehouse')
    fireEvent.change(screen.getByLabelText('manage.listSearch'), { target: { value: 'query' } })
    expect(screen.queryByText('Warehouse')).toBeNull()
    expect(screen.getByText('Dashboard')).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
  })
  it('retries a failed directory request instead of presenting an empty list', async () => {
    const answer = api.get.getMockImplementation()!
    api.get.mockImplementation((url: string) => (url === '/api/admin/tokens' && api.get.mock.calls.filter((c) => c[0] === url).length === 1 ? Promise.reject(new Error('Offline')) : answer(url)))
    render(<App><MemoryRouter><TokensPage /></MemoryRouter></App>)
    fireEvent.click(await screen.findByRole('button', { name: /common.retry/ }))
    await screen.findByText('Warehouse')
  })
  it('shows a grant as compact tags, and a legacy token by the scopes its old scope maps to', async () => {
    render(<App><MemoryRouter><TokensPage /></MemoryRouter></App>)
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
    render(<App><MemoryRouter><TokensPage /></MemoryRouter></App>)
    await screen.findByText('Old ingest')
    // One tag, on the legacy token only.
    const tags = screen.getAllByText('scopes.legacyWriteOnly')
    expect(tags).toHaveLength(1)
    fireEvent.mouseEnter(tags[0])
    expect(await screen.findByText('scopes.legacyWriteOnlyHint')).toBeTruthy()
  })
})

describe('Adding and editing a token', () => {
  const Where = () => { const l = useLocation(); return <div data-testid="where">{l.pathname}</div> }
  const mount = () => render(<App><MemoryRouter><TokensPage /><Where /></MemoryRouter></App>)
  it('opens the create page from Add instead of a dialog', async () => {
    mount()
    await screen.findByText('Warehouse')
    fireEvent.click(screen.getByRole('button', { name: /common.add/ }))
    expect(screen.getByTestId('where').textContent).toBe('/manage/tokens/new')
    expect(document.querySelector('.ant-modal')).toBeNull()
    expect(api.post).not.toHaveBeenCalled()
  })
  it('opens the edit page of the row from its pencil', async () => {
    mount()
    const row = (await screen.findByText('Dashboard')).closest('tr') as HTMLElement
    fireEvent.click(within(row).getByRole('button', { name: 'common.edit' }))
    expect(screen.getByTestId('where').textContent).toBe('/manage/tokens/2/edit')
    expect(document.querySelector('.ant-modal')).toBeNull()
  })
})

describe('Regenerating a key', () => {
  const regenerate = async () => {
    render(<App><MemoryRouter><TokensPage /></MemoryRouter></App>)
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
