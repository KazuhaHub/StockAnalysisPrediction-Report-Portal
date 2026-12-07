import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import CodeSnippet from './CodeSnippet'

const { copy } = vi.hoisted(() => ({ copy: vi.fn() }))
vi.mock('../lib/mcp', () => ({ copyText: copy }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))

const MULTI = '{\n  "mcpServers": {}\n}'
const mount = (text: string) => render(<ConfigProvider theme={{ token: { motion: false } }}><App><CodeSnippet label="JSON" text={text} /></App></ConfigProvider>)

// The row itself is a button too; the copy control is the real <button> inside it.
const copyButton = () => screen.getAllByRole('button', { name: /mcp\.me\.copySnippet/ }).find((b) => b.tagName === 'BUTTON')!

describe('CodeSnippet', () => {
  beforeEach(() => { copy.mockReset().mockResolvedValue(true) })
  afterEach(cleanup)

  it('starts collapsed for a block of several lines, showing only the label and a copy button', () => {
    mount(MULTI)
    expect(screen.getByText('JSON')).toBeTruthy()
    expect(screen.queryByText(/mcpServers/)).toBeNull()
    expect(copyButton()).toBeTruthy()
  })

  it('copies the code without expanding it', async () => {
    mount(MULTI)
    fireEvent.click(copyButton())
    await waitFor(() => expect(copy).toHaveBeenCalledWith(MULTI))
    expect(screen.queryByText(/mcpServers/)).toBeNull()
  })

  it('opens the code when the row is clicked', async () => {
    mount(MULTI)
    fireEvent.click(screen.getByText('JSON'))
    expect(await screen.findByText(/mcpServers/)).toBeTruthy()
  })

  it('never collapses a one-line value', () => {
    mount('claude mcp add --transport http report-portal https://x/mcp')
    expect(screen.getByText('claude mcp add --transport http report-portal https://x/mcp')).toBeTruthy()
    expect(document.querySelector('.ant-collapse')).toBeNull()
  })
})
