import { Radio, Table, Tooltip, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useTranslation } from 'react-i18next'
import { SCOPE_LEVELS, clampGrid, scopeRank, type ScopeGridValue, type ScopeLevel, type ScopeLimits, type ScopeResource } from '../lib/scopes'

/**
 * The permission grid of ADR 0054: a row per resource, a radio per level (none, read, write), shared by the
 * machine token form, the personal token form and anything else that grants scopes. Write includes read, so
 * a row holds one level and the list it makes names the highest. A cell is disabled where the resource has no
 * such level, where the kind of credential cannot hold it, or where the account lacks it; the tooltip says
 * which. `limits` names the highest level each resource may reach and why it stops there.
 */
export default function ScopeGrid({ resources, value, onChange, limits, disabled }: {
  resources: ScopeResource[]
  value: ScopeGridValue
  onChange: (value: ScopeGridValue) => void
  limits: ScopeLimits
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const choose = (name: string, level: ScopeLevel) => {
    const next = { ...value }
    if (level === 'none') delete next[name]
    else next[name] = level
    onChange(clampGrid(next, limits))
  }
  const cell = (r: ScopeResource, level: ScopeLevel) => {
    const limit = limits[r.name] ?? { max: 'none' as ScopeLevel }
    const ownMax = r.levels.includes('write') ? 2 : r.levels.includes('read') ? 1 : 0
    const rank = scopeRank(level)
    const noLevel = rank > ownMax
    const blocked = !noLevel && rank > scopeRank(limit.max)
    const off = !!disabled || noLevel || blocked
    const reason = noLevel ? 'scopes.reason.noWrite' : blocked ? `scopes.reason.${limit.reason ?? 'account'}` : ''
    const checked = (value[r.name] ?? 'none') === level
    const radio = (
      <Radio
        name={`scope-${r.name}`}
        value={level}
        checked={checked}
        disabled={off}
        aria-label={`${t(`scopes.resource.${r.name}`)} ${t(`scopes.level.${level}`)}`}
        onChange={() => choose(r.name, level)}
      />
    )
    // A disabled input fires no pointer events, so the tooltip hangs on the span around it.
    return <Tooltip title={reason && !disabled ? t(reason) : undefined}><span className="rp-scope-cell">{radio}</span></Tooltip>
  }
  const columns: ColumnsType<ScopeResource> = [
    {
      key: 'resource',
      title: t('scopes.column.resource'),
      render: (_, r) => (
        <div>
          <Typography.Text strong>{t(`scopes.resource.${r.name}`)}</Typography.Text>
          <div><Typography.Text type="secondary" style={{ fontSize: 12 }}>{t(`scopes.resourceHint.${r.name}`)}</Typography.Text></div>
        </div>
      ),
    },
    ...SCOPE_LEVELS.map((level) => ({
      key: level,
      title: t(`scopes.level.${level}`),
      align: 'center' as const,
      width: 56,
      render: (_: unknown, r: ScopeResource) => cell(r, level),
    })),
  ]
  return (
    <Table<ScopeResource>
      className="rp-scope-grid"
      rowKey="name"
      size="small"
      pagination={false}
      dataSource={resources}
      columns={columns}
      aria-label={t('scopes.gridLabel')}
    />
  )
}
