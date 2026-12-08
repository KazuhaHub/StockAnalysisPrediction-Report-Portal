// The AI assistants the connect page knows how to set up (ADR 0050, docs/mcp.md). One entry per client:
// adding a client is one entry here plus its strings in the three locale files. Product names are proper
// nouns and are not translated; every sentence is an i18n key.
//
// Each entry was checked against the vendor's own documentation (`docUrl`); a client whose current steps
// could not be verified is not listed.

import { methodAllows, type McpAuthMethods } from '../api/mcp'

/** Chat apps are shown first and expanded; developer tools are collapsed. */
export type McpClientGroup = 'chat' | 'dev'

/**
 * How the client signs in. `oauth`: paste the address, sign in, approve (the default). `token`: the client
 * cannot do the OAuth round trip, so a personal token is the way. `both`: OAuth first, a token as the
 * fallback.
 */
export type McpClientAuth = 'oauth' | 'token' | 'both'

/** The language of a copy-ready block, which picks its label. */
export type McpSnippetKind = 'shell' | 'json' | 'toml' | 'text'

export interface McpSnippet {
  kind: McpSnippetKind
  text: string
}

export interface McpClient {
  /** A stable slug; also the i18n key segment. */
  id: string
  /** The product's name, never translated. */
  name: string
  group: McpClientGroup
  auth: McpClientAuth
  /** Keys of the numbered steps for the main path (OAuth when the client has it, otherwise the token path). */
  steps: string[]
  /** Keys of extra lines under the steps (plan requirements, network requirements, unverified details). */
  notes?: string[]
  /** Keys of the token-path steps, for a chat app whose form takes a token. */
  tokenSteps?: string[]
  /** What to paste for the OAuth path (developer tools). */
  oauthSnippet?: (url: string) => McpSnippet
  /** What to paste for the token path; the token is filled in once one has been created. */
  tokenSnippet?: (url: string, token: string) => McpSnippet
  /** The vendor documentation this entry was checked against. */
  docUrl: string
  /** Further pages the guide relies on (a client that borrows another product's configuration format). */
  moreDocs?: { name: string; url: string }[]
}

/** What stands in for the token until the person has created one. */
export const TOKEN_PLACEHOLDER = 'YOUR_TOKEN'

/** The name the portal is registered under in a client's configuration. */
const SERVER = 'report-portal'

const keys = (id: string, n: number, prefix = 's'): string[] => Array.from({ length: n }, (_, i) => `connect.client.${id}.${prefix}${i + 1}`)
const note = (id: string, ...names: string[]): string[] => names.map((n) => `connect.client.${id}.${n}`)

const shell = (text: string): McpSnippet => ({ kind: 'shell', text })
const json = (value: unknown): McpSnippet => ({ kind: 'json', text: JSON.stringify(value, null, 2) })
const bearer = (token: string) => `Bearer ${token}`

