import type { DirectoryMember, DirectoryOu, DirectoryResolvedItem } from '../api/types'

// The rules behind the recipient picker, kept apart from the rendering so they can be tested
// without a DOM. A value is a list of principals: `g:<id>` for an OU, `u:<name>` for an account.

export type RecipientMode = 'union' | 'nearest'

/** What the picker knows about one principal: a resolved label, plus the OU id when it is known. */
export interface RecipientInfo extends DirectoryResolvedItem {
  /** For an account, the OU it belongs to (from browsing, search and resolve). */
  ouId?: number
}

export type OuIndex = Map<number, DirectoryOu>
export type InfoMap = Record<string, RecipientInfo | undefined>

export const isOuPrincipal = (p: string) => p.startsWith('g:')
export const ouIdOf = (p: string) => Number(p.slice(2))
export const indexOus = (ous: DirectoryOu[]): OuIndex => new Map(ous.map((o) => [o.id, o]))

/** Units from the root down to `id` (inclusive). A cycle in the data is cut rather than followed. */
export function ouChain(id: number, byId: OuIndex): DirectoryOu[] {
  const out: DirectoryOu[] = []
  const seen = new Set<number>()
  let cur = byId.get(id)
  while (cur && !seen.has(cur.id)) {
    seen.add(cur.id)
    out.unshift(cur)
    cur = cur.parentId ? byId.get(cur.parentId) : undefined
  }
  return out
}

/**
 * Units from the top of the browsable tree down to `id`. The Default OU is the root of the whole
 * tree and is implicit in every path (it is the "all organisation" level), so it only appears when
 * `id` is the Default OU itself. Matches the paths the directory API returns.
 */
export function shownChain(id: number, byId: OuIndex): DirectoryOu[] {
  const chain = ouChain(id, byId)
  return chain.length > 1 && chain[0].isDefault ? chain.slice(1) : chain
}

export const ouNamePath = (id: number, byId: OuIndex): string[] => shownChain(id, byId).map((o) => o.name)

export function infoFromOu(o: DirectoryOu, byId: OuIndex): RecipientInfo {
  const path = ouNamePath(o.id, byId)
  return { principal: o.principal, kind: 'group', name: o.name, display: o.name, path: path.slice(0, -1), restricted: o.restricted, missing: false }
}

export function infoFromMember(m: DirectoryMember): RecipientInfo {
  return { principal: m.principal, kind: 'user', name: m.username, display: m.display, path: m.ouPath, restricted: m.restricted, missing: false, ouId: m.ouId }
}

/** An OU result from search carries its own path; the path may or may not end with its own name. */
export function ancestorPath(path: string[], name: string): string[] {
  return path.length > 0 && path[path.length - 1] === name ? path.slice(0, -1) : path
}

/**
 * The selected OU that already includes `principal` under union semantics: an OU's selected
 * ancestor, or the selected OU an account sits in or beneath. null when nothing selected covers it.
 * The Default OU is the root of the tree, so the parent chain already makes it cover every unit and
 * account beneath it. The explicit check below only adds what the chain cannot reach: a legacy
 * parentless unit, or an account whose unit is not known (the server reads a grant to the Default
 * OU as everyone). An account is placed by its OU id.
 */
export function coveringOu(principal: string, selected: readonly string[], byId: OuIndex, infos: InfoMap): DirectoryOu | null {
  const chosen = new Set(selected)
  const everything = [...byId.values()].find((o) => o.isDefault && chosen.has(o.principal) && o.principal !== principal)
  if (everything) return everything
  const covers = (chain: DirectoryOu[]) => [...chain].reverse().find((o) => chosen.has(o.principal) && o.principal !== principal) ?? null
  if (isOuPrincipal(principal)) {
    const self = byId.get(ouIdOf(principal))
    return self?.parentId ? covers(ouChain(self.parentId, byId)) : null
  }
  const ouId = infos[principal]?.ouId
  return ouId !== undefined && byId.has(ouId) ? covers(ouChain(ouId, byId)) : null
}

export interface DraftContext {
  mode: RecipientMode
  byId: OuIndex
  infos: InfoMap
}

/** Adds a principal to a draft. In union mode an OU absorbs what it now already includes. */
export function addPrincipal(draft: string[], principal: string, ctx: DraftContext): string[] {
  if (draft.includes(principal)) return draft
  if (ctx.mode !== 'union' || !isOuPrincipal(principal)) return [...draft, principal]
  const kept = draft.filter((q) => coveringOu(q, [principal], ctx.byId, ctx.infos) === null)
  return [...kept, principal]
}

/**
 * The units listed at the top level of the browser (the Default OU's level): its children, plus any
 * legacy non-default unit with no parent, which is a root too. The Default OU itself is not in the
 * list: it is the level being browsed, offered as its own row only where it is selectable.
 */
export const rootChildren = (ous: DirectoryOu[]) => {
  const def = ous.find((o) => o.isDefault)
  return ous.filter((o) => !o.isDefault && (o.parentId === 0 || (def !== undefined && o.parentId === def.id)))
}
export const childrenOf = (id: number, ous: DirectoryOu[]) => ous.filter((o) => o.parentId === id)
export const hasChildren = (id: number, ous: DirectoryOu[]) => ous.some((o) => o.parentId === id)

export function summarize(value: readonly string[]) {
  const ous = value.filter(isOuPrincipal).length
  return { ous, users: value.length - ous }
}
