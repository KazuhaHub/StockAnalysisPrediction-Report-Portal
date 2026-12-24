import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { theme } from 'antd'
import { expect, it } from 'vitest'

// Scrolling past either end of the page (the macOS / iOS rubber band) shows the browser canvas, which
// takes the root element's background. Without one it is plain white, whatever the page's own colour.
const root = dirname(fileURLToPath(import.meta.url))
const rules = readFileSync(join(root, 'index.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

it('paints the browser canvas in the page background of each theme', () => {
  const canvas = rules.match(/:root\s*\{[^}]*\bbackground-color\s*:\s*light-dark\(\s*(#\w+)\s*,\s*(#\w+)\s*\)/)
  expect(canvas?.slice(1)).toEqual([
    theme.getDesignToken({ algorithm: theme.defaultAlgorithm }).colorBgLayout,
    theme.getDesignToken({ algorithm: theme.darkAlgorithm }).colorBgLayout,
  ])
})
