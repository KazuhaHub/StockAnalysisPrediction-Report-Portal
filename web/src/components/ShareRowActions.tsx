import { useEffect, useRef, useState } from 'react'
import { App, Button, Dropdown } from 'antd'
import { EllipsisOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import SharePasscodeDialog from './SharePasscodeDialog'
import Confirm, { confirmAction } from './Confirm'
import { api } from '../api/client'
import { shareErrText } from '../lib/shareErrors'
import { notifyError } from '../lib/notify'
import type { ShareRow } from '../api/shares'
import { ABOVE_POPOVER_Z, type EditableShare } from './EditShareModal'

/**
 * What can be done to one link (ADR 0049). A live link has exactly one destructive action, Revoke, as a
 * button; Edit sits in the menu beside it. An ended link has the menu only: Extend for an expired one, and
 * Delete where the caller may delete (an administrator, and only once the link has ended).
 * `compact` (the report page's Share popover) puts Revoke in the menu too, so a link stays one line in a
 * narrow panel; its confirmation then stacks above the popover, and `onHold` tells the popover to stay
 * open while it is up: a press in the confirmation is a press outside the popover.
 */
export default function ShareRowActions({ row, admin, canDelete, compact, editDisabled, onEdit, onChanged, onHold }: {
  row: Pick<ShareRow, 'id' | 'state' | 'has_passcode'>
  /** The administrator's endpoints, for the console and for another person's link. */
  admin: boolean
  canDelete?: boolean
  compact?: boolean
  onHold?: (held: boolean) => void
  /** Edit and Extend wait for something the dialog needs (the longest lifetime). */
  editDisabled?: boolean
  onEdit: (row: EditableShare) => void
  onChanged: () => void
}) {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const ended = row.state === 'expired' || row.state === 'revoked'
  const [viewing, setViewing] = useState(false)
  // If the row goes away while the dialog is up (a refresh, a revoke), its onClosed never fires: let go
  // of the popover here so it does not stay held open.
  const holdRef = useRef(onHold)
  holdRef.current = onHold
  const viewingRef = useRef(false)
  viewingRef.current = viewing
  useEffect(() => () => { if (viewingRef.current) holdRef.current?.(false) }, [])
  const viewPasscode = () => {
    onHold?.(true)
    setViewing(true)
  }
  const revoke = async () => {
    try {
      await api.post(admin ? `/api/admin/shares/${row.id}/revoke` : `/api/shares/${row.id}/revoke`)
      message.success(t('share.revokedDone'))
      onChanged()
    } catch (e) {
      notifyError(shareErrText(e, t))
    }
  }
  const confirmRevoke = () => {
    onHold?.(true)
    confirmAction(modal, {
      title: t('share.revokeTitle'),
      okText: t('share.revokeAction'),
      description: t('share.revokeBody'),
      irreversible: true,
      zIndex: ABOVE_POPOVER_Z,
      afterClose: () => onHold?.(false),
      onOk: revoke,
    }, t)
  }
  const remove = () =>
    confirmAction(modal, {
      title: t('share.deleteTitle'),
      okText: t('share.deleteAction'),
      description: t('share.deleteBody'),
      irreversible: true,
      onOk: async () => {
        try {
          await api.del(`/api/admin/shares/${row.id}`)
          message.success(t('share.deletedDone'))
          onChanged()
        } catch (e) {
          notifyError(shareErrText(e, t))
        }
      },
    }, t)
  const items = [
    ...(!ended ? [{ key: 'edit', label: t('share.edit'), disabled: editDisabled }] : []),
    ...(!ended && compact ? [{ type: 'divider' as const }, { key: 'revoke', label: t('share.revoke'), danger: true }] : []),
    ...(row.has_passcode && row.state !== 'revoked' && row.state !== 'withdrawn' ? [{ key: 'passcode', label: t('share.viewPasscode') }] : []),
    ...(row.state === 'expired' ? [{ key: 'extend', label: t('share.extend'), disabled: editDisabled }] : []),
    ...(ended && canDelete ? [{ key: 'delete', label: t('share.delete'), danger: true }] : []),
  ]
  return (
    <span className="rp-share-row-actions">
      {!ended && !compact && (
        <Confirm title={t('share.revokeTitle')} description={t('share.revokeBody')} okText={t('share.revokeAction')} irreversible onConfirm={revoke}>
          <Button size="small" danger>{t('share.revoke')}</Button>
        </Confirm>
      )}
      {items.length > 0 && (
        <Dropdown trigger={['click']} menu={{ items, onClick: ({ key, domEvent }) => {
          domEvent.stopPropagation()
          if (key === 'delete') remove()
          else if (key === 'revoke') confirmRevoke()
          else if (key === 'passcode') viewPasscode()
          else onEdit(row)
        } }}>
          <Button size="small" type="text" icon={<EllipsisOutlined aria-hidden="true" />} aria-label={t('share.more')} onClick={(e) => e.stopPropagation()} />
        </Dropdown>
      )}
      {viewing && <SharePasscodeDialog id={row.id} admin={admin} live={row.state === 'live'} onChanged={onChanged} onClosed={() => { setViewing(false); onHold?.(false) }} />}
    </span>
  )
}
