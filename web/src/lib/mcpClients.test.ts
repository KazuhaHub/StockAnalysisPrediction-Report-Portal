import { describe, expect, it } from 'vitest'
import en from '../locales/en-US.json'
import zhCN from '../locales/zh-CN.json'
import zhTW from '../locales/zh-TW.json'
import { MCP_CLIENTS, TOKEN_PLACEHOLDER, clientHasOAuth, clientHasToken, clientKeys, clientPaths, clientsOf, mcpClientById, tokenSnippets } from './mcpClients'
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
        // A client may split its token configuration into several blocks (Codex: the shell export and the TOML).
        const all = tokenSnippets(c, URL, TOKEN).map((x) => x.text).join('\n')
        expect(c.tokenSnippet(URL, TOKEN).text, c.id).toContain(TOKEN)
        expect(all, c.id).toMatch(/[Bb]earer/)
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

describe('the expanded assistant list', () => {
  const ids = (group: 'chat' | 'dev', tier?: string) => clientsOf(group, tier as never).map((c) => c.id)

  it('lists the featured chat apps, then the rest, then the open-ended entry, in the owner\'s order', () => {
    expect(ids('chat', 'featured')).toEqual(['claude', 'chatgpt', 'workbuddy', 'cherry', 'gemini'])
    expect(ids('chat', 'more')).toEqual(['mistral', 'perplexity', 'chatbox', 'msty', 'openwebui', 'lmstudio', 'anythingllm'])
    expect(ids('chat', 'end')).toEqual(['other-chat'])
    expect(ids('chat').slice(-1)[0]).toBe('other-chat')
  })

  it('lists the featured developer tools, then the rest, then the open-ended entry', () => {
    expect(ids('dev', 'featured')).toEqual(['claude-code', 'vscode', 'codex', 'cursor', 'gemini-cli', 'trae'])
    expect(ids('dev', 'more')).toEqual([
      'cline', 'qwen-code', 'kimi-cli', 'codebuddy', 'windsurf', 'jetbrains', 'zed', 'roo', 'kilo', 'kiro', 'warp', 'opencode', 'goose', 'visualstudio', 'androidstudio', 'copilot-cli',
    ])
    expect(ids('dev', 'end')).toEqual(['other-dev'])
    expect(ids('dev').slice(-1)[0]).toBe('other-dev')
  })

  it('keeps every featured entry ahead of every other one within a group', () => {
    for (const group of ['chat', 'dev'] as const) {
      expect(ids(group)).toEqual([...ids(group, 'featured'), ...ids(group, 'more'), ...ids(group, 'end')])
    }
  })

  it('labels Cursor with its new product name', () => {
    expect(mcpClientById('cursor')!.name).toBe('Cursor (Grok Build)')
    expect(mcpClientById('cursor')!.docUrl).toBe('https://docs.grok.com/build/agents-window/mcp')
  })

  it('gives Gemini its restrictions as a note', () => {
    const gemini = mcpClientById('gemini')!
    expect(gemini.notes).toContain('connect.client.gemini.restrictionsNote')
    const text = (en as Record<string, string>)['connect.client.gemini.restrictionsNote']
    expect(text).toMatch(/US/)
    expect(text).toMatch(/18/)
    expect(text).toMatch(/personal Google account/i)
    expect(text).toMatch(/English/)
    expect(text).toMatch(/History/)
  })

  it('declares how each new client signs in', () => {
    const auth = Object.fromEntries(MCP_CLIENTS.map((c) => [c.id, c.auth]))
    expect(auth).toMatchObject({
      gemini: 'oauth', mistral: 'both', perplexity: 'oauth', chatbox: 'oauth', msty: 'both', openwebui: 'both', lmstudio: 'token', anythingllm: 'token',
      cursor: 'both', windsurf: 'both', jetbrains: 'oauth', zed: 'both', roo: 'token', kilo: 'both', kiro: 'both', warp: 'both', opencode: 'both',
      goose: 'oauth', visualstudio: 'oauth', androidstudio: 'both', 'copilot-cli': 'oauth', 'other-chat': 'both', 'other-dev': 'both',
    })
  })

  const cfg = (id: string, token = false) => {
    const c = mcpClientById(id)!
    return JSON.parse((token ? c.tokenSnippet!(URL, TOKEN) : c.oauthSnippet!(URL)).text)
  }
  const H = { Authorization: `Bearer ${TOKEN}` }

  it('writes the exact configuration shape of each file-based client', () => {
    expect(cfg('cursor').mcpServers['report-portal']).toEqual({ url: URL })
    expect(cfg('cursor', true).mcpServers['report-portal']).toEqual({ url: URL, headers: H })
    expect(cfg('windsurf').mcpServers['report-portal']).toEqual({ url: URL, transport: 'http' })
    expect(cfg('windsurf', true).mcpServers['report-portal']).toEqual({ url: URL, transport: 'http', headers: H })
    expect(cfg('jetbrains').mcpServers['report-portal']).toEqual({ url: URL })
    expect(cfg('zed').context_servers['report-portal']).toEqual({ url: URL })
    expect(cfg('zed', true).context_servers['report-portal']).toEqual({ url: URL, headers: H })
    expect(cfg('roo', true).mcpServers['report-portal']).toEqual({ type: 'streamable-http', url: URL, headers: H })
    expect(cfg('kilo').mcp['report-portal']).toEqual({ type: 'remote', url: URL, enabled: true })
    expect(cfg('kilo', true).mcp['report-portal']).toEqual({ type: 'remote', url: URL, enabled: true, oauth: false, headers: H })
    expect(cfg('kiro').mcpServers['report-portal']).toEqual({ url: URL })
    expect(cfg('kiro', true).mcpServers['report-portal']).toEqual({ url: URL, headers: H })
    expect(cfg('warp')['report-portal']).toEqual({ url: URL })
    expect(cfg('warp', true)['report-portal']).toEqual({ url: URL, headers: H })
    expect(cfg('opencode').mcp.servers['report-portal']).toEqual({ type: 'remote', url: URL })
    expect(cfg('opencode', true).mcp.servers['report-portal']).toEqual({ type: 'remote', url: URL, oauth: false, headers: H })
    expect(cfg('visualstudio').servers['report-portal']).toEqual({ url: URL })
    expect(cfg('androidstudio').mcpServers['report-portal']).toEqual({ httpUrl: URL })
    expect(cfg('androidstudio', true).mcpServers['report-portal']).toEqual({ httpUrl: URL, headers: H })
    expect(cfg('lmstudio', true).mcpServers['report-portal']).toEqual({ url: URL, headers: H })
    expect(cfg('anythingllm', true).mcpServers['report-portal']).toEqual({ type: 'streamable', url: URL, headers: H })
  })

  it('gives the open-ended entries the protocol-level configuration, in both groups', () => {
    for (const id of ['other-chat', 'other-dev']) {
      expect(cfg(id).mcpServers['report-portal']).toEqual({ type: 'streamable-http', url: URL })
      expect(cfg(id, true).mcpServers['report-portal']).toEqual({ type: 'streamable-http', url: URL, headers: H })
      expect(mcpClientById(id)!.nameKey).toBe('connect.client.other.name')
    }
  })

  it('gives Copilot CLI only the add command, and Goose no snippet', () => {
    expect(mcpClientById('copilot-cli')!.oauthSnippet!(URL).text).toBe(`copilot mcp add --transport http report-portal ${URL}`)
    expect(mcpClientById('copilot-cli')!.tokenSnippet).toBeUndefined()
    expect(mcpClientById('goose')!.oauthSnippet).toBeUndefined()
  })

  it('lets each declared method drive a unit\'s availability', () => {
    const avail = (id: string, m: 'oauth' | 'token' | 'both') => clientPaths(mcpClientById(id)!, m).available
    expect(avail('lmstudio', 'oauth')).toBe(false)
    expect(avail('lmstudio', 'token')).toBe(true)
    expect(avail('anythingllm', 'oauth')).toBe(false)
    expect(avail('roo', 'oauth')).toBe(false)
    expect(avail('androidstudio', 'oauth')).toBe(true)
    expect(avail('androidstudio', 'token')).toBe(true)
    expect(avail('chatbox', 'token')).toBe(false)
    expect(avail('chatbox', 'oauth')).toBe(true)
    expect(avail('gemini', 'token')).toBe(false)
    expect(avail('goose', 'token')).toBe(false)
    expect(avail('other-chat', 'token')).toBe(true)
    expect(avail('other-dev', 'oauth')).toBe(true)
  })
})

