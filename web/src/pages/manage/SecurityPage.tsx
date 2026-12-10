import OrgUnitTreeSelect from '../../components/OrgUnitTreeSelect'
import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Card, ConfigProvider, Divider, Input, InputNumber, Radio, Select, Space, Switch, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { api, errText } from '../../api/client'
import type { LoadOpts } from '../../lib/loadFailure'
import { useLoadFailure } from '../../lib/useOnReconnect'
import LoadGate from '../../components/LoadGate'
import CompactNumberInput from '../../components/CompactNumberInput'
import SettingsWorkspace, { SettingsPanel } from './SettingsWorkspace'
import SettingsSaveBar from './SettingsSaveBar'
import { PolicyPage } from './OUPolicyWorkspace'
import { notifyError } from '../../lib/notify'

// Login protection and self-service registration.
//
// The two live on one page because they are one decision: opening a public signup form is what
// makes the captcha matter, and the captcha is what makes the signup form survivable.

interface CaptchaCfg {
  provider: string
  site_key: string
  has_secret: boolean
  login: boolean
  forgot: boolean
  register: boolean
  trigger: string
  fail_threshold: string
}
interface RegCfg {
  enabled: boolean
  require_verify: boolean
  domains: string
  default_group: string
  expiry_days: string
}
// The two login axes (login_mode.go). `effective` is what the portal actually does right now —
// it differs from `mode` when no provider is enabled and the mode degrades — so the admin can be
// told their choice is currently inert instead of wondering why nothing changed.
interface LoginCfg {
  mode: string
  effective: string
  sso_only: boolean
  sso_available: boolean
}

// The second-factor and lockout policy (internal/app/security_policy.go).
//
// The 2FA switches mean ALLOW TO ENROL, and the page has to say so: turning one off does not
// disable a factor that is already registered, and an admin who reads it as "turn 2FA off" would
// believe they had done something they have not. The per-OU rules live on the OU itself.
interface TwoFACfg {
  totp_enroll: boolean
  passkey_enroll: boolean
  require_staff: boolean
}
interface LockoutCfg {
  enabled: boolean
  duration_min: number
  scope: string
}

// Session lifetime, request ceilings and forecast capacity (internal/app/limits.go). Every value the
// server reports is the one in force, including on a portal that has never saved them, so the form
// opens on what the portal is doing rather than on this file's idea of it.
interface LimitsCfg {
  session_ttl_hours: number
  login_fail_max: number
  login_fail_window_min: number
  apiv1_rate_per_min: number
  forecast_slots_official: number
  forecast_slots_explore: number
  forecast_wait_sec: number
  forecast_custom_per_min: number
  forecast_members_per_min: number
}

interface GroupRow {
  id: number
  name: string
  restricted?: boolean
  parent_id?: number
  is_default?: boolean
}

interface SecurityDraft {
  captcha: CaptchaCfg | null
  registration: RegCfg | null
  login: LoginCfg | null
  limits: LimitsCfg | null
  twofa: TwoFACfg | null
  recovery: string
  lockout: LockoutCfg | null
}

export default function SecurityPage() {
  return <PolicyPage section="security"><GlobalSecuritySettings /></PolicyPage>
}

