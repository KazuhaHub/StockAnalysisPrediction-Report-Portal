import { Link } from 'react-router'
import { Button, Typography } from 'antd'
import type { TablePaginationConfig } from 'antd'
import { useTranslation } from 'react-i18next'
import CardTable from './CardTable'
import Confirm from './Confirm'
import StatusTag from './StatusTag'
import { auditTime } from '../lib/auditTime'
import { mcpStatusTone } from '../lib/mcp'
import type { McpToken } from '../api/mcp'

/**
 * Account tokens as a table (cards on a phone): the one list behind the account page, an account's admin
 * page and the portal-wide console. The portal-wide list adds who holds each token and in which unit.
 * A token's value is never in the data, only its prefix.
 */
export default function McpTokenTable({
  tokens,
  loading,
  portal,
  busy,
  onRevoke,
  pagination,
  filtered,
  onClearFilters,
}: {
  tokens: McpToken[]
  loading?: boolean
  /** Add the account and unit columns. */
  portal?: boolean
  /** A revoke is in flight: every revoke button waits. */
  busy?: boolean
  onRevoke: (token: McpToken) => void | Promise<unknown>
  pagination?: false | TablePaginationConfig
  filtered?: boolean
  onClearFilters?: () => void
}) {
  const { t } = useTranslation()
  const stamp = (value: string) => (value ? auditTime(value, '').text : '')
  return (
    <CardTable<McpToken>
      rowKey="id"
      size="small"
      loading={loading}
      dataSource={tokens}
      filtered={filtered}
      onClearFilters={onClearFilters}
      pagination={pagination ?? { pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
      scroll={{ x: 'max-content' }}
      locale={filtered ? undefined : { emptyText: t('mcp.empty') }}
      columns={[
        {
          title: t('mcp.col.name'),
          dataIndex: 'name',
          render: (_: string, token) => (
            <div>
              <Typography.Text strong>{token.name}</Typography.Text>
              <div>
                <Typography.Text type="secondary" className="rp-mono">{token.prefix}…</Typography.Text>
                {' '}
                <Typography.Text type="secondary">{t(`mcp.kind.${token.kind}`)}</Typography.Text>
              </div>
            </div>
          ),
        },
        ...(portal ? [
          {
            title: t('mcp.col.account'),
            dataIndex: 'username',
            render: (name: string) => <Link to={`/manage/users/${encodeURIComponent(name)}`}>{name}</Link>,
          },
          { title: t('mcp.col.ou'), dataIndex: 'ou_name', render: (name?: string) => name || '—' },
        ] : []),
        {
          title: t('mcp.col.level'),
          dataIndex: 'level',
          render: (_: string, token) => (
            <div>
              <span>{t(`mcp.level.${token.level}`)}</span>
              {token.status === 'active' && token.effective_level && token.effective_level !== token.level && (
                <div><Typography.Text type="secondary">{t('mcp.effectiveAt', { level: t(`mcp.level.${token.effective_level}`) })}</Typography.Text></div>
              )}
            </div>
          ),
        },
        { title: t('mcp.col.created'), dataIndex: 'created_at', render: (v: string) => stamp(v) },
        {
          title: t('mcp.col.lastUsed'),
          dataIndex: 'last_used_at',
          render: (_: string, token) => token.last_used_at ? (
            <div>
              <span>{stamp(token.last_used_at)}</span>
              {token.last_used_ip && <div><Typography.Text type="secondary" className="rp-mono">{token.last_used_ip}</Typography.Text></div>}
            </div>
          ) : <Typography.Text type="secondary">{t('mcp.neverUsed')}</Typography.Text>,
        },
        { title: t('mcp.col.expires'), dataIndex: 'expires_at', render: (v: string) => stamp(v) },
        {
          title: t('mcp.col.status'),
          dataIndex: 'status',
          render: (_: string, token) => <StatusTag tone={mcpStatusTone(token.status)}>{t(`mcp.status.${token.status}`)}</StatusTag>,
        },
        {
          title: '',
          key: 'actions',
          fixed: 'right',
          align: 'right',
          render: (_: unknown, token) => token.status === 'revoked' ? null : (
            <Confirm
              title={t('mcp.revokeConfirm', { name: token.name })}
              okText={t('mcp.revokeAction')}
              onConfirm={() => onRevoke(token)}
              disabled={busy}
            >
              <Button size="small" danger disabled={busy} aria-label={`${t('mcp.revoke')} ${token.name}`}>{t('mcp.revoke')}</Button>
            </Confirm>
          ),
        },
      ]}
    />
  )
}
