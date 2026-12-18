import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { MemoryRouter, useLocation } from 'react-router'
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
/** Shows the current query string, so a test can see what the address keeps. */
function Where() { return <output data-testid="where">{useLocation().search}</output> }
/** The "More" toggle of a group (0 chat apps, 1 developer tools). */
const moreButton = (group: 0 | 1) => within(screen.getAllByRole('radiogroup')[group].closest('.rp-connect-chipbar') as HTMLElement).queryByRole('button', { name: /connect\.(more|less)/ })
const names = (group: 0 | 1) => within(screen.getAllByRole('radiogroup')[group]).getAllByRole('radio').map((r) => [...r.childNodes].filter((n) => !(n as Element).classList?.contains('rp-connect-icon')).map((n) => n.textContent).join(''))
const mount = (at = '/connect') => render(<MemoryRouter initialEntries={[at]}><ConfigProvider theme={{ token: { motion: false } }}><App><ConnectPage /><Where /></App></ConfigProvider></MemoryRouter>)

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
    fireEvent.click(await screen.findByRole('tab', { name: 'connect.tab.manage' }))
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
    expect(screen.getByText('connect.tab.add')).toBeTruthy()
    expect(screen.queryByText('connect.loadFailed')).toBeNull()
  })

  it('opens on a chosen chat app, with the address once inside its card', async () => {
    mount()
    expect(await screen.findAllByDisplayValue('https://portal.example.com/mcp')).toHaveLength(1)
    expect(screen.getByRole('radio', { name: /^Claude$/ }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByText('connect.stepsTitle:{"name":"Claude"}')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getAllByDisplayValue('https://portal.example.com/mcp')).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: /common\.copy/ })).toHaveLength(1)
  })

  it('leads WorkBuddy with the configuration to paste and the sign-in step', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getByText(/connect\.client\.workbuddy\.s3/)).toBeTruthy()
    expect(await codeText()).toContain('"type": "streamableHttp"')
    expect(screen.getAllByRole('link', { name: /connect\.docs/ }).map((a) => a.getAttribute('href'))).toContain('https://www.codebuddy.cn/docs/ide/User-guide/MCP')
  })

  it('offers ChatGPT no token fallback, and Claude one behind a single link', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /ChatGPT/ }))
    expect(screen.queryByRole('button', { name: 'connect.tokenSwitch' })).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: /^Claude$/ }))
    const toggle = screen.getByRole('button', { name: 'connect.tokenSwitch' })
    expect(screen.queryByText(/connect\.client\.claude\.t1/)).toBeNull()
    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(await screen.findByText(/connect\.client\.claude\.t1/)).toBeTruthy()
  })

  it('names the token copy of a configuration apart from the sign-in copy, and shows each assistant\'s logo', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getByRole('radio', { name: /WorkBuddy/ }).querySelector('.rp-connect-icon svg')).toBeTruthy()
    expect(screen.getAllByText('connect.snippet.json')).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'connect.tokenSwitch' }))
    expect(await screen.findByText('connect.tokenHeading')).toBeTruthy()
    expect(screen.getByText(/connect\.snippetWithToken/)).toBeTruthy()
    expect(screen.getAllByText('connect.snippet.json')).toHaveLength(1)
  })

  it('lists chat apps before developer tools, all visible at once', async () => {
    mount()
    await screen.findByDisplayValue('https://portal.example.com/mcp')
    const groups = screen.getAllByRole('radiogroup')
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual(['connect.group.chat', 'connect.group.dev'])
    expect(within(groups[1]).getByRole('radio', { name: /Trae/ })).toBeTruthy()
    expect(within(groups[1]).getByRole('radio', { name: /Claude Code/ })).toBeTruthy()
  })

  it('shows the numbered steps of the chosen chat app', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /ChatGPT/ }))
    expect(screen.getByText('connect.stepsTitle:{"name":"ChatGPT"}')).toBeTruthy()
    const steps = document.querySelectorAll('.rp-connect-steps > li')
    expect(steps).toHaveLength(6)
    expect(screen.getByRole('radio', { name: /ChatGPT/ }).getAttribute('aria-checked')).toBe('true')
  })

  it('gives a developer tool its command, with the token path behind the link', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /Claude Code/ }))
    expect(screen.getByText('claude mcp add --transport http report-portal https://portal.example.com/mcp')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'connect.tokenSwitch' })).toBeTruthy()
  })

  it('carries the account\'s tokens and connected apps: create, list and revoke live on this page', async () => {
    apiMock.get.mockResolvedValue({ ...list, tokens: [{ id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: { mcp: { level: 'read' } }, client_id: '', status: 'active', created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '', last_used_ip: '', revoked_at: '', revoked_by: '' }] })
    mount()
    fireEvent.click(await screen.findByRole('tab', { name: 'connect.tab.manage' }))
    expect(await screen.findByText('mcp.me.title')).toBeTruthy()
    expect(await screen.findByText('laptop')).toBeTruthy()
    expect(screen.getByRole('button', { name: /mcp\.me\.create$/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: /mcp\.revoke laptop/ })).toBeTruthy()
  })

  it('opens the token path straight away for a client that has no other, and its button leads to the tokens tab', async () => {
    mount('/connect?client=cline')
    fireEvent.click(await screen.findByRole('radio', { name: /Cline/ }))
    expect(screen.getByText('connect.tokenOnly:{"name":"Cline"}')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /connect\.tokenCreate/ }))
    await waitFor(() => expect(screen.getByRole('tab', { name: 'connect.tab.manage' }).getAttribute('aria-selected')).toBe('true'))
  })

  it('falls back to the page origin when no public URL is set', async () => {
    apiMock.get.mockResolvedValue({ ...list, public_url: '' })
    mount()
    expect(await screen.findByDisplayValue(`${window.location.origin}/mcp`)).toBeTruthy()
  })

  it('names the official documentation of the chosen app', async () => {
    mount()
    fireEvent.click(await screen.findByRole('radio', { name: /^Claude$/ }))
    const link = screen.getByRole('link', { name: /connect\.docs/ })
    expect(link.getAttribute('href')).toMatch(/^https:\/\/support\.claude\.com\//)
    expect(within(link.parentElement as HTMLElement).getByText(/connect\.docs/)).toBeTruthy()
  })
  it('keeps the chosen assistant and tab in the address, so a sign-in round trip returns to them', async () => {
    mount('/connect?client=cline&tab=manage')
    expect((await screen.findByRole('tab', { name: 'connect.tab.manage' })).getAttribute('aria-selected')).toBe('true')
    fireEvent.click(screen.getByRole('tab', { name: 'connect.tab.add' }))
    expect((await screen.findByRole('radio', { name: /Cline/ })).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(screen.getByRole('radio', { name: /WorkBuddy/ }))
    expect(screen.getByTestId('where').textContent).toBe('?client=workbuddy')
  })

  it('ignores an unknown assistant in the address', async () => {
    mount('/connect?client=nope')
    expect((await screen.findByRole('radio', { name: /^Claude$/ })).getAttribute('aria-checked')).toBe('true')
  })

  it('says on the tokens tab which assistant a new token is set up for', async () => {
    mount('/connect?client=trae&tab=manage')
    expect(await screen.findByText('connect.tokenFor:{"name":"Trae"}')).toBeTruthy()
  })

  it('moves the choice with the arrow keys, with one tab stop per group', async () => {
    mount()
    const claude = await screen.findByRole('radio', { name: /^Claude$/ })
    expect(claude.getAttribute('tabindex')).toBe('0')
    expect(screen.getByRole('radio', { name: /ChatGPT/ }).getAttribute('tabindex')).toBe('-1')
    fireEvent.keyDown(claude, { key: 'ArrowRight' })
    const next = screen.getByRole('radio', { name: /ChatGPT/ })
    expect(next.getAttribute('aria-checked')).toBe('true')
    expect(document.activeElement).toBe(next)
    fireEvent.keyDown(next, { key: 'ArrowLeft' })
    expect(screen.getByRole('radio', { name: /^Claude$/ }).getAttribute('aria-checked')).toBe('true')
  })

  describe('when the unit limits the sign-in methods', () => {
    const withMethods = (auth_methods: string, tokens: unknown[] = []) =>
      apiMock.get.mockResolvedValue({ ...list, policy: { ...list.policy, auth_methods }, tokens })

    it('hides the token switch of a client that has OAuth, and the create button on the tokens tab, when tokens are off', async () => {
      withMethods('oauth')
      mount()
      await screen.findByRole('radio', { name: /^Claude$/ })
      expect(screen.queryByRole('button', { name: 'connect.tokenSwitch' })).toBeNull()
      fireEvent.click(screen.getByRole('tab', { name: 'connect.tab.manage' }))
      await screen.findByText('mcp.me.title')
      expect(screen.queryByRole('button', { name: /mcp\.me\.create$/ })).toBeNull()
      expect(screen.getByText('mcp.me.tokenOff')).toBeTruthy()
    })

    it('marks a token-only client unavailable with the reason, and shows no steps or create button for it', async () => {
      withMethods('oauth')
      mount('/connect?client=cline')
      const chip = await screen.findByRole('radio', { name: /Cline/ })
      expect(chip.getAttribute('title')).toBe('connect.unavailable.tokenOff')
      fireEvent.click(chip)
      expect(screen.getByText('connect.unavailable.tokenOff')).toBeTruthy()
      expect(screen.queryByRole('button', { name: /connect\.tokenCreate/ })).toBeNull()
      expect(document.querySelectorAll('.rp-connect-steps > li')).toHaveLength(0)
      // A client that can sign in is not marked.
      expect(screen.getByRole('radio', { name: /^Claude$/ }).getAttribute('title')).toBeNull()
    })

    it('opens the token path straight away for a client that has both, when OAuth is off', async () => {
      withMethods('token')
      mount()
      await screen.findByRole('radio', { name: /^Claude$/ })
      expect(screen.getByText('connect.oauthOff:{"name":"Claude"}')).toBeTruthy()
      // The token steps are the path, with no OAuth steps and no switch to the token path.
      expect(screen.getByText(/connect\.client\.claude\.t1/)).toBeTruthy()
      expect(screen.queryByText(/connect\.client\.claude\.s3/)).toBeNull()
      expect(screen.queryByRole('button', { name: 'connect.tokenSwitch' })).toBeNull()
      expect(screen.getByRole('button', { name: /connect\.tokenCreate/ })).toBeTruthy()
    })

    it('puts the developer tool\'s token configuration where its OAuth command was, when OAuth is off', async () => {
      withMethods('token')
      mount()
      fireEvent.click(await screen.findByRole('radio', { name: /Claude Code/ }))
      expect(await codeText()).toContain('--header')
      expect(screen.queryByText('claude mcp add --transport http report-portal https://portal.example.com/mcp')).toBeNull()
    })

    it('marks an OAuth-only client unavailable when OAuth is off', async () => {
      withMethods('token')
      mount()
      const chip = await screen.findByRole('radio', { name: /ChatGPT/ })
      expect(chip.getAttribute('title')).toBe('connect.unavailable.oauthOff')
      fireEvent.click(chip)
      expect(screen.getByText('connect.unavailable.oauthOff')).toBeTruthy()
    })

    it('shows both paths as before when both are on, and a suspended token with its status', async () => {
      withMethods('both')
      mount()
      await screen.findByRole('radio', { name: /^Claude$/ })
      expect(screen.getByRole('button', { name: 'connect.tokenSwitch' })).toBeTruthy()
      expect(screen.queryByText('connect.oauthOff:{"name":"Claude"}')).toBeNull()
    })

    it('lists a credential its unit has suspended, with that status', async () => {
      withMethods('oauth', [{ id: 1, username: 'alice', name: 'laptop', kind: 'personal', prefix: 'rpm_ab12', level: 'read', effective: {}, client_id: '', status: 'suspended', created_at: '2026-12-01T09:00:00Z', expires_at: '2027-01-01T09:00:00Z', last_used_at: '', last_used_ip: '', revoked_at: '', revoked_by: '' }])
      mount()
      fireEvent.click(await screen.findByRole('tab', { name: 'connect.tab.manage' }))
      expect(await screen.findByText('mcp.status.suspended')).toBeTruthy()
      expect(screen.getByRole('button', { name: /mcp\.revoke laptop/ })).toBeTruthy()
    })

    it('says so when neither method is allowed', async () => {
      withMethods('none')
      mount()
      const chip = await screen.findByRole('radio', { name: /^Claude$/ })
      expect(chip.getAttribute('title')).toBe('connect.unavailable.none')
    })
  })

  describe('the expanded assistant list', () => {
    it('shows a short featured list per group, with the hidden count on the More toggle', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      expect(names(0)).toEqual(['Claude', 'ChatGPT', 'WorkBuddy', 'Cherry Studio', 'Gemini', 'connect.client.other.name'])
      expect(names(1)).toEqual(['Claude Code', 'VS Code (Copilot)', 'OpenAI Codex', 'Cursor (Grok Build)', 'Gemini CLI', 'Trae', 'connect.client.other.name'])
      expect(moreButton(0)!.textContent).toBe('connect.more:{"count":7}')
      expect(moreButton(1)!.textContent).toBe('connect.more:{"count":16}')
      expect(moreButton(0)!.getAttribute('aria-expanded')).toBe('false')
    })

    it('expands and collapses the rest of a group, keeping Other last', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      fireEvent.click(moreButton(0)!)
      await waitFor(() => expect(names(0)).toHaveLength(13))
      expect(names(0).slice(5, 12)).toEqual(['Mistral Le Chat', 'Perplexity', 'Chatbox', 'Msty Studio', 'Open WebUI', 'LM Studio', 'AnythingLLM'])
      expect(names(0).slice(-1)[0]).toBe('connect.client.other.name')
      expect(moreButton(0)!.textContent).toBe('connect.less')
      expect(moreButton(0)!.getAttribute('aria-expanded')).toBe('true')
      expect(names(1)).toHaveLength(7)
      fireEvent.click(moreButton(0)!)
      await waitFor(() => expect(names(0)).toHaveLength(6))
    })

    it('flows the unfolded chips on in the same row as the featured ones, not in a block of their own', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      fireEvent.click(moreButton(1)!)
      const cline = await screen.findByRole('radio', { name: /Cline/ })
      const group = screen.getAllByRole('radiogroup')[1]
      // One wrapping row: the unfolded chip's nearest chip row is the group itself, and nothing between
      // them takes a box of its own (the panel exists for aria-controls but lays out as its children).
      expect(cline.closest('.rp-connect-chips')).toBe(group)
      for (let el = cline.parentElement; el && el !== group; el = el.parentElement) {
        expect(el.className).toContain('rp-connect-more')
      }
    })

    it('never folds away or re-creates the chosen hidden assistant', async () => {
      mount('/connect?client=kilo')
      const kilo = await screen.findByRole('radio', { name: /Kilo Code/ })
      fireEvent.click(moreButton(1)!)
      // Folding: the chosen chip is not one of the chips that fade out, and it is the same element after.
      expect(kilo.className).not.toContain('rp-connect-chip--folded')
      await waitFor(() => expect(names(1)).toHaveLength(8))
      expect(screen.getByRole('radio', { name: /Kilo Code/ })).toBe(kilo)
      fireEvent.click(moreButton(1)!)
      await waitFor(() => expect(names(1)).toHaveLength(23))
      expect(screen.getByRole('radio', { name: /Kilo Code/ })).toBe(kilo)
    })

    it('turns a fold back from where it is when the toggle is pressed again mid-fold', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      fireEvent.click(moreButton(1)!)
      await waitFor(() => expect(names(1)).toHaveLength(23))
      const cline = screen.getByRole('radio', { name: /Cline/ })
      fireEvent.click(moreButton(1)!)
      expect(cline.className).toContain('rp-connect-chip--folded')
      fireEvent.click(moreButton(1)!)
      // Reopened before it was removed: the same chip, which a transition carries back from where it is.
      await waitFor(() => expect(cline.className).not.toContain('rp-connect-chip--folded'))
      expect(screen.getByRole('radio', { name: /Cline/ })).toBe(cline)
    })

    it('starts a group expanded when the address names a hidden assistant', async () => {
      mount('/connect?client=kilo')
      expect((await screen.findByRole('radio', { name: /Kilo Code/ })).getAttribute('aria-checked')).toBe('true')
      expect(moreButton(1)!.textContent).toBe('connect.less')
      expect(moreButton(0)!.textContent).toBe('connect.more:{"count":7}')
      expect(names(1).slice(-1)[0]).toBe('connect.client.other.name')
    })

    it('keeps Other visible and chooses it like any assistant', async () => {
      mount()
      const other = (await screen.findAllByRole('radio', { name: /connect\.client\.other\.name/ }))[1]
      fireEvent.click(other)
      expect(screen.getByTestId('where').textContent).toBe('?client=other-dev')
      expect(await codeText()).toContain('"type": "streamable-http"')
    })

    it('shows Gemini\'s restrictions and the Cursor label in the guide', async () => {
      mount('/connect?client=gemini')
      expect(await screen.findByText('connect.client.gemini.restrictionsNote')).toBeTruthy()
      fireEvent.click(screen.getByRole('radio', { name: /Cursor \(Grok Build\)/ }))
      expect(screen.getByText('connect.stepsTitle:{"name":"Cursor (Grok Build)"}')).toBeTruthy()
    })

    it('draws the generic icon for an assistant without its own mark', async () => {
      mount('/connect?client=chatbox')
      const chip = await screen.findByRole('radio', { name: /Chatbox/ })
      expect(chip.querySelector('.rp-connect-icon svg, .rp-connect-icon .anticon')).toBeTruthy()
      expect(screen.getByRole('radio', { name: /Gemini$/ }).querySelector('.rp-connect-icon svg')).toBeTruthy()
    })

    it('marks LM Studio unavailable without tokens and Chatbox unavailable without OAuth', async () => {
      apiMock.get.mockResolvedValue({ ...list, policy: { ...list.policy, auth_methods: 'oauth' } })
      mount('/connect?client=lmstudio')
      expect((await screen.findByRole('radio', { name: /LM Studio/ })).getAttribute('title')).toBe('connect.unavailable.tokenOff')
      cleanup()
      apiMock.get.mockResolvedValue({ ...list, policy: { ...list.policy, auth_methods: 'token' } })
      mount('/connect?client=chatbox')
      expect((await screen.findByRole('radio', { name: /Chatbox/ })).getAttribute('title')).toBe('connect.unavailable.oauthOff')
    })

    it('keeps the toggle outside the radio group, and points it at the panel it folds', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      for (const g of [0, 1] as const) {
        const group = screen.getAllByRole('radiogroup')[g]
        expect(within(group).queryByRole('button')).toBeNull()
        const toggle = moreButton(g)!
        const panel = document.getElementById(toggle.getAttribute('aria-controls')!)
        expect(panel).toBeTruthy()
        expect(group.contains(panel)).toBe(true)
      }
    })

    it('keeps the chosen hidden assistant visible and checked after the group is folded', async () => {
      mount('/connect?client=kilo')
      await screen.findByRole('radio', { name: /Kilo Code/ })
      fireEvent.click(moreButton(1)!)
      await waitFor(() => expect(names(1)).toHaveLength(8))
      expect(names(1).slice(-2)).toEqual(['Kilo Code', 'connect.client.other.name'])
      expect(screen.getByRole('radio', { name: /Kilo Code/ }).getAttribute('aria-checked')).toBe('true')
      expect(screen.getByRole('radio', { name: /Kilo Code/ }).getAttribute('tabindex')).toBe('0')
      expect(moreButton(1)!.textContent).toBe('connect.more:{"count":16}')
    })

    it('moves the arrow keys through the visible chips only, featured then unfolded then Other', async () => {
      mount()
      const trae = await screen.findByRole('radio', { name: /Trae/ })
      // Folded: from the last featured chip the next one is Other, never a folded chip.
      fireEvent.keyDown(trae, { key: 'ArrowRight' })
      expect(document.activeElement?.textContent).toContain('connect.client.other.name')
      expect(screen.getByTestId('where').textContent).toBe('?client=other-dev')
      fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' })
      expect(document.activeElement?.textContent).toContain('Trae')
      // Unfolded: the hidden chips sit between the featured ones and Other.
      fireEvent.click(moreButton(1)!)
      await waitFor(() => expect(names(1)).toHaveLength(23))
      fireEvent.keyDown(screen.getByRole('radio', { name: /Trae/ }), { key: 'ArrowRight' })
      expect(document.activeElement?.textContent).toContain('Cline')
      fireEvent.keyDown(screen.getByRole('radio', { name: /GitHub Copilot CLI/ }), { key: 'ArrowRight' })
      expect(document.activeElement?.textContent).toContain('connect.client.other.name')
    })

    it('has one tab stop per group, folded or not', async () => {
      mount()
      await screen.findByDisplayValue('https://portal.example.com/mcp')
      const stops = (g: 0 | 1) => within(screen.getAllByRole('radiogroup')[g]).getAllByRole('radio').filter((r) => r.getAttribute('tabindex') === '0')
      expect(stops(0)).toHaveLength(1)
      expect(stops(1)).toHaveLength(1)
      fireEvent.click(moreButton(1)!)
      await waitFor(() => expect(names(1)).toHaveLength(23))
      expect(stops(1)).toHaveLength(1)
    })
  })
})
