import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import McpPolicyCard, { mcpPolicyPatch } from './McpPolicyCard'
import { findFailure } from '../../test/notifications'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('../../api/client', () => ({ api, errText: () => 'Request failed', ApiError: class extends Error {} }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const res = <T,>(own: T | null, effective: T, source: number) => ({ own, effective, source_ou: source, inherited: own === null, available: true })
let groups: Record<string, unknown>[]
const tree = () => ({ ceiling_days: 365, groups })

function mount(ou: number) {
  const router = createMemoryRouter([{ path: '*', element: (
    <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary><McpPolicyCard ou={ou} /></AdminDraftBoundary></App></ConfigProvider>
  ) }], { initialEntries: ['/manage/mcp?scope=ou'] })
  render(<RouterProvider router={router} />)
}
const save = () => fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

describe('McpPolicyCard', () => {
  beforeEach(() => {
    groups = [
      { id: 1, name: 'Default', parent_id: 0, is_default: true, access: res('off', 'off', 1), token_max_days: res(90, 90, 1), live_tokens: 3 },
      { id: 7, name: 'Research', parent_id: 1, is_default: false, access: res(null, 'off', 1), token_max_days: res(null, 90, 1), live_tokens: 0 },
      { id: 8, name: 'Desk', parent_id: 7, is_default: false, access: res('account', 'account', 8), token_max_days: res(30, 30, 8), live_tokens: 2 },
    ]
    api.get.mockReset().mockImplementation(() => Promise.resolve(tree()))
    api.put.mockReset().mockResolvedValue({ group: groups[1], ceiling_days: 365 })
  })

  it('says what a unit inherits and from where, and how many live tokens it carries', async () => {
    mount(7)
    expect(await screen.findByText('mcp.policy.live:{"count":0}')).toBeTruthy()
    expect(api.get).toHaveBeenCalledWith('/api/admin/mcp/policy')
    // Both fields inherit the Default unit's values.
    expect(screen.getAllByRole('button', { name: 'ou.override' }).length).toBe(2)
    expect(screen.getByText('ou.inheritedAs:{"from":"Default","value":"mcp.level.off"}')).toBeTruthy()
    expect(screen.getByText('ou.inheritedAs:{"from":"Default","value":"mcp.policy.days:{\\"count\\":90}"}')).toBeTruthy()
    // Nothing to save until something changes.
    expect(screen.queryByRole('button', { name: 'common.save' })).toBeNull()
  })

  it('saves an override of the access level as a one-field patch', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[0])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.access' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { access: 'read' }))
  })

  it('saves a new longest lifetime', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[1])
    const input = await screen.findByRole('spinbutton', { name: 'mcp.policy.maxDays' })
    fireEvent.change(input, { target: { value: '14' } })
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { token_max_days: 14 }))
  })

  it('returns an overriding unit to inheriting with null', async () => {
    mount(8)
    fireEvent.click(await screen.findByRole('button', { name: /ou.inheritedAs:\{"from":"Default","value":"mcp.level.off"\}/ }))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/8', { access: null }))
  })

  it('has nothing to inherit on the Default unit', async () => {
    mount(1)
    expect(await screen.findByRole('combobox', { name: 'mcp.policy.access' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'ou.override' })).toBeNull()
    expect(screen.queryByRole('button', { name: /ou.inheritedAs/ })).toBeNull()
  })

  it('warns that live tokens narrow at once when the level is lowered, and that raising it restores them', async () => {
    mount(8)
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'mcp.policy.access' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    expect(await screen.findByText('mcp.policy.narrowing')).toBeTruthy()
  })

  it('does not warn when no token is affected', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[0])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.access' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    expect(screen.queryByText('mcp.policy.narrowing')).toBeNull()
  })

  it('reports a refused save and keeps the draft', async () => {
    api.put.mockRejectedValue(new Error('refused'))
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[1])
    fireEvent.change(await screen.findByRole('spinbutton', { name: 'mcp.policy.maxDays' }), { target: { value: '14' } })
    save()
    expect(await findFailure('Request failed')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'common.save' })).toBeTruthy()
  })

  it('says so, with a retry, when the policy cannot be read', async () => {
    api.get.mockRejectedValue(new Error('boom'))
    mount(7)
    expect(await screen.findByText('common.loadFailed')).toBeTruthy()
    api.get.mockImplementation(() => Promise.resolve(tree()))
    fireEvent.click(screen.getByRole('button', { name: /common.retry/ }))
    expect(await screen.findByText('mcp.policy.live:{"count":0}')).toBeTruthy()
  })
})

describe('mcpPolicyPatch', () => {
  const entry = { id: 7, name: 'R', parent_id: 1, is_default: false, access: res<'off' | 'read' | 'account'>('read', 'read', 7), token_max_days: res<number>(null, 90, 1), live_tokens: 0 }
  it('is empty when the draft equals what is stored', () => {
    expect(mcpPolicyPatch(entry, { accessInherit: false, access: 'read', daysInherit: true, days: 30 })).toEqual({})
  })
  it('names only the fields that changed, null meaning inherit', () => {
    expect(mcpPolicyPatch(entry, { accessInherit: true, access: 'read', daysInherit: false, days: 20 })).toEqual({ access: null, token_max_days: 20 })
  })
})
