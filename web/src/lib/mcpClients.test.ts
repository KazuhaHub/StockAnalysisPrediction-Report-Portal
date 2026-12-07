import { describe, expect, it } from 'vitest'
import en from '../locales/en-US.json'
import zhCN from '../locales/zh-CN.json'
import zhTW from '../locales/zh-TW.json'
import { MCP_CLIENTS, TOKEN_PLACEHOLDER, clientHasOAuth, clientHasToken, clientKeys } from './mcpClients'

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
      for (const key of clientKeys(c)) expect((en as Record<string, string>)[key]).not.toMatch(/[㐀-鿿]/)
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

  it('produces JSON that parses for every JSON configuration', () => {
    for (const c of MCP_CLIENTS) {
      for (const snippet of [c.oauthSnippet?.(URL), c.tokenSnippet?.(URL, TOKEN)]) {
        if (snippet?.kind === 'json') expect(() => JSON.parse(snippet.text), c.id).not.toThrow()
      }
    }
  })
})