export const MCP_CLIENTS: McpClient[] = [
  // ---------- chat apps ----------
  {
    id: 'claude',
    name: 'Claude',
    group: 'chat',
    auth: 'both',
    steps: keys('claude', 5),
    notes: note('claude', 'planNote', 'networkNote'),
    tokenSteps: keys('claude', 3, 't'),
    // The custom connector form's own fields, not a file. "Send as" is a choice, not a value: its
    // "Authorization: Bearer" option adds the prefix itself, so the key field holds the bare token.
    tokenSnippet: (url, token) => ({
      kind: 'text',
      text: `URL: ${url}\nSign-in method: API key\nAPI key: ${token}\nSend as: Authorization: Bearer`,
    }),
    docUrl: 'https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp',
  },
  {
    id: 'chatgpt',
    name: 'ChatGPT',
    group: 'chat',
    auth: 'oauth',
    steps: keys('chatgpt', 6),
    notes: note('chatgpt', 'planNote'),
    docUrl: 'https://developers.openai.com/api/docs/guides/developer-mode',
  },
  {
    id: 'workbuddy',
    name: 'WorkBuddy',
    group: 'chat',
    auth: 'both',
    steps: keys('workbuddy', 3),
    notes: note('workbuddy', 'detailNote'),
    // The custom connector takes the CodeBuddy MCP configuration format.
    oauthSnippet: (url) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url } } }),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://www.workbuddy.cn/docs/workbuddy/From-Beginner-to-Expert-Guide/Function-Description/Connector',
    moreDocs: [{ name: 'CodeBuddy', url: 'https://www.codebuddy.cn/docs/ide/User-guide/MCP' }],
  },
  {
    id: 'cherry',
    name: 'Cherry Studio',
    group: 'chat',
    auth: 'both',
    steps: keys('cherry', 4),
    notes: note('cherry', 'detailNote'),
    tokenSnippet: (_url, token) => ({ kind: 'text', text: `Authorization: ${bearer(token)}` }),
    docUrl: 'https://cherryai.com.cn/docs/zh-cn/advanced-basic/extensions/mcp/',
  },

  // ---------- developer tools ----------
  {
    id: 'claude-code',
    name: 'Claude Code',
    group: 'dev',
    auth: 'both',
    steps: keys('claude-code', 2),
    oauthSnippet: (url) => shell(`claude mcp add --transport http ${SERVER} ${url}`),
    tokenSnippet: (url, token) => shell(`claude mcp add --transport http ${SERVER} ${url} \\\n  --header "Authorization: ${bearer(token)}"`),
    docUrl: 'https://code.claude.com/docs/en/mcp',
  },
  {
    id: 'codex',
    name: 'OpenAI Codex',
    group: 'dev',
    auth: 'both',
    steps: keys('codex', 2),
    oauthSnippet: (url) => shell(`codex mcp add ${SERVER} --url ${url}\ncodex mcp login ${SERVER}`),
    tokenSnippet: (url, token) => ({
      kind: 'toml',
      text: `# ~/.codex/config.toml\n[mcp_servers.${SERVER}]\nurl = "${url}"\nbearer_token_env_var = "REPORT_PORTAL_TOKEN"\n\n# in your shell profile\nexport REPORT_PORTAL_TOKEN="${token}"`,
    }),
    docUrl: 'https://learn.chatgpt.com/docs/extend/mcp',
  },
  {
    id: 'gemini-cli',
    name: 'Gemini CLI',
    group: 'dev',
    auth: 'both',
    steps: keys('gemini-cli', 2),
    oauthSnippet: (url) => shell(`gemini mcp add --transport http ${SERVER} ${url}`),
    tokenSnippet: (url, token) => shell(`gemini mcp add --transport http --header "Authorization: ${bearer(token)}" ${SERVER} ${url}`),
    docUrl: 'https://github.com/google-gemini/gemini-cli/blob/main/docs/tools/mcp-server.md',
  },
  {
    id: 'vscode',
    name: 'VS Code (Copilot)',
    group: 'dev',
    auth: 'token',
    steps: keys('vscode', 3),
    tokenSnippet: (url, token) => json({ servers: { [SERVER]: { type: 'http', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://code.visualstudio.com/docs/copilot/customization/mcp-servers',
  },
  {
    id: 'cline',
    name: 'Cline',
    group: 'dev',
    auth: 'token',
    steps: keys('cline', 3),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://docs.cline.bot/mcp/adding-and-configuring-servers',
  },
  {
    id: 'qwen-code',
    name: 'Qwen Code',
    group: 'dev',
    auth: 'token',
    steps: keys('qwen-code', 2),
    tokenSnippet: (url, token) => shell(`qwen mcp add --transport http ${SERVER} ${url} \\\n  --header "Authorization: ${bearer(token)}"`),
    docUrl: 'https://github.com/QwenLM/qwen-code/blob/main/docs/users/features/mcp.md',
  },
  {
    id: 'kimi-cli',
    name: 'Kimi CLI',
    group: 'dev',
    auth: 'both',
    steps: keys('kimi-cli', 2),
    oauthSnippet: (url) => shell(`kimi mcp add --transport http --auth oauth ${SERVER} ${url}\nkimi mcp auth ${SERVER}`),
    tokenSnippet: (url, token) => shell(`kimi mcp add --transport http ${SERVER} ${url} \\\n  --header "Authorization: ${bearer(token)}"`),
    docUrl: 'https://moonshotai.github.io/kimi-cli/en/customization/mcp.html',
  },
  {
    id: 'codebuddy',
    name: 'CodeBuddy',
    group: 'dev',
    auth: 'both',
    steps: keys('codebuddy', 3),
    oauthSnippet: (url) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url } } }),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://www.codebuddy.cn/docs/ide/User-guide/MCP',
  },
  {
    id: 'trae',
    name: 'Trae',
    group: 'dev',
    auth: 'token',
    steps: keys('trae', 3),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://docs.trae.ai/ide/add-mcp-servers',
  },
]

export const mcpClientById = (id: string): McpClient | undefined => MCP_CLIENTS.find((c) => c.id === id)

/** Whether the client's guide offers the OAuth path (the default) and the personal-token path. */
export const clientHasOAuth = (c: McpClient): boolean => c.auth !== 'token'
export const clientHasToken = (c: McpClient): boolean => c.auth !== 'oauth' || !!c.tokenSnippet

/** Every i18n key a client's guide uses, so a test can hold the locale files to them. */
export function clientKeys(c: McpClient): string[] {
  return [...c.steps, ...(c.notes ?? []), ...(c.tokenSteps ?? [])]
}

/**
 * Which paths of a client's guide a unit's sign-in methods leave open: the OAuth path needs the client to have
 * it and the unit to allow OAuth, the token path likewise. `available` is false when neither is left, which is
 * how a token-only client reads in a unit that allows OAuth only, and the reverse.
 */
export function clientPaths(c: McpClient, methods: McpAuthMethods | undefined): { oauth: boolean; token: boolean; available: boolean } {
  const oauth = clientHasOAuth(c) && methodAllows(methods, 'oauth')
  const token = clientHasToken(c) && methodAllows(methods, 'token')
  return { oauth, token, available: oauth || token }
}

/** Why a client is unavailable: the i18n key of the short reason, for a unit whose methods leave it no path. */
export function clientUnavailableKey(c: McpClient, methods: McpAuthMethods | undefined): string {
  if (methods === 'none') return 'connect.unavailable.none'
  return clientHasOAuth(c) && !methodAllows(methods, 'oauth') && !clientHasToken(c) ? 'connect.unavailable.oauthOff' : 'connect.unavailable.tokenOff'
}
