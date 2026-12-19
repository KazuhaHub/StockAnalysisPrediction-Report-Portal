import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// The home table sits on the page gutter like the cards and the list; its first column keeps its text
// as far inside the rounded container as its corners (antd's paddingSM, the phone gutter), not the 8 px a
// middle table puts between columns, which read as "too close to the edge" on a phone. Header and body
// cells share the rule, the pinned first column included, so "Stock" and the names under it line up
// whether or not the table is scrolled sideways. Read from disk: a ?raw stylesheet is empty under vitest.
const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'index.css'), 'utf8')
const rules = css.replace(/\/\*[\s\S]*?\*\//g, '')

describe('the home table inset', () => {
  it('pads the first column like the container corners, header and body alike', () => {
    const rule = rules.match(/([^{}]*\.rp-home-table[^{}]*:first-child[^{}]*)\{([^}]*)\}/)
    expect(rule).not.toBeNull()
    // Anchored on the wrapper and the table: a plainer selector loses to antd's size rule.
    expect(rule![1]).toContain('.rp-home-table.ant-table-wrapper .ant-table .ant-table-thead > tr > th:first-child')
    expect(rule![1]).toContain('.rp-home-table.ant-table-wrapper .ant-table .ant-table-tbody > tr > td:first-child')
    expect(rule![2]).toMatch(/padding-inline-start:\s*var\(--ant-padding-sm\)/)
  })
})
