// The AI assistants the connect page knows how to set up (ADR 0050, docs/mcp.md). One entry per client:
// adding a client is one entry here plus its strings in the three locale files. Product names are proper
// nouns and are not translated; every sentence is an i18n key.
//
// Order. Featured chat apps are in the owner's order, with Gemini last among them: its custom apps are
// restricted to US personal accounts. Developer tools follow the Stack Overflow Developer
// Survey 2026 (Claude Code 66%, GitHub Copilot 59% among coding agents), with Trae featured for readers in
// China. Everything else follows in the same spirit, and the open-ended entry closes each group. Reviewed
// 2026-12-07.
//
// Each entry was checked against the vendor's own documentation (`docUrl`); a client whose current steps
// could not be verified is not listed.

import { methodAllows, type McpAuthMethods } from '../api/mcp'

/** Chat apps are shown first and expanded; developer tools are collapsed. */
export type McpClientGroup = 'chat' | 'dev'

/**
 * Where a client sits in its group. `featured` chips are always shown; `more` ones sit behind the group's
 * "More" toggle; `end` is the open-ended "any MCP client" entry, always shown after the rest.
 */
export type McpClientTier = 'featured' | 'more' | 'end'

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
  /** An i18n key for the name, for an entry that is not a product (the open-ended one); `name` is its fallback. */
  nameKey?: string
  group: McpClientGroup
  tier: McpClientTier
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
  /** Further blocks of the token path, shown after `tokenSnippet` (a configuration that needs a second file). */
  tokenSnippetMore?: (url: string, token: string) => McpSnippet[]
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
const OTHER_DOC = 'https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization'

const cfgUrl = (url: string, extra: Record<string, unknown> = {}) => ({ url, ...extra })
const hdr = (token: string) => ({ headers: { Authorization: bearer(token) } })
/** `{ mcpServers: { report-portal: <entry> } }`, the shape most file-based clients share. */
const servers = (entry: unknown) => json({ mcpServers: { [SERVER]: entry } })

