import { useEffect, useState } from 'react'
import { Alert, Empty, Space, Tag, Typography, theme } from 'antd'
import { DesktopOutlined, EnvironmentOutlined, GlobalOutlined, SafetyCertificateOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { useLoadFailure } from '../lib/useOnReconnect'
import type { LoginActivityResponse } from '../api/types'
import { auditTime } from '../lib/auditTime'
import { formatRegion } from '../lib/geo'
import { clientLabel } from '../lib/clientInfo'
import { LoadingPlaceholder } from './LoadGate'

/** The signed-in user's recent sign-ins, or, with `account`, that account's, read through the admin endpoint. */
export default function LoginActivityPanel({ account }: { account?: string }) {
  const { t, i18n } = useTranslation()
  const { token } = theme.useToken()
  const [data, setData] = useState<LoginActivityResponse | null>(null)
  const [failed, setFailed] = useState(false)
  const { failure, retryKey } = useLoadFailure()

  useEffect(() => {
    let live = true
    api
      .get<LoginActivityResponse>(`${account ? `/api/admin/users/${encodeURIComponent(account)}` : '/api/me'}/login-activity?limit=10`)
      .then((r) => {
        if (live) setData(r)
      })
      .catch((e) => {
        if (live && failure(e) !== null) setFailed(true)
      })
    return () => {
      live = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [retryKey, account])

  if (failed) return <Alert type="error" showIcon title={t('loginActivity.loadFailed')} />
  if (!data) return <LoadingPlaceholder minHeight={180} />

  return (
    <div style={{ width: '100%' }}>
      <Typography.Paragraph type="secondary">{t('loginActivity.hint')}</Typography.Paragraph>
      {!data.items?.length && <Empty description={t('loginActivity.empty')} />}
      <div role="list" style={{ border: `1px solid ${token.colorBorderSecondary}`, borderRadius: token.borderRadiusLG, overflow: 'hidden' }}>
        {data.items.map((item, index) => {
          const at = auditTime(item.at, data.timezone)
          const place = formatRegion(item.geo, i18n?.resolvedLanguage || i18n?.language || navigator.language)
          const methodKey = `account.loginMethod.${item.method || 'unknown'}`
          const client = clientLabel(item.client, item.client?.device_type ? t(`loginActivity.deviceType.${item.client.device_type}`) : '')
          return (
            <div
              role="listitem"
              key={item.id}
              style={{ padding: '16px 20px', borderTop: index ? `1px solid ${token.colorBorderSecondary}` : undefined }}
            >
              <div style={{ width: '100%', display: 'flex', gap: 16, justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap' }}>
                <Space orientation="vertical" size={3}>
                  <Space wrap>
                    <Typography.Text strong>{at.text}</Typography.Text>
                    {index === 0 && <Tag color="blue">{t('loginActivity.latest')}</Tag>}
                  </Space>
                  {at.local && <Typography.Text type="secondary">{t('loginActivity.localTime', { time: at.local })}</Typography.Text>}
                  <Space wrap size={12}>
                    <Typography.Text><GlobalOutlined /> {item.ip || t('loginActivity.unknown')}</Typography.Text>
                    <Typography.Text type={place ? undefined : 'secondary'}>
                      <EnvironmentOutlined /> {place || t('loginActivity.locationUnknown')}
                    </Typography.Text>
                  </Space>
                  {client && <Typography.Text type="secondary"><DesktopOutlined /> {client}</Typography.Text>}
                </Space>
                <Tag icon={<SafetyCertificateOutlined />}>{t(methodKey)}</Tag>
              </div>
            </div>
          )
        })}
      </div>
      {data.total > data.items.length && (
        <Typography.Paragraph type="secondary" style={{ marginTop: 12, marginBottom: 0 }}>
          {t('loginActivity.showing', { count: data.items.length, total: data.total })}
        </Typography.Paragraph>
      )}
    </div>
  )
}
