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
      { id: 1, name: 'Default', parent_id: 0, is_default: true, access: res('off', 'off', 1), api_access: res('read', 'read', 1), token_max_days: res(90, 90, 1), auth_methods: res('both', 'both', 1), live_tokens: 3 },
      { id: 7, name: 'Research', parent_id: 1, is_default: false, access: res(null, 'off', 1), api_access: res(null, 'read', 1), token_max_days: res(null, 90, 1), auth_methods: res(null, 'both', 1), live_tokens: 0 },
      { id: 8, name: 'Desk', parent_id: 7, is_default: false, access: res('account', 'account', 8), api_access: res('account', 'account', 8), token_max_days: res(30, 30, 8), auth_methods: res('both', 'both', 8), live_tokens: 2 },
    ]
    api.get.mockReset().mockImplementation(() => Promise.resolve(tree()))
    api.put.mockReset().mockResolvedValue({ group: groups[1], ceiling_days: 365 })
  })

  it('says what a unit inherits and from where, and how many live tokens it carries', async () => {
    mount(7)
    expect(await screen.findByText('mcp.policy.live:{"count":0}')).toBeTruthy()
    expect(api.get).toHaveBeenCalledWith('/api/admin/mcp/policy')
    // Both fields inherit the Default unit's values.
    expect(screen.getAllByRole('button', { name: 'ou.override' }).length).toBe(4)
    expect(screen.getByText('ou.inheritedAs:{"from":"Default","value":"mcp.level.off"}')).toBeTruthy()
    expect(screen.getByText('ou.inheritedAs:{"from":"Default","value":"mcp.policy.days:{\\"count\\":90}"}')).toBeTruthy()
    // Nothing to save until something changes.
    expect(screen.queryByRole('button', { name: 'common.save' })).toBeNull()
  })

  it('sets the API level on its own, apart from the MCP level', async () => {
    mount(7)
    await screen.findByText('mcp.policy.live:{"count":0}')
    fireEvent.click(screen.getAllByRole('button', { name: 'ou.override' })[1])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.apiAccess' }))
    fireEvent.click(await screen.findByText('mcp.level.account'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { api_access: 'account' }))
  })

  it('labels the two levels apart and says the lifetime and methods are shared', async () => {
    mount(7)
    await screen.findByText('mcp.policy.live:{"count":0}')
    expect(screen.getByText('mcp.policy.mcpAccess')).toBeTruthy()
    expect(screen.getByText('mcp.policy.apiAccess')).toBeTruthy()
    expect(screen.getByText('mcp.policy.sharedNote')).toBeTruthy()
  })

  it('names only the API level in a patch when only it changed', () => {
    const entry = { id: 7, name: 'R', parent_id: 1, is_default: false, access: res<'off' | 'read' | 'account'>('read', 'read', 7), api_access: res<'off' | 'read' | 'account'>(null, 'off', 1), token_max_days: res<number>(null, 90, 1), auth_methods: res<'token' | 'oauth' | 'both' | 'none'>(null, 'both', 1), live_tokens: 0 }
    const draft = { accessInherit: false, access: 'read' as const, apiInherit: false, apiAccess: 'account' as const, daysInherit: true, days: 30, methodsInherit: true, methods: 'both' as const }
    expect(mcpPolicyPatch(entry, draft)).toEqual({ api_access: 'account' })
    expect(mcpPolicyPatch(entry, { ...draft, apiInherit: true })).toEqual({})
  })

  it('saves an override of the access level as a one-field patch', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[0])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.mcpAccess' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { access: 'read' }))
  })

  it('saves no limit as 0, with a warning that tokens may then never expire', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[2])
    fireEvent.click(await screen.findByRole('checkbox', { name: 'mcp.policy.noLimit' }))
    expect(screen.getByText('mcp.policy.noLimitWarn')).toBeTruthy()
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { token_max_days: 0 }))
  })

  it('shows a unit that has no limit as such, and lets a number replace it', async () => {
    groups[2] = { ...groups[2], token_max_days: res(0, 0, 8) }
    mount(8)
    const box = (await screen.findByRole('checkbox', { name: 'mcp.policy.noLimit' })) as HTMLInputElement
    expect(box.checked).toBe(true)
    expect(screen.getByText('mcp.policy.noLimitWarn')).toBeTruthy()
    fireEvent.click(box)
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/8', { token_max_days: 90 }))
  })

  it('names an inherited no limit in the words, not as zero days', async () => {
    groups[0] = { ...groups[0], token_max_days: res(0, 0, 1) }
    groups[1] = { ...groups[1], token_max_days: res(null, 0, 1) }
    mount(7)
    expect(await screen.findByText('ou.inheritedAs:{"from":"Default","value":"mcp.policy.noLimit"}')).toBeTruthy()
  })

  it('saves a new longest lifetime', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[2])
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

  it('shows the inherited sign-in methods with where they come from', async () => {
    groups[0] = { ...groups[0], auth_methods: res('token', 'token', 1) }
    groups[1] = { ...groups[1], auth_methods: res(null, 'token', 1) }
    mount(7)
    expect(await screen.findByText('ou.inheritedAs:{"from":"Default","value":"mcp.authMethods.token"}')).toBeTruthy()
  })

  it('saves an override of the sign-in methods as a one-field patch', async () => {
    mount(7)
    const overrides = await screen.findAllByRole('button', { name: 'ou.override' })
    expect(overrides.length).toBe(4)
    fireEvent.click(overrides[3])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.authMethods' }))
    fireEvent.click(await screen.findByTitle('mcp.authMethods.oauth'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { auth_methods: 'oauth' }))
  })

  it('returns an overriding unit to inheriting the sign-in methods with null', async () => {
    groups[2] = { ...groups[2], auth_methods: res('token', 'token', 8) }
    mount(8)
    fireEvent.click(await screen.findByRole('button', { name: /ou.inheritedAs:\{"from":"Default","value":"mcp.authMethods.both"\}/ }))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/8', { auth_methods: null }))
  })

  it('offers the three methods on the Default unit, with nothing to inherit', async () => {
    mount(1)
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'mcp.policy.authMethods' }))
    for (const m of ['token', 'oauth']) expect(await screen.findByTitle(`mcp.authMethods.${m}`)).toBeTruthy()
    expect(document.querySelectorAll('.ant-select-item-option[title="mcp.authMethods.both"]').length).toBe(1)
  })

  it('warns that credentials of a method being turned off are suspended, and only when some are live', async () => {
    mount(8)
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'mcp.policy.authMethods' }))
    fireEvent.click(await screen.findByTitle('mcp.authMethods.token'))
    expect(await screen.findByText('mcp.policy.methodsNarrowing')).toBeTruthy()
  })

  it('does not warn about suspension when no credential is live', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[3])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.authMethods' }))
    fireEvent.click(await screen.findByTitle('mcp.authMethods.token'))
    expect(screen.queryByText('mcp.policy.methodsNarrowing')).toBeNull()
  })

  it('shows an unreadable stored value as such, and changing only the access level does not send the methods', async () => {
    groups[1] = { ...groups[1], auth_methods: res('none', 'none', 7) }
    mount(7)
    expect(await screen.findByText('mcp.policy.authMethodsUnreadable')).toBeTruthy()
    // The selector shows no value rather than a widest choice the admin never made.
    expect(document.querySelector('.ant-select-content-has-value[title^="mcp.authMethods"]')).toBeNull()
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[0])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.mcpAccess' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { access: 'read' }))
  })

  it('saves the methods once the admin picks a value for an unreadable one', async () => {
    groups[1] = { ...groups[1], auth_methods: res('none', 'none', 7) }
    mount(7)
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'mcp.policy.authMethods' }))
    fireEvent.click(await screen.findByTitle('mcp.authMethods.token'))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/api/admin/mcp/policy/7', { auth_methods: 'token' }))
  })

  it('has nothing to inherit on the Default unit', async () => {
    mount(1)
    expect(await screen.findByRole('combobox', { name: 'mcp.policy.mcpAccess' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'ou.override' })).toBeNull()
    expect(screen.queryByRole('button', { name: /ou.inheritedAs/ })).toBeNull()
  })

  it('warns that live tokens narrow at once when the level is lowered, and that raising it restores them', async () => {
    mount(8)
    fireEvent.mouseDown(await screen.findByRole('combobox', { name: 'mcp.policy.mcpAccess' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    expect(await screen.findByText('mcp.policy.narrowing')).toBeTruthy()
  })

  it('does not warn when no token is affected', async () => {
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[0])
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'mcp.policy.mcpAccess' }))
    fireEvent.click(await screen.findByTitle('mcp.level.read'))
    expect(screen.queryByText('mcp.policy.narrowing')).toBeNull()
  })

  it('reports a refused save and keeps the draft', async () => {
    api.put.mockRejectedValue(new Error('refused'))
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[2])
    fireEvent.change(await screen.findByRole('spinbutton', { name: 'mcp.policy.maxDays' }), { target: { value: '14' } })
    save()
    expect(await findFailure('Request failed')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'common.save' })).toBeTruthy()
  })

  it('shows an error with a retry, not an editor, for a unit the server could not resolve', async () => {
    groups[1] = { ...groups[1], access: { ...res(null, 'off', 0), available: false } }
    mount(7)
    expect(await screen.findByText('mcp.policy.unavailable')).toBeTruthy()
    expect(screen.queryByRole('combobox', { name: 'mcp.policy.mcpAccess' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'ou.override' })).toBeNull()
    groups[1] = { ...groups[1], access: res(null, 'off', 1) }
    fireEvent.click(screen.getByRole('button', { name: /common.retry/ }))
    expect((await screen.findAllByRole('button', { name: 'ou.override' })).length).toBe(4)
  })

  it('shows the same error for a unit that is not in the answer at all', async () => {
    mount(99)
    expect(await screen.findByText('mcp.policy.unavailable')).toBeTruthy()
  })

  it('never shows the Default unit as inheriting, even if the server sent no own value for it', async () => {
    groups[0] = { ...groups[0], access: res(null, 'read', 1), token_max_days: res(null, 60, 1) }
    mount(1)
    expect(await screen.findByRole('combobox', { name: 'mcp.policy.mcpAccess' })).toBeTruthy()
    expect((screen.getByRole('spinbutton', { name: 'mcp.policy.maxDays' }) as HTMLInputElement).value).toBe('60')
    expect(screen.queryByRole('button', { name: 'ou.override' })).toBeNull()
  })

  it('starts an override of the lifetime from the value in force, with no made-up default', async () => {
    groups[1] = { ...groups[1], token_max_days: res(null, 45, 1) }
    mount(7)
    fireEvent.click((await screen.findAllByRole('button', { name: 'ou.override' }))[2])
    expect((await screen.findByRole('spinbutton', { name: 'mcp.policy.maxDays' }) as HTMLInputElement).value).toBe('45')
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
  const entry = { id: 7, name: 'R', parent_id: 1, is_default: false, access: res<'off' | 'read' | 'account'>('read', 'read', 7), api_access: res<'off' | 'read' | 'account'>('read', 'read', 7), token_max_days: res<number>(null, 90, 1), auth_methods: res<'token' | 'oauth' | 'both' | 'none'>(null, 'both', 1), live_tokens: 0 }
  it('is empty when the draft equals what is stored', () => {
    expect(mcpPolicyPatch(entry, { accessInherit: false, access: 'read', apiInherit: false, apiAccess: 'read', daysInherit: true, days: 30, methodsInherit: true, methods: 'both' })).toEqual({})
  })
  it('never names the methods while they are unreadable and unchosen', () => {
    const bad = { ...entry, auth_methods: res<'token' | 'oauth' | 'both' | 'none'>('none', 'none', 7) }
    expect(mcpPolicyPatch(bad, { accessInherit: false, access: 'read', apiInherit: false, apiAccess: 'read', daysInherit: true, days: 30, methodsInherit: false, methods: '' })).toEqual({})
    expect(mcpPolicyPatch(bad, { accessInherit: false, access: 'read', apiInherit: false, apiAccess: 'read', daysInherit: true, days: 30, methodsInherit: true, methods: '' })).toEqual({ auth_methods: null })
  })
  it('names only the fields that changed, null meaning inherit', () => {
    expect(mcpPolicyPatch(entry, { accessInherit: true, access: 'read', apiInherit: false, apiAccess: 'read', daysInherit: false, days: 20, methodsInherit: false, methods: 'oauth' })).toEqual({ access: null, token_max_days: 20, auth_methods: 'oauth' })
  })
})
