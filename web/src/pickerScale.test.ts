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

  it('each group of views in the manage menu, and the menu as a whole', () => {
    const group = ruleFor(/\.rp-home-vmenu--many \.rp-home-vmenu__views > \.ant-dropdown-menu-item-group-list/)
    expect(group).toMatch(/max-height:/)
    expect(group).toMatch(/overflow-y:\s*auto/)
    const menu = ruleFor(/\.rp-home-vmenu > \.ant-dropdown-menu/)
    expect(menu).toMatch(/max-height:/)
  })
})
