import { describe, expect, it } from 'vitest'
import { grantInheritance, ouTreeData, type GrantOU } from './versionGrantTree'

// Default ─ Clients ─┬─ Acme
//                    └─ Beta ─ Beta-EU
const ous: GrantOU[] = [
  { principal: 'g:1', name: 'Default', parent_id: 0 },
  { principal: 'g:2', name: 'Clients', parent_id: 1 },
  { principal: 'g:3', name: 'Acme', parent_id: 2 },
  { principal: 'g:4', name: 'Beta', parent_id: 2 },
  { principal: 'g:5', name: 'Beta-EU', parent_id: 4 },
]

describe('ouTreeData', () => {
  it('nests units under their parents', () => {
    const tree = ouTreeData(ous)
    expect(tree.map((n) => n.title)).toEqual(['Default'])
    expect(tree[0].children?.[0].children?.map((n) => n.title)).toEqual(['Acme', 'Beta'])
  })
  it('keeps a unit whose parent is missing at the top rather than dropping it', () => {
    expect(ouTreeData([{ principal: 'g:9', name: 'Orphan', parent_id: 42 }]).map((n) => n.title)).toEqual(['Orphan'])
  })
})

describe('grantInheritance', () => {
  // Nearest OU with ANY grant wins (grantedVersionsSourced), across all versions.
  it('reaches every descendant that has no grant of its own', () => {
    const got = grantInheritance(['g:2'], ous, {})
    expect(got.inherits).toEqual(['Acme', 'Beta', 'Beta-EU'])
    expect(got.stopped).toEqual([])
  })
  it('stops at a descendant with its own grant on another version, and below it', () => {
    const got = grantInheritance(['g:2'], ous, { 'g:4': ['client'] })
    expect(got.inherits).toEqual(['Acme'])
    expect(got.stopped).toEqual(['Beta'])
  })
  it('does not list a selected descendant as inheriting', () => {
    const got = grantInheritance(['g:2', 'g:3'], ous, {})
    expect(got.inherits).toEqual(['Beta', 'Beta-EU'])
  })
  it('counts a parentless unit as inheriting from Default, as the read path does', () => {
    const flat: GrantOU[] = [
      { principal: 'g:1', name: 'Default', parent_id: 0, is_default: true },
      { principal: 'g:6', name: 'Desk', parent_id: 0 },
    ]
    expect(grantInheritance(['g:1'], flat, {}).inherits).toEqual(['Desk'])
  })
})
