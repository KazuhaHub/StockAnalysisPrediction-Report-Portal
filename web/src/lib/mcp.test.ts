import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import { claudeCodeSnippet, copyText, cursorSnippet, mcpEndpoint, mcpErrText, mcpStatusTone } from './mcp'

describe('mcp helpers', () => {
  it('builds the address from the portal origin', () => {
    expect(mcpEndpoint('https://portal.example.com')).toBe('https://portal.example.com/mcp')
  })

  it('writes the Claude Code command exactly as docs/mcp.md shows it', () => {
    expect(claudeCodeSnippet('https://portal.example.com/mcp', 'rpm_x')).toBe(
      'claude mcp add --transport http report-portal https://portal.example.com/mcp \\\n  --header "Authorization: Bearer rpm_x"',
    )
  })

  it('writes the Cursor configuration as JSON a client can load', () => {
    expect(JSON.parse(cursorSnippet('https://portal.example.com/mcp', 'rpm_x'))).toEqual({
      mcpServers: { 'report-portal': { url: 'https://portal.example.com/mcp', headers: { Authorization: 'Bearer rpm_x' } } },
    })
  })

  it('tells each status by tone', () => {
    expect(mcpStatusTone('active')).toBe('success')
    expect(mcpStatusTone('expired')).toBe('warning')
    expect(mcpStatusTone('revoked')).toBe('neutral')
  })

  it('translates a refusal by its code and gives the sentence the numbers the server sent', () => {
    // The sentence is a plural, so the number arrives as `count`, which is what picks the singular or plural string.
    const t = ((key: string, values?: Record<string, unknown>) => (key === 'err.mcp_days_over_policy' ? `at most ${values?.count} days` : key)) as never
    const error = new ApiError(400, 'x', 'mcp_days_over_policy', { max_days: 30 })
    expect(mcpErrText(error, t)).toBe('at most 30 days')
  })

  it('falls back to the server message for a code with no string of its own', () => {
    const t = ((key: string) => key) as never
    expect(mcpErrText(new ApiError(400, 'plain words', 'mcp_unknown'), t)).toBe('plain words')
  })

  it('reports a clipboard that refuses instead of throwing', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: () => Promise.reject(new Error('denied')) } })
    expect(await copyText('x')).toBe(false)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: () => Promise.resolve() } })
    expect(await copyText('x')).toBe(true)
  })
})
