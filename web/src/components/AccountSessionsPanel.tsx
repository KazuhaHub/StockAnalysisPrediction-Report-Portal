import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Button, Card, Empty, Space, Tag, Typography } from 'antd'
import { DesktopOutlined, EnvironmentOutlined, GlobalOutlined, ReloadOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from './Confirm'
import { api, errText } from '../api/client'
import type { LoadOpts } from '../lib/loadFailure'
import { useLoadFailure } from '../lib/useOnReconnect'
import type { AccountSessionsResponse } from '../api/types'
import { auditTime } from '../lib/auditTime'
import { clientLabel } from '../lib/clientInfo'
import { formatRegion } from '../lib/geo'
import { notifyError } from '../lib/notify'
import { LoadingPlaceholder } from './LoadGate'

/**
 * The signed-in user's own sessions. `account` puts the panel on an administrator's account page
 * instead: the same list, read and revoked through that account's admin endpoints, with one
 * account-wide sign-out in place of the self-service "other sessions" choice.
 */
export default function AccountSessionsPanel({ account }: { account?: string }) {
  const { t, i18n } = useTranslation()
  const { message } = App.useApp()
  const base = account ? `/api/admin/users/${encodeURIComponent(account)}` : '/api/me'
  const [data, setData] = useState<AccountSessionsResponse | null>(null)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const { failure, retryKey } = useLoadFailure()
  const load = useCallback(async (opts?: LoadOpts) => {
    try {
      const result = await api.get<AccountSessionsResponse>(`${base}/sessions`)
      setData({ ...result, items: result.items ?? [] })
      setFailed(false)
    } catch (e) {
      // A lost connection is not an answer: the panel keeps its spinner and loads again when it returns.
      if (failure(e, opts) !== null) setFailed(true)
    }
  }, [failure, base])
  useEffect(() => { void load() }, [load, retryKey])

  const revoke = async (idOrScope: string, bulk: boolean) => {
    setBusy(true)
    try {
      const result = bulk
        ? await api.post<{ signed_out: boolean }>(`${base}/sessions/revoke`, { scope: idOrScope })
        : await api.del<{ signed_out: boolean }>(`${base}/sessions/${encodeURIComponent(idOrScope)}`)
      if (result.signed_out) {
        window.location.assign('/login')
        return
      }
      message.success(t('sessions.revoked'))
      await load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) }
    finally { setBusy(false) }
  }

  const stamp = (value: number) => auditTime(new Date(value * 1000).toISOString(), data?.timezone ?? '').text
  return (
    <Card title={t('sessions.title')} extra={<Button aria-label={t('sessions.refresh')} icon={<ReloadOutlined />} disabled={busy} onClick={() => void load()} />}>
      <Typography.Paragraph type="secondary">{t(account ? 'sessions.adminHint' : 'sessions.hint')}</Typography.Paragraph>
      <Space wrap style={{ marginBottom: 16 }}>
        {!account && (
          <Confirm title={t('sessions.othersConfirm')} onConfirm={() => revoke('others', true)} okText={t('sessions.logoutOthers')}>
            <Button disabled={busy} loading={busy}>{t('sessions.logoutOthers')}</Button>
          </Confirm>
        )}
        <Confirm title={t(account ? 'sessions.adminAllConfirm' : 'sessions.allConfirm')} onConfirm={() => revoke('all', true)} okText={t(account ? 'sessions.adminLogoutAll' : 'sessions.logoutAll')}>
          <Button danger disabled={busy}>{t(account ? 'sessions.adminLogoutAll' : 'sessions.logoutAll')}</Button>
        </Confirm>
      </Space>
      {failed ? <Alert type="error" showIcon title={t('sessions.loadFailed')} /> : !data ? <LoadingPlaceholder /> : !data.items.length ? <Empty /> : (
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          {data.items.map((item) => {
            const place = formatRegion(item.geo, i18n?.resolvedLanguage || i18n?.language || navigator.language)
            return (
              <div key={item.id} style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 12, padding: '12px 0', borderTop: '1px solid var(--ant-color-border-secondary)' }}>
                <Space orientation="vertical" size={3}>
                  <Space wrap>
                    <Typography.Text strong><DesktopOutlined /> {clientLabel(item.client, item.client?.device_type ? t(`loginActivity.deviceType.${item.client.device_type}`) : '') || t('loginActivity.unknown')}</Typography.Text>
                    {item.current && <Tag color="blue">{t('sessions.current')}</Tag>}
                    {item.method && <Tag>{t(`account.loginMethod.${item.method}`)}</Tag>}
                  </Space>
                  <Space wrap size={12}>
                    <Typography.Text><GlobalOutlined /> {item.ip || t('loginActivity.unknown')}</Typography.Text>
                    <Typography.Text type={place ? undefined : 'secondary'}>
                      <EnvironmentOutlined /> {place || t('loginActivity.locationUnknown')}
                    </Typography.Text>
                  </Space>
                  <Typography.Text type="secondary">{t('sessions.created', { time: stamp(item.created_at) })}</Typography.Text>
                  <Typography.Text type="secondary">{t('sessions.lastSeen', { time: stamp(item.last_seen) })}</Typography.Text>
                  <Typography.Text type="secondary">{t('sessions.expires', { time: stamp(item.expires_at) })}</Typography.Text>
                </Space>
                <Confirm title={t(item.current ? 'sessions.currentConfirm' : 'sessions.revokeConfirm')} onConfirm={() => revoke(item.id, false)} okText={t(item.current ? 'sessions.logoutCurrent' : 'sessions.revokeAction')}>
                  <Button danger disabled={busy}>{t(item.current ? 'sessions.logoutCurrent' : 'sessions.revoke')}</Button>
                </Confirm>
              </div>
            )
          })}
        </Space>
      )}
    </Card>
  )
}
