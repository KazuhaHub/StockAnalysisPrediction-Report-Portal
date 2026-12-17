import { useCallback, useEffect, useState } from 'react'
import {
  Alert,
  App,
  Button,
  Card,
  Form,
  Input,
  Modal,
  Space,
  Tag,
  Tabs,
  Typography,
} from 'antd'
import { KeyOutlined, LockOutlined, SafetyCertificateOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from '../components/Confirm'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { api, errText } from '../api/client'
import { useAuth } from '../auth'
import { formatReportDateTime } from '../lib/datetime'
import ProofModal, { takeStepUpResume } from '../components/StepUpModal'
import { createCredential, passkeySupported } from '../lib/webauthn'
import SettingsWorkspace, { SettingsPanel } from './manage/SettingsWorkspace'
import LoginActivityPanel from '../components/LoginActivityPanel'
import AccountSessionsPanel from '../components/AccountSessionsPanel'
import { notifyError } from '../lib/notify'
import StatusTag from '../components/StatusTag'
import PreferencesPanel from '../components/PreferencesPanel'

// Personal settings: display preferences that follow the account (ADR 0053), then self-service
// security (ADR 0023) and login activity. The bare /account stays on security, where the enrolment
// requirement and the server's redirect send a reader; the account menu opens /account/preferences.
//
// Self-service account security (ADR 0023). The 2FA, recovery-code and passkey endpoints existed
// with no way for a user to reach them: enrolment was an admin errand. Security settings remain one
// tab of this account centre; successful login history is the other.
//
// Every credential change asks for a proof first — the account password, or a current code once 2FA
// is on — which the client sends in the X-Step-Up-Proof header. The proof is held only for the
// duration of one ceremony and never stored, so a stolen session cannot register an authenticator
// and a change of mind leaves nothing behind.

interface Passkey {
  id: number
  label: string
  created_at?: string
  last_used_at?: string
}

export default function AccountPage() {
  const { t } = useTranslation()
  const location = useLocation()
  const navigate = useNavigate()
  const { user, name, federated, totpEnabled, totpAllowed, passkeyCount, passkeyAllowed, mustEnroll, refresh } = useAuth()
  // The section is in the address (?section=passkeys), so a page that is left for the identity provider and
  // comes back, a reload and a link all land on the same section.
  const [params, setParams] = useSearchParams()
  const asked = params.get('section') ?? ''
  const section = ['password', 'totp', 'passkeys'].includes(asked) ? asked : 'password'
  const setSection = (key: string) => setParams((prev) => {
    const next = new URLSearchParams(prev)
    if (key === 'password') next.delete('section'); else next.set('section', key)
    return next
  }, { replace: true })
  const [activitySection, setActivitySection] = useState('sessions')
  const [passkeys, setPasskeys] = useState<Passkey[]>([])
  // An account that must enrol a second factor sees only the security tab's reason and remedy.
  const activeTab = location.pathname.endsWith('/login-activity')
    ? 'login-activity'
    : location.pathname.endsWith('/preferences') && !mustEnroll
      ? 'preferences'
      : 'security'

  const loadPasskeys = useCallback(() => {
    api
      .get<{ passkeys: Passkey[] }>('/api/me/passkeys')
      .then((r) => setPasskeys(r.passkeys ?? []))
      .catch(() => setPasskeys([]))
  }, [])
  useEffect(() => {
    if (activeTab === 'security') loadPasskeys()
  }, [activeTab, loadPasskeys])

  return (
    <div className="rp-account-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>
          {t('account.title')}
        </Typography.Title>
        <Typography.Text type="secondary">{name || user}</Typography.Text>
      </div>

      <Tabs
        style={{ width: '100%' }}
        activeKey={activeTab}
        onChange={(key) => navigate(`/account/${key}`)}
        items={[
          { key: 'preferences', label: t('account.preferencesTab') },
          { key: 'security', label: t('account.securityTab') },
          { key: 'login-activity', label: t('account.loginActivityTab') },
        ]}
      />

      {activeTab === 'preferences' ? (
        <PreferencesPanel />
      ) : activeTab === 'login-activity' ? (
        <SettingsWorkspace active={activitySection} onChange={setActivitySection} sections={[
          {key:'sessions',label:t('account.sessionsTab')},{key:'activity',label:t('account.loginHistoryTab')},
        ]}>
          <SettingsPanel section="sessions"><AccountSessionsPanel /></SettingsPanel>
          <SettingsPanel section="activity"><LoginActivityPanel /></SettingsPanel>
        </SettingsWorkspace>
      ) : (
        <div className="rp-account-security">
          {federated && <Alert type="info" showIcon title={t('account.federatedNotice')} />}
          {/* Why the rest of the portal is refusing: an administrator required a second factor of this
              account. Without this the reader sees every page fail and no reason for it. */}
          {mustEnroll && (
            <Alert
              type="warning"
              showIcon
              title={t('account.mustEnrollTitle')}
              description={!totpAllowed && !passkeyAllowed ? t('account.mustEnrollNoMethod') : t('account.mustEnrollBody')}
            />
          )}

          <SettingsWorkspace active={federated ? 'passkeys' : !totpAllowed && !totpEnabled && section === 'totp' ? 'password' : section} onChange={setSection} sections={[
            ...(!federated ? [{key:'password',label:t('account.passwordTab')}] : []),
            ...(!federated && (totpAllowed || totpEnabled) ? [{key:'totp',label:t('account.totpTab')}] : []),
            {key:'passkeys',label:t('account.passkeyTab')},
          ]}>
          {!federated && <SettingsPanel section="password"><PasswordCard /></SettingsPanel>}
          {/* Shown while the account MAY enrol, and also while it still has a factor to remove: an OU
              that withdraws enrolment must not strand an account inside the factor it already holds. */}
          {!federated && (totpAllowed || totpEnabled) && (
            <SettingsPanel section="totp"><TwoFactorCard enabled={totpEnabled} allowed={totpAllowed} onChange={refresh} /></SettingsPanel>
          )}
          <SettingsPanel section="passkeys"><PasskeyCard
            passkeys={passkeys}
            federated={federated}
            totpEnabled={totpEnabled}
            allowed={passkeyAllowed}
            count={passkeyCount}
            onChange={() => {
              loadPasskeys()
              refresh()
            }}
          /></SettingsPanel>
          </SettingsWorkspace>
        </div>
      )}
    </div>
  )
}

// ---------- password ----------

function PasswordCard() {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)

  return (
    <Card title={<Space><LockOutlined />{t('account.passwordTitle')}</Space>}>
      <Typography.Paragraph type="secondary">{t('account.passwordHint')}</Typography.Paragraph>
      <Form
        form={form}
        layout="vertical"
        onFinish={async (v) => {
          setBusy(true)
          try {
            await api.post('/api/me/password', { current: v.current, new: v.next })
            message.success(t('account.passwordChanged'))
            form.resetFields()
          } catch (e) {
            notifyError(errText(e, t))
          } finally {
            setBusy(false)
          }
        }}
      >
        <Form.Item name="current" label={t('account.currentPassword')} rules={[{ required: true }]}>
          <Input.Password autoComplete="current-password" />
        </Form.Item>
        <Form.Item
          name="next"
          label={t('account.newPassword')}
          rules={[{ required: true }, { min: 12, message: t('account.passwordTooShort') }]}
        >
          <Input.Password autoComplete="new-password" />
        </Form.Item>
        <Form.Item
          name="confirm"
          label={t('account.confirmPassword')}
          dependencies={['next']}
          rules={[
            { required: true },
            ({ getFieldValue }) => ({
              validator: (_, value) =>
                !value || getFieldValue('next') === value
                  ? Promise.resolve()
                  : Promise.reject(new Error(t('account.passwordMismatch'))),
            }),
          ]}
        >
          <Input.Password autoComplete="new-password" />
        </Form.Item>
        <Button type="primary" htmlType="submit" loading={busy}>
          {t('account.changePassword')}
        </Button>
        <Typography.Paragraph type="secondary" style={{ marginTop: 12, marginBottom: 0 }}>
          {t('account.passwordRevokes')}
        </Typography.Paragraph>
      </Form>
    </Card>
  )
}

