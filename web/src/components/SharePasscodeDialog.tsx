import { useEffect, useRef, useState } from 'react'
import { Alert, App, Button, Modal, Space, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { ABOVE_POPOVER_Z, PasscodeField } from './EditShareModal'
import { LoadingPlaceholder } from './LoadGate'
import ShareValueField from './ShareValueField'
import { api } from '../api/client'
import { shareErrCode, shareErrText } from '../lib/shareErrors'
import { generatePasscode, passcodeValid } from '../lib/shares'
import { notifyError } from '../lib/notify'

type Shown =
  | { kind: 'loading' }
  | { kind: 'value'; passcode: string }
  | { kind: 'unrecoverable' }
  | { kind: 'error'; text: string }

/**
 * A link's passcode, read back on request (ADR 0049, amendment). A passcode is a convenience gate, not a
 * credential, so whoever manages the link may see it again; it is fetched when this opens and held only
 * while it is open, never in a list. A link made before the passcode was kept has nothing to show, and
 * the dialog offers to set a new one. On a live link the person may also change it here to one of
 * their own, which is saved through the link's edit endpoint and shown at once. It stacks above the
 * Share popover (ABOVE_POPOVER_Z); the caller holds the popover open while it is up.
 */
export default function SharePasscodeDialog({ id, admin, live, onChanged, onClosed }: {
  id: number
  /** The administrator's endpoint, for the console and for another person's link. */
  admin: boolean
  /** Only a live link's passcode can be changed: extending an expired one leaves it as it is. */
  live: boolean
  /** The passcode was changed; the list behind may want to read again. */
  onChanged: () => void
  /** The dialog has finished closing: the caller unmounts it and lets go of the popover. */
  onClosed: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [open, setOpen] = useState(true)
  const [shown, setShown] = useState<Shown>({ kind: 'loading' })
  // The passcode being typed while changing it; null while only viewing.
  const [draft, setDraft] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const onClose = () => setOpen(false)
  const startChange = () => setDraft(shown.kind === 'value' ? shown.passcode : generatePasscode())
  const save = async () => {
    if (draft === null) return
    setSaving(true)
    try {
      await api.patch(admin ? `/api/admin/shares/${id}` : `/api/shares/${id}`, { passcode: draft })
      setShown({ kind: 'value', passcode: draft })
      setDraft(null)
      message.success(t('common.saved'))
      onChanged()
    } catch (e) {
      notifyError(shareErrText(e, t))
    } finally {
      setSaving(false)
    }
  }

  // One opening is one reveal, and every reveal is an audit row: the fetch runs once per mount, not
  // again when the language changes (a new t) or StrictMode runs the effect twice.
  const fetched = useRef(false)
  useEffect(() => {
    if (fetched.current) return
    fetched.current = true
    api.get<{ passcode: string }>(admin ? `/api/admin/shares/${id}/passcode` : `/api/shares/${id}/passcode`)
      .then((r) => { setShown({ kind: 'value', passcode: r.passcode }) })
      .catch((e) => {
        setShown(shareErrCode(e) === 'passcode_unrecoverable' ? { kind: 'unrecoverable' } : { kind: 'error', text: shareErrText(e, t) })
      })
    // The cleanup is deliberately absent: under StrictMode it would run between the two passes and drop
    // the one response this mount will ever get.
    // eslint-disable-next-line react-hooks/exhaustive-deps -- fetched once per mount, by design
  }, [])

  // The clipboard needs a secure context; the field selects itself on focus, so the value stays
  // recoverable by hand.
  const copy = async (passcode: string) => {
    try {
      await navigator.clipboard.writeText(passcode)
      message.success(t('share.copiedPasscode'))
    } catch {
      message.warning(t('share.copyFailedPasscode'))
    }
  }

  return (
    <Modal
      open={open}
      className="rp-share-passcode-modal"
      title={t(draft !== null ? 'share.passcodeChange' : 'share.viewPasscodeTitle')}
      onCancel={onClose}
      afterClose={onClosed}
      zIndex={ABOVE_POPOVER_Z}
      destroyOnHidden
      closable={!saving}
      maskClosable={!saving}
      keyboard={!saving}
      footer={draft !== null ? (
        <Space>
          <Button disabled={saving} onClick={() => setDraft(null)}>{t('common.cancel')}</Button>
          <Button type="primary" loading={saving}
            disabled={!passcodeValid(draft) || (shown.kind === 'value' && draft === shown.passcode)} onClick={save}>{t('common.save')}</Button>
        </Space>
      ) : (
        <Space>
          {live && shown.kind === 'value' && <Button onClick={startChange}>{t('share.passcodeChange')}</Button>}
          <Button onClick={onClose}>{t('common.close')}</Button>
        </Space>
      )}
    >
      {draft !== null ? (
        <div>
          <Typography.Text type="secondary">{t('share.passcodeChangeHint')}</Typography.Text>
          <PasscodeField value={draft} onChange={setDraft} disabled={saving} autoFocus />
        </div>
      ) : (
        <>
          {shown.kind === 'loading' && <LoadingPlaceholder minHeight={64} />}
          {shown.kind === 'value' && (
            <ShareValueField label={t('share.passcode')} value={shown.passcode} copyLabel={t('share.copyPasscode')}
              onCopy={() => copy(shown.passcode)} />
          )}
          {shown.kind === 'unrecoverable' && (
            <Alert type="info" showIcon
              title={t(live ? 'share.passcodeUnrecoverable' : 'share.passcodeUnrecoverableExpired')}
              action={live ? <Button size="small" onClick={startChange}>{t('share.passcodeSetNew')}</Button> : undefined} />
          )}
          {shown.kind === 'error' && <Alert type="error" showIcon title={shown.text} />}
        </>
      )}
    </Modal>
  )
}
