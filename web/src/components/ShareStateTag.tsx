import { Tooltip } from 'antd'
import { LockOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import StatusTag, { type StatusTone } from './StatusTag'
import type { ShareReason, ShareState } from '../api/shares'

const TONE: Record<ShareState, StatusTone> = {
  live: 'success',
  expired: 'waiting',
  revoked: 'neutral',
  withdrawn: 'warning',
}

/**
 * A link's state (ADR 0049): Live, Expired, Revoked, or Unavailable (the computed `withdrawn`), with the
 * failing rule on hover when the administrator's read names one. A live link that is locked now carries a
 * lock beside the tag, with "Locked after wrong passcodes" on hover.
 */
export default function ShareStateTag({ state, locked, reason }: { state: ShareState; locked?: boolean; reason?: ShareReason }) {
  const { t } = useTranslation()
  const title = state === 'withdrawn' ? t(reason ? `share.reason.${reason}` : 'share.reason.generic') : undefined
  return (
    <span className="rp-share-state">
      <StatusTag tone={TONE[state]} title={title}>{t(`share.state.${state}`)}</StatusTag>
      {locked && state !== 'expired' && state !== 'revoked' && (
        <Tooltip title={t('share.locked')}>
          <LockOutlined role="img" aria-label={t('share.locked')} />
        </Tooltip>
      )}
    </span>
  )
}
