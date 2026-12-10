import OrgUnitTreeSelect from '../../components/OrgUnitTreeSelect'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { flushSync } from 'react-dom'
import { Alert, App, Button, Card, DatePicker, Descriptions, Dropdown, Form, Input, Result, Select, Space, Tabs, Tag, Typography } from 'antd'
import type { MenuProps } from 'antd'
import { ArrowLeftOutlined, EllipsisOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'
import { api, errText } from '../../api/client'
import type { UserGroupRow, UserRow, UsersResp } from '../../api/types'
import Confirm, { confirmAction } from '../../components/Confirm'
import LongId from '../../components/LongId'
import LoadGate from '../../components/LoadGate'
import StatusTag from '../../components/StatusTag'
import UserAvatar from '../../components/UserAvatar'
import AccountFactorsPanel from '../../components/AccountFactorsPanel'
import AccountSessionsPanel from '../../components/AccountSessionsPanel'
import McpAccountAccessPanel from '../../components/McpAccountAccessPanel'
import LoginActivityPanel from '../../components/LoginActivityPanel'
import { useNarrow } from '../../lib/useNarrow'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { notifyError } from '../../lib/notify'
import AccessSummary from './AccessSummary'
import AccountAuditPanel, { ACCOUNT_AUDIT_PREFIX } from './AccountAuditPanel'
import { auditUrlKeys } from '../../lib/auditUrlState'
import ResetPasswordModal from './ResetPasswordModal'
import SettingsSaveBar from './SettingsSaveBar'
import useSettingsDraft from './useSettingsDraft'
import { ROLE_COLOR, accountStatus, ouPath } from './userMeta'

// One account's page: who it is and what it may do (Overview), how it signs in (Sign-in), where it is signed
// in (Sessions), its tokens (MCP and API) and what it and others did to it (Audit). It replaced the edit dialog on the Users list, which had outgrown a
// dialog. The profile is a draft saved from the save bar; the tab and the draft are kept apart, so
// switching tabs neither asks nor loses what was typed, and only leaving the page does.

const TABS = ['overview', 'signin', 'sessions', 'mcp', 'audit'] as const
type Tab = (typeof TABS)[number]
// Links to the page from before the Security tab was split keep working: they land on the sign-in tab.
const LEGACY_TABS: Record<string, Tab> = { security: 'signin' }

interface Profile {
  display_name: string
  email: string
  role: string
  /** 0 = inherit the Default unit. */
  primary_group: number
  /** A panel-timezone civil date, '' = never. */
  expires_at: string
}
const EMPTY: Profile = { display_name: '', email: '', role: 'user', primary_group: 0, expires_at: '' }
const profileOf = (u: UserRow): Profile => ({
  display_name: u.display_name || '',
  email: u.email || '',
  role: u.role,
  primary_group: u.primary_group || 0,
  expires_at: u.expires_at || '',
})
const EMAIL = /^[^\s@]+@[^\s@]+$/

interface Identity { provider: string; issuer: string; subject: string; slug: string }

export default function UserDetailPage() {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const { username: param = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const narrow = useNarrow()
  const { failure, retryKey } = useLoadFailure({ guardDrafts: true })
  const draft = useSettingsDraft<Profile>(EMPTY)
  const [data, setData] = useState<UsersResp | null>(null)
  const [identity, setIdentity] = useState<Identity | null>(null)
  const [identityFailed, setIdentityFailed] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadErr, setLoadErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [emailShown, setEmailShown] = useState(false)
  const [pwOpen, setPwOpen] = useState(false)

  // The list carries the roles and units this page needs too, so one local request names everything the
  // first paint shows. The identity is asked beside it and gates the same paint: the SSO tag is in the header.
  const load = useCallback(async (reset: boolean) => {
    try {
      const list = await api.get<UsersResp>('/api/admin/users')
      const row = list.users.find((x) => x.username === param.toLowerCase() || x.username === param)
      const bound = row
        ? await api.get<{ identity: Identity | null }>(`/api/admin/users/${encodeURIComponent(row.username)}/identity`).catch(() => null)
        : { identity: null }
      setData(list)
      // A binding that could not be read is not a local account: it is shown as unknown, with a retry.
      setIdentityFailed(bound === null)
      setIdentity(bound?.identity ?? null)
      setLoadErr('')
      setLoading(false)
      if (row && reset) draft.accept(profileOf(row))
    } catch (e) {
      // A lost connection is not an answer: the page keeps waiting and loads again when it returns.
      const text = failure(e)
      if (text !== null) { setLoadErr(text); setLoading(false) }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [param, failure])
  useEffect(() => {
    setLoading(true)
    void load(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [param, retryKey])

  const u = data?.users.find((x) => x.username === param.toLowerCase() || x.username === param)
  const roles = data?.roles ?? []
  const groups: UserGroupRow[] = data?.groups ?? []
  const defaultGroup = groups.find((g) => g.is_default)
  const unit = u?.primary_group ? groups.find((g) => g.id === u.primary_group) : undefined
  const isSelf = !!u && u.username === data?.me
  const adminCount = (data?.users ?? []).filter((x) => x.role === 'admin').length
  const lastAdmin = u?.role === 'admin' && adminCount <= 1
  const roleName = (code: string) => roles.find((r) => r.code === code)?.name || code

  // Leaving for the list after a delete: the draft is cleared and the navigation starts in one commit, so
  // the leave guard does not ask about a form for an account that no longer exists.
  const leave = () => {
    flushSync(() => draft.acknowledge(draft.value))
    navigate('/manage/users')
  }

  const toggleActive = async () => {
    if (!u) return
    try {
      await api.put(`/api/admin/users/${encodeURIComponent(u.username)}`, { active: !u.active })
      await load(false)
    } catch (e) { notifyError(errText(e, t)) }
  }
  const remove = () => u && confirmAction(modal, {
    title: t('userDetail.deleteConfirm', { name: u.display_name || u.username }),
    okText: t('users.deleteAction'),
    irreversible: true,
    onOk: async () => {
      try {
        await api.del(`/api/admin/users/${encodeURIComponent(u.username)}`)
        leave()
      } catch (e) { notifyError(errText(e, t)) }
    },
  }, t)

  const emailBad = !!draft.value.email && !EMAIL.test(draft.value.email)
  const save = async () => {
    if (!u) return
    if (emailBad) { setEmailShown(true); return }
    setSaving(true)
    try {
      const v = draft.value
      await api.put(`/api/admin/users/${encodeURIComponent(u.username)}`, {
        role: v.role, display_name: v.display_name, email: v.email, primary_group: v.primary_group, expires_at: v.expires_at,
      })
      draft.acknowledge(v)
      setEmailShown(false)
      message.success(t('common.saved'))
      await load(false)
    } catch (e) { notifyError(errText(e, t)) } finally { setSaving(false) }
  }

  const unlink = async () => {
    if (!u) return
    try {
      await api.del(`/api/admin/users/${encodeURIComponent(u.username)}/identity`)
      message.success(t('users.unlinked'))
      await load(false)
    } catch (e) { notifyError(errText(e, t)) }
  }

  const rawTab = params.get('tab') ?? ''
  const tab: Tab = (TABS as readonly string[]).includes(rawTab) ? (rawTab as Tab) : (LEGACY_TABS[rawTab] ?? 'overview')
  const changeTab = (key: string) => setParams((prev) => {
    const next = new URLSearchParams(prev)
    if (key === 'overview') next.delete('tab'); else next.set('tab', key)
    // The audit filters belong to the audit tab: leaving it leaves them behind.
    if (key !== 'audit') auditUrlKeys(ACCOUNT_AUDIT_PREFIX).forEach((k) => next.delete(k))
    return next
  })

  const moreItems = useMemo<NonNullable<MenuProps['items']>>(() => {
    if (!u) return []
    const phone: NonNullable<MenuProps['items']> = narrow ? [
      { key: 'password', label: t('userDetail.resetPassword'), onClick: () => setPwOpen(true) },
      { key: 'toggle', label: t(u.active ? 'userDetail.disable' : 'userDetail.enable'), disabled: isSelf || lastAdmin, onClick: () => void toggleActive() },
      { type: 'divider' },
    ] : []
    return [...phone, { key: 'delete', danger: true, label: t('userDetail.delete'), disabled: isSelf, onClick: () => remove() }]
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [u, narrow, isSelf, lastAdmin, t])

  const back = (
    <Link to="/manage/users">
      <ArrowLeftOutlined aria-hidden="true" /> {t('userDetail.back')}
    </Link>
  )

  if (!loading && !loadErr && !u) {
    return (
      <>
        {back}
        <Result status="404" title={t('userDetail.notFound')} extra={<Button type="primary" onClick={() => navigate('/manage/users')}>{t('userDetail.back')}</Button>} />
      </>
    )
  }

  const status = u ? accountStatus(u) : 'active'
  const statusTag = status === 'active'
    ? <StatusTag tone="success">{t('users.active')}</StatusTag>
    : status === 'disabled'
      ? <StatusTag tone="neutral">{t('users.disabled')}</StatusTag>
      : <StatusTag tone="warning">{t('users.expired')}</StatusTag>

  return (
    <LoadGate loading={loading} error={loadErr} onRetry={() => { setLoading(true); void load(true) }}>
      {u && (
        <>
          <div style={{ marginBottom: 12 }}>{back}</div>
          <div className="rp-user-detail__head">
            <div className="rp-user-detail__identity">
              <UserAvatar name={u.display_name || u.username} seed={u.username} size={64} />
              <div className="rp-user-detail__text">
                <Typography.Title level={3} style={{ margin: 0 }}>{u.display_name || u.username}</Typography.Title>
                <Typography.Text type="secondary">@{u.username}</Typography.Text>
                {u.email && <Typography.Text type="secondary">{u.email}</Typography.Text>}
                <div className="rp-user-detail__tags">
                  <Tag color={ROLE_COLOR[u.role] ?? 'default'}>{roleName(u.role)}</Tag>
                  <Tag color="blue">
                    {unit
                      ? <Link to={ouPath(unit.id)}>{unit.name}</Link>
                      : defaultGroup
                        ? <Link to={ouPath(defaultGroup.id)}>{defaultGroup.name} · {t('users.inheritedTag')}</Link>
                        : t('users.defaultGroupTag')}
                  </Tag>
                  {statusTag}
                  {identity && <Tag color="geekblue">{t('users.federatedTag', { slug: identity.slug || u.sso_slug || 'SSO' })}</Tag>}
                  {isSelf && <Tag color="green">{t('users.me')}</Tag>}
                </div>
                <Typography.Text type="secondary">
                  {t('users.lastSeen')}: {u.last_seen || t('users.never')}
                  {' · '}
                  {t('users.lastLoginWas', { at: u.last_login || t('users.never') })}
                </Typography.Text>
              </div>
            </div>
            <div className="rp-user-detail__actions">
              {!narrow && (
                <>
                  <Button onClick={() => setPwOpen(true)}>{t('userDetail.resetPassword')}</Button>
                  <Button disabled={isSelf || lastAdmin} onClick={() => void toggleActive()}>
                    {t(u.active ? 'userDetail.disable' : 'userDetail.enable')}
                  </Button>
                </>
              )}
              <Dropdown trigger={['click']} placement="bottomRight" menu={{ items: moreItems }}>
                <Button aria-label={t('common.more')} icon={<EllipsisOutlined />}>{narrow ? t('common.more') : undefined}</Button>
              </Dropdown>
            </div>
          </div>

          <Tabs
            className="rp-user-detail__tabs"
            activeKey={tab}
            onChange={changeTab}
            destroyOnHidden
            items={[
              {
                key: 'overview',
                label: t('userDetail.tabOverview'),
                children: (
                  <div className="rp-user-detail__overview">
                    <Card title={t('userDetail.profile')}>
                      <Form layout="vertical" component="div" className="rp-user-detail__fields">
                        <Form.Item label={t('users.username')} htmlFor="ud-username">
                          <Typography.Text id="ud-username" className="rp-user-detail__static" copyable={{ text: u.username }}>{u.username}</Typography.Text>
                        </Form.Item>
                        <Form.Item label={t('users.displayName')} htmlFor="ud-display">
                          <Input id="ud-display" autoComplete="off" value={draft.value.display_name} onChange={(e) => draft.patch({ display_name: e.target.value })} />
                        </Form.Item>
                        <Form.Item label={t('users.email')} htmlFor="ud-email" validateStatus={emailShown && emailBad ? 'error' : undefined} help={emailShown && emailBad ? t('users.emailInvalid') : undefined}>
                          <Input id="ud-email" autoComplete="off" value={draft.value.email} onChange={(e) => draft.patch({ email: e.target.value })} />
                        </Form.Item>
                        <Form.Item label={t('users.role')} htmlFor="ud-role">
                          <Select id="ud-role" value={draft.value.role} onChange={(role) => draft.patch({ role })} options={roles.map((r) => ({ value: r.code, label: r.name }))} />
                        </Form.Item>
                        <Form.Item label={t('users.group')} htmlFor="ud-group" extra={t('users.primaryGroupHint')}>
                          <OrgUnitTreeSelect
                            id="ud-group"
                            groups={groups}
                            includeDefault
                            defaultLabel={t('users.defaultGroupTag')}
                            allowClear
                            placeholder={t('users.inheritDefault')}
                            value={draft.value.primary_group || undefined}
                            onChange={(id) => draft.patch({ primary_group: id === undefined ? 0 : Number(id) })}
                          />
                        </Form.Item>
                        <Form.Item label={t('users.expires')} htmlFor="ud-expires" extra={t('users.expiresHint')}>
                          <DatePicker
                            id="ud-expires"
                            style={{ width: '100%' }}
                            placeholder={t('users.expiresNever')}
                            value={draft.value.expires_at ? dayjs(draft.value.expires_at) : null}
                            onChange={(d) => draft.patch({ expires_at: d ? d.format('YYYY-MM-DD') : '' })}
                          />
                        </Form.Item>
                      </Form>
                    </Card>
                    <AccessSummary username={u.username} role={draft.value.role} primaryGroup={draft.value.primary_group} />
                  </div>
                ),
              },
              {
                key: 'signin',
                label: t('userDetail.tabSignin'),
                children: (
                  <Space orientation="vertical" size={16} style={{ width: '100%' }}>
                    <Card title={t('userDetail.identityTitle')}>
                      {identity ? (
                        <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                          <Descriptions size="small" column={1} items={[
                            { key: 'p', label: t('userDetail.idProvider'), children: identity.slug || identity.provider },
                            { key: 'i', label: t('userDetail.idIssuer'), children: <LongId value={identity.issuer} /> },
                            { key: 's', label: t('userDetail.idSubject'), children: <LongId value={identity.subject} /> },
                          ]} />
                          <div>
                            <Confirm title={t('users.unlinkConfirm', { slug: identity.slug || 'SSO' })} onConfirm={unlink} okText={t('users.unlinkAction')}>
                              <Button danger>{t('users.unlinkAction')}</Button>
                            </Confirm>
                          </div>
                        </Space>
                      ) : identityFailed ? (
                        <Alert
                          type="warning"
                          showIcon
                          title={t('userDetail.identityFailed')}
                          action={<Button size="small" onClick={() => void load(false)}>{t('common.retry')}</Button>}
                        />
                      ) : (
                        <Typography.Text type="secondary">{t('userDetail.localIdentity')}</Typography.Text>
                      )}
                    </Card>
                    <AccountFactorsPanel account={u.username} />
                  </Space>
                ),
              },
              {
                key: 'sessions',
                label: t('userDetail.tabSessions'),
                children: (
                  <Space orientation="vertical" size={16} style={{ width: '100%' }}>
                    <AccountSessionsPanel account={u.username} />
                    <Card title={t('userDetail.loginHistory')}>
                      <LoginActivityPanel account={u.username} />
                    </Card>
                  </Space>
                ),
              },
              {
                key: 'mcp',
                label: t('userDetail.tabMcp'),
                children: (
                  <Space orientation="vertical" size={16} style={{ width: '100%' }}>
                    <McpAccountAccessPanel account={u.username} />
                  </Space>
                ),
              },
              { key: 'audit', label: t('userDetail.tabAudit'), children: <AccountAuditPanel account={u.username} /> },
            ]}
          />

          <SettingsSaveBar dirty={draft.dirty} saving={saving} onSave={() => void save()} onDiscard={() => { draft.discard(); setEmailShown(false) }} ignoreQuery={['tab', ...auditUrlKeys(ACCOUNT_AUDIT_PREFIX)]} />
          <ResetPasswordModal username={pwOpen ? u.username : null} onClose={() => setPwOpen(false)} />
        </>
      )}
    </LoadGate>
  )
}

