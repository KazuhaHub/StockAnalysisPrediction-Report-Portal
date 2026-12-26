import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { claimReadQuotaNotice, onReadQuota } from '../lib/readQuota'
import { notify } from '../lib/notify'

// Once a day, tells a reader who is close to the daily reading limit how far along they are.
export default function ReadQuotaNotice({ user }: { user: string }) {
  const { t } = useTranslation()
  useEffect(() => {
    onReadQuota(({ used, limit }) => {
      if (claimReadQuotaNotice(user)) notify({ kind: 'partial', key: 'read-quota-near', title: t('readQuota.near', { used, limit }) })
    })
    return () => onReadQuota(null)
  }, [user, t])
  return null
}
