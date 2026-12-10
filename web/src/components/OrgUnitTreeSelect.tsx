import type { ReactNode } from 'react'
import { Tag, TreeSelect } from 'antd'
import { useTranslation } from 'react-i18next'

// A single-OU select for settings pages: the units as the tree they are, searchable by name,
// open fully expanded. Pages already load their units as `{ id, name, parent_id, ... }` lists, so
// it takes that shape (either spelling of the parent and default fields).

export interface OuTreeGroup {
  id: number
  name: string
  parent_id?: number
  parentId?: number
  restricted?: boolean
  is_default?: boolean
  isDefault?: boolean
}

export interface OuTreeNode {
  value: number | string
  /** What the tree row shows. */
  title: ReactNode
  /** What the closed select shows: the plain name. */
  label: string
  /** What search matches on. */
  name: string
  children?: OuTreeNode[]
}

export function buildOuTreeData(
  groups: OuTreeGroup[],
  opts: { includeDefault?: boolean; extraOptions?: Array<{ value: number | string; label: string }>; restrictedLabel?: string; defaultLabel?: string } = {},
): OuTreeNode[] {
  const { includeDefault = false, extraOptions = [], restrictedLabel, defaultLabel } = opts
  const kept = groups.filter((g) => includeDefault || !(g.is_default ?? g.isDefault))
  const nodes = new Map<number, OuTreeNode>()
  for (const g of kept) {
    nodes.set(g.id, {
      value: g.id,
      label: g.name,
      name: g.name,
      title: (g.restricted && restrictedLabel) || (defaultLabel && (g.is_default ?? g.isDefault)) ? (
        <span>
          {g.name}
          {defaultLabel && (g.is_default ?? g.isDefault) && <> <Tag style={{ marginInlineEnd: 0 }}>{defaultLabel}</Tag></>}
          {g.restricted && restrictedLabel && <> <Tag color="volcano" style={{ marginInlineEnd: 0 }}>{restrictedLabel}</Tag></>}
        </span>
      ) : g.name,
    })
  }
  const roots: OuTreeNode[] = extraOptions.map((o) => ({ value: o.value, title: o.label, label: o.label, name: o.label }))
  for (const g of kept) {
    const parent = g.parent_id ?? g.parentId ?? 0
    const node = nodes.get(g.id)!
    const up = parent && parent !== g.id ? nodes.get(parent) : undefined
    if (up) (up.children ??= []).push(node)
    else roots.push(node)
  }
  return roots
}

export interface OrgUnitTreeSelectProps {
  groups: OuTreeGroup[]
  value?: number | string
  onChange?: (value: number | string | undefined, ...rest: unknown[]) => void
  allowClear?: boolean
  placeholder?: string
  /** Offer the Default OU too. */
  includeDefault?: boolean
  /** Tag the Default OU with this text (only meaningful with includeDefault). */
  defaultLabel?: string
  /** Top-level choices that are not units, e.g. a "none" sentinel. */
  extraOptions?: Array<{ value: number | string; label: string }>
  disabled?: boolean
  id?: string
  'aria-label'?: string
}

export default function OrgUnitTreeSelect({ groups, value, onChange, allowClear, placeholder, includeDefault = false, defaultLabel, extraOptions, disabled, id, 'aria-label': ariaLabel }: OrgUnitTreeSelectProps) {
  const { t } = useTranslation()
  const data = buildOuTreeData(groups, { includeDefault, extraOptions, restrictedLabel: t('recipient.restricted'), defaultLabel })
  return (
    <TreeSelect<number | string>
      // treeDefaultExpandAll only reads its first render, and a page's units usually arrive after it.
      key={groups.length}
      id={id}
      aria-label={ariaLabel}
      showSearch
      treeDefaultExpandAll
      allowClear={allowClear}
      disabled={disabled}
      value={value}
      onChange={onChange as never}
      placeholder={placeholder}
      treeData={data}
      treeNodeLabelProp="label"
      filterTreeNode={(input, node) => String((node as unknown as OuTreeNode).name).toLowerCase().includes(input.trim().toLowerCase())}
      style={{ width: '100%' }}
      styles={{ popup: { root: { maxWidth: 'calc(100vw - 32px)' } } }}
    />
  )
}
