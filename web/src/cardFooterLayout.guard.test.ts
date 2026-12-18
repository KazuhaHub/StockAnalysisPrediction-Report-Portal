import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// Two layout rules that jsdom cannot measure, pinned at the source so they cannot drift:
//
// 1. A home card's footer (date, report count) sits at the bottom of the card whatever the card
//    holds: the body is a column and the footer takes `margin-top: auto`. Without it a card with no
//    fields leaves the footer floating mid-card in a row stretched to its neighbours' height.
// 2. A report page's card header is ONE row: the title takes the remaining width and wraps, the
//    actions keep their size on the first line. It never wraps the actions under the title.
const root = dirname(fileURLToPath(import.meta.url))
const css = readFileSync(join(root, 'index.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

function rule(selector: string): string {
  const esc = selector.replace(/[.*+?^${}()|[\]\\>]/g, '\\$&')
  const m = css.match(new RegExp(`(?:^|\\})\\s*${esc}\\s*\\{([^}]*)\\}`))
  if (!m) throw new Error(`no rule for ${selector}`)
  return m[1].replace(/\s+/g, ' ')
}

describe('home card footer', () => {
  it('stretches the card body into a column and pins the footer to its bottom', () => {
    expect(rule('.rp-report-card > .ant-card-body')).toMatch(/display: flex/)
    expect(rule('.rp-report-card > .ant-card-body')).toMatch(/flex-direction: column/)
    expect(rule('.rp-report-card__body')).toMatch(/flex: 1/)
    expect(rule('.rp-report-card__footer')).toMatch(/margin-top: auto/)
  })
})

describe('report page header', () => {
  it('lays the title and the actions out as one non-wrapping row', () => {
    expect(rule('.rp-doc-card > .ant-card-head .ant-card-head-wrapper')).toMatch(/flex-wrap: nowrap/)
    expect(rule('.rp-doc-card > .ant-card-head .ant-card-head-wrapper')).toMatch(/align-items: flex-start/)
    const title = rule('.rp-doc-card > .ant-card-head .ant-card-head-title')
    expect(title).toMatch(/flex: 1 1 0/)
    expect(title).toMatch(/min-width: 0/)
    expect(title).toMatch(/white-space: normal/)
    expect(rule('.rp-doc-card > .ant-card-head .ant-card-extra')).toMatch(/flex: none/)
  })

  it('has no container query that wraps the actions under the title again', () => {
    expect(css).not.toMatch(/\.rp-doc-card > \.ant-card-head \.ant-card-extra\s*\{[^}]*flex:\s*1 0 100%/)
  })
})
