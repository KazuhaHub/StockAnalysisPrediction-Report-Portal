import type { EditableShare } from './EditShareModal'
import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Button, Input, Radio, Select, Space, Typography } from 'antd'
import { CheckCircleFilled, CopyOutlined, ShareAltOutlined } from '@ant-design/icons'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import PopoverOrSheet from './PopoverOrSheet'
import ActionTrigger from './ActionTrigger'
import ShareStateTag from './ShareStateTag'
import ShareRowActions from './ShareRowActions'
import { PasscodeField, lifetimeOptions, useShareEditor } from './EditShareModal'
import { LoadingPlaceholder } from './LoadGate'
import { api } from '../api/client'
import type { ShareAdminList, ShareAdminRow, ShareCreated, SharePolicy, ShareRow } from '../api/shares'
import { useAuth } from '../auth'
import { useSharePolicy } from '../lib/useSharePolicy'
import { defaultLifetime, generatePasscode, passcodeValid, relativeTime, shareUrl } from '../lib/shares'
import { shareErrText } from '../lib/shareErrors'
import { notifyError } from '../lib/notify'
import type { Translate } from '../lib/translate'

// "Share" on the report page (ADR 0049). Offered only when the reader's policy allows it. It opens as a
// popover on a desktop and as a sheet on a phone: lifetime, an optional passcode and Create; then the link
// itself, once, with Copy; below, the reader's links for this report. An administrator sees everyone's links
// for the report, with a way into the console.
export default function ShareButton({ reportId }: { reportId: number }) {
  const { t } = useTranslation()
  const { policy } = useSharePolicy()
  const { admin } = useAuth()
  const [open, setOpen] = useState(false)
  const [reload, setReload] = useState(0)
  // A confirmation opened from a link line, outside the popover like the edit dialog.
  const [held, setHeld] = useState(false)
  const editor = useShareEditor({ admin, maxDays: policy?.max_days ?? null, onSaved: () => setReload((n) => n + 1) })
  if (!policy?.allowed) return null
  return (
    <>
      <PopoverOrSheet
        open={open}
        // The edit dialog and the revoke confirmation open outside the popover, and a press in them is a
        // press outside it; closing then would destroy a link just created and not yet copied.
        onOpenChange={(next) => { if (next || !(editor.active || held)) setOpen(next) }}
        title={t('share.dialog.title')}
        content={<ShareDialog reportId={reportId} policy={policy} admin={admin} reload={reload} onEdit={editor.edit} onChanged={() => setReload((n) => n + 1)} onHold={setHeld} onDone={() => setOpen(false)} />}
      >
        <ActionTrigger icon={<ShareAltOutlined />} label={t('share.button')} aria-haspopup="dialog" aria-expanded={open} />
      </PopoverOrSheet>
      {editor.modal}
    </>
  )
}

type Line = ShareRow | ShareAdminRow

/** When a link ends, said in the tense of its state: an ended link is not "expiring" in the past. */
function lineWhen(row: Line, t: Translate, language: string) {
  if (row.state === 'revoked' && row.revoked_at) return t('share.revokedAgo', { when: relativeTime(row.revoked_at, language) })
  if (row.state === 'expired' && row.expires_at) return t('share.expiredAgo', { when: relativeTime(row.expires_at, language) })
  return row.expires_at ? t('share.expiresIn', { when: relativeTime(row.expires_at, language) }) : t('share.neverExpires')
}

