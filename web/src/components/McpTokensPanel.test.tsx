import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter } from 'react-router'
import McpTokensPanel from './McpTokensPanel'
import { mcpClientById } from '../lib/mcpClients'
import { findFailure } from '../test/notifications'
import { mockWideViewport } from '../test/wide'

const { apiMock, authMock, ApiErrorMock } = vi.hoisted(() => {
  class ApiErrorMock extends Error {
    status: number
    code?: string
    data?: unknown
    constructor(status: number, message: string, code?: string, data?: unknown) { super(message); this.status = status; this.code = code; this.data = data }
  }
  return {
    apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn(), stepUp: vi.fn() },
    authMock: { totpEnabled: false },
    ApiErrorMock,
  }
})
vi.mock('../api/client', () => ({
  api: apiMock,
  ApiError: ApiErrorMock,
  errText: (e: unknown) => (e instanceof Error ? e.message : 'Request failed'),
}))
vi.mock('../auth', () => ({ useAuth: () => authMock }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const RAW = 'rpm_secretvalue0123456789abcdefghijklmnop'
const tok = (over: Record<string, unknown>) => ({
  id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: { mcp: { level: 'read' } }, client_id: '', status: 'active',
  created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '2026-12-05T10:00:00Z', last_used_ip: '198.51.100.9',
  revoked_at: '', revoked_by: '', ...over,
})
let list: Record<string, unknown>
const res = (name: string, over: Record<string, unknown> = {}) => ({ name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over })
const RESOURCES = [res('reports'), res('tracking'), res('predictions', { levels: ['read'] }), res('runs', { machine: '' }), res('schedules', { machine: '' }), res('notifications', { levels: ['write'], machine: '', account: '' }), res('extensions', { machine: '', account: '' })]
let scopesInfo: Record<string, unknown>
const FULL = ['reports:read', 'reports:write', 'tracking:read', 'tracking:write', 'predictions:read', 'runs:read', 'runs:write', 'schedules:read', 'schedules:write']
// What the backend gives a token that names no grant (GET /api/scopes, account.defaults): the library's reads at
// the read level, everything grantable at the account level. The panel must tick exactly this.
const READ_DEFAULT = ['reports:read', 'tracking:read', 'predictions:read']
const accountInfo = (grantable: string[], defaults?: { read: string[]; account: string[] }) =>
  ({ level: 'account', enabled: true, grantable, defaults: defaults ?? { read: READ_DEFAULT.filter((s) => grantable.includes(s)), account: grantable } })
const cell = (resource: string, level: string) => screen.getByLabelText(`scopes.resource.${resource} scopes.level.${level}`) as HTMLInputElement
const mount = () => render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpTokensPanel /></App></ConfigProvider></MemoryRouter>)
const mountFor = (id: string) => render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpTokensPanel client={mcpClientById(id)} /></App></ConfigProvider></MemoryRouter>)
async function createToken() {
  await fillAndSubmit()
  fireEvent.change(await proofInput(), { target: { value: 'pw' } })
  fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
  await screen.findByLabelText('mcp.me.tokenValue')
}
/** The text of the code block on screen: long blocks start collapsed, so open them first. */
const codeText = async () => {
  document.querySelectorAll('.rp-code-collapse .ant-collapse-header').forEach((h) => fireEvent.click(h))
  await waitFor(() => { if (!document.querySelector('pre.rp-code')) throw new Error('no code block') })
  return document.querySelector('pre.rp-code')!.textContent!
}
const dialog = () => document.querySelector('.ant-modal') as HTMLElement
const confirm = async (name: string) => {
  const popover = await waitFor(() => {
    const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
    if (!p) throw new Error('no confirmation open')
    return p as HTMLElement
  })
  fireEvent.click(within(popover).getByRole('button', { name }))
}

/** Fill the create dialog and submit it, leaving the proof dialog open. */
async function fillAndSubmit(name = 'work laptop') {
  fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
  const input = await screen.findByPlaceholderText('mcp.me.namePlaceholder')
  fireEvent.change(input, { target: { value: name } })
  fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
}
const proofInput = () => waitFor(() => {
  const el = document.querySelector('input[type="password"]')
  if (!el) throw new Error('no proof field')
  return el as HTMLInputElement
})