export const MCP_CLIENTS: McpClient[] = [
  // ---------- chat apps: featured ----------
  {
    id: 'claude',
    name: 'Claude',
    group: 'chat',
    tier: 'featured',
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
    tier: 'featured',
    auth: 'oauth',
    steps: keys('chatgpt', 6),
    notes: note('chatgpt', 'planNote'),
    docUrl: 'https://developers.openai.com/api/docs/guides/developer-mode',
  },
  {
    id: 'workbuddy',
    name: 'WorkBuddy',
    group: 'chat',
    tier: 'featured',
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
    tier: 'featured',
    auth: 'both',
    steps: keys('cherry', 4),
    notes: note('cherry', 'detailNote'),
    tokenSnippet: (_url, token) => ({ kind: 'text', text: `Authorization: ${bearer(token)}` }),
    docUrl: 'https://cherryai.com.cn/docs/zh-cn/advanced-basic/extensions/mcp/',
  },
  {
    id: 'gemini',
    name: 'Gemini',
    group: 'chat',
    tier: 'featured',
    auth: 'oauth',
    steps: keys('gemini', 5),
    notes: note('gemini', 'restrictionsNote'),
    docUrl: 'https://support.google.com/gemini/answer/17209137',
  },

  // ---------- chat apps: more ----------
  {
    id: 'mistral',
    name: 'Mistral Le Chat',
    group: 'chat',
    tier: 'more',
    auth: 'both',
    steps: keys('mistral', 4),
    notes: note('mistral', 'adminNote'),
    tokenSteps: keys('mistral', 3, 't'),
    tokenSnippet: (url, token) => ({ kind: 'text', text: `Server URL: ${url}\nAuthentication: HTTP Bearer\nToken: ${token}` }),
    docUrl: 'https://docs.mistral.ai/le-chat/knowledge-integrations/connectors/mcp-connectors',
  },
  {
    id: 'perplexity',
    name: 'Perplexity',
    group: 'chat',
    tier: 'more',
    // Its Authentication choice is None / API Key / OAuth, and how an API key is sent is not documented, so
    // only the OAuth path is offered.
    auth: 'oauth',
    steps: keys('perplexity', 4),
    notes: note('perplexity', 'orgNote'),
    docUrl: 'https://www.perplexity.ai/help-center/en/articles/13915507-adding-custom-remote-connectors',
    moreDocs: [{ name: 'Perplexity MCP', url: 'https://www.perplexity.ai/help-center/en/articles/11502712-local-and-remote-mcps-for-perplexity' }],
  },
  {
    id: 'chatbox',
    name: 'Chatbox',
    group: 'chat',
    tier: 'more',
    // Its guide documents a name and an address only, no headers: the sign-in is whatever the server asks for.
    auth: 'oauth',
    steps: keys('chatbox', 3),
    notes: note('chatbox', 'signInNote'),
    docUrl: 'https://docs.chatboxai.app/guides/mcp',
  },
  {
    id: 'msty',
    name: 'Msty Studio',
    group: 'chat',
    tier: 'more',
    auth: 'both',
    steps: keys('msty', 4),
    tokenSteps: keys('msty', 3, 't'),
    tokenSnippet: (url, token) => ({ kind: 'text', text: `MCP Server URL: ${url}\nAuthentication: Bearer token\nToken: ${token}` }),
    docUrl: 'https://docs.msty.ai/studio/v3/toolbox/tools',
  },
  {
    id: 'openwebui',
    name: 'Open WebUI',
    group: 'chat',
    tier: 'more',
    auth: 'both',
    steps: keys('openwebui', 4),
    notes: note('openwebui', 'adminNote'),
    tokenSteps: keys('openwebui', 3, 't'),
    tokenSnippet: (url, token) => ({ kind: 'text', text: `Type: MCP (Streamable HTTP)\nURL: ${url}\nAuth: Bearer\nKey: ${token}` }),
    docUrl: 'https://docs.openwebui.com/features/extensibility/mcp',
  },
  {
    id: 'lmstudio',
    name: 'LM Studio',
    group: 'chat',
    tier: 'more',
    auth: 'token',
    steps: keys('lmstudio', 3),
    notes: note('lmstudio', 'versionNote'),
    tokenSnippet: (url, token) => servers(cfgUrl(url, hdr(token))),
    docUrl: 'https://lmstudio.ai/docs/app/mcp',
  },
  {
    id: 'anythingllm',
    name: 'AnythingLLM',
    group: 'chat',
    tier: 'more',
    auth: 'token',
    steps: keys('anythingllm', 3),
    notes: note('anythingllm', 'typeNote'),
    // `type` defaults to SSE when omitted, so it must be set.
    tokenSnippet: (url, token) => servers({ type: 'streamable', url, ...hdr(token) }),
    docUrl: 'https://docs.useanything.com/mcp-compatibility/overview',
  },

  // ---------- chat apps: any other ----------
  {
    id: 'other-chat',
    name: 'Other (any MCP client)',
    nameKey: 'connect.client.other.name',
    group: 'chat',
    tier: 'end',
    auth: 'both',
    steps: keys('other', 4),
    notes: note('other', 'discoveryNote'),
    oauthSnippet: (url) => servers({ type: 'streamable-http', url }),
    tokenSnippet: (url, token) => servers({ type: 'streamable-http', url, ...hdr(token) }),
    docUrl: OTHER_DOC,
  },

  // ---------- developer tools: featured ----------
  {
    id: 'claude-code',
    name: 'Claude Code',
    group: 'dev',
    tier: 'featured',
    auth: 'both',
    steps: keys('claude-code', 2),
    oauthSnippet: (url) => shell(`claude mcp add --transport http ${SERVER} ${url}`),
    tokenSnippet: (url, token) => shell(`claude mcp add --transport http ${SERVER} ${url} \\\n  --header "Authorization: ${bearer(token)}"`),
    docUrl: 'https://code.claude.com/docs/en/mcp',
  },
  {
    id: 'vscode',
    name: 'VS Code (Copilot)',
    group: 'dev',
    tier: 'featured',
    auth: 'token',
    steps: keys('vscode', 3),
    tokenSnippet: (url, token) => json({ servers: { [SERVER]: { type: 'http', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://code.visualstudio.com/docs/copilot/customization/mcp-servers',
  },
  {
    id: 'codex',
    name: 'OpenAI Codex',
    group: 'dev',
    tier: 'featured',
    auth: 'both',
    steps: keys('codex', 2),
    oauthSnippet: (url) => shell(`codex mcp add ${SERVER} --url ${url}\ncodex mcp login ${SERVER}`),
    // Two blocks, each in its own language: the token is exported in the shell, the config names the variable.
    tokenSnippet: (_url, token) => shell(`# in your shell profile\nexport REPORT_PORTAL_TOKEN="${token}"`),
    tokenSnippetMore: (url) => [
      { kind: 'toml', text: `# ~/.codex/config.toml\n[mcp_servers.${SERVER}]\nurl = "${url}"\nbearer_token_env_var = "REPORT_PORTAL_TOKEN"` },
    ],
    docUrl: 'https://learn.chatgpt.com/docs/extend/mcp',
  },
  {
    id: 'cursor',
    // Cursor was acquired and the app renamed Grok Build on 2026-11-30. Its docs moved to docs.grok.com; the
    // configuration file is still .cursor/mcp.json.
    name: 'Cursor (Grok Build)',
    group: 'dev',
    tier: 'featured',
    auth: 'both',
    steps: keys('cursor', 3),
    notes: note('cursor', 'renameNote'),
    oauthSnippet: (url) => servers(cfgUrl(url)),
    tokenSnippet: (url, token) => servers(cfgUrl(url, hdr(token))),
    docUrl: 'https://docs.grok.com/build/agents-window/mcp',
  },
  {
    id: 'gemini-cli',
    name: 'Gemini CLI',
    group: 'dev',
    tier: 'featured',
    auth: 'both',
    steps: keys('gemini-cli', 2),
    oauthSnippet: (url) => shell(`gemini mcp add --transport http ${SERVER} ${url}`),
    tokenSnippet: (url, token) => shell(`gemini mcp add --transport http --header "Authorization: ${bearer(token)}" ${SERVER} ${url}`),
    docUrl: 'https://github.com/google-gemini/gemini-cli/blob/main/docs/tools/mcp-server.md',
  },
  {
    id: 'trae',
    name: 'Trae',
    group: 'dev',
    tier: 'featured',
    auth: 'token',
    steps: keys('trae', 3),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://docs.trae.ai/ide/add-mcp-servers',
  },

  // ---------- developer tools: more ----------
  {
    id: 'cline',
    name: 'Cline',
    group: 'dev',
    tier: 'more',
    auth: 'token',
    steps: keys('cline', 3),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://docs.cline.bot/mcp/adding-and-configuring-servers',
  },
  {
    id: 'qwen-code',
    name: 'Qwen Code',
    group: 'dev',
    tier: 'more',
    auth: 'token',
    steps: keys('qwen-code', 2),
    tokenSnippet: (url, token) => shell(`qwen mcp add --transport http ${SERVER} ${url} \\\n  --header "Authorization: ${bearer(token)}"`),
    docUrl: 'https://github.com/QwenLM/qwen-code/blob/main/docs/users/features/mcp.md',
  },
  {
    id: 'kimi-cli',
    name: 'Kimi CLI',
    group: 'dev',
    tier: 'more',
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
    tier: 'more',
    auth: 'both',
    steps: keys('codebuddy', 3),
    oauthSnippet: (url) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url } } }),
    tokenSnippet: (url, token) => json({ mcpServers: { [SERVER]: { type: 'streamableHttp', url, headers: { Authorization: bearer(token) } } } }),
    docUrl: 'https://www.codebuddy.cn/docs/ide/User-guide/MCP',
  },
  {
    id: 'windsurf',
    name: 'Windsurf',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('windsurf', 3),
    notes: note('windsurf', 'devinNote'),
    oauthSnippet: (url) => servers(cfgUrl(url, { transport: 'http' })),
    tokenSnippet: (url, token) => servers(cfgUrl(url, { transport: 'http', ...hdr(token) })),
    docUrl: 'https://docs.devin.ai/desktop/cascade/mcp',
  },
  {
    id: 'jetbrains',
    name: 'JetBrains IDEs (AI Assistant)',
    group: 'dev',
    tier: 'more',
    // Headers and OAuth are not documented: the IDE handles the sign-in where it supports one.
    auth: 'oauth',
    steps: keys('jetbrains', 3),
    notes: note('jetbrains', 'signInNote', 'policyNote'),
    oauthSnippet: (url) => servers(cfgUrl(url)),
    docUrl: 'https://www.jetbrains.com/help/ai-assistant/mcp.html',
  },
  {
    id: 'zed',
    name: 'Zed',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('zed', 3),
    oauthSnippet: (url) => json({ context_servers: { [SERVER]: { url } } }),
    tokenSnippet: (url, token) => json({ context_servers: { [SERVER]: { url, ...hdr(token) } } }),
    docUrl: 'https://zed.dev/docs/ai/mcp',
  },
  {
    id: 'roo',
    name: 'Roo Code',
    group: 'dev',
    tier: 'more',
    auth: 'token',
    steps: keys('roo', 3),
    notes: note('roo', 'typeNote'),
    tokenSnippet: (url, token) => servers({ type: 'streamable-http', url, ...hdr(token) }),
    docUrl: 'https://roocodeinc.github.io/Roo-Code/features/mcp/using-mcp-in-roo',
  },
  {
    id: 'kilo',
    name: 'Kilo Code',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('kilo', 3),
    oauthSnippet: (url) => json({ mcp: { [SERVER]: { type: 'remote', url, enabled: true } } }),
    tokenSnippet: (url, token) => json({ mcp: { [SERVER]: { type: 'remote', url, enabled: true, oauth: false, ...hdr(token) } } }),
    docUrl: 'https://kilo.ai/docs/automate/mcp/using-in-kilo-code',
  },
  {
    id: 'kiro',
    name: 'Kiro',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('kiro', 3),
    oauthSnippet: (url) => servers(cfgUrl(url)),
    tokenSnippet: (url, token) => servers(cfgUrl(url, hdr(token))),
    docUrl: 'https://kiro.dev/docs/mcp/configuration/',
  },
  {
    id: 'warp',
    name: 'Warp',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('warp', 3),
    oauthSnippet: (url) => json({ [SERVER]: { url } }),
    tokenSnippet: (url, token) => json({ [SERVER]: { url, ...hdr(token) } }),
    docUrl: 'https://docs.warp.dev/knowledge-and-collaboration/mcp',
  },
  {
    id: 'opencode',
    name: 'opencode',
    group: 'dev',
    tier: 'more',
    auth: 'both',
    steps: keys('opencode', 3),
    // Remote servers sit under `mcp.servers` in opencode's current documentation.
    oauthSnippet: (url) => json({ mcp: { servers: { [SERVER]: { type: 'remote', url } } } }),
    tokenSnippet: (url, token) => json({ mcp: { servers: { [SERVER]: { type: 'remote', url, oauth: false, ...hdr(token) } } } }),
    docUrl: 'https://opencode.ai/docs/mcp-servers/',
  },
  {
    id: 'goose',
    name: 'Goose',
    group: 'dev',
    tier: 'more',
    // Headers are not documented for its remote extensions.
    auth: 'oauth',
    steps: keys('goose', 3),
    docUrl: 'https://block.github.io/goose/docs/getting-started/using-extensions',
  },
  {
    id: 'visualstudio',
    name: 'Visual Studio',
    group: 'dev',
    tier: 'more',
    // Microsoft's page documents OAuth for remote servers but not a header shape, so no token path is offered.
    auth: 'oauth',
    steps: keys('visualstudio', 3),
    notes: note('visualstudio', 'policyNote'),
    oauthSnippet: (url) => json({ servers: { [SERVER]: { url } } }),
    docUrl: 'https://learn.microsoft.com/en-us/visualstudio/ide/mcp-servers',
  },
  {
    id: 'androidstudio',
    name: 'Android Studio (Gemini)',
    group: 'dev',
    tier: 'more',
    // It documents an OAuth sign-in that fails with some servers, so the header path stays as the fallback.
    auth: 'both',
    steps: keys('androidstudio', 3),
    notes: note('androidstudio', 'oauthNote'),
    tokenSteps: keys('androidstudio', 2, 't'),
    oauthSnippet: (url) => servers({ httpUrl: url }),
    tokenSnippet: (url, token) => servers({ httpUrl: url, ...hdr(token) }),
    docUrl: 'https://developer.android.com/studio/gemini/add-mcp-server',
  },
  {
    id: 'copilot-cli',
    name: 'GitHub Copilot CLI',
    group: 'dev',
    tier: 'more',
    // Only the add command is documented: headers and OAuth details are not, so no token path is offered.
    auth: 'oauth',
    steps: keys('copilot-cli', 2),
    notes: note('copilot-cli', 'configNote'),
    oauthSnippet: (url) => shell(`copilot mcp add --transport http ${SERVER} ${url}`),
    docUrl: 'https://docs.github.com/en/copilot/how-tos/use-copilot-agents/use-copilot-cli',
  },

  // ---------- developer tools: any other ----------
  {
    id: 'other-dev',
    name: 'Other (any MCP client)',
    nameKey: 'connect.client.other.name',
    group: 'dev',
    tier: 'end',
    auth: 'both',
    steps: keys('other', 4),
    notes: note('other', 'discoveryNote'),
    oauthSnippet: (url) => servers({ type: 'streamable-http', url }),
    tokenSnippet: (url, token) => servers({ type: 'streamable-http', url, ...hdr(token) }),
    docUrl: OTHER_DOC,
  },
]

/** A group's clients in display order, optionally only one tier of it. */
export const clientsOf = (group: McpClientGroup, tier?: McpClientTier): McpClient[] =>
  MCP_CLIENTS.filter((c) => c.group === group && (!tier || c.tier === tier))

/** Every block of a client's token path, in the order to paste them. */
export const tokenSnippets = (c: McpClient, url: string, token: string): McpSnippet[] =>
  c.tokenSnippet ? [c.tokenSnippet(url, token), ...(c.tokenSnippetMore?.(url, token) ?? [])] : []

/** The name to show: the translated one for an entry that is not a product, otherwise the product name. */
export const clientName = (c: McpClient, t: (key: string) => string): string => (c.nameKey ? t(c.nameKey) : c.name)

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
