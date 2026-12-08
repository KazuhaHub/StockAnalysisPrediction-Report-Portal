import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const css = readFileSync(join(__dirname, 'index.css'), 'utf8')
const block = (needle: string) =>
  (css.match(/\.rp-card-table--cards[^{}]*\{[^}]*\}/g) ?? []).filter((r) => r.split('{')[0].includes(needle))

// On a phone a card's row controls sit in its top corners: the expand chevron leads (start corner,
// beside the row title) and the selection box and row actions trail (end corner), each in its own slot.
describe('phone card row controls', () => {
  it('puts the expand chevron at the start corner, away from the end-corner controls', () => {
    const expand = block('td.ant-table-row-expand-icon-cell').filter((r) => r.includes('inset-inline-start'))
    expect(expand.length).toBeGreaterThan(0)
    const endRule = block('td.ant-table-selection-column').find((r) => r.includes('inset-inline-end'))
    expect(endRule).toBeTruthy()
    // The expand cell is never in a rule that anchors it to the end corner.
    for (const r of block('td.ant-table-row-expand-icon-cell')) {
      expect(r.split('{')[0]).not.toMatch(/ant-table-selection-column|data-label/)
      expect(r).not.toMatch(/inset-inline-end:\s*(?!\s|auto)/)
    }
  })

  it('shifts the row actions inward when a selection box shares the end corner', () => {
    expect(css).toMatch(/:has\(> td\.ant-table-selection-column\)[^{]*td\[data-label=''\]:last-child[^{]*\{[^}]*inset-inline-end:\s*calc\(/)
  })

  it('leaves the title room on the leading side for the chevron', () => {
    expect(css).toMatch(/:has\(> td\.ant-table-row-expand-icon-cell\)[^{]*td\[data-primary\][^{]*\{[^}]*padding-inline-start/)
  })

  it('joins an expanded row to the card it belongs to', () => {
    expect(css).toMatch(/tr\.ant-table-row:has\(\+ tr\.ant-table-expanded-row[^{]*\{[^}]*border-bottom-(left|right)-radius:\s*0/)
    expect(css).toMatch(/\.rp-card-table--cards[^{]*tr\.ant-table-expanded-row[^{]*\{[^}]*border-top:\s*0/)
  })

  it('joins only an open expanded row, not the hidden one antd keeps after collapsing', () => {
    // antd keeps a collapsed row's expanded <tr> in the DOM with style="display: none".
    // A join selector that matched it would leave a collapsed card glued to the next one.
    const joins = (css.match(/[^{}]*\{/g) ?? [])
      .map((r) => r.slice(0, -1))
      .filter((sel) => sel.includes('rp-card-table--cards') && sel.includes(':has(+ tr.ant-table-expanded-row'))
    expect(joins.length).toBeGreaterThan(0)
    for (const sel of joins) expect(sel).toContain(`:has(+ tr.ant-table-expanded-row:not([style*='display: none'], .rp-row-folded))`)
  })

  it('keeps a wide-screen detail row\'s padding inside the fold', () => {
    expect(css).toMatch(/\.rp-job-rows:not\(\.rp-card-table--cards\)[^{]*tr\.ant-table-expanded-row > td\s*\{[^}]*padding:\s*0/)
    expect(css).toMatch(/\.rp-job-row-detail\s*\{[^}]*padding:/)
  })

  it('folds the detail box away with the fold instead of dropping it on unmount', () => {
    expect(css).toMatch(/tr\.ant-table-expanded-row\.rp-row-folded\s*\{[^}]*margin-bottom:\s*0[^}]*padding-block:\s*0/)
  })

  it('fades a clamped value only when it overflows', () => {
    const mask = (css.match(/[^{}]*\{[^}]*mask-image[^}]*\}/g) ?? []).filter((r) => r.split('{')[0].includes('rp-run-inputs'))
    expect(mask.length).toBeGreaterThan(0)
    for (const r of mask) expect(r.split('{')[0]).toContain('rp-run-inputs__value--overflowing')
  })
})
