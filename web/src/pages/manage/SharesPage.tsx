import type { ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Tabs } from 'antd'
import { PolicyPage } from './OUPolicyWorkspace'
import ShareLimitsCard from './ShareLimitsCard'
import SharePolicyCard from './SharePolicyCard'
import ShareList from './ShareList'

/** The tabs of the share links console, in order. Links is the default and has no `?tab=`. */
const SHARE_TABS = ['links', 'policy'] as const
type ShareTab = (typeof SHARE_TABS)[number]
const LABELS: Record<ShareTab, string> = { links: 'share.tab.links', policy: 'share.tab.policy' }

/**
 * The editor beside the scope rail: the links, which an administrator comes for, and on a second tab the
 * policy and limits, which are tuned rarely. The tab lives in the address (`?tab=policy`), so it survives a
 * reload, can be linked to, and switching away from an unsaved policy asks first like any other leave. Only
 * the active tab is mounted, so returning to Links reads the list afresh after a policy change.
 */
function ShareTabs({ links, policy }: { links: ReactNode; policy: ReactNode }) {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const active: ShareTab = params.get('tab') === 'policy' ? 'policy' : 'links'
  const choose = (key: string) => {
    if (key === active) return
    const next = new URLSearchParams(params)
    if (key === 'policy') next.set('tab', 'policy')
    else next.delete('tab')
    setParams(next)
  }
  return (
    <Tabs
      className="rp-share-tabs"
      activeKey={active}
      destroyOnHidden
      onTabClick={choose}
      items={SHARE_TABS.map((key) => ({ key, label: t(LABELS[key]), children: key === 'links' ? links : policy }))}
    />
  )
}

// Share links (ADR 0049): the scope rail on the left, and for the chosen scope the two tabs. Global holds
// every link and the portal-wide limits; a unit holds its own links and its own policy. The list keeps its
// state in the address, so the rail remounts the editor on a change of scope only.
export default function SharesPage() {
  return (
    <PolicyPage
      section="shares"
      remount="scope"
      renderOU={(group) => <ShareTabs links={<ShareList ou={group.id} />} policy={<SharePolicyCard ou={group.id} />} />}
    >
      <ShareTabs links={<ShareList />} policy={<ShareLimitsCard />} />
    </PolicyPage>
  )
}