describe('McpTokensPanel', () => {
  beforeEach(() => {
    authMock.totpEnabled = false
    list = { enabled: true, policy: { access: 'account', max_days: 90, ou: 1 }, tokens: [tok({ id: 1 }), tok({ id: 2, name: 'ended', status: 'expired', effective: {} })] }
    scopesInfo = { levels: ['read', 'write'], resources: RESOURCES, machine_presets: [], account: { ...accountInfo(FULL), api: accountInfo(FULL) } }
    apiMock.get.mockReset().mockImplementation((url: string) =>
      Promise.resolve(url === '/api/account/stepup/policy' ? { password: true, sso: false } : url === '/api/scopes' ? scopesInfo : list))
    apiMock.post.mockReset().mockResolvedValue({ ok: true })
    apiMock.del.mockReset().mockResolvedValue({ ok: true })
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true, token: RAW, item: tok({ id: 3, name: 'work laptop' }) })
  })

  it('lists each token with its access, last use and address, expiry and status', async () => {
    mount()
    expect(await screen.findByText('laptop')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith('/api/me/mcp/tokens')
    expect(screen.getAllByText('rpm_ab12…').length).toBe(2)
    expect(screen.getAllByText('198.51.100.9').length).toBe(2)
    expect(screen.getByText('mcp.status.active')).toBeTruthy()
    expect(screen.getByText('mcp.status.expired')).toBeTruthy()
    expect(screen.getByText('mcp.me.limits:{"level":"mcp.level.account","count":90}')).toBeTruthy()
  })

  describe('a unit that limits the sign-in methods', () => {
    it('hides the create button and says tokens are not allowed when the token method is off, keeping the list', async () => {
      list.policy = { access: 'account', max_days: 90, auth_methods: 'oauth', ou: 1 }
      list.tokens = [tok({ id: 1, status: 'suspended', effective: {} })]
      mount()
      expect(await screen.findByText('laptop')).toBeTruthy()
      expect(screen.queryByRole('button', { name: /mcp.me.create$/ })).toBeNull()
      expect(screen.getByText('mcp.me.tokenOff')).toBeTruthy()
      expect(screen.queryByText(/mcp\.me\.limits/)).toBeNull()
      expect(screen.getByText('mcp.status.suspended')).toBeTruthy()
    })

    it('keeps creating tokens when only OAuth is off, and says the connected apps are suspended', async () => {
      list.policy = { access: 'account', max_days: 90, auth_methods: 'token', ou: 1 }
      list.tokens = [tok({ id: 1 }), tok({ id: 5, name: 'Claude', kind: 'oauth', status: 'suspended', effective: {}, client_id: 'rpc_x' })]
      mount()
      expect(await screen.findByRole('button', { name: /mcp.me.create$/ })).toBeTruthy()
      expect(screen.queryByText('mcp.me.tokenOff')).toBeNull()
      expect(screen.getByText('mcp.me.oauthOff')).toBeTruthy()
    })

    it('says nothing extra when both methods are on', async () => {
      list.policy = { access: 'account', max_days: 90, auth_methods: 'both', ou: 1 }
      mount()
      await screen.findByText('laptop')
      expect(screen.queryByText('mcp.me.tokenOff')).toBeNull()
      expect(screen.queryByText('mcp.me.oauthOff')).toBeNull()
    })
  })

  describe('a unit with no lifetime limit', () => {
    beforeEach(() => { list.policy = { access: 'account', max_days: 0, ou: 1 } })

    it('says so, and offers a token that never expires', async () => {
      mount()
      expect(await screen.findByText('mcp.me.limitsNone:{"level":"mcp.level.account"}')).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: /mcp.me.create$/ }))
      expect(await screen.findByRole('checkbox', { name: 'mcp.me.never' })).toBeTruthy()
    })

    it('sends never instead of a number of days', async () => {
      mount()
      fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
      fireEvent.change(await screen.findByPlaceholderText('mcp.me.namePlaceholder'), { target: { value: 'forever' } })
      fireEvent.click(screen.getByRole('checkbox', { name: 'mcp.me.never' }))
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      fireEvent.change(await proofInput(), { target: { value: 'pw' } })
      fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
      await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
      expect(apiMock.stepUp).toHaveBeenCalledWith('POST', '/api/me/mcp/tokens', 'pw', { name: 'forever', level: 'read', never: true, surfaces: ['mcp'] })
    })

    it('still sends a lifetime when never is not ticked', async () => {
      mount()
      await fillAndSubmit()
      fireEvent.change(await proofInput(), { target: { value: 'pw' } })
      fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
      await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
      expect(apiMock.stepUp.mock.calls[0][3]).toEqual({ name: 'work laptop', level: 'read', days: 30, surfaces: ['mcp'] })
    })
  })

  it('does not offer never in a unit that limits the lifetime', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
    await screen.findByPlaceholderText('mcp.me.namePlaceholder')
    expect(screen.queryByRole('checkbox', { name: 'mcp.me.never' })).toBeNull()
  })

  it('reads a permanent token as Never, and a clamped one by the date it really ends', async () => {
    list.tokens = [
      tok({ id: 1, name: 'forever', expires_at: '9999-12-31T23:59:59Z', effective_expires_at: '9999-12-31T23:59:59Z', never_expires: true }),
      tok({ id: 2, name: 'clamped', expires_at: '9999-12-31T23:59:59Z', effective_expires_at: '2027-02-03T09:00:00Z', never_expires: true }),
    ]
    mount()
    expect(await screen.findByText('forever')).toBeTruthy()
    expect(screen.getByText('mcp.never')).toBeTruthy()
    expect(document.body.textContent).not.toContain('9999')
    expect(document.body.textContent).toMatch(/2027/)
  })

  it('shows no configuration when no assistant is chosen, and says to choose one', async () => {
    mount()
    await createToken()
    expect(document.querySelector('pre.rp-code')).toBeNull()
    expect(screen.getByText('mcp.me.pickClient')).toBeTruthy()
  })

  it('shows none for an assistant that has no token path, rather than another assistant\'s lines', async () => {
    mountFor('chatgpt')
    await createToken()
    expect(document.querySelector('pre.rp-code')).toBeNull()
    expect(screen.queryByText('mcp.me.pickClient')).toBeNull()
  })

  it('shows the fields of Claude\'s custom connector form with the bare token, since its Authorization: Bearer option adds the prefix', async () => {
    mountFor('claude')
    await createToken()
    const text = await codeText()
    expect(text).toContain(`API key: ${RAW}`)
    expect(text).toContain(`API key: ${RAW}`)
    expect(text).toContain('Send as: Authorization: Bearer')
    expect(text).not.toContain(`Bearer ${RAW}`)
  })

  it('does not load the account\'s tokens a second time when its page already did', async () => {
    const source = { data: { ...(list as object), tokens: [] } as never, error: '', loading: false, reload: vi.fn().mockResolvedValue(undefined) }
    render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpTokensPanel source={source} /></App></ConfigProvider></MemoryRouter>)
    expect(await screen.findByRole('button', { name: /mcp.me.create$/ })).toBeTruthy()
    expect(apiMock.get.mock.calls.filter(([u]) => u === '/api/me/mcp/tokens')).toEqual([])
  })

  it('shows the assistant being set up its own configuration, with the token in it', async () => {
    const client = mcpClientById('qwen-code')!
    render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpTokensPanel client={client} /></App></ConfigProvider></MemoryRouter>)
    await fillAndSubmit()
    fireEvent.change(await proofInput(), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    await screen.findByLabelText('mcp.me.tokenValue')
    const text = await codeText()
    expect(text).toContain('qwen mcp add --transport http report-portal')
    expect(text).toContain(`Bearer ${RAW}`)
  })

  it('says a token acts at a lower level when its unit has narrowed it', async () => {
    list.tokens = [tok({ level: 'account', effective: { mcp: { level: 'read' } } })]
    mount()
    expect(await screen.findByText('mcp.effectiveOn:{"surface":"mcp.surface.mcp","level":"mcp.level.read"}')).toBeTruthy()
  })

  it('shows both surfaces of a token that carries both, each with its own level', async () => {
    list.tokens = [tok({ level: 'account', surfaces: ['mcp', 'api'], effective: { mcp: { level: 'account' }, api: { level: 'read' } } })]
    mount()
    expect(await screen.findByText('mcp.effectiveOn:{"surface":"mcp.surface.mcp","level":"mcp.level.account"}')).toBeTruthy()
    expect(screen.getByText('mcp.effectiveOn:{"surface":"mcp.surface.api","level":"mcp.level.read"}')).toBeTruthy()
  })

  it('asks for the proof before it creates, and sends the form and the proof in one request', async () => {
    mount()
    await fillAndSubmit()
    // Nothing is sent until the account re-proves itself.
    expect(apiMock.stepUp).not.toHaveBeenCalled()
    expect(apiMock.post).not.toHaveBeenCalled()
    fireEvent.change(await proofInput(), { target: { value: 'correct horse' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
    expect(apiMock.stepUp).toHaveBeenCalledWith('POST', '/api/me/mcp/tokens', 'correct horse', { name: 'work laptop', level: 'read', days: 30, surfaces: ['mcp'] })
    expect(apiMock.post).not.toHaveBeenCalled()
  })

  it('shows the new token once, with the chosen client\'s lines, and forgets it when closed', async () => {
    mountFor('claude-code')
    await createToken()
    expect((screen.getByLabelText('mcp.me.tokenValue') as HTMLInputElement).value).toBe(RAW)
    expect(screen.getByText('mcp.me.createdWarn')).toBeTruthy()
    // The header carries the token, the URL is this portal's own.
    const claude = await codeText()
    expect(claude).toContain(`claude mcp add --transport http report-portal ${window.location.origin}/mcp`)
    expect(claude).toContain(`--header "Authorization: Bearer ${RAW}"`)
    // The list refreshed behind it, and carries only the prefix.
    await waitFor(() => expect(apiMock.get.mock.calls.filter(([u]) => u === '/api/me/mcp/tokens').length).toBe(2))
    fireEvent.click(screen.getByRole('button', { name: 'mcp.me.saved' }))
    await waitFor(() => expect(document.body.textContent).not.toContain(RAW))
    expect(screen.queryByLabelText('mcp.me.tokenValue')).toBeNull()
  })

  it('offers only the levels the unit allows, and a lifetime no longer than its longest', async () => {
    list.policy = { access: 'read', max_days: 7, ou: 1 }
    mount()
    await fillAndSubmit('short')
    fireEvent.change(await proofInput(), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalled())
    expect(apiMock.stepUp.mock.calls[0][3]).toEqual({ name: 'short', level: 'read', days: 7, surfaces: ['mcp'] })
  })

  it('does not offer the account level in a unit that only allows read', async () => {
    list.policy = { access: 'read', max_days: 90, ou: 1 }
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
    await screen.findByPlaceholderText('mcp.me.namePlaceholder')
    fireEvent.mouseDown(within(dialog()).getAllByRole('combobox')[0])
    await waitFor(() => { if (!document.querySelector('.ant-select-dropdown')) throw new Error('the list is not open') })
    expect(document.querySelector('.ant-select-item-option[title="mcp.level.read"]')).not.toBeNull()
    expect(document.querySelector('.ant-select-item-option[title="mcp.level.account"]')).toBeNull()
  })

  describe('surfaces', () => {
    const mountApi = () => render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><McpTokensPanel surface="api" /></App></ConfigProvider></MemoryRouter>)
    const apiList = (over: Record<string, unknown> = {}) => ({ enabled: true, api_enabled: true, policy: { access: 'account', api_access: 'account', max_days: 90, ou: 1 }, tokens: [], ...over })
    const send = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      fireEvent.change(await proofInput(), { target: { value: 'pw' } })
      fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
      await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
      return apiMock.stepUp.mock.calls[0][3]
    }
    const openForm = async () => {
      fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
      fireEvent.change(await screen.findByPlaceholderText('mcp.me.namePlaceholder'), { target: { value: 'both' } })
    }
    const box = (name: RegExp | string) => screen.getByRole('checkbox', { name }) as HTMLInputElement

    it('shows where each token works as tags, and reads a token with no surfaces as MCP only', async () => {
      list.tokens = [tok({ id: 1, name: 'script', surfaces: ['api'] }), tok({ id: 2, name: 'both', surfaces: ['mcp', 'api'] }), tok({ id: 3, name: 'old' })]
      mount()
      await screen.findByText('script')
      const rows = [...document.querySelectorAll('tbody tr')].map((r) => [...r.querySelectorAll('.rp-surface-tag')].map((t) => t.textContent))
      expect(rows).toEqual([['mcp.surface.api'], ['mcp.surface.mcp', 'mcp.surface.api'], ['mcp.surface.mcp']])
    })

    it('makes an MCP token on the connect page and offers the API as a second box', async () => {
      list = { ...list, api_enabled: true, policy: { access: 'account', api_access: 'account', max_days: 90, ou: 1 } }
      mount()
      await openForm()
      expect(box('mcp.surface.mcp').checked).toBe(true)
      expect(box('mcp.surface.api').checked).toBe(false)
      expect(await send()).toMatchObject({ surfaces: ['mcp'] })
    })

    it('makes an API token on the API page', async () => {
      list = apiList()
      mountApi()
      await openForm()
      expect(box('mcp.surface.api').checked).toBe(true)
      expect(box('mcp.surface.mcp').checked).toBe(false)
      expect(await send()).toMatchObject({ surfaces: ['api'] })
    })

    it('sends both surfaces, in the server order, when both are ticked from either page', async () => {
      list = apiList()
      mountApi()
      await openForm()
      fireEvent.click(box('mcp.surface.mcp'))
      expect((await send()).surfaces).toEqual(['mcp', 'api'])
    })

    it('will not create with no surface ticked', async () => {
      list = apiList()
      mountApi()
      await openForm()
      fireEvent.click(box('mcp.surface.api'))
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      expect(await screen.findByText('mcp.me.surfacesRequired')).toBeTruthy()
      expect(apiMock.stepUp).not.toHaveBeenCalled()
    })

    it('disables the other surface while the account cannot use it, and says so', async () => {
      list = apiList({ enabled: false })
      mountApi()
      await openForm()
      const mcp = screen.getByRole('checkbox', { name: /mcp\.surface\.mcp/ }) as HTMLInputElement
      expect(mcp.disabled).toBe(true)
      expect(mcp.closest('label')?.textContent).toContain('mcp.me.surfaceUnavailable')
    })

    it('caps the level at the lowest of the surfaces ticked', async () => {
      list = apiList({ policy: { access: 'account', api_access: 'read', max_days: 90, ou: 1 } })
      mount()
      await openForm()
      const levelOptions = async () => {
        fireEvent.mouseDown(within(dialog()).getAllByRole('combobox')[0])
        await waitFor(() => { if (!document.querySelector('.ant-select-dropdown')) throw new Error('the list is not open') })
        return [...document.querySelectorAll('.ant-select-item-option')].map((o) => o.getAttribute('title'))
      }
      expect(await levelOptions()).toEqual(['mcp.level.read', 'mcp.level.account'])
      fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
      fireEvent.click(box('mcp.surface.api'))
      await waitFor(async () => expect(await levelOptions()).toEqual(['mcp.level.read']))
    })

    it('words the panel for the surface of its page', async () => {
      list = apiList({ api_enabled: false })
      mountApi()
      expect(await screen.findByText('apiAccess.tokens.title')).toBeTruthy()
      expect(screen.getByText('apiAccess.offPortal')).toBeTruthy()
      expect(screen.queryByText('mcp.me.title')).toBeNull()
      cleanup()
      list = { ...list, enabled: false }
      mount()
      expect(await screen.findByText('mcp.me.title')).toBeTruthy()
      expect(screen.getByText('mcp.me.offPortal')).toBeTruthy()
    })

    it('keeps the assistant pointers to the connect page', async () => {
      list = apiList()
      mountApi()
      await screen.findByText('apiAccess.tokens.title')
      expect(screen.queryByText(/mcp\.me\.urlHint/)).toBeNull()
    })
  })

  describe('the permission grid', () => {
    const submit = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      fireEvent.change(await proofInput(), { target: { value: 'pw' } })
      fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
      await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
      return apiMock.stepUp.mock.calls[0][3]
    }
    const openForm = async (name = 'grid') => {
      fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
      fireEvent.change(await screen.findByPlaceholderText('mcp.me.namePlaceholder'), { target: { value: name } })
      await screen.findByLabelText('scopes.resource.reports scopes.level.write')
    }

    const accountLevel = async () => {
      fireEvent.mouseDown(within(dialog()).getAllByRole('combobox')[0])
      await waitFor(() => { if (!document.querySelector('.ant-select-item-option[title="mcp.level.account"]')) throw new Error('the list is not open') })
      fireEvent.click(document.querySelector('.ant-select-item-option[title="mcp.level.account"]')!)
    }

    it('starts on read of everything the account may grant at the read level, and names no grant when left alone', async () => {
      mount()
      await openForm()
      expect(cell('reports', 'read').checked).toBe(true)
      expect(cell('predictions', 'read').checked).toBe(true)
      expect(cell('reports', 'write').disabled).toBe(true)
      expect(await submit()).toEqual({ name: 'grid', level: 'read', days: 30, surfaces: ['mcp'] })
    })

    it('ticks the backend default at the read level, which leaves out the run and schedule reads, and sends a grant once it differs', async () => {
      mount()
      await openForm()
      // The account may grant runs:read, but a token that names no grant does not hold it: the grid must not
      // show it ticked, or the token would get less than the grid said.
      expect(cell('runs', 'none').checked).toBe(true)
      expect(cell('schedules', 'none').checked).toBe(true)
      fireEvent.click(cell('runs', 'read'))
      expect(await submit()).toEqual({ name: 'grid', level: 'read', days: 30, surfaces: ['mcp'], scopes: ['reports:read', 'tracking:read', 'predictions:read', 'runs:read'] })
    })

    it('shows exactly the backend default whatever it is: the grid holds no default of its own', async () => {
      scopesInfo.account = accountInfo(FULL, { read: ['reports:read', 'runs:read'], account: FULL })
      mount()
      await openForm()
      expect(cell('reports', 'read').checked).toBe(true)
      expect(cell('runs', 'read').checked).toBe(true)
      expect(cell('tracking', 'none').checked).toBe(true)
      expect(await submit()).toEqual({ name: 'grid', level: 'read', days: 30, surfaces: ['mcp'] })
    })

    it('offers the write cells and ticks everything grantable when the level is account', async () => {
      mount()
      await openForm()
      await accountLevel()
      await waitFor(() => expect(cell('reports', 'write').checked).toBe(true))
      expect(cell('runs', 'write').checked).toBe(true)
      expect(cell('reports', 'write').disabled).toBe(false)
    })

    it('disables what the account cannot grant', async () => {
      scopesInfo.account = accountInfo(['reports:read', 'reports:write'])
      mount()
      await openForm()
      await accountLevel()
      await waitFor(() => expect(cell('reports', 'write').disabled).toBe(false))
      expect(cell('tracking', 'read').disabled).toBe(true)
      expect(cell('runs', 'write').disabled).toBe(true)
      expect(cell('extensions', 'read').disabled).toBe(true)
      expect(cell('reports', 'write').disabled).toBe(false)
    })

    it('sends the grant when it was narrowed', async () => {
      mount()
      await openForm()
      await accountLevel()
      await waitFor(() => expect(cell('runs', 'write').checked).toBe(true))
      fireEvent.click(cell('runs', 'none'))
      fireEvent.click(cell('schedules', 'none'))
      fireEvent.click(cell('tracking', 'read'))
      expect(await submit()).toEqual({ name: 'grid', level: 'account', days: 30, surfaces: ['mcp'], scopes: ['reports:write', 'tracking:read', 'predictions:read'] })
    })

    it('refuses to create a token with nothing granted', async () => {
      scopesInfo.account = accountInfo(['reports:read'])
      mount()
      await openForm()
      fireEvent.click(cell('reports', 'none'))
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      expect(await screen.findByText('scopes.pickOne')).toBeTruthy()
      expect(document.querySelector('input[type="password"]')).toBeNull()
    })

    it('shows what each listed token holds', async () => {
      list.tokens = [tok({ id: 1, scopes: ['reports:write', 'tracking:read'] }), tok({ id: 2, name: 'open', scopes: null })]
      mount()
      await screen.findByText('laptop')
      expect(screen.getByText('scopes.resource.reports·scopes.levelShort.write')).toBeTruthy()
      expect(screen.getByText('scopes.resource.tracking·scopes.levelShort.read')).toBeTruthy()
      expect(screen.getByText('scopes.accountDefault')).toBeTruthy()
    })

    it('says which scopes the server refused', async () => {
      apiMock.stepUp.mockRejectedValue(new ApiErrorMock(403, 'no', 'scope_not_allowed', { scopes: ['runs:write'] }))
      mount()
      await openForm()
      fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
      fireEvent.change(await proofInput(), { target: { value: 'pw' } })
      fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
      expect(await findFailure('err.scope_not_allowed:{"scopes":"scopes.resource.runs·scopes.levelShort.write"}')).toBeTruthy()
    })
  })

  it('refuses a blank name before asking for a proof', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /mcp.me.create$/ }))
    await screen.findByPlaceholderText('mcp.me.namePlaceholder')
    fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
    expect(await screen.findByText('mcp.me.nameRequired')).toBeTruthy()
    expect(document.querySelector('input[type="password"]')).toBeNull()
    expect(apiMock.stepUp).not.toHaveBeenCalled()
  })

  it('reports a refusal with the server\'s reason and creates nothing on screen', async () => {
    apiMock.stepUp.mockRejectedValue(new ApiErrorMock(409, 'too many', 'mcp_too_many_tokens'))
    mount()
    await fillAndSubmit()
    fireEvent.change(await proofInput(), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    expect(await findFailure('err.mcp_too_many_tokens:{}')).toBeTruthy()
    expect(screen.queryByLabelText('mcp.me.tokenValue')).toBeNull()
  })

  it('revokes a token on its own endpoint, after confirmation', async () => {
    mount()
    await screen.findByText('laptop')
    fireEvent.click(screen.getByRole('button', { name: 'mcp.revoke laptop' }))
    expect(apiMock.del).not.toHaveBeenCalled()
    await confirm('mcp.revokeAction')
    await waitFor(() => expect(apiMock.del).toHaveBeenCalledWith('/api/me/mcp/tokens/1'))
    await waitFor(() => expect(apiMock.get.mock.calls.filter(([u]) => u === '/api/me/mcp/tokens').length).toBe(2))
  })

  describe('when MCP is not available', () => {
    it('explains a portal-wide off and cannot create, but still lists tokens to revoke', async () => {
      list.enabled = false
      mount()
      expect(await screen.findByText('mcp.me.offPortal')).toBeTruthy()
      expect((screen.getByRole('button', { name: /mcp.me.create$/ }) as HTMLButtonElement).disabled).toBe(true)
      expect(screen.getByText('laptop')).toBeTruthy()
      expect(screen.getByRole('button', { name: 'mcp.revoke laptop' })).toBeTruthy()
    })

    it('explains a unit that has it off, and cannot create', async () => {
      list.policy = { access: 'off', max_days: 90, ou: 1 }
      mount()
      expect(await screen.findByText('mcp.me.offOU')).toBeTruthy()
      expect(screen.queryByText('mcp.me.offPortal')).toBeNull()
      expect((screen.getByRole('button', { name: /mcp.me.create$/ }) as HTMLButtonElement).disabled).toBe(true)
    })

    it('shows neither notice when it is available', async () => {
      mount()
      await screen.findByText('laptop')
      expect(screen.queryByText('mcp.me.offPortal')).toBeNull()
      expect(screen.queryByText('mcp.me.offOU')).toBeNull()
    })
  })

  it('says so, with a retry, when the list cannot be read', async () => {
    apiMock.get.mockRejectedValue(new ApiErrorMock(500, 'boom'))
    mount()
    expect(await screen.findByText('mcp.loadFailed')).toBeTruthy()
    apiMock.get.mockImplementation(() => Promise.resolve(list))
    fireEvent.click(screen.getByRole('button', { name: /common.retry/ }))
    expect(await screen.findByText('laptop')).toBeTruthy()
  })
})

