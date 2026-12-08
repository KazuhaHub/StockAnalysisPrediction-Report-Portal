import { describe, expect, it } from 'vitest'
import { MCP_CLIENTS } from './mcpClients'
import { MCP_CLIENT_ICONS } from './mcpClientIcons'

// Clients whose product has no mark in the icon package: the page draws a generic one for them.
const NO_MARK = ['chatbox', 'msty', 'anythingllm', 'jetbrains', 'zed', 'warp', 'visualstudio', 'androidstudio', 'copilot-cli']

describe('MCP client icons', () => {
  it('gives every listed assistant that has a mark its own icon', () => {
    const marked = MCP_CLIENTS.filter((c) => !NO_MARK.includes(c.id) && !c.id.startsWith('other-'))
    for (const c of marked) {
      expect(MCP_CLIENT_ICONS[c.id], c.id).toMatch(/^<svg[\s\S]*<\/svg>\s*$/)
    }
    const used = marked.map((c) => MCP_CLIENT_ICONS[c.id])
    expect(new Set(used).size).toBe(used.length)
  })

  it('draws the generic protocol mark for the open-ended entries', () => {
    expect(MCP_CLIENT_ICONS['other-chat']).toBe(MCP_CLIENT_ICONS['other-dev'])
    expect(MCP_CLIENT_ICONS['other-chat']).toMatch(/^<svg/)
  })

  it('leaves the clients without a mark out of the table, so the page falls back to the generic icon', () => {
    for (const id of NO_MARK) {
      expect(MCP_CLIENTS.map((c) => c.id), id).toContain(id)
      expect(MCP_CLIENT_ICONS[id], id).toBeUndefined()
    }
  })

  it('keeps every icon free of script and event handlers', () => {
    for (const svg of Object.values(MCP_CLIENT_ICONS)) {
      expect(svg).not.toMatch(/<script|\son[a-z]+=|javascript:/i)
    }
  })

  it('lists no icon for an assistant that is not on the page', () => {
    const ids = new Set(MCP_CLIENTS.map((c) => c.id))
    expect(Object.keys(MCP_CLIENT_ICONS).filter((k) => !ids.has(k))).toEqual([])
  })
})
