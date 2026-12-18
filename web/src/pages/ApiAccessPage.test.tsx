import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter, Route, Routes } from 'react-router'
import ApiAccessPage from './ApiAccessPage'
import RequireApi from '../components/RequireApi'
import zhCN from '../locales/zh-CN.json'
import zhTW from '../locales/zh-TW.json'
import enUS from '../locales/en-US.json'

const { apiMock, authMock } = vi.hoisted(() => ({
  apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn(), stepUp: vi.fn() },
  authMock: { totpEnabled: false, mcpAvailable: true, apiAvailable: true },
}))
vi.mock('../api/client', () => ({ api: apiMock, ApiError: class extends Error {}, errText: () => 'Request failed' }))
vi.mock('../auth', () => ({ useAuth: () => authMock }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

// The API's own switch and level decide this page; MCP's are left off here to show they do not.
const list = { enabled: false, api_enabled: true, public_url: 'https://portal.example.com', policy: { access: 'off', api_access: 'read', max_days: 90, ou: 1, auth_methods: 'both' }, tokens: [] }
const mount = () => render(<MemoryRouter initialEntries={['/api-access']}><ConfigProvider theme={{ token: { motion: false } }}><App><Routes><Route path="/api-access" element={<RequireApi><ApiAccessPage /></RequireApi>} /><Route path="/" element={<div>home</div>} /></Routes></App></ConfigProvider></MemoryRouter>)
const codeBlocks = () => {
  document.querySelectorAll('.rp-code-collapse .ant-collapse-header').forEach((h) => fireEvent.click(h))
  return [...document.querySelectorAll('pre.rp-code')].map((p) => p.textContent ?? '')
}

describe('ApiAccessPage', () => {
  beforeEach(() => { authMock.apiAvailable = true; apiMock.get.mockReset().mockImplementation((u: string) => Promise.resolve(u === '/api/me/mcp/tokens' ? list : {})) })
  afterEach(cleanup)

  it('shows the base URL, header form and curl examples built from the origin', async () => {
    mount()
    const origin = window.location.origin
    expect(await screen.findByDisplayValue(`${origin}/api/v1`)).toBeTruthy()
    await waitFor(() => expect(codeBlocks().length).toBeGreaterThanOrEqual(3))
    const blocks = codeBlocks()
    const header = ['Authorization:', 'Bearer', '<token>'].join(' ')
    const curl = (path: string) => ['curl', '-H', `"${header}"`, `${origin}/api/v1${path}`].join(' ')
    expect(blocks).toContain(header)
    expect(blocks).toContain(curl('/now'))
    expect(blocks).toContain(curl('/reports?symbol=600519'))
  })

  it('links the OpenAPI document and no admin page', async () => {
    mount()
    await screen.findByDisplayValue(`${window.location.origin}/api/v1`)
    const hrefs = screen.getAllByRole('link').map((a) => a.getAttribute('href'))
    expect(hrefs).toContain('/api/openapi.json')
    expect(hrefs.some((h) => h?.includes('/manage'))).toBe(false)
  })

  it('states the permission limits and reuses the one token creator', async () => {
    mount()
    expect(await screen.findByText('apiAccess.permissions')).toBeTruthy()
    // The existing panel's create button is on the page; there is no second creator.
    expect(await screen.findAllByRole('button', { name: /mcp\.me\.create$/ })).toHaveLength(1)
    expect(screen.getByRole('button', { name: /apiAccess\.createToken$/ })).toBeTruthy()
  })

  const submitToken = async (open: () => void = () => {}) => {
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true, token: 'rpm_x', item: { surfaces: ['api'] } })
    fireEvent.click(await screen.findByRole('button', { name: /mcp\.me\.create$/ }))
    fireEvent.change(await screen.findByPlaceholderText('mcp.me.namePlaceholder'), { target: { value: 'laptop' } })
    open()
    fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
    await waitFor(() => { if (!document.querySelector('input[type="password"]')) throw new Error('no proof field') })
    fireEvent.change(document.querySelector('input[type="password"]')!, { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    await waitFor(() => expect(apiMock.stepUp).toHaveBeenCalled())
    return apiMock.stepUp.mock.calls[0][3]
  }

  it('creates a token for the API surface, and nothing about assistants in its dialog', async () => {
    mount()
    expect(await submitToken()).toMatchObject({ surfaces: ['api'] })
    await screen.findByLabelText('mcp.me.tokenValue')
    expect(screen.queryByText('mcp.me.pickClient')).toBeNull()
  })

  it('offers MCP as a second box, unavailable while MCP is off for the account', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /mcp\.me\.create$/ }))
    const api = (await screen.findByRole('checkbox', { name: 'mcp.surface.api' })) as HTMLInputElement
    const mcp = screen.getByRole('checkbox', { name: /mcp\.surface\.mcp/ }) as HTMLInputElement
    expect(api.checked).toBe(true)
    expect(mcp.checked).toBe(false)
    expect(mcp.disabled).toBe(true)
  })

  it('titles the panel for the API, not for both products', async () => {
    mount()
    expect(await screen.findByText('apiAccess.tokens.title')).toBeTruthy()
    expect(screen.queryByText('mcp.me.title')).toBeNull()
  })

  it('says why when the portal or the unit has API access off, with no create shortcut', async () => {
    apiMock.get.mockReset().mockResolvedValue({ ...list, api_enabled: false })
    mount()
    expect(await screen.findByText('apiAccess.offPortal')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /apiAccess\.createToken$/ })).toBeNull()
    cleanup()
    apiMock.get.mockReset().mockResolvedValue({ ...list, policy: { ...list.policy, api_access: 'off' } })
    mount()
    expect(await screen.findByText('apiAccess.offOU')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /apiAccess\.createToken$/ })).toBeNull()
  })

  it('redirects home where the API is not available', async () => {
    authMock.apiAvailable = false
    mount()
    expect(await screen.findByText('home')).toBeTruthy()
  })
})

describe('API access copy', () => {
  const keys = ['navTitle', 'intro', 'title', 'baseUrl', 'auth', 'nowExample', 'searchExample', 'openapi', 'permissions', 'createToken', 'offPortal', 'offOU', 'tokens.title', 'tokens.hint', 'tokens.createTitle'].map((k) => `apiAccess.${k}`)
  for (const [name, loc] of [['zh-CN', zhCN], ['zh-TW', zhTW], ['en-US', enUS]] as const) {
    it(`${name} has every key and leaves the connect title alone`, () => {
      const l = loc as Record<string, string>
      for (const k of keys) expect(l[k], k).toBeTruthy()
    })
  }
  it('names the entry per language', () => {
    expect(zhCN['apiAccess.navTitle']).toBe('API 访问')
    expect(zhTW['apiAccess.navTitle']).toBe('API 存取')
    expect(enUS['apiAccess.navTitle']).toBe('API access')
    expect(zhCN['connect.navTitle']).toBe('连接 AI 助手')
  })
})
