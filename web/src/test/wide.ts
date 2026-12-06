import { afterEach, beforeEach } from 'vitest'

/**
 * Registers hooks that make `matchMedia` answer every min-width query as true, as a desktop window does.
 * The default test environment never matches, which antd reads as a phone: tables fold to cards showing
 * every column, so a column hidden by default can only be tested under this.
 */
export function mockWideViewport() {
  const real = window.matchMedia
  beforeEach(() => {
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      value: (query: string) => ({
        matches: query.includes('min-width'),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }),
    })
    localStorage.clear()
  })
  afterEach(() => { Object.defineProperty(window, 'matchMedia', { configurable: true, value: real }) })
}
