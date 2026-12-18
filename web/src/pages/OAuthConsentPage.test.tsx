import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter } from 'react-router'
import OAuthConsentPage from './OAuthConsentPage'

const { apiMock, authMock, ApiErrorMock, navMock } = vi.hoisted(() => {
  class ApiErrorMock extends Error {
    status: number
    code?: string
    data?: unknown
    constructor(status: number, message: string, code?: string, data?: unknown) { super(message); this.status = status; this.code = code; this.data = data }
  }
  return {
    apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn(), stepUp: vi.fn() },
    authMock: { user: 'alice', totpEnabled: false },
    navMock: vi.fn(),
    ApiErrorMock,
  }
})
vi.mock('../api/client', () => ({
  api: apiMock,
  ApiError: ApiErrorMock,
  errText: (e: unknown) => (e instanceof Error ? e.message : 'Request failed'),
}))
vi.mock('../auth', () => ({ useAuth: () => authMock }))
vi.mock('../lib/hardNavigate', () => ({ hardNavigate: (u: string) => navMock(u) }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const info = (over: Record<string, unknown> = {}) => ({
  enabled: true, access: 'account', allowed_levels: ['read', 'account'], default_level: 'read', lifetime_days: 90,
  client: { id: 'rpc_x', name: 'Claude' }, redirect: { uri: 'https://claude.ai/api/mcp/auth_callback', kind: 'web', host: 'claude.ai' },
  ...over,
})
let current: Record<string, unknown>
const mount = (search = '?request=req123') => render(
  <MemoryRouter initialEntries={[`/oauth/consent${search}`]}>
    <ConfigProvider theme={{ token: { motion: false } }}><App><OAuthConsentPage /></App></ConfigProvider>
  </MemoryRouter>,
)

const SCOPED = {
  allowed_scopes: ['reports:read', 'reports:write', 'tracking:read', 'tracking:write', 'predictions:read', 'runs:read', 'runs:write'],
  // What the backend ticks for a client that named nothing: the library's reads, not the run reads.
  default_scopes: ['reports:read', 'tracking:read', 'predictions:read'],
  requested_scopes: ['reports:read', 'tracking:read', 'predictions:read'],
  scopes_named: false,
}
// GET /api/scopes: the backend's default grant per level, which the page ticks when the person changes the level.
const BACKEND_DEFAULTS = {
  read: ['reports:read', 'tracking:read', 'predictions:read'],
  account: ['reports:read', 'reports:write', 'tracking:read', 'tracking:write', 'predictions:read', 'runs:read', 'runs:write'],
}
const scopesAnswer = { levels: ['read', 'write'], resources: [], machine_presets: [], account: { level: 'account', enabled: true, grantable: BACKEND_DEFAULTS.account, defaults: BACKEND_DEFAULTS } }
const box = (scope: string) => screen.getByRole('checkbox', { name: `scopes.word.${scope.replace(':', '.')}` }) as HTMLInputElement
const allowButton = () => screen.getByRole('button', { name: 'oauth.consent.allow' })

describe('OAuthConsentPage scopes', () => {
  beforeEach(() => {
    sessionStorage.clear()
    navMock.mockReset()
    current = info({ recent_signin: true, ...SCOPED })
    apiMock.get.mockReset().mockImplementation((url: string) =>
      Promise.resolve(url === '/api/account/stepup/policy' ? { password: true, sso: false } : url === '/api/scopes' ? scopesAnswer : current))
    apiMock.post.mockReset().mockResolvedValue({ redirect: 'https://claude.ai/cb?code=c' })
    apiMock.stepUp.mockReset()
  })
  afterEach(() => cleanup())

  it('lists the scopes in words, ticked as the server defaults them', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    expect(box('reports:read').checked).toBe(true)
    expect(box('reports:write').checked).toBe(false)
    expect(box('runs:read').checked).toBe(false)
    expect(box('predictions:read').checked).toBe(true)
  })

  it('ticks the backend default for the level the person picks, and sends no scopes while it is unchanged', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    fireEvent.click(await screen.findByLabelText('oauth.consent.level.account'))
    await waitFor(() => expect(box('runs:write').checked).toBe(true))
    // Back to read: the read default again, without the run reads the account could also grant.
    fireEvent.click(await screen.findByLabelText('oauth.consent.level.read'))
    await waitFor(() => expect(box('runs:read').checked).toBe(false))
    expect(box('tracking:read').checked).toBe(true)
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, level: 'read' }))
  })

  it('sends only the level when the boxes were left alone, as before the registry', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, level: 'read' }))
  })

  it('sends the scopes that stay ticked when the person unticks one', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.runs.read' })
    fireEvent.click(box('tracking:read'))
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, level: 'read', scopes: ['reports:read', 'predictions:read'] }))
  })

  it('ticks read with write, and unticks write with read', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.write' })
    fireEvent.click(await screen.findByLabelText('oauth.consent.level.account'))
    fireEvent.click(box('tracking:read'))
    expect(box('tracking:read').checked).toBe(false)
    fireEvent.click(box('tracking:write'))
    expect(box('tracking:write').checked).toBe(true)
    expect(box('tracking:read').checked).toBe(true)
    fireEvent.click(box('tracking:read'))
    expect(box('tracking:write').checked).toBe(false)
  })

  it('offers the write boxes only at the account level, and ticks everything the account may grant there', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.write' })
    expect(box('reports:write').disabled).toBe(true)
    fireEvent.click(await screen.findByLabelText('oauth.consent.level.account'))
    await waitFor(() => expect(box('reports:write').disabled).toBe(false))
    expect(box('reports:write').checked).toBe(true)
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, level: 'account' }))
  })

  it('shows only what the client asked for when it named scopes, with no level choice, and sends them', async () => {
    current = info({ recent_signin: true, ...SCOPED, scopes_named: true, requested_scopes: ['reports:read', 'reports:write', 'tracking:read'], default_scopes: ['reports:read', 'reports:write', 'tracking:read'] })
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.write' })
    expect(screen.queryByRole('checkbox', { name: 'scopes.word.runs.read' })).toBeNull()
    expect(screen.queryByLabelText('oauth.consent.level.account')).toBeNull()
    fireEvent.click(box('tracking:read'))
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, scopes: ['reports:write'] }))
  })

  it('sends a named request as it stands when nothing was unticked', async () => {
    current = info({ recent_signin: true, ...SCOPED, scopes_named: true, requested_scopes: ['reports:read', 'tracking:read'], default_scopes: ['reports:read', 'tracking:read'] })
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    fireEvent.click(allowButton())
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, scopes: ['reports:read', 'tracking:read'] }))
  })

  it('shows a requested scope the account cannot grant as unavailable and unticked', async () => {
    current = info({ recent_signin: true, ...SCOPED, scopes_named: true, requested_scopes: ['reports:read', 'runs:write', 'runs:read'], default_scopes: ['reports:read'], allowed_scopes: ['reports:read'] })
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.runs.write' })
    expect(box('runs:write').disabled).toBe(true)
    expect(box('runs:write').checked).toBe(false)
  })

  it('does not allow an approval with nothing ticked', async () => {
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    for (const s of ['reports:read', 'tracking:read', 'predictions:read']) fireEvent.click(box(s))
    expect((allowButton() as HTMLButtonElement).disabled).toBe(true)
  })

  it('says which scopes the server refused', async () => {
    apiMock.post.mockRejectedValue(new ApiErrorMock(403, 'no', 'scope_not_allowed', { scopes: ['runs:write'] }))
    mount()
    await screen.findByRole('checkbox', { name: 'scopes.word.reports.read' })
    fireEvent.click(box('runs:read'))
    fireEvent.click(allowButton())
    expect(await screen.findByText('err.scope_not_allowed:{"scopes":"scopes.resource.runs·scopes.levelShort.write"}')).toBeTruthy()
  })
})

