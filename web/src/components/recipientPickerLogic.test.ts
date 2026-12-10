import { describe, expect, it } from 'vitest'
import type { DirectoryOu } from '../api/types'
import {
  addPrincipal,
  coveringOu,
  hasChildren,
  indexOus,
  ouNamePath,
  rootChildren,
  summarize,
  type RecipientInfo,
} from './recipientPickerLogic'

const ou = (id: number, name: string, parentId = 0, extra: Partial<DirectoryOu> = {}): DirectoryOu => ({
  id, principal: `g:${id}`, name, parentId, restricted: false, isDefault: false, directMembers: 0, headcount: 0, ...extra,
})

// Default(1) is the root: Research(2) > Macro(3) > Rates(4) and Sales(5) hang below it.
const OUS = [ou(1, 'Default', 0, { isDefault: true }), ou(2, 'Research', 1), ou(3, 'Macro', 2), ou(4, 'Rates', 3), ou(5, 'Sales', 1)]
const byId = indexOus(OUS)

const user = (name: string, ouId: number, path: string[]): RecipientInfo => ({
  principal: `u:${name}`, kind: 'user', name, display: name, path, restricted: false, missing: false, ouId,
})

describe('ouNamePath', () => {
  it('lists names from the root, ending at the unit itself', () => {
    expect(ouNamePath(4, byId)).toEqual(['Research', 'Macro', 'Rates'])
  })
  it('leaves the implicit Default root out, but keeps it for the Default OU itself', () => {
    expect(ouNamePath(2, byId)).toEqual(['Research'])
    expect(ouNamePath(1, byId)).toEqual(['Default'])
  })
  it('survives a cycle in the data', () => {
    const cyc = indexOus([ou(1, 'A', 2), ou(2, 'B', 1)])
    expect(ouNamePath(1, cyc).length).toBeLessThanOrEqual(2)
  })
})

describe('coveringOu', () => {
  it('finds the selected ancestor of an OU', () => {
    expect(coveringOu('g:4', ['g:2'], byId, {})?.name).toBe('Research')
  })
  it('does not cover the unit itself or a sibling', () => {
    expect(coveringOu('g:2', ['g:2'], byId, {})).toBeNull()
    expect(coveringOu('g:5', ['g:2'], byId, {})).toBeNull()
  })
  it('covers an account through its OU id', () => {
    const infos = { 'u:ann': user('ann', 4, ['Research', 'Macro', 'Rates']) }
    expect(coveringOu('u:ann', ['g:3'], byId, infos)?.name).toBe('Macro')
  })
  it('places an account by the OU id resolve gave it, with no path matching', () => {
    // The name path is deliberately misleading: only the id counts.
    const info = user('bob', 3, ['Sales'])
    expect(coveringOu('u:bob', ['g:2'], byId, { 'u:bob': info })?.name).toBe('Research')
    expect(coveringOu('u:bob', ['g:5'], byId, { 'u:bob': info })).toBeNull()
  })
  it('does not cover an account whose OU is not known', () => {
    const info = { ...user('bob', 0, ['Research']), ouId: undefined }
    expect(coveringOu('u:bob', ['g:2'], byId, { 'u:bob': info })).toBeNull()
  })
  it('the Default OU covers every other unit and every account, known or not', () => {
    expect(coveringOu('g:4', ['g:1'], byId, {})?.name).toBe('Default')
    expect(coveringOu('g:5', ['g:1'], byId, {})?.name).toBe('Default')
    expect(coveringOu('u:ann', ['g:1'], byId, {})?.name).toBe('Default')
    expect(coveringOu('g:1', ['g:1'], byId, {})).toBeNull()
  })
  it('the Default OU still covers a legacy parentless unit and an account in the Default OU', () => {
    const withLegacy = indexOus([...OUS, ou(9, 'Legacy', 0)])
    expect(coveringOu('g:9', ['g:1'], withLegacy, {})?.name).toBe('Default')
    const info = user('nick', 1, ['Default'])
    expect(coveringOu('u:nick', ['g:1'], byId, { 'u:nick': info })?.name).toBe('Default')
  })
})

describe('addPrincipal', () => {
  const infos = {
    'u:ann': user('ann', 4, ['Research', 'Macro', 'Rates']),
    'u:zed': user('zed', 5, ['Sales']),
  }
  it('union: picking an OU drops selected descendants and their accounts', () => {
    const next = addPrincipal(['g:4', 'u:ann', 'u:zed', 'g:5'], 'g:2', { mode: 'union', byId, infos })
    expect(next).toEqual(['u:zed', 'g:5', 'g:2'])
  })
  it('nearest: nothing is dropped', () => {
    const next = addPrincipal(['g:4', 'u:ann'], 'g:2', { mode: 'nearest', byId, infos })
    expect(next).toEqual(['g:4', 'u:ann', 'g:2'])
  })
  it('union: picking the Default OU drops everything else', () => {
    const next = addPrincipal(['g:4', 'u:ann', 'u:zed', 'g:5'], 'g:1', { mode: 'union', byId, infos })
    expect(next).toEqual(['g:1'])
  })
  it('does not add twice', () => {
    expect(addPrincipal(['g:2'], 'g:2', { mode: 'union', byId, infos })).toEqual(['g:2'])
  })
})

describe('browse helpers', () => {
  it('lists the Default OU\'s children at the root, never the Default OU itself', () => {
    expect(rootChildren(OUS).map((o) => o.name)).toEqual(['Research', 'Sales'])
  })
  it('also lists a legacy parentless unit as a root', () => {
    expect(rootChildren([...OUS, ou(9, 'Legacy', 0)]).map((o) => o.name)).toEqual(['Research', 'Sales', 'Legacy'])
  })
  it('knows which units have children', () => {
    expect(hasChildren(2, OUS)).toBe(true)
    expect(hasChildren(4, OUS)).toBe(false)
  })
})

describe('summarize', () => {
  it('counts units and accounts', () => {
    expect(summarize(['g:1', 'g:2', 'u:a'])).toEqual({ ous: 2, users: 1 })
  })
})
