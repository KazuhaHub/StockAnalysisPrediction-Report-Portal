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
    expect(css).toMatch(/:has\(> td\.ant-table-selection-column\)[^{]*td\[data-label=''\]:is\(:nth-last-child\(1 of \[data-label\]\)\)[^{]*\{[^}]*inset-inline-end:\s*calc\(/)
  })

  it('leaves the title room on the leading side for the chevron', () => {
    expect(css).toMatch(/:has\(> td\.ant-table-row-expand-icon-cell\)[^{]*td\[data-primary\][^{]*\{[^}]*padding-inline-start/)
  })

  it('unfolds an expanded row inside its card instead of joining a second box to it', () => {
    expect(css).toMatch(/\.rp-card-table--cards[^{]*td\.rp-card-detail\s*\{[^}]*display:\s*block/)
    expect(css).toMatch(/\.rp-card-table--cards[^{]*tr\.rp-card-detail-host\s*\{[^}]*display:\s*none/)
    // No card is glued to a following expanded row any more: two boxes moving never read as one.
    expect(css).not.toMatch(/\.rp-card-table--cards[^{]*:has\(\+ tr\.ant-table-expanded-row/)
  })

  it('finds the row actions as the last labelled cell, so an in-card detail cell may follow it', () => {
    expect(css).not.toMatch(/td\[data-label=''\]:last-child/)
    expect(css).toMatch(/td\[data-label=''\]:is\(:nth-last-child\(1 of \[data-label\]\)\)/)
  })

  it('lays out only its own table as cards, not a table nested inside a card', () => {
    for (const sel of css.match(/[^{}]+\{/g) ?? []) {
      for (const part of sel.slice(0, -1).split(',')) {
        if (!part.includes('.rp-card-table--cards')) continue
        // A bare descendant table/tbody/colgroup would also reach a Descriptions inside an in-card detail.
        expect(part.trim(), part).not.toMatch(/\s(table|tbody|colgroup)\s*$/)
      }
    }
  })

  it('never nests :has(), which would void the whole rule', () => {
    const nested = (sel: string) => {
      // Depth of parentheses opened by :has( that are still open where the next :has( starts.
      const open: boolean[] = []
      for (let i = 0; i < sel.length; i++) {
        if (sel.startsWith(':has(', i)) {
          if (open.includes(true)) return true
          open.push(true)
          i += 4
        } else if (sel[i] === '(') open.push(false)
        else if (sel[i] === ')') open.pop()
      }
      return false
    }
    for (const sel of css.match(/[^{}]+\{/g) ?? []) expect(nested(sel), sel).toBe(false)
  })

  it('keeps a wide-screen detail row\'s padding inside the fold', () => {
    expect(css).toMatch(/\.rp-job-rows:not\(\.rp-card-table--cards\)[^{]*tr\.ant-table-expanded-row > td\s*\{[^}]*padding:\s*0/)
    expect(css).toMatch(/\.rp-job-row-detail\s*\{[^}]*padding:/)
  })

  it('fades a clamped value only when it overflows', () => {
    const mask = (css.match(/[^{}]*\{[^}]*mask-image[^}]*\}/g) ?? []).filter((r) => r.split('{')[0].includes('rp-run-inputs'))
    expect(mask.length).toBeGreaterThan(0)
    for (const r of mask) expect(r.split('{')[0]).toContain('rp-run-inputs__value--overflowing')
  })

  // A table on a drawer or modal sits on the elevated surface: its body must not be a darker
  // well under a header that matches the surface (the inverted look of a table in the job drawer).
  it('lets a table on an elevated surface take that surface, with a header a step above it', () => {
    expect(css).toMatch(/:is\(\.ant-drawer, \.ant-modal\) \.ant-table\s*\{[^}]*background:\s*transparent/)
    expect(css).toMatch(/:is\(\.ant-drawer, \.ant-modal\) \.ant-table-thead > tr > th[^{]*\{[^}]*--ant-color-fill-alter[^}]*--ant-color-bg-elevated/)
  })

  // The same surface carries on below a row: an expanded row's band and a phone card must not
  // read as a different shade from the rows and the drawer around them.
  it('tints an open row and its detail as one block, in both themes', () => {
    expect(css).toMatch(/:root\s*\{\s*--rp-row-open-bg:/)
    expect(css).toMatch(/:root\[data-theme='dark'\]\s*\{\s*--rp-row-open-bg:/)
    expect(css).toMatch(/tr\.rp-row-open:not\(\.ant-table-row-selected\) > td[^{]*\{[^}]*background:\s*var\(--rp-row-open-bg\)/)
    // Only the detail of a row the reader has open is shaded: never an uncontrolled or closing one.
    expect(css).toMatch(/tr\.rp-row-open \+ tr\.ant-table-expanded-row > td[^{]*\{[^}]*background:\s*var\(--rp-row-open-bg\)/)
    expect(css).not.toMatch(/[^+] tr\.ant-table-expanded-row(:hover)? > td[^{]*\{[^}]*--rp-row-open-bg/)
    // A selected row keeps the selection colour.
    expect(css).toMatch(/tr\.rp-row-open:not\(\.ant-table-row-selected\) > td/)
  })

  it('drops the line between an open row and its detail', () => {
    expect(css).toMatch(/tr\.rp-row-open > td[^{]*\{[^}]*border-bottom-color:\s*transparent/)
  })

  it('keeps expanded rows and phone cards on the elevated surface', () => {
    expect(css).toMatch(/:is\(\.ant-drawer, \.ant-modal\) \.ant-table-tbody > tr\.ant-table-expanded-row[^{]*\{[^}]*background:\s*transparent/)
    expect(css).toMatch(/:is\(\.ant-drawer, \.ant-modal\) \.rp-card-table--cards \.ant-table-tbody > tr\.ant-table-row\s*\{[^}]*background:\s*var\(--ant-color-bg-elevated\)/)
  })
})
