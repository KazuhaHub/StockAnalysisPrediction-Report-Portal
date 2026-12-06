import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Button, Card, Empty, Space, Tag, Typography } from 'antd'
import { KeyOutlined, MobileOutlined, ReloadOutlined, SafetyCertificateOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { confirmAction } from './Confirm'
import { api, errText } from '../api/client'
import { useAuth } from '../auth'
import ProofModal from './StepUpModal'
import type { AccountFactors } from '../api/types'
import type { LoadOpts } from '../lib/loadFailure'
import { useLoadFailure } from '../lib/useOnReconnect'
import { auditTime } from '../lib/auditTime'
import { notifyError } from '../lib/notify'
import { LoadingPlaceholder } from './LoadGate'

/**
 * An account's second factors on an administrator's account page: what it holds, and the way to
 * remove it. An administrator can only remove or reset, never enrol one or read a secret.
 */
export default function AccountFactorsPanel({ account }: { account: string }) {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const base = `/api/admin/users/${encodeURIComponent(account)}`
  const [data, setData] = useState<AccountFactors | null>(null)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const { failure, retryKey } = useLoadFailure()
  const load = useCallback(async (opts?: LoadOpts) => {
    try {
      setData(await api.get<AccountFactors>(`${base}/factors`))
      setFailed(false)
    } catch (e) {
      if (failure(e, opts) !== null) setFailed(true)
    }
  }, [failure, base])
  useEffect(() => { void load() }, [load, retryKey])

  // The acting administrator re-proves themselves before any removal (the same step-up the account
  // page asks for its own credential changes). `pending` holds the confirmed removal until the proof
  // arrives; nothing is cached afterwards.
  const { totpEnabled } = useAuth()
  const [pending, setPending] = useState<((proof: string) => Promise<unknown>) | null>(null)
  const act = async (run: (proof: string) => Promise<unknown>, proof: string) => {
    setBusy(true)
    try {
      await run(proof)
      message.success(t('factors.removed'))
      await load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) }
    finally { setBusy(false) }
  }
  // Every removal says what follows: an account left with no factor is held at the enrolment wall
  // again if one is required, and signs in with its password alone otherwise; an account that keeps
  // another factor is unaffected either way.
  const ask = (title: string, okText: string, remains: boolean, run: (proof: string) => Promise<unknown>) => confirmAction(modal, {
    title,
    okText,
    description: t(remains ? 'factors.consequenceRemains' : data?.required ? 'factors.consequenceRequired' : 'factors.consequenceOptional'),
    onOk: () => setPending(() => run),
  }, t)

  const stamp = (v: string) => (v ? auditTime(v, '').text : '')
  const holds = !!data && (data.totp.enabled || data.passkeys.length > 0)

  return (
    <Card
      title={t('factors.title')}
      extra={<Button aria-label={t('factors.refresh')} icon={<ReloadOutlined />} disabled={busy} onClick={() => void load()} />}
    >
      {failed ? <Alert type="error" showIcon title={t('factors.loadFailed')} /> : !data ? <LoadingPlaceholder minHeight={180} /> : (
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('factors.hint')}</Typography.Paragraph>
          {data.federated ? (
            <Alert type="info" showIcon title={t('factors.federated')} />
          ) : (
            <Typography.Text>
              <SafetyCertificateOutlined /> {t(data.required ? 'factors.requiredYes' : 'factors.requiredNo')}
            </Typography.Text>
          )}

          <div className="rp-factor-row">
            <Space orientation="vertical" size={2}>
              <Typography.Text strong><MobileOutlined /> {t('factors.totp')}</Typography.Text>
              <Typography.Text type="secondary">
                {data.totp.enabled
                  ? `${t('factors.totpOn')}${data.totp.since ? ` · ${t('factors.since', { time: stamp(data.totp.since) })}` : ''}`
                  : t('factors.totpOff')}
              </Typography.Text>
              {data.totp.enabled && (
                <Typography.Text type="secondary">{t('factors.recoveryLeft', { count: data.recovery_codes_left })}</Typography.Text>
              )}
            </Space>
            {data.totp.enabled && !data.federated && (
              <Button danger disabled={busy} onClick={() => ask(t('factors.resetTotpConfirm'), t('factors.resetTotp'), data.passkeys.length > 0, (proof) => api.stepUp('DELETE', `${base}/totp`, proof))}>
                {t('factors.resetTotp')}
              </Button>
            )}
          </div>

          <div>
            <Typography.Text strong><KeyOutlined /> {t('factors.passkeys')}</Typography.Text>
            {data.passkeys.length === 0 ? (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('factors.noPasskeys')} />
            ) : data.passkeys.map((key) => (
              <div key={key.id} className="rp-factor-row">
                <Space orientation="vertical" size={2}>
                  <Space wrap>
                    <Typography.Text>{key.label || t('factors.unnamedPasskey')}</Typography.Text>
                    <Tag>{t('factors.passkeyTag')}</Tag>
                  </Space>
                  <Typography.Text type="secondary">{t('factors.created', { time: stamp(key.created_at) || t('loginActivity.unknown') })}</Typography.Text>
                  <Typography.Text type="secondary">
                    {key.last_used_at ? t('factors.lastUsed', { time: stamp(key.last_used_at) }) : t('factors.neverUsed')}
                  </Typography.Text>
                </Space>
                {!data.federated && <Button danger disabled={busy} onClick={() => ask(t('factors.removePasskeyConfirm', { name: key.label || t('factors.unnamedPasskey') }), t('factors.removePasskey'), data.totp.enabled || data.passkeys.length > 1, (proof) => api.stepUp('DELETE', `${base}/passkeys/${key.id}`, proof))}>
                  {t('factors.removePasskey')}
                </Button>}
              </div>
            ))}
          </div>

          {holds && !data.federated && (
            <div>
              <Button danger disabled={busy} onClick={() => ask(t('factors.resetAllConfirm'), t('factors.resetAll'), false, (proof) => api.stepUp('POST', `${base}/factors/reset`, proof, {}))}>
                {t('factors.resetAll')}
              </Button>
            </div>
          )}
        </Space>
      )}
      <ProofModal
        open={pending !== null}
        totpEnabled={totpEnabled}
        onCancel={() => setPending(null)}
        onSubmit={async (proof) => {
          const run = pending
          setPending(null)
          if (run) await act(run, proof)
        }}
      />
    </Card>
  )
}