describe('client guide details', () => {
  it('labels the Codex shell export and its TOML configuration separately', () => {
    const codex = mcpClientById('codex')!
    const [first, ...rest] = tokenSnippets(codex, URL, TOKEN)
    expect(first.kind).toBe('shell')
    expect(first.text).toContain(`export REPORT_PORTAL_TOKEN="${TOKEN}"`)
    expect(first.text).not.toContain('[mcp_servers')
    expect(rest).toHaveLength(1)
    expect(rest[0].kind).toBe('toml')
    expect(rest[0].text).toContain('[mcp_servers.report-portal]')
    expect(rest[0].text).toContain(`url = "${URL}"`)
    expect(rest[0].text).not.toContain('export ')
    expect(rest[0].text).not.toContain(TOKEN)
  })

  it('offers VS Code the token path only, as its documentation does not describe OAuth for remote servers', () => {
    expect(mcpClientById('vscode')!.auth).toBe('token')
  })

  it('names the project file of Kilo Code as its documentation does', () => {
    for (const bundle of [en, zhCN, zhTW] as Record<string, string>[]) {
      const s1 = bundle['connect.client.kilo.s1']
      expect(s1).toContain('.kilo/kilo.jsonc')
      expect(s1).not.toContain('kilo.json ')
      expect(s1).not.toMatch(/kilo\.json[^c]/)
    }
  })

  it('writes the new Traditional Chinese strings with corner-bracket quotes and Taiwan wording', () => {
    const tw = zhTW as Record<string, string>
    for (const [k, v] of Object.entries(tw)) {
      if (!/^connect\.client\.(gemini|mistral|perplexity|chatbox|msty|openwebui|lmstudio|anythingllm|cursor|windsurf|jetbrains|zed|roo|kilo|kiro|warp|opencode|goose|visualstudio|androidstudio|copilot-cli|other)\./.test(k)) continue
      expect(v, k).not.toMatch(/[“”]/)
      expect(v, k).not.toMatch(/点击|登录|设置|服务器|默认|信息/)
      expect(v, k).not.toMatch(/點擊|登錄/)
    }
  })
})