describe('OAuthConsentPage', () => {
  beforeEach(() => {
    sessionStorage.clear()
    current = info()
    navMock.mockReset()
    apiMock.get.mockReset().mockImplementation((url: string) =>
      Promise.resolve(url === '/api/account/stepup/policy' ? { password: true, sso: false } : current))
    apiMock.post.mockReset().mockResolvedValue({ redirect: 'https://claude.ai/api/mcp/auth_callback?error=access_denied&state=s' })
    apiMock.stepUp.mockReset().mockResolvedValue({ redirect: 'https://claude.ai/api/mcp/auth_callback?code=c1&state=s' })
  })
  afterEach(() => cleanup())

  it('names the app and where it is sent back to, so a made-up name can be checked against its address', async () => {
    mount()
    expect(await screen.findByText('oauth.consent.title:{"name":"Claude"}')).toBeTruthy()
    expect(screen.getByText('oauth.consent.sendBack.web:{"host":"claude.ai"}')).toBeTruthy()
    expect(screen.getByText('oauth.consent.unverified')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith('/api/oauth/requests/req123')
  })

  it('names the app by its scheme when the app is sent back through a custom scheme', async () => {
    current = info({ redirect: { uri: 'workbuddy://callback', kind: 'app', host: 'workbuddy' } })
    mount()
    expect(await screen.findByText('oauth.consent.sendBack.app:{"host":"workbuddy"}')).toBeTruthy()
  })

  it('says how long it stays connected and how to disconnect, in plain words', async () => {
    mount()
    expect(await screen.findByText('oauth.consent.stays:{"count":90}')).toBeTruthy()
    expect(screen.getByText('oauth.consent.revokeHint')).toBeTruthy()
  })

  it('links the disconnect hint to the connect page tab that lists connected assistants', async () => {
    mount()
    const link = await screen.findByRole('link', { name: /connect\.tab\.manage/ })
    expect(link.getAttribute('href')).toBe('/connect?tab=manage')
    // The consent page stays open behind it: the link opens in a new tab, without handing it this window.
    expect(link.getAttribute('target')).toBe('_blank')
    expect(link.getAttribute('rel')).toContain('noopener')
    expect(link.textContent).toContain('nav.workbench')
    expect(link.textContent).toContain('connect.navTitle')
  })

  it('says it stays connected until disconnected when the unit has no limit', async () => {
    current = info({ lifetime_days: 0 })
    mount()
    expect(await screen.findByText('oauth.consent.staysForever')).toBeTruthy()
  })

  it('asks for the proof, then approves at the chosen level and goes back to the app', async () => {
    mount()
    fireEvent.click(await screen.findByLabelText('oauth.consent.level.account'))
    fireEvent.click(screen.getByRole('button', { name: 'oauth.consent.allow' }))
    const field = await waitFor(() => {
      const el = document.querySelector('input[type="password"]')
      if (!el) throw new Error('no proof field')
      return el as HTMLInputElement
    })
    fireEvent.change(field, { target: { value: 'my-password' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalledWith('POST', '/api/oauth/requests/req123/decision', 'my-password', { allow: true, level: 'account' }))
    await waitFor(() => expect(navMock).toHaveBeenCalledWith('https://claude.ai/api/mcp/auth_callback?code=c1&state=s'))
  })

  it('approves without a password prompt when the person signed in a moment ago', async () => {
    current = info({ recent_signin: true })
    apiMock.post.mockResolvedValue({ redirect: 'https://claude.ai/api/mcp/auth_callback?code=c2&state=s' })
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'oauth.consent.allow' }))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: true, level: 'read' }))
    await waitFor(() => expect(navMock).toHaveBeenCalledWith('https://claude.ai/api/mcp/auth_callback?code=c2&state=s'))
    expect(apiMock.stepUp).not.toHaveBeenCalled()
    expect(document.querySelector('input[type="password"]')).toBeNull()
  })

  it('asks for the proof after all when the server finds the sign-in too old', async () => {
    current = info({ recent_signin: true })
    apiMock.post.mockRejectedValue(new ApiErrorMock(403, 'confirm with your password or a current code first'))
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'oauth.consent.allow' }))
    await waitFor(() => expect(document.querySelector('input[type="password"]')).not.toBeNull())
    expect(navMock).not.toHaveBeenCalled()
  })

  it('offers only the levels the unit allows', async () => {
    current = info({ access: 'read', allowed_levels: ['read'] })
    mount()
    expect(await screen.findByLabelText('oauth.consent.level.read')).toBeTruthy()
    expect(screen.queryByLabelText('oauth.consent.level.account')).toBeNull()
  })

  it('denies without asking for a proof', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'oauth.consent.deny' }))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: false }))
    await waitFor(() => expect(navMock).toHaveBeenCalledWith('https://claude.ai/api/mcp/auth_callback?error=access_denied&state=s'))
    expect(apiMock.stepUp).not.toHaveBeenCalled()
  })

  it('explains, with no Allow button, when the whole portal has MCP off', async () => {
    current = info({ enabled: false, allowed_levels: [], default_level: '' })
    mount()
    expect(await screen.findByText('oauth.consent.offPortal')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'oauth.consent.allow' })).toBeNull()
    expect(screen.getByRole('button', { name: 'oauth.consent.deny' })).toBeTruthy()
  })

  it('explains, with no Allow button, when the unit has MCP off', async () => {
    current = info({ access: 'off', allowed_levels: [], default_level: '' })
    mount()
    expect(await screen.findByText('oauth.consent.offOU')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'oauth.consent.allow' })).toBeNull()
  })

  it('shows an expired request as expired, not as a failure to load', async () => {
    apiMock.get.mockReset().mockRejectedValue(new ApiErrorMock(410, 'gone', 'oauth_request_expired'))
    mount()
    expect(await screen.findByText('oauth.consent.expiredTitle')).toBeTruthy()
  })

  it('explains a request the server refused to start, naming no button that could approve it', async () => {
    mount('?error=invalid_client')
    expect(await screen.findByText('oauth.consent.err.invalid_client')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'oauth.consent.allow' })).toBeNull()
    expect(apiMock.get).not.toHaveBeenCalled()
  })

  it('says there is no request when opened with nothing', async () => {
    mount('')
    expect(await screen.findByText('oauth.consent.noRequest')).toBeTruthy()
  })

  it('says OAuth is not allowed when the request is refused for the unit\'s sign-in methods', async () => {
    apiMock.get.mockReset().mockRejectedValue(new ApiErrorMock(403, 'no', 'mcp_oauth_method_off'))
    mount()
    expect(await screen.findByText('oauth.consent.err.oauth_not_allowed')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'oauth.consent.allow' })).toBeNull()
  })

  it('offers a button that sends the refusal back to the app', async () => {
    apiMock.get.mockReset().mockRejectedValue(new ApiErrorMock(403, 'no', 'mcp_oauth_method_off'))
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'oauth.consent.backToApp' }))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/oauth/requests/req123/decision', { allow: false }))
    await waitFor(() => expect(navMock).toHaveBeenCalledWith('https://claude.ai/api/mcp/auth_callback?error=access_denied&state=s'))
  })
})
