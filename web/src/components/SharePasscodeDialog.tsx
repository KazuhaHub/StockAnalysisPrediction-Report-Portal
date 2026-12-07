import { useEffect, useState } from 'react'
import { Alert, App, Button, Input, Modal } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { ABOVE_POPOVER_Z } from './EditShareModal'
import { LoadingPlaceholder } from './LoadGate'
import { api } from '../api/client'
import { shareErrCode, shareErrText } from '../lib/shareErrors'

type Shown =
  | { kind: 'loading' }
  | { kind: 'value'; passcode: string }
  | { kind: 'unrecoverable' }
  | { kind: 'error'; text: string }

/**
 * A link's passcode, read back on request (ADR 0049, amendment). A passcode is a convenience gate, not a
 * credential, so whoever manages the link may see it again; it is fetched when this opens and held only
 * while it is open, never in a list. A link made before the passcode was kept has nothing to show, and
 * the dialog says to set a new one from Edit. It stacks above the Share popover (ABOVE_POPOVER_Z); the
 * caller holds the popover open while it is up.
 */
export default function SharePasscodeDialog({ id, admin, onClosed }: {
  id: number
  /** The administrator's endpoint, for the console and for another person's link. */
  admin: boolean
  /** The dialog has finished closing: the caller unmounts it and lets go of the popover. */
  onClosed: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [open, setOpen] = useState(true)
  const [shown, setShown] = useState<Shown>({ kind: 'loading' })
  const onClose = () => setOpen(false)

  useEffect(() => {
    let live = true
    api.get<{ passcode: string }>(admin ? `/api/admin/shares/${id}/passcode` : `/api/shares/${id}/passcode`)
      .then((r) => { if (live) setShown({ kind: 'value', passcode: r.passcode }) })
      .catch((e) => {
        if (!live) return
        setShown(shareErrCode(e) === 'passcode_unrecoverable' ? { kind: 'unrecoverable' } : { kind: 'error', text: shareErrText(e, t) })
      })
    return () => { live = false }
  }, [admin, id, t])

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
      title={t('share.viewPasscodeTitle')}
      onCancel={onClose}
      afterClose={onClosed}
      zIndex={ABOVE_POPOVER_Z}
      destroyOnHidden
      footer={<Button onClick={onClose}>{t('common.close')}</Button>}
    >
      {shown.kind === 'loading' && <LoadingPlaceholder minHeight={64} />}
      {shown.kind === 'value' && (
        <Input
          readOnly
          aria-label={t('share.passcode')}
          value={shown.passcode}
          onFocus={(e) => e.currentTarget.select()}
          addonAfter={<Button size="small" type="link" icon={<CopyOutlined />} aria-label={t('share.copyPasscode')} onClick={() => copy(shown.passcode)}>{t('common.copy')}</Button>}
        />
      )}
      {shown.kind === 'unrecoverable' && <Alert type="info" showIcon title={t('share.passcodeUnrecoverable')} />}
      {shown.kind === 'error' && <Alert type="error" showIcon title={shown.text} />}
    </Modal>
  )
}
