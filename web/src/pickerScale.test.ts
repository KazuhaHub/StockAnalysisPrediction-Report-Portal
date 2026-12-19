import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// A picker is built for its largest count: a long list scrolls inside a box of its own instead of
// pushing the rest of the panel or menu away. Read from disk: a ?raw stylesheet is empty under vitest.
const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'index.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
const ruleFor = (selector: RegExp) => {
  const m = css.match(new RegExp(`${selector.source}[^{]*\\{([^}]*)\\}`))
  return m ? m[1] : ''
}

describe('long pickers scroll in their own box', () => {
  it('the field list', () => {
    const r = ruleFor(/\.rp-home-fields__list/)
    expect(r).toMatch(/max-height:/)
    expect(r).toMatch(/overflow-y:\s*auto/)
  })

  it('the ⋯ menu of the open view', () => {
    const menu = ruleFor(/\.rp-home-vmenu \.ant-dropdown-menu/)
    expect(menu).toMatch(/max-height:/)
    expect(menu).toMatch(/overflow-y:\s*auto/)
  })

  it('the view list: a fixed width, and a height that keeps it on screen', () => {
    expect(ruleFor(/\.rp-home-vlist(?=\s*\{)/)).toMatch(/width:/)
    const menu = ruleFor(/\.rp-home-vlist > \.ant-dropdown-menu/)
    expect(menu).toMatch(/max-height:/)
    expect(menu).toMatch(/overflow-y:\s*auto/)
  })
})
