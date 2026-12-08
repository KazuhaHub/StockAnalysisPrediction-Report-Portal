import { useEffect, useState } from 'react'
import { Alert, Card, Descriptions, Space, Spin, Tag, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import { builtinAppByKey } from '../../lib/builtinApps'
import TagOverflow from '../../components/TagOverflow'

// What one account may read, run, export and open, resolved by the server from the role, OU chain,
// account flag and grants the request-time gates use (POST /api/admin/users/access-preview). The
// edit dialog passes its draft role and OU, so the answer is visible before anything is saved.

interface OURef { id: number; name: string; inherited?: boolean }
export interface AccessView {
  username: string
  role: string
  active: boolean
  ou: OURef
  manage: boolean
  edit_report: boolean
  read: {
    scope: 'all' | 'granted'
    reason: 'admin' | 'unrestricted' | 'ou' | 'account'
    restricted_by: OURef
    versions: { name: string; label: string; visibility: 'owner' | 'group' | 'all' }[]
    grant_source?: 'account' | 'ou' | 'none'
    grant_ou: OURef
  }
  run: { allowed: boolean; targets: { id: number; name: string; surfaces: string }[] | null; quota: { limit: number; period: string } | null }
  export: { allowed: boolean; unlimited: boolean; source_ou: OURef }
  apps: { key: string; kind: string; name: string; open: boolean; source_ou: OURef }[]
}

const VISIBILITY = { owner: 'versions.visOwner', group: 'versions.visGroup', all: 'versions.visAll' } as const

export default function AccessSummary({ username, role, primaryGroup }: { username?: string; role?: string; primaryGroup?: number }) {
  const { t } = useTranslation()
  const [view, setView] = useState<AccessView | null>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    let live = true
    // A different account must not show the previous one's answer while its own is on the way.
    setView((v) => (v && v.username !== (username ?? '') ? null : v))
    setFailed(false)
    // A short pause so picking through the OU list does not send one request per keystroke.
    const timer = setTimeout(() => {
      api.post<AccessView>('/api/admin/users/access-preview', { ...(username ? { username } : {}), role: role ?? 'user', primary_group: primaryGroup ?? 0 })
        .then((v) => { if (live) { setView(v); setFailed(false) } })
        .catch(() => { if (live) setFailed(true) })
    }, 200)
    return () => { live = false; clearTimeout(timer) }
  }, [username, role, primaryGroup])

  // Every state sits in the same card, so the overview's grid keeps its two columns whatever the answer is.
  if (failed) return <Card size="small" title={t('access.title')} className="rp-access-summary"><Alert type="warning" showIcon title={t('access.loadFailed')} /></Card>
  if (!view) return <Card size="small" title={t('access.title')} className="rp-access-summary"><Spin size="small" /></Card>

  const yesNo = (v: boolean) => (v ? t('access.yes') : t('access.no'))
  const read = view.read
  const versionTags = (
    <TagOverflow key={`versions-${view.username}`}>
      {read.versions.map((v) => (
        <Tag key={v.name}>
          {v.label || v.name}
          {read.scope === 'granted' && <span style={{ opacity: 0.65 }}> · {t(VISIBILITY[v.visibility] ?? v.visibility)}</span>}
        </Tag>
      ))}
    </TagOverflow>
  )
  const readWhy = {
    admin: t('access.readAllAdmin'),
    unrestricted: t('access.readAllUnrestricted', { ou: view.ou.name }),
    ou: t('access.restrictedByOU', { ou: read.restricted_by.name }),
    account: t('access.restrictedByAccount'),
  }[read.reason]
  const grantLine = read.scope === 'granted' && (
    read.grant_source === 'account' ? t('access.grantFromAccount')
      : read.grant_source === 'ou' ? t('access.grantFromOU', { ou: read.grant_ou.name })
        : t('access.grantNone'))

  let runLine: string
  if (!view.run.allowed) runLine = t('access.runNone')
  else if (view.run.targets == null) runLine = t('access.runAll')
  else if (view.run.targets.length === 0) runLine = t('access.runNoTargets')
  else runLine = t('access.runTargets', { list: view.run.targets.map((x) => x.name).join('、') })

  // A built-in app also needs its own permission; run_batch is the only one any of them asks for.
  const roleOpens = (key: string) => {
    const builtin = key.startsWith('builtin:') ? builtinAppByKey(key.slice('builtin:'.length)) : undefined
    if (!builtin || !builtin.perm) return true
    return builtin.perm === 'run_batch' ? view.run.allowed : view.manage
  }
  const appName = (a: AccessView['apps'][number]) => {
    const builtin = a.kind === 'builtin' ? builtinAppByKey(a.name) : undefined
    return builtin ? t(builtin.titleKey) : a.name
  }
  const usable = view.apps.filter((a) => a.open && roleOpens(a.key))
  const closed = view.apps.filter((a) => !a.open).length

  return (
    <Card size="small" title={t('access.title')} className="rp-access-summary">
      {!view.active && <Alert type="warning" showIcon title={t('access.inactive')} />}
      <Descriptions size="small" column={1} colon={false} styles={{ label: { width: 96 } }}>
        <Descriptions.Item label={t('access.read')}>
          <Space orientation="vertical" size={4}>
            <Typography.Text>{read.scope === 'all' ? t('access.readAll') : t('access.readGranted')}</Typography.Text>
            {read.versions.length > 0 && versionTags}
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>{readWhy}</Typography.Text>
            {grantLine && <Typography.Text type={read.grant_source === 'none' ? 'warning' : 'secondary'} style={{ fontSize: 12 }}>{grantLine}</Typography.Text>}
          </Space>
        </Descriptions.Item>
        <Descriptions.Item label={t('access.run')}>
          <Space orientation="vertical" size={2}>
            <Typography.Text>{runLine}</Typography.Text>
            {view.run.quota && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {t('access.quota', { limit: view.run.quota.limit, period: t(`ou.period.${view.run.quota.period}`) })}
              </Typography.Text>
            )}
          </Space>
        </Descriptions.Item>
        <Descriptions.Item label={t('access.edit')}>{yesNo(view.edit_report)}</Descriptions.Item>
        <Descriptions.Item label={t('access.manage')}>{yesNo(view.manage)}</Descriptions.Item>
        <Descriptions.Item label={t('access.export')}>{yesNo(view.export.allowed)}</Descriptions.Item>
        <Descriptions.Item label={t('access.apps')}>
          <Space orientation="vertical" size={4}>
            {usable.length > 0
              ? <TagOverflow key={`apps-${view.username}`}>{usable.map((a) => <Tag key={a.key}>{appName(a)}</Tag>)}</TagOverflow>
              : <Typography.Text type="secondary">{t('access.appsNone')}</Typography.Text>}
            {closed > 0 && <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('access.appsClosed', { count: closed })}</Typography.Text>}
          </Space>
        </Descriptions.Item>
      </Descriptions>
    </Card>
  )
}
