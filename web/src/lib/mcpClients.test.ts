import { describe, expect, it } from 'vitest'
import en from '../locales/en-US.json'
import zhCN from '../locales/zh-CN.json'
import zhTW from '../locales/zh-TW.json'
import { MCP_CLIENTS, TOKEN_PLACEHOLDER, clientHasOAuth, clientHasToken, clientKeys, clientPaths, mcpClientById } from './mcpClients'
import { methodAllows } from '../api/mcp'

const URL = 'https://portal.example.com/mcp'
const TOKEN = 'rpm_abcdefghijklmnopqrstuvwxyz0123456789ABCDE'

describe('MCP client definitions', () => {
  it('has unique ids and the two groups, chat apps listed', () => {
    const ids = MCP_CLIENTS.map((c) => c.id)
    expect(new Set(ids).size).toBe(ids.length)
    expect(MCP_CLIENTS.some((c) => c.group === 'chat')).toBe(true)
    expect(MCP_CLIENTS.some((c) => c.group === 'dev')).toBe(true)
  })

  it('has every step and note string in all three locales', () => {
    for (const c of MCP_CLIENTS) {
      for (const key of clientKeys(c)) {
        for (const [name, bundle] of [['en-US', en], ['zh-CN', zhCN], ['zh-TW', zhTW]] as const) {
          expect((bundle as Record<string, string>)[key], `${name}: ${key}`).toBeTruthy()
        }
      }
    }
  })

  it('keeps Chinese out of the English strings', () => {
    for (const c of MCP_CLIENTS) {
      for (const key of clientKeys(c)) expect((en as Record<string, string>)[key]).not.toMatch(/[\u3400-\u9fff]/)
    }
  })

  it('points every client at its vendor documentation', () => {
    for (const c of MCP_CLIENTS) expect(c.docUrl).toMatch(/^https:\/\//)
  })

  it('gives a client that cannot sign in on a portal page a token configuration', () => {
    for (const c of MCP_CLIENTS) {
      if (c.auth === 'token') expect(c.tokenSnippet, c.id).toBeTruthy()
      if (c.auth === 'both') expect(c.tokenSnippet || c.tokenSteps, c.id).toBeTruthy()
      expect(clientHasOAuth(c) || clientHasToken(c)).toBe(true)
    }
  })

  it('puts the address in every configuration and the token only in the token one', () => {
    for (const c of MCP_CLIENTS) {
      if (c.oauthSnippet) {
        const text = c.oauthSnippet(URL).text
        expect(text, c.id).toContain(URL)
        expect(text, c.id).not.toMatch(/Bearer|rpm_/)
      }
      if (c.tokenSnippet) {
        const text = c.tokenSnippet(URL, TOKEN).text
        expect(text, c.id).toContain(TOKEN)
        expect(text, c.id).toMatch(/[Bb]earer/)
        expect(c.tokenSnippet(URL, TOKEN_PLACEHOLDER).text, c.id).toContain(TOKEN_PLACEHOLDER)
      }
    }
  })

  it('lists the verified additions and points Codex at the current documentation', () => {
    const byId = (id: string) => MCP_CLIENTS.find((c) => c.id === id)!
    expect(byId('trae').group).toBe('dev')
    expect(byId('trae').auth).toBe('token')
    expect(byId('trae').docUrl).toBe('https://docs.trae.ai/ide/add-mcp-servers')
    expect(JSON.parse(byId('trae').tokenSnippet!(URL, TOKEN).text).mcpServers['report-portal']).toEqual({ url: URL, headers: { Authorization: `Bearer ${TOKEN}` } })
    expect(byId('codex').docUrl).toBe('https://learn.chatgpt.com/docs/extend/mcp')
    expect(MCP_CLIENTS.map((c) => c.id)).not.toContain('cursor')
  })

  it('gives WorkBuddy and CodeBuddy the same streamable HTTP configuration, with the token as a header', () => {
    for (const id of ['workbuddy', 'codebuddy']) {
      const c = MCP_CLIENTS.find((x) => x.id === id)!
      expect(JSON.parse(c.oauthSnippet!(URL).text).mcpServers['report-portal']).toEqual({ type: 'streamableHttp', url: URL })
      expect(JSON.parse(c.tokenSnippet!(URL, TOKEN).text).mcpServers['report-portal'].headers).toEqual({ Authorization: `Bearer ${TOKEN}` })
    }
    expect(MCP_CLIENTS.find((c) => c.id === 'workbuddy')!.moreDocs?.[0].url).toBe('https://www.codebuddy.cn/docs/ide/User-guide/MCP')
  })

  it('says WorkBuddy\'s steps follow its documentation, and keeps CodeBuddy\'s configuration path off the gear', () => {
    const wb = MCP_CLIENTS.find((c) => c.id === 'workbuddy')!
    expect(wb.steps).toHaveLength(3)
    expect(wb.notes).toContain('connect.client.workbuddy.detailNote')
    expect((en as Record<string, string>)['connect.client.codebuddy.s1']).toMatch(/\+.*Configure MCP/)
    expect((en as Record<string, string>)['connect.client.codebuddy.s1']).not.toMatch(/gear/)
  })

  it('gives Claude the exact fields of its connector form, and ChatGPT no token path at all', () => {
    const claude = MCP_CLIENTS.find((c) => c.id === 'claude')!
    const text = claude.tokenSnippet!(URL, TOKEN).text
    // "Authorization: Bearer" adds the prefix itself: the token appears once, bare, in the key field.
    expect(text).toContain(`API key: ${TOKEN}`)
    expect(text).toContain('Send as: Authorization: Bearer')
    expect(text).not.toContain(`Bearer ${TOKEN}`)
    expect(text.split(TOKEN)).toHaveLength(2)
    const chatgpt = MCP_CLIENTS.find((c) => c.id === 'chatgpt')!
    expect(chatgpt.tokenSnippet).toBeUndefined()
    expect(clientHasToken(chatgpt)).toBe(false)
  })

  it('produces JSON that parses for every JSON configuration', () => {
    for (const c of MCP_CLIENTS) {
      for (const snippet of [c.oauthSnippet?.(URL), c.tokenSnippet?.(URL, TOKEN)]) {
        if (snippet?.kind === 'json') expect(() => JSON.parse(snippet.text), c.id).not.toThrow()
      }
    }
  })
})

describe('which sign-in paths a unit leaves a client', () => {
  const claude = mcpClientById('claude')!
  const chatgpt = mcpClientById('chatgpt')!
  const cline = mcpClientById('cline')!

  it('reads a missing or unknown value as both for display, and none as nothing', () => {
    expect(methodAllows(undefined, 'token')).toBe(true)
    expect(methodAllows('both', 'oauth')).toBe(true)
    expect(methodAllows('token', 'oauth')).toBe(false)
    expect(methodAllows('oauth', 'token')).toBe(false)
    expect(methodAllows('none', 'token')).toBe(false)
    expect(methodAllows('none', 'oauth')).toBe(false)
  })

  it('keeps every path when both are on', () => {
    expect(clientPaths(claude, 'both')).toEqual({ oauth: true, token: true, available: true })
    expect(clientPaths(cline, 'both')).toEqual({ oauth: false, token: true, available: true })
  })

  it('takes the token path away from a unit that allows OAuth only, and with it the token-only clients', () => {
    expect(clientPaths(claude, 'oauth')).toEqual({ oauth: true, token: false, available: true })
    expect(clientPaths(chatgpt, 'oauth')).toEqual({ oauth: true, token: false, available: true })
    expect(clientPaths(cline, 'oauth')).toEqual({ oauth: false, token: false, available: false })
  })

  it('takes OAuth away from a unit that allows tokens only, and with it the OAuth-only clients', () => {
    expect(clientPaths(claude, 'token')).toEqual({ oauth: false, token: true, available: true })
    expect(clientPaths(chatgpt, 'token')).toEqual({ oauth: false, token: false, available: false })
    expect(clientPaths(cline, 'token')).toEqual({ oauth: false, token: true, available: true })
  })

  it('leaves nothing when no method is allowed', () => {
    for (const c of MCP_CLIENTS) expect(clientPaths(c, 'none').available).toBe(false)
  })
})
