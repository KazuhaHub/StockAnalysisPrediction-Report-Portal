import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Space } from 'antd'
import { PolicyPage } from './OUPolicyWorkspace'
import ShareLimitsCard from './ShareLimitsCard'
import SharePolicyCard from './SharePolicyCard'
import ShareList from './ShareList'
import { SHARE_LIST_PARAMS } from '../../lib/shareConsole'

// Share links (ADR 0049): the scope rail on the left, and for the chosen scope the policy above the links.
// Global holds the portal-wide limits (a closed disclosure); a unit holds its own policy card. The list
// keeps its state in the address, so the rail remounts the editor on a change of scope only.
export default function SharesPage() {
  const { t } = useTranslation()
  // A unit's policy can revoke links; the list below it reads again when the policy is saved.
  const [listVersion, setListVersion] = useState(0)
  return (
    <PolicyPage
      section="shares"
      remount="scope"
      renderOU={(group) => (
        <Space orientation="vertical" size={16} style={{ width: '100%' }} aria-label={group.name}>
          <SharePolicyCard ou={group.id} ignoreQuery={SHARE_LIST_PARAMS} onChanged={() => setListVersion((n) => n + 1)} />
          <ShareList ou={group.id} refresh={listVersion} />
        </Space>
      )}
    >
      <Space orientation="vertical" size={16} style={{ width: '100%' }} aria-label={t('nav.shareLinks')}>
        <ShareLimitsCard ignoreQuery={SHARE_LIST_PARAMS} />
        <ShareList />
      </Space>
    </PolicyPage>
  )
}
