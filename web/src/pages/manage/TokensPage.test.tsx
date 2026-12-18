import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TokensPage from './TokensPage'
import { ApiError } from '../../api/client'
import { findFailure } from '../../test/notifications'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), del: vi.fn() }))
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