describe('McpTokensPanel on a wide screen', () => {
  mockWideViewport()
  beforeEach(() => {
    list = { enabled: true, policy: { access: 'account', max_days: 90, ou: 1 }, tokens: [tok({ id: 1 })] }
    apiMock.get.mockReset().mockImplementation(() => Promise.resolve(list))
  })

  it('keeps the source address out of the default columns', async () => {
    mount()
    await screen.findByText('laptop')
    expect(screen.queryByText('198.51.100.9')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'mcp.col.address' })).toBeNull()
  })
})

describe('McpTokensPanel with the portal address', () => {
  beforeEach(() => {
    list = { enabled: true, public_url: 'https://portal.example.com', policy: { access: 'account', max_days: 90, ou: 1 }, tokens: [] }
    apiMock.get.mockReset().mockImplementation(() => Promise.resolve(list))
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true, token: RAW, item: tok({ id: 3 }) })
  })

  it('writes the client lines with the configured public URL, not the address in the browser bar', async () => {
    mountFor('claude-code')
    await createToken()
    const claude = await codeText()
    expect(claude).toContain('https://portal.example.com/mcp')
    expect(claude).not.toContain(window.location.origin)
  })
})

describe('McpTokensPanel creating through an identity provider (step-up by SSO only)', () => {
  const realLocation = window.location
  let assigned = ''
  beforeEach(() => {
    sessionStorage.clear()
    assigned = ''
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { pathname: '/connect', search: '', origin: realLocation.origin, set href(v: string) { assigned = v }, get href() { return assigned } },
    })
    list = { enabled: true, policy: { access: 'account', max_days: 90, ou: 1 }, tokens: [] }
    apiMock.get.mockReset().mockImplementation((url: string) => Promise.resolve(url === '/api/account/stepup/policy'
      ? { password: false, sso: true, providers: [{ slug: 'corp', kind: 'oidc', name: 'Corp', icon: '' }] }
      : list))
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true, token: RAW, item: tok({ id: 3, name: 'work laptop' }) })
  })
  afterEach(() => { Object.defineProperty(window, 'location', { configurable: true, value: realLocation }); sessionStorage.clear() })

  it('remembers the form, never a token, and comes back to the same section', async () => {
    mount()
    await fillAndSubmit()
    fireEvent.click(await screen.findByRole('button', { name: /account.confirmViaSSO/ }))
    // The round trip returns to this very section, so the panel is mounted again on the far side.
    expect(assigned).toContain('/api/auth/oidc/corp/start?purpose=step_up&next=')
    expect(decodeURIComponent(assigned)).toContain('next=/connect')
    expect(sessionStorage.getItem('rp_stepup_resume')).toBe('mcp-create')
    const kept = Object.values(sessionStorage).join(' ')
    expect(kept).toContain('work laptop')
    expect(kept).not.toContain('rpm_')
    expect(apiMock.stepUp).not.toHaveBeenCalled()
  })

  it('finishes the creation on the way back with an empty typed proof, and forgets the form', async () => {
    mount()
    await fillAndSubmit()
    fireEvent.click(await screen.findByRole('button', { name: /account.confirmViaSSO/ }))
    cleanup()
    mount()
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledTimes(1))
    expect(apiMock.stepUp).toHaveBeenCalledWith('POST', '/api/me/mcp/tokens', '', { name: 'work laptop', level: 'read', days: 30, surfaces: ['mcp'] })
    expect((await screen.findByLabelText('mcp.me.tokenValue') as HTMLInputElement).value).toBe(RAW)
    expect(sessionStorage.getItem('rp_stepup_resume')).toBeNull()
    expect(Object.values(sessionStorage).join(' ')).not.toContain('work laptop')
  })

  it('does not create anything on a visit that is not a step-up return', async () => {
    mount()
    await screen.findByRole('button', { name: /mcp.me.create$/ })
    expect(apiMock.stepUp).not.toHaveBeenCalled()
  })
})
