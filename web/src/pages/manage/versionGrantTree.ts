// The OU half of a version's grant list, as a tree, and what a grant reaches below the units it
// names. Reading resolves version grants nearest-wins (grantedVersionsSourced on the server): an
// account without grants of its own takes the versions of the nearest OU up its chain that has ANY
// grant, on any version. So a unit with a grant of its own shields itself and everything below it.

export interface GrantOU { principal: string; name: string; parent_id: number; restricted?: boolean; is_default?: boolean }
export interface OUTreeNode { value: string; title: string; restricted?: boolean; children?: OUTreeNode[] }

const idOf = (principal: string) => Number(principal.slice(2))

export function ouTreeData(ous: GrantOU[]): OUTreeNode[] {
  const ids = new Set(ous.map((ou) => idOf(ou.principal)))
  const nodes = new Map<number, OUTreeNode>()
  for (const ou of ous) nodes.set(idOf(ou.principal), { value: ou.principal, title: ou.name, restricted: ou.restricted })
  const roots: OUTreeNode[] = []
  for (const ou of ous) {
    const node = nodes.get(idOf(ou.principal))!
    const parent = ou.parent_id && ids.has(ou.parent_id) ? nodes.get(ou.parent_id)! : null
    if (parent) (parent.children ??= []).push(node)
    else roots.push(node)
  }
  return roots
}

/** Which descendants of the selected units take this grant, and which stop it with their own. */
export function grantInheritance(selected: string[], ous: GrantOU[], otherGrants: Record<string, string[]>) {
  // A parentless unit other than Default still inherits from Default (policyChain appends it), so
  // for reach it counts as Default's child.
  const def = ous.find((ou) => ou.is_default)
  const defID = def ? idOf(def.principal) : 0
  const children = new Map<number, GrantOU[]>()
  for (const ou of ous) {
    if (ou === def) continue
    const parent = ou.parent_id || defID
    const list = children.get(parent) ?? []
    list.push(ou)
    children.set(parent, list)
  }
  const chosen = new Set(selected)
  const inherits: string[] = []
  const stopped: string[] = []
  const walk = (id: number) => {
    for (const child of children.get(id) ?? []) {
      if (chosen.has(child.principal)) continue // its own selection; walked from there
      if ((otherGrants[child.principal] ?? []).length > 0) { stopped.push(child.name); continue }
      inherits.push(child.name)
      walk(idOf(child.principal))
    }
  }
  for (const principal of selected) walk(idOf(principal))
  return { inherits, stopped }
}
