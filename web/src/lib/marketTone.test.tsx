import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { ConfigProvider, theme } from 'antd'
import { PrefsProvider } from '../prefs'
import { SiteProvider } from '../site'
import { MARKET_COLORS_KEY, marketTone, resolveMarketColors } from './marketTone'
import { useMarketTone } from './useMarketTone'

vi.mock('../api/client', () => ({ api: { get: vi.fn(() => new Promise(() => {})) } }))

const algorithms = [
  ['light', theme.defaultAlgorithm],
  ['dark', theme.darkAlgorithm],
] as const

describe('marketTone', () => {
  it.each(algorithms)('paints a rise red and a fall green under red_up (%s)', (_, algorithm) => {
    const token = theme.getDesignToken({ algorithm })
    const tone = marketTone(token, 'red_up')
    expect(tone.up).toBe(token.colorError)
    expect(tone.down).toBe(token.colorSuccess)
    expect(tone.flat).toBe(token.colorText)
  })

  it.each(algorithms)('paints a rise green and a fall red under green_up (%s)', (_, algorithm) => {
    const token = theme.getDesignToken({ algorithm })
    const tone = marketTone(token, 'green_up')
    expect(tone.up).toBe(token.colorSuccess)
    expect(tone.down).toBe(token.colorError)
    expect(tone.flat).toBe(token.colorText)
  })

  it('picks a colour by the sign of a move', () => {
    const token = theme.getDesignToken({})
    const tone = marketTone(token, 'red_up')
    expect(tone.of(3)).toBe(tone.up)
    expect(tone.of(-0.5)).toBe(tone.down)
    expect(tone.of(0)).toBe(tone.flat)
  })
})

describe('resolveMarketColors', () => {
  it('follows the site unless the reader chose a convention', () => {
    expect(resolveMarketColors('site', 'green_up')).toBe('green_up')
    expect(resolveMarketColors('red_up', 'green_up')).toBe('red_up')
    expect(resolveMarketColors('green_up', 'red_up')).toBe('green_up')
  })

  it('falls back to red_up for anything it does not know', () => {
    expect(resolveMarketColors(undefined, undefined)).toBe('red_up')
    expect(resolveMarketColors('site', 'purple_up' as never)).toBe('red_up')
    expect(resolveMarketColors('bogus' as never, undefined)).toBe('red_up')
  })
})

function Probe() {
  const tone = useMarketTone()
  return <span data-testid="up">{tone.up}</span>
}

function bootstrap(settings: Record<string, unknown>) {
  const block = document.createElement('script')
  block.type = 'application/json'
  block.id = 'rp-bootstrap'
  block.textContent = JSON.stringify(settings)
  document.head.appendChild(block)
  return block
}

describe('useMarketTone', () => {
  const light = theme.getDesignToken({})
  let block: HTMLScriptElement | null = null
  beforeEach(() => localStorage.clear())
  afterEach(() => {
    block?.remove()
    block = null
  })

  const renderAll = () =>
    render(
      <MemoryRouter>
        <PrefsProvider>
          <SiteProvider>
            <Probe />
          </SiteProvider>
        </PrefsProvider>
      </MemoryRouter>,
    )

  it('is red_up with no provider at all', () => {
    render(<Probe />)
    expect(screen.getByTestId('up').textContent).toBe(light.colorError)
  })

  it('follows the site default', () => {
    block = bootstrap({ marketColors: 'green_up' })
    renderAll()
    expect(screen.getByTestId('up').textContent).toBe(light.colorSuccess)
  })

  it('lets the reader override the site default', () => {
    block = bootstrap({ marketColors: 'green_up' })
    localStorage.setItem(MARKET_COLORS_KEY, 'red_up')
    renderAll()
    expect(screen.getByTestId('up').textContent).toBe(light.colorError)
  })

  it('never takes the convention from the UI language', () => {
    // An English or zh-TW reader may follow any market: the language alone keeps the site default.
    localStorage.setItem('rp_locale', 'en-US')
    renderAll()
    expect(screen.getByTestId('up').textContent).toBe(light.colorError)
  })

  it('takes the colours from the theme in force', () => {
    const dark = theme.getDesignToken({ algorithm: theme.darkAlgorithm })
    localStorage.setItem(MARKET_COLORS_KEY, 'green_up')
    render(
      <ConfigProvider theme={{ algorithm: theme.darkAlgorithm }}>
        <PrefsProvider>
          <Probe />
        </PrefsProvider>
      </ConfigProvider>,
    )
    expect(screen.getByTestId('up').textContent).toBe(dark.colorSuccess)
  })
})