function GlobalSecuritySettings() {
  const { t } = useTranslation()
  const { failure, catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const { message } = App.useApp()
  const [captcha, setCaptcha] = useState<CaptchaCfg | null>(null)
  const [reg, setReg] = useState<RegCfg | null>(null)
  const [login, setLogin] = useState<LoginCfg | null>(null)
  const [limits, setLimits] = useState<LimitsCfg | null>(null)
  const [twofa, setTwofa] = useState<TwoFACfg | null>(null)
  const [recovery, setRecovery] = useState('hidden')
  const [lockout, setLockout] = useState<LockoutCfg | null>(null)
  const [groups, setGroups] = useState<GroupRow[]>([])
  const [emailOK, setEmailOK] = useState(true)
  const [secret, setSecret] = useState<string | null>(null) // null = leave the stored one alone
  const [busy, setBusy] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [section, setSection] = useState('login')
  const [savedValues, setSavedValues] = useState<SecurityDraft | null>(null)
  const currentValues: SecurityDraft = { captcha, registration: reg, login, limits, twofa, recovery, lockout }
  const dirty = savedValues !== null && (secret !== null || JSON.stringify(currentValues) !== JSON.stringify(savedValues))

  const load = useCallback((opts?: LoadOpts) => {
    setLoadErr('')
    return api
      .get<{
        captcha: CaptchaCfg
        registration: RegCfg
        login: LoginCfg
        limits: LimitsCfg
        twofa: TwoFACfg
        recovery: { enabled: boolean; mode?: string }
        lockout: LockoutCfg
        groups: GroupRow[]
        email_configured: boolean
      }>('/api/admin/security')
      .then((r) => {
        setCaptcha(r.captcha)
        setReg(r.registration)
        setLogin(r.login)
        setLimits(r.limits)
        setTwofa(r.twofa)
        setRecovery(r.recovery.mode ?? (r.recovery.enabled ? 'email' : 'hidden'))
        setLockout(r.lockout)
        setGroups(r.groups ?? [])
        setEmailOK(r.email_configured)
        setSecret(null)
        setSavedValues({ captcha: r.captcha, registration: r.registration, login: r.login,
          limits: r.limits, twofa: r.twofa, recovery: r.recovery.mode ?? (r.recovery.enabled ? 'email' : 'hidden'), lockout: r.lockout })
      })
      .catch((e) => {
        // A lost connection keeps the spinner and loads again when the connection returns.
        const text = failure(e, opts)
        if (text === null) return
        setLoadErr(text)
        notifyError(text)
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => { void load() }, [load, retryKey])

  const save = async () => {
    if (!captcha || !reg || !login || !limits || !twofa || !lockout) return
    setBusy(true)
    try {
      await api.post('/api/admin/security', {
        captcha: {
          provider: captcha.provider,
          site_key: captcha.site_key,
          // Omitted entirely when untouched, so saving the page never clears a secret the admin
          // cannot see and therefore cannot retype.
          ...(secret === null ? {} : { secret_key: secret }),
          login: captcha.login,
          forgot: captcha.forgot,
          register: captcha.register,
          trigger: captcha.trigger,
          fail_threshold: Number(captcha.fail_threshold) || 3,
        },
        registration: reg,
        login: { mode: login.mode, sso_only: login.sso_only },
        limits,
        twofa,
        recovery: { enabled: recovery === 'email', mode: recovery },
        lockout,
      })
      message.success(t('common.saved'))
      await load({ quiet: true })
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  // Loading, not "nothing here": this used to render null, so a slow link showed a blank panel
  // with no explanation and a failed load looked identical to a page with no settings on it.
  if (!captcha || !reg || !login || !limits || !twofa || !lockout) {
    return (
      <LoadGate loading={!loadErr} error={loadErr} onRetry={load}>
        {null}
      </LoadGate>
    )
  }
  const tokenProvider = captcha.provider !== 'image'
  const sections = [
    { key: 'login', label: t('security.loginTitle') },
    { key: 'captcha', label: t('security.captchaTitle') },
    { key: 'twofa', label: t('security.twofaTitle') },
    { key: 'recovery', label: t('security.recoveryTitle') },
    { key: 'registration', label: t('security.regTitle') },
    { key: 'lockout', label: t('security.lockoutTitle') },
    { key: 'limits', label: t('security.limitsTitle') },
  ]
  const discard = () => {
    if (!savedValues) return
    setCaptcha(savedValues.captcha)
    setReg(savedValues.registration)
    setLogin(savedValues.login)
    setLimits(savedValues.limits)
    setTwofa(savedValues.twofa)
    setRecovery(savedValues.recovery)
    setLockout(savedValues.lockout)
    setSecret(null)
  }

  return (
    <div>
      <ConfigProvider componentDisabled={busy}>
      <SettingsWorkspace sections={sections} active={section} onChange={setSection}>
      <SettingsPanel section="login">
      <Card title={t('security.loginTitle')}>
        <Row label={t('security.loginMode')} hint={t('security.loginModeHint')}>
          <Select
            style={{ width: 280 }}
            value={login.mode}
            onChange={(v) => setLogin({ ...login, mode: v })}
            options={[
              { value: 'dual', label: t('security.loginDual') },
              { value: 'sso_first', label: t('security.loginSSOFirst') },
              { value: 'sso_redirect', label: t('security.loginSSORedirect') },
              { value: 'local_only', label: t('security.loginLocalOnly') },
            ]}
          />
        </Row>
        <Row label={t('security.ssoOnly')} hint={t('security.ssoOnlyHint')}>
          <Switch checked={login.sso_only} onChange={(v) => setLogin({ ...login, sso_only: v })} />
        </Row>
        {!login.sso_available && (login.mode !== 'local_only' || login.sso_only) && (
          <Alert type="warning" showIcon title={t('security.noProviderWarning')} />
        )}
      </Card>
      </SettingsPanel>
      <SettingsPanel section="captcha">
      <Card title={t('security.captchaTitle')}>
        <Typography.Paragraph type="secondary">{t('security.captchaDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Row label={t('security.provider')} hint={t('security.providerHint')}>
            <Select
              value={captcha.provider}
              style={{ width: '100%' }}
              onChange={(v) => setCaptcha({ ...captcha, provider: v })}
              options={[
                { value: 'image', label: t('security.providerImage') },
                { value: 'turnstile', label: 'Cloudflare Turnstile' },
                { value: 'recaptcha', label: 'Google reCAPTCHA v2' },
                { value: 'hcaptcha', label: 'hCaptcha' },
              ]}
            />
          </Row>
          {tokenProvider && (
            <>
              <Alert type="info" showIcon title={t('security.tokenProviderNote')} />
              <Row label={t('security.siteKey')}>
                <Input value={captcha.site_key} onChange={(e) => setCaptcha({ ...captcha, site_key: e.target.value })} />
              </Row>
              <Row label={t('security.secretKey')} hint={t('security.secretKeyHint')}>
                <Input.Password
                  value={secret ?? ''}
                  placeholder={captcha.has_secret ? t('security.secretStored') : t('security.secretEmpty')}
                  onChange={(e) => setSecret(e.target.value)}
                />
              </Row>
            </>
          )}
          <Divider style={{ margin: '4px 0' }} />
          <Row label={t('security.onLogin')} hint={t('security.onLoginHint')}>
            <Switch checked={captcha.login} onChange={(v) => setCaptcha({ ...captcha, login: v })} />
          </Row>
          {captcha.login && (
            <>
              <Row label={t('security.trigger')}>
                <Select
                  value={captcha.trigger}
                  style={{ width: '100%' }}
                  onChange={(v) => setCaptcha({ ...captcha, trigger: v })}
                  options={[
                    { value: 'always', label: t('security.triggerAlways') },
                    { value: 'after_failures', label: t('security.triggerAfterFailures') },
                  ]}
                />
              </Row>
              {captcha.trigger === 'after_failures' && (
                <Row label={t('security.threshold')} hint={t('security.thresholdHint')}>
                  <InputNumber
                    min={1}
                    max={20}
                    value={Number(captcha.fail_threshold) || 3}
                    onChange={(v) => setCaptcha({ ...captcha, fail_threshold: String(v ?? 3) })}
                  />
                </Row>
              )}
            </>
          )}
          <Row label={t('security.onForgot')} hint={t('security.onForgotHint')}>
            <Switch checked={captcha.forgot} onChange={(v) => setCaptcha({ ...captcha, forgot: v })} />
          </Row>
          <Row label={t('security.onRegister')}>
            <Switch checked={captcha.register} onChange={(v) => setCaptcha({ ...captcha, register: v })} />
          </Row>
        </Space>
      </Card>
      </SettingsPanel>
      <SettingsPanel section="twofa">
      <Card title={t('security.twofaTitle')}>
        <Typography.Paragraph type="secondary">{t('security.twofaDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Row label={t('security.allowTOTP')} hint={t('security.allowTOTPHint')}>
            <Switch checked={twofa.totp_enroll} onChange={(v) => setTwofa({ ...twofa, totp_enroll: v })} />
          </Row>
          <Row label={t('security.allowPasskey')} hint={t('security.allowPasskeyHint')}>
            <Switch checked={twofa.passkey_enroll} onChange={(v) => setTwofa({ ...twofa, passkey_enroll: v })} />
          </Row>
          {/* The mandate. It sits with the methods because the two are one decision: a requirement
              with no method enabled is a wall nobody can climb, and the server refuses that pair. */}
          <Row label={t('security.requireStaff')} hint={t('security.requireStaffHint')}>
            <Switch checked={twofa.require_staff} onChange={(v) => setTwofa({ ...twofa, require_staff: v })} />
          </Row>
          {/* Said once, in the card rather than beside each switch: it is a property of both. */}
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('security.twofaLocalOnly')}</Typography.Text>
        </Space>
      </Card>
      </SettingsPanel>
      <SettingsPanel section="recovery">
      <Card title={t('security.recoveryTitle')}>
        <Typography.Paragraph type="secondary">{t('security.recoveryDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          {recovery === 'email' && !emailOK && <Alert type="error" showIcon title={t('security.recoveryNeedsEmail')} />}
          <Row label={t('security.recoveryEnabled')} hint={t('security.recoveryEnabledHint')}>
            <Radio.Group aria-label={t('security.recoveryEnabled')} className="rp-security-recovery-options" value={recovery} onChange={event => setRecovery(event.target.value)}>
              {['hidden', 'contact', 'email'].map(value => <Radio key={value} value={value}>
                <span className="rp-security-recovery-label"><span>{t(`security.recoveryMode.${value}`)}</span><Typography.Text type="secondary">{t(`security.recoveryModeHint.${value}`)}</Typography.Text></span>
              </Radio>)}
            </Radio.Group>
          </Row>
        </Space>
      </Card>
      </SettingsPanel>
      <SettingsPanel section="registration">
      <Card title={t('security.regTitle')}>
        <Typography.Paragraph type="secondary">{t('security.regDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          {reg.enabled && reg.require_verify && !emailOK && (
            <Alert type="error" showIcon title={t('security.regNeedsEmail')} />
          )}
          <Row label={t('security.regEnabled')}>
            <Switch checked={reg.enabled} onChange={(v) => setReg({ ...reg, enabled: v })} />
          </Row>
          <Row label={t('security.regVerify')} hint={t('security.regVerifyHint')}>
            <Switch checked={reg.require_verify} onChange={(v) => setReg({ ...reg, require_verify: v })} />
          </Row>
          <Row label={t('security.regDomains')} hint={t('security.regDomainsHint')}>
            <Input
              value={reg.domains}
              placeholder="example.com, corp.example"
              onChange={(e) => setReg({ ...reg, domains: e.target.value })}
            />
          </Row>
          <Row label={t('security.regGroup')} hint={t('security.regGroupHint')}>
            <OrgUnitTreeSelect
              groups={groups}
              includeDefault
              defaultLabel={t('users.defaultGroupTag')}
              value={reg.default_group ? Number(reg.default_group) : ''}
              onChange={(v) => setReg({ ...reg, default_group: v === undefined || v === '' ? '' : String(v) })}
              extraOptions={[{ value: '', label: t('security.regGroupNone') }]}
            />
          </Row>
          <Row label={t('security.regExpiry')} hint={t('security.regExpiryHint')}>
            <InputNumber
              min={0}
              max={3650}
              value={Number(reg.expiry_days) || 0}
              onChange={(v) => setReg({ ...reg, expiry_days: v ? String(v) : '' })}
            />
          </Row>
        </Space>
      </Card>
      </SettingsPanel>
      <SettingsPanel section="lockout">
      {/* The lockout sits with the ceilings because that is what it extends: it is the failure
          ceiling below, held for longer than the window it was reached in. It is off by default —
          the window alone is what every deployment had before this existed. */}
      <Card title={t('security.lockoutTitle')}>
        <Typography.Paragraph type="secondary">{t('security.lockoutDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Row label={t('security.lockoutEnabled')} hint={t('security.lockoutEnabledHint')}>
            <Switch checked={lockout.enabled} onChange={(v) => setLockout({ ...lockout, enabled: v })} />
          </Row>
          {lockout.enabled && (
            <>
              <Row label={t('security.lockoutDuration')} hint={t('security.lockoutDurationHint')}>
                <CompactNumberInput
                  min={1}
                  max={7 * 24 * 60}
                  value={lockout.duration_min}
                  onChange={(v) => setLockout({ ...lockout, duration_min: v || 1 })}
                  after={t('security.minutes')}
                />
              </Row>
              <Row label={t('security.lockoutScope')} hint={t('security.lockoutScopeHint')}>
                <Select
                  value={lockout.scope}
                  style={{ width: '100%' }}
                  onChange={(v) => setLockout({ ...lockout, scope: v })}
                  options={[
                    { value: 'ip_account', label: t('security.lockoutScopeIPAccount') },
                    { value: 'ip', label: t('security.lockoutScopeIP') },
                    { value: 'account', label: t('security.lockoutScopeAccount') },
                  ]}
                />
              </Row>
              {/* The one scope that can refuse a correct password. It is not hidden — it is a
                  deliberate policy an operator may want — but it has to be labelled as what it is. */}
              {lockout.scope === 'account' && (
                <Alert type="warning" showIcon title={t('security.lockoutAccountWarning')} />
              )}
            </>
          )}
        </Space>
      </Card>
      </SettingsPanel>
      <SettingsPanel section="limits">
      {/* Three ceilings that were compiled in until now. They sit with the login policy because
          that is what they are: how long being signed in lasts, and how hard someone may knock. */}
      <Card title={t('security.limitsTitle')}>
        <Typography.Paragraph type="secondary">{t('security.limitsDesc')}</Typography.Paragraph>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Row label={t('security.sessionTTL')} hint={t('security.sessionTTLHint')}>
            <CompactNumberInput
              min={1}
              max={24 * 365}
              value={limits.session_ttl_hours}
              onChange={(v) => setLimits({ ...limits, session_ttl_hours: v || 1 })}
              after={t('security.hours')}
            />
          </Row>
          <Row label={t('security.loginFailMax')} hint={t('security.loginFailMaxHint')}>
            <CompactNumberInput
              min={1}
              max={1000}
              value={limits.login_fail_max}
              onChange={(v) => setLimits({ ...limits, login_fail_max: v || 1 })}
              after={t('security.times')}
            />
          </Row>
          <Row label={t('security.loginFailWindow')} hint={t('security.loginFailWindowHint')}>
            <CompactNumberInput
              min={1}
              max={24 * 60}
              value={limits.login_fail_window_min}
              onChange={(v) => setLimits({ ...limits, login_fail_window_min: v || 1 })}
              after={t('security.minutes')}
            />
          </Row>
          <Row label={t('security.apiRate')} hint={t('security.apiRateHint')}>
            <CompactNumberInput
              min={0}
              max={100000}
              value={limits.apiv1_rate_per_min}
              onChange={(v) => setLimits({ ...limits, apiv1_rate_per_min: v ?? 0 })}
              after={t('security.perMin')}
            />
          </Row>
          <Typography.Title level={5}>{t('security.forecastLimits')}</Typography.Title>
          {([
            ['forecast_slots_official', 'security.forecastSlotsOfficial', 'security.forecastSlotsOfficialHint', 1, 8, 'security.slots'],
            ['forecast_slots_explore', 'security.forecastSlotsExplore', 'security.forecastSlotsExploreHint', 0, 8, 'security.slots'],
            ['forecast_wait_sec', 'security.forecastWait', 'security.forecastWaitHint', 1, 60, 'security.seconds'],
            ['forecast_custom_per_min', 'security.forecastCustomRate', 'security.forecastCustomRateHint', 0, 600, 'security.perMin'],
            ['forecast_members_per_min', 'security.forecastMembersRate', 'security.forecastMembersRateHint', 0, 600, 'security.perMin'],
          ] as const).map(([key, label, hint, min, max, unit]) => (
            <Row key={key} label={t(label)} hint={t(hint)}>
              <CompactNumberInput
                aria-label={t(label)}
                min={min}
                max={max}
                value={limits[key]}
                onChange={(v) => setLimits({ ...limits, [key]: v ?? min })}
                after={t(unit)}
              />
            </Row>
          ))}
          <Typography.Text type="secondary">
            <Link to="/manage/shares?scope=global&tab=policy">{t('security.shareLimitsLink')}</Link>
          </Typography.Text>
        </Space>
      </Card>
      </SettingsPanel>
      </SettingsWorkspace>
      </ConfigProvider>
      <SettingsSaveBar dirty={dirty} saving={busy} onSave={save} onDiscard={discard} />
    </div>
  )
}

function Row({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div>
      <Typography.Text strong>{label}</Typography.Text>
      <div style={{ marginTop: 6 }}>{children}</div>
      {hint && (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {hint}
        </Typography.Text>
      )}
    </div>
  )
}
