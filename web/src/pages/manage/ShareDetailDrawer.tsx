import { useEffect, useRef, useState } from 'react'
import { Alert, Descriptions, Space, Timeline, Typography } from 'antd'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import SideDrawer from '../../components/SideDrawer'
import LoadGate from '../../components/LoadGate'
import ShareRowActions from '../../components/ShareRowActions'
import ShareStateTag from '../../components/ShareStateTag'
import type { EditableShare } from '../../components/EditShareModal'
import { api, ApiError, errText } from '../../api/client'
import type { ShareAdminRow } from '../../api/shares'
import type { AuditEntry } from '../../api/types'
import { auditTime } from '../../lib/auditTime'
import { formatReportDateTime } from '../../lib/datetime'

// One link in full (ADR 0049): who made it, what it opens, its state and counters, what can be done to it,
// and its history from the audit log. The URL is not here and cannot be: only a hash of the token is kept.

interface History { items: AuditEntry[]; total: number; timezone: string }

/** What was read for one link. Kept with its id so another link's number never shows this one's answer. */
interface Loaded { id: number; row: ShareAdminRow | null; history: History }

export default function ShareDetailDrawer({ id, canDelete = true, refresh = 0, editDisabled, onClose, onChanged, onEdit }: {
  id: number | null
  canDelete?: boolean
  /** Changes whenever the list around the drawer changed something (an edit, a bulk action): read the link again. */
  refresh?: number
  editDisabled?: boolean
  onClose: () => void
  onChanged: () => void
  onEdit: (row: EditableShare) => void
}) {
  const { t } = useTranslation()
  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [version, setVersion] = useState(0)
  // While the drawer slides shut its id is already null; the link it showed stays until it is gone.
  const shown = useRef(id)
  if (id !== null) shown.current = id
  const current = loaded && loaded.id === shown.current ? loaded : null
  const row = current?.row ?? null
  const gone = current !== null && current.row === null
  const history = current?.history ?? null

  useEffect(() => {
    if (id === null) return
    let live = true
    setLoading(true); setError('')
    Promise.all([
      api.get<ShareAdminRow>(`/api/admin/shares/${id}`).then((r) => ({ r })).catch((e) => {
        // A deleted link has no row but still has history: the audit rows are the record of what happened.
        if (e instanceof ApiError && e.status === 404) return { r: null }
        throw e
      }),
      api.get<History>(`/api/admin/shares/${id}/history`),
    ]).then(([{ r }, h]) => {
      if (live) setLoaded({ id, row: r, history: h })
    }).catch((e) => { if (live) setError(errText(e, t)) })
      .finally(() => { if (live) setLoading(false) })
    return () => { live = false }
  }, [id, version, refresh]) // eslint-disable-line react-hooks/exhaustive-deps

  const changed = () => { setVersion((v) => v + 1); onChanged() }
  const stamp = (at: string | null) => (at ? formatReportDateTime(at) : t('share.never'))
  return (
    <SideDrawer rootClassName="rp-admin-editor-drawer" open={id !== null} size={560} title={t('share.detail.title', { id })} onClose={onClose}>
      <LoadGate loading={loading && !current} error={error} onRetry={() => setVersion((v) => v + 1)}>
        <Space orientation="vertical" size={16} style={{ width: '100%' }}>
          {gone && <Alert type="info" showIcon title={t('share.detail.gone')} />}
          {row && (
            <>
              {row.state === 'withdrawn' && <Alert type="warning" showIcon title={t(row.reason ? `share.reason.${row.reason}` : 'share.reason.generic')} />}
              <Descriptions size="small" column={1} bordered>
                <Descriptions.Item label={t('share.col.report')}>
                  {row.title
                    ? <Space orientation="vertical" size={0}>
                        {row.symbol ? <Link to={`/stock/${encodeURIComponent(row.symbol)}?r=${row.report_id}`}>{row.title}</Link> : row.title}
                        {row.version_label && <Typography.Text type="secondary">{row.version_label}</Typography.Text>}
                      </Space>
                    : <Typography.Text type="secondary">{t('share.reportUnavailable')}</Typography.Text>}
                </Descriptions.Item>
                <Descriptions.Item label={t('share.col.state')}><ShareStateTag state={row.state} locked={row.locked} reason={row.reason} /></Descriptions.Item>
                <Descriptions.Item label={t('share.col.sharer')}>{row.sharer}{row.ou ? ` · ${row.ou.name}` : ''}</Descriptions.Item>
                <Descriptions.Item label={t('share.col.created')}>{stamp(row.created_at)}</Descriptions.Item>
                <Descriptions.Item label={t('share.col.expires')}>{stamp(row.expires_at)}</Descriptions.Item>
                {row.revoked_at && <Descriptions.Item label={t('share.state.revoked')}>{stamp(row.revoked_at)}</Descriptions.Item>}
                <Descriptions.Item label={t('share.col.passcode')}>{row.has_passcode ? t('share.passcode.yes') : t('share.passcode.no')}</Descriptions.Item>
                <Descriptions.Item label={t('share.col.opened')}>
                  {row.views > 0 ? t('share.openedLine', { count: row.views, when: stamp(row.last_opened_at) }) : t('share.never')}
                </Descriptions.Item>
              </Descriptions>
              <ShareRowActions row={row} admin canDelete={canDelete} editDisabled={editDisabled} onEdit={onEdit} onChanged={changed} />
              <Typography.Text type="secondary">{t('share.detail.noUrl')}</Typography.Text>
            </>
          )}
          <div>
            <Typography.Title level={5}>{t('share.detail.history')}</Typography.Title>
            {history && history.items.length === 0 && <Typography.Text type="secondary">{t('share.detail.noHistory')}</Typography.Text>}
            {history && history.items.length > 0 && (
              <Timeline
                className="rp-share-history"
                items={history.items.map((e) => ({
                  key: e.id,
                  content: (
                    <div>
                      <div>{t(`audit.a.${e.action}`, e.action)}</div>
                      <Typography.Text type="secondary">
                        {[e.actor || t('audit.machine'), auditTime(e.at, history.timezone).text].join(' · ')}
                      </Typography.Text>
                    </div>
                  ),
                }))}
              />
            )}
            {id !== null && (
              <Link to={`/manage/audit?target_type=share&target_id=${id}`}>{t('share.detail.openAudit')}</Link>
            )}
          </div>
        </Space>
      </LoadGate>
    </SideDrawer>
  )
}