function ShareDialog({ reportId, policy, admin, reload, onEdit, onChanged, onHold, onDone }: {
  reportId: number
  policy: SharePolicy
  admin: boolean
  reload: number
  onEdit: (row: EditableShare) => void
  onChanged: () => void
  onHold: (held: boolean) => void
  onDone: () => void
}) {
  const { t, i18n } = useTranslation()
  const { message } = App.useApp()
  const [days, setDays] = useState<number | 'never'>(() => defaultLifetime(policy.max_days))
  const [withPasscode, setWithPasscode] = useState(true)
  const [passcode, setPasscode] = useState(() => generatePasscode())
  const [busy, setBusy] = useState(false)
  const [created, setCreated] = useState<{ url: string; passcode: string | null } | null>(null)
  const [lines, setLines] = useState<Line[] | null>(null)

  const loadLines = useCallback(() => {
    const request = admin
      ? api.get<ShareAdminList>(`/api/admin/shares?report_id=${reportId}&state=all&page_size=50`).then((r) => r.shares)
      : api.get<{ shares: ShareRow[] }>(`/api/shares?report_id=${reportId}`).then((r) => r.shares)
    return request.then((rows) => setLines(rows ?? [])).catch(() => setLines([]))
  }, [admin, reportId])
  useEffect(() => { void loadLines() }, [loadLines, reload])

  const valid = !withPasscode || passcodeValid(passcode)
  const create = async () => {
    setBusy(true)
    try {
      const body = {
        report_id: reportId,
        ...(days === 'never' ? { never: true } : { days }),
        ...(withPasscode ? { passcode } : {}),
      }
      const res = await api.post<ShareCreated>('/api/shares', body)
      setCreated({ url: shareUrl(res.token), passcode: withPasscode ? passcode : null })
      void loadLines()
    } catch (e) {
      notifyError(shareErrText(e, t))
    } finally {
      setBusy(false)
    }
  }
  const another = () => {
    setCreated(null)
    setPasscode(generatePasscode())
  }
  // The clipboard needs a secure context; the field it copies from selects itself on focus, so the value
  // stays recoverable by hand instead of being lost.
  const copy = async (text: string, done: 'share.copied' | 'share.copiedPasscode') => {
    try {
      await navigator.clipboard.writeText(text)
      message.success(t(done))
    } catch {
      message.warning(t(done === 'share.copied' ? 'share.copyFailed' : 'share.copyFailedPasscode'))
    }
  }

  return (
    <div className="rp-share-dialog">
      {created ? (
        <div className="rp-share-created">
          <Typography.Text strong className="rp-share-created__title">
            <CheckCircleFilled className="rp-share-created__icon" aria-hidden="true" />{t('share.created.title')}
          </Typography.Text>
          <div className="rp-share-created__field">
            <div className="rp-share-created__head">
              <Typography.Text type="secondary">{t('share.created.url')}</Typography.Text>
              <Button size="small" type="link" icon={<CopyOutlined />} aria-label={t('share.copyLink')} onClick={() => copy(created.url, 'share.copied')}>{t('common.copy')}</Button>
            </div>
            <Input.TextArea readOnly aria-label={t('share.created.url')} value={created.url} autoSize={{ minRows: 1, maxRows: 4 }}
              className="rp-share-created__value" onFocus={(e) => e.currentTarget.select()} />
          </div>
          {created.passcode && (
            <div className="rp-share-created__field">
              <div className="rp-share-created__head">
                <Typography.Text type="secondary">{t('share.created.passcode')}</Typography.Text>
                <Button size="small" type="link" icon={<CopyOutlined />} aria-label={t('share.copyPasscode')} onClick={() => copy(created.passcode ?? '', 'share.copiedPasscode')}>{t('common.copy')}</Button>
              </div>
              <Input readOnly aria-label={t('share.passcode')} value={created.passcode} className="rp-share-created__value" onFocus={(e) => e.currentTarget.select()} />
            </div>
          )}
          <Alert type="warning" showIcon title={t('share.created.once')} className="rp-share-created__once" />
          <div className="rp-share-created__actions">
            <Button onClick={another}>{t('share.created.another')}</Button>
            <Button type="primary" onClick={onDone}>{t('common.done')}</Button>
          </div>
        </div>
      ) : (
        <Space orientation="vertical" size={12} style={{ width: '100%' }}>
          <div>
            <Typography.Text strong>{t('share.lifetime.label')}</Typography.Text>
            <Select<number | 'never'> aria-label={t('share.lifetime.label')} style={{ width: '100%', marginTop: 6 }} value={days} onChange={setDays}
              options={lifetimeOptions(policy.max_days, t, false)} />
          </div>
          <div>
            <Typography.Text strong>{t('share.passcode')}</Typography.Text>
            <Radio.Group value={withPasscode} onChange={(e) => setWithPasscode(e.target.value)} style={{ display: 'flex', flexDirection: 'column', gap: 4, marginTop: 6 }}>
              <Radio value={true}>{t('share.passcodeUse')}</Radio>
              <Radio value={false}>{t('share.passcodeNone')}</Radio>
            </Radio.Group>
            {withPasscode && <PasscodeField value={passcode} onChange={setPasscode} />}
          </div>
          <Button type="primary" block loading={busy} disabled={!valid} onClick={create}>{t('share.create')}</Button>
        </Space>
      )}
      <div className="rp-share-link-list">
        <Typography.Text strong>{t(admin ? 'share.links.allTitle' : 'share.links.title')}</Typography.Text>
        {lines === null ? <LoadingPlaceholder minHeight={80} /> : lines.length === 0 ? (
          <Typography.Paragraph type="secondary" style={{ margin: '4px 0 0' }}>{t('share.links.none')}</Typography.Paragraph>
        ) : lines.map((row) => (
          <div className="rp-share-link-line" key={row.id}>
            <div className="rp-share-link-line__text">
              <ShareStateTag state={row.state} locked={row.locked} reason={'reason' in row ? row.reason : undefined} />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {[
                  'sharer' in row ? row.sharer : '',
                  lineWhen(row, t, i18n?.language ?? 'en'),
                  t('share.views', { count: row.views }),
                ].filter(Boolean).join(' · ')}
              </Typography.Text>
            </div>
            <ShareRowActions row={row} admin={admin} compact onEdit={onEdit} onChanged={onChanged} onHold={onHold} />
          </div>
        ))}
        {admin && <Link to={`/manage/shares?report_id=${reportId}&state=all`}>{t('share.links.manageAll')}</Link>}
      </div>
    </div>
  )
}
