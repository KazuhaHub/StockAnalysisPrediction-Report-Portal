import { describe, expect, it } from 'vitest'
import { MCP_CLIENTS } from './mcpClients'
import { MCP_CLIENT_ICONS } from './mcpClientIcons'

describe('MCP client icons', () => {
  it('gives every listed assistant its own icon', () => {
    for (const c of MCP_CLIENTS) {
      expect(MCP_CLIENT_ICONS[c.id], c.id).toMatch(/^<svg[\s\S]*<\/svg>\s*$/)
    }
    const used = MCP_CLIENTS.map((c) => MCP_CLIENT_ICONS[c.id])
    expect(new Set(used).size).toBe(used.length)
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
