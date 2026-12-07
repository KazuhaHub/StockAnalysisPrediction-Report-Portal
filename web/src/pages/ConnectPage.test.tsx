import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter } from 'react-router'
import ConnectPage from './ConnectPage'

const { apiMock, authMock } = vi.hoisted(() => ({
  apiMock: { get: vi.fn(), post: vi.fn(), del: vi.fn(), stepUp: vi.fn() },
  authMock: { totpEnabled: false, mcpAvailable: true },
}))
vi.mock('../api/client', () => ({ api: apiMock, ApiError: class extends Error {}, errText: () => 'Request failed' }))
vi.mock('../auth', () => ({ useAuth: () => authMock }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const list = { enabled: true, public_url: 'https://portal.example.com', policy: { access: 'read', max_days: 90, ou: 1 }, tokens: [] }
/** The text of the code block on screen: long blocks start collapsed, so open them first. */
const codeText = async () => {
  document.querySelectorAll('.rp-code-collapse .ant-collapse-header').forEach((h) => fireEvent.click(h))
  await waitFor(() => { if (!document.querySelector('pre.rp-code')) throw new Error('no code block') })
  return document.querySelector('pre.rp-code')!.textContent!
}
const mount = () => render(<MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App><ConnectPage /></App></ConfigProvider></MemoryRouter>)

describe('ConnectPage', () => {
  beforeEach(() => { apiMock.get.mockReset().mockResolvedValue(list) })
  afterEach(cleanup)

  it('loads the account\'s tokens once for the whole page', async () => {
    mount()
    await screen.findByText('mcp.me.title')
    expect(apiMock.get.mock.calls.filter(([u]) => u === '/api/me/mcp/tokens')).toHaveLength(1)
  })

  it('keeps the one-time token dialog when the list refresh after creating fails', async () => {
    apiMock.stepUp.mockReset().mockResolvedValue({ ok: true, token: 'rpm_onetimevalue0123456789', item: {} })
    let refreshes = 0
    apiMock.get.mockReset().mockImplementation((url: string) => {
      if (url !== '/api/me/mcp/tokens') return Promise.resolve({})
      refreshes += 1
      return refreshes === 1 ? Promise.resolve(list) : Promise.reject(new Error('boom'))
    })
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /mcp\.me\.create$/ }))
    fireEvent.change(await screen.findByPlaceholderText('mcp.me.namePlaceholder'), { target: { value: 'laptop' } })
    fireEvent.click(screen.getByRole('button', { name: 'mcp.me.createAction' }))
    await waitFor(() => { if (!document.querySelector('input[type="password"]')) throw new Error('no proof field') })
    fireEvent.change(document.querySelector('input[type="password"]')!, { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'account.confirmOk' }))
    const field = (await screen.findByLabelText('mcp.me.tokenValue')) as HTMLInputElement
    await waitFor(() => expect(refreshes).toBeGreaterThanOrEqual(2))
    // The page is still there, with the guides and the dialog that holds the only copy of the token.
    expect(field.value).toBe('rpm_onetimevalue0123456789')
    expect(screen.getByLabelText('mcp.me.tokenValue')).toBeTruthy()
    expect(screen.getByText('connect.chooseTitle')).toBeTruthy()
    expect(screen.queryByText('connect.loadFailed')).toBeNull()
  })

  it('shows the address again, with its own copy button, inside the chosen assistant\'s guide', async () => {
    mount()
    expect(await screen.findAllByDisplayValue('https://portal.example.com/mcp')).toHaveLength(1)
    fireEvent.click(await screen.findByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getAllByDisplayValue('https://portal.example.com/mcp')).toHaveLength(2)
    expect(screen.getAllByRole('button', { name: /common\.copy/ })).toHaveLength(2)
  })

  it('leads WorkBuddy with the configuration to paste and the sign-in step', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getByText(/connect\.client\.workbuddy\.s3/)).toBeTruthy()
    expect(await codeText()).toContain('"type": "streamableHttp"')
    expect(screen.getAllByRole('link', { name: /connect\.docs/ }).map((a) => a.getAttribute('href'))).toContain('https://www.codebuddy.cn/docs/ide/User-guide/MCP')
  })

  it('offers ChatGPT no token fallback, and Claude one with the form\'s own fields', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /ChatGPT/ }))
    expect(screen.queryByText('connect.tokenTitle')).toBeNull()
    expect(screen.queryByText('connect.tokenFilled')).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: /^Claude/ }))
    expect(screen.getByText('connect.tokenTitle')).toBeTruthy()
  })

  it('lists Trae among the developer tools', async () => {
    mount()
    fireEvent.click(await screen.findByText('connect.group.dev'))
    expect(await screen.findByRole('radio', { name: /Trae/ })).toBeTruthy()
  })

  it('leads with the address, and chat apps before developer tools', async () => {
    mount()
    const address = await screen.findByDisplayValue('https://portal.example.com/mcp')
    expect(address).toBeTruthy()
    expect(screen.getByRole('button', { name: /common\.copy/ })).toBeTruthy()
    const groups = screen.getAllByRole('radiogroup')
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual(['connect.group.chat'])
    // Developer tools are collapsed: their cards are not rendered until it is opened.
    expect(screen.queryByRole('radio', { name: /Claude Code/ })).toBeNull()
    expect(screen.getByRole('radio', { name: /^Claude/ })).toBeTruthy()
    expect(screen.getByRole('radio', { name: /ChatGPT/ })).toBeTruthy()
  })

  it('shows the numbered steps of the chosen chat app, with the address in them', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /ChatGPT/ }))
    expect(screen.getByText('connect.stepsTitle:{"name":"ChatGPT"}')).toBeTruthy()
    expect(screen.getByText(/connect\.client\.chatgpt\.s1/)).toBeTruthy()
    expect(screen.getByText(/connect\.client\.chatgpt\.s6/)).toBeTruthy()
    expect(screen.getByRole('radio', { name: /ChatGPT/ }).getAttribute('aria-checked')).toBe('true')
  })

  it('opens the developer tools group and offers a command and the token path', async () => {
    mount()
    fireEvent.click(await screen.findByText('connect.group.dev'))
    fireEvent.click(await screen.findByRole('radio', { name: /Claude Code/ }))
    expect(screen.getByText('claude mcp add --transport http report-portal https://portal.example.com/mcp')).toBeTruthy()
    // The token path is the advanced fallback: present as a closed section.
    expect(screen.getByText('connect.tokenTitle')).toBeTruthy()
  })

  it('carries the account\'s tokens and connected apps: create, list and revoke live on this page', async () => {
    apiMock.get.mockResolvedValue({ ...list, tokens: [{ id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective_level: 'read', client_id: '', status: 'active', created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '', last_used_ip: '', revoked_at: '', revoked_by: '' }] })
    mount()
    expect(await screen.findByText('mcp.me.title')).toBeTruthy()
    expect(await screen.findByText('laptop')).toBeTruthy()
    expect(screen.getByRole('button', { name: /mcp\.me\.create$/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: /mcp\.revoke laptop/ })).toBeTruthy()
  })

  it('opens the token path straight away for a client that has no other', async () => {
    mount()
    fireEvent.click(await screen.findByText('connect.group.dev'))
    fireEvent.click(await screen.findByRole('radio', { name: /Cline/ }))
    expect(screen.getByText('connect.tokenOnly:{"name":"Cline"}')).toBeTruthy()
    expect(await screen.findByText('mcp.me.title')).toBeTruthy()
  })

  it('falls back to the page origin when no public URL is set', async () => {
    apiMock.get.mockResolvedValue({ ...list, public_url: '' })
    mount()
    expect(await screen.findByDisplayValue(`${window.location.origin}/mcp`)).toBeTruthy()
  })

  it('names the official documentation of the chosen app', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /^Claude/ }))
    const link = screen.getByRole('link', { name: /connect\.docs/ })
    expect(link.getAttribute('href')).toMatch(/^https:\/\/support\.claude\.com\//)
    expect(within(link.parentElement as HTMLElement).getByText(/connect\.docs/)).toBeTruthy()
  })
})