// ---------- two-factor ----------

function TwoFactorCard({ enabled, allowed, onChange }: { enabled: boolean; allowed: boolean; onChange: () => void }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [stage, setStage] = useState<'idle' | 'proof' | 'confirm'>('idle')
  const [secret, setSecret] = useState('')
  const [uri, setUri] = useState('')
  const [code, setCode] = useState('')
  const [recovery, setRecovery] = useState<string[]>([])
  const [busy, setBusy] = useState(false)

  // The far side of a trip to the identity provider: the proof is a cookie the browser is already
  // carrying, so the interrupted action runs with an empty typed proof.
  useEffect(() => {
    if (takeStepUpResume('totp-enable') === 'totp-enable') void beginEnrol('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const beginEnrol = async (proof: string) => {
    setBusy(true)
    try {
      const r = await api.stepUp<{ secret: string; uri: string }>('POST', '/api/me/2fa/setup', proof)
      setSecret(r.secret)
      setUri(r.uri)
      setStage('confirm')
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  const confirmEnrol = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ recovery_codes: string[] }>('/api/me/2fa/enable', { code: code.trim() })
      setRecovery(r.recovery_codes ?? [])
      setStage('idle')
      setCode('')
      onChange()
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  const disable = async (proof: string) => {
    setBusy(true)
    try {
      await api.post('/api/me/2fa/disable', { code: proof })
      message.success(t('account.totpDisabled'))
      onChange()
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card
      title={<Space><SafetyCertificateOutlined />{t('account.totpTitle')}</Space>}
      extra={enabled ? <StatusTag tone="success">{t('account.on')}</StatusTag> : <StatusTag tone="neutral">{t('account.off')}</StatusTag>}
    >
      <Typography.Paragraph type="secondary">{t('account.totpHint')}</Typography.Paragraph>
      {!allowed && <Alert type="info" showIcon title={t('account.totpEnrolOff')} />}
      {enabled ? (
        <Button danger loading={busy} onClick={() => setStage('proof')}>
          {t('account.totpDisable')}
        </Button>
      ) : (
        <Button type="primary" loading={busy} onClick={() => setStage('proof')}>
          {t('account.totpEnable')}
        </Button>
      )}

      <ProofModal
        open={stage === 'proof'}
        totpEnabled={enabled}
        resume={enabled ? undefined : 'totp-enable'}
        onCancel={() => setStage('idle')}
        onSubmit={async (proof) => {
          setStage('idle')
          if (enabled) await disable(proof)
          else await beginEnrol(proof)
        }}
      />

      <Modal
        open={stage === 'confirm'}
        title={t('account.totpScanTitle')}
        okText={t('account.totpConfirm')}
        confirmLoading={busy}
        onOk={confirmEnrol}
        onCancel={() => {
          setStage('idle')
          setCode('')
        }}
      >
        <Typography.Paragraph>{t('account.totpScanHint')}</Typography.Paragraph>
        <Typography.Paragraph copyable={{ text: uri }} style={{ wordBreak: 'break-all' }}>
          <Typography.Text code>{secret}</Typography.Text>
        </Typography.Paragraph>
        <Input
          value={code}
          onChange={(e) => setCode(e.target.value)}
          placeholder={t('account.totpCodePlaceholder')}
          maxLength={10}
          autoComplete="one-time-code"
          inputMode="numeric"
        />
      </Modal>

      <Modal
        open={recovery.length > 0}
        title={t('account.recoveryTitle')}
        okText={t('account.recoverySaved')}
        onOk={() => setRecovery([])}
        onCancel={() => setRecovery([])}
        cancelButtonProps={{ style: { display: 'none' } }}
      >
        <Alert type="warning" showIcon title={t('account.recoveryWarn')} />
        <Typography.Paragraph copyable={{ text: recovery.join('\n') }}>
          {recovery.map((c) => (
            <div key={c}>
              <Typography.Text code>{c}</Typography.Text>
            </div>
          ))}
        </Typography.Paragraph>
      </Modal>
    </Card>
  )
}

// ---------- passkeys ----------

function PasskeyCard({
  passkeys,
  federated,
  totpEnabled,
  allowed,
  count,
  onChange,
}: {
  passkeys: Passkey[]
  federated: boolean
  totpEnabled: boolean
  allowed: boolean
  count: number
  onChange: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [proofFor, setProofFor] = useState<'register' | number | null>(null)
  const [busy, setBusy] = useState(false)
  const supported = passkeySupported()

  useEffect(() => {
    if (takeStepUpResume('passkey-register') === 'passkey-register') void register('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const register = async (proof: string) => {
    setBusy(true)
    try {
      const begin = await api.stepUp<{ token: string; options: { publicKey: any } }>(
        'POST',
        '/api/me/passkeys/register/begin',
        proof,
      )
      const attestation = await createCredential(begin.options.publicKey ?? begin.options)
      const label = navigator.platform || 'Passkey'
      await api.post(
        `/api/me/passkeys/register/finish?token=${encodeURIComponent(begin.token)}&label=${encodeURIComponent(label)}`,
        attestation,
      )
      message.success(t('account.passkeyAdded'))
      onChange()
    } catch (e) {
      // A user who dismisses the browser prompt is not an error worth shouting about.
      if (e instanceof DOMException && (e.name === 'NotAllowedError' || e.name === 'AbortError')) return
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (id: number, proof: string) => {
    setBusy(true)
    try {
      await api.stepUp('DELETE', `/api/me/passkeys/${id}`, proof)
      message.success(t('account.passkeyRemoved'))
      onChange()
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card
      title={<Space><KeyOutlined />{t('account.passkeyTitle')}</Space>}
      extra={<Tag>{t('account.passkeyCount', { count })}</Tag>}
      // A federated account has no local factor to step up with, so it cannot add one either.
      // Saying so is kinder than a 403 on submit.
    >
      <Typography.Paragraph type="secondary">{t('account.passkeyHint')}</Typography.Paragraph>
      {!supported && <Alert type="warning" showIcon title={t('account.passkeyUnsupported')} />}
      {federated && <Alert type="info" showIcon title={t('account.passkeyFederated')} />}
      {!allowed && !federated && <Alert type="info" showIcon title={t('account.passkeyEnrolOff')} />}
      {passkeys.length > 0 && (
        <div className="rp-plain-list" role="list" style={{ marginBottom: 12 }}>
          {passkeys.map((k) => (
            <div className="rp-plain-list__item" role="listitem" key={k.id}>
              <span className="rp-plain-list__content">
                <Typography.Text strong>{k.label}</Typography.Text>
                <Typography.Text type="secondary">
                  {k.last_used_at
                    ? t('account.passkeyLastUsed', { when: formatReportDateTime(k.last_used_at) })
                    : t('account.passkeyNeverUsed')}
                </Typography.Text>
              </span>
              <Confirm title={t('account.passkeyRevokeConfirm')} onConfirm={() => setProofFor(k.id)} okText={t('account.passkeyRevokeAction')}>
                <Button type="text" danger size="small">
                  {t('account.passkeyRevoke')}
                </Button>
              </Confirm>
            </div>
          ))}
        </div>
      )}
      <Button
        type="primary"
        disabled={!supported || federated || !allowed}
        loading={busy}
        onClick={() => setProofFor('register')}
      >
        {t('account.passkeyAdd')}
      </Button>

      <ProofModal
        open={proofFor !== null}
        totpEnabled={totpEnabled}
        resume={proofFor === 'register' ? 'passkey-register' : undefined}
        onCancel={() => setProofFor(null)}
        onSubmit={async (proof) => {
          const target = proofFor
          setProofFor(null)
          if (target === 'register') await register(proof)
          else if (typeof target === 'number') await revoke(target, proof)
        }}
      />
    </Card>
  )
}
