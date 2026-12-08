import { useCallback, useEffect, useRef, useState } from 'react'
import { Alert, Button, Card, Radio, Result, Space, Typography } from 'antd'
import { useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, ApiError } from '../api/client'
import { useAuth } from '../auth'
import type { McpTokenLevel } from '../api/mcp'
import type { OAuthDecisionResult, OAuthRequestInfo } from '../api/oauth'
import LoadGate from '../components/LoadGate'
import ProofModal, { takeStepUpResume } from '../components/StepUpModal'
import { hardNavigate } from '../lib/hardNavigate'
import { mcpErrText } from '../lib/mcp'
import { useLoadFailure } from '../lib/useOnReconnect'

// The page an MCP client sends a person to (ADR 0050, phase 3): who is asking, what it may do, and Allow or
// Deny. It is written for someone who has never heard of OAuth: the app's name, where it will be sent back
// to (so a name an app made up for itself can be checked against its address), the level in plain words and
// how long it stays connected.
//
// The page only ever acts on a request the server holds (the `request` in the address); the app, the
// redirect and the code challenge are the server's, never taken from this page's own address.
const RESUME = 'oauth-consent'
const LEVEL_KEY = 'rp_oauth_level'

const keepLevel = (level: string) => {
  try { sessionStorage.setItem(LEVEL_KEY, level) } catch { /* the trip still works; it just will not resume itself */ }
}
const takeLevel = (): McpTokenLevel | '' => {
  try {
    const v = sessionStorage.getItem(LEVEL_KEY)
    sessionStorage.removeItem(LEVEL_KEY)
    return v === 'read' || v === 'account' ? v : ''
  } catch { return '' }
}

export default function OAuthConsentPage() {
  const { t } = useTranslation()
  const { user, totpEnabled } = useAuth()
  const [params] = useSearchParams()
  const request = params.get('request') ?? ''
  const errorCode = params.get('error') ?? ''
  const { failure, retryKey } = useLoadFailure()
  const [info, setInfo] = useState<OAuthRequestInfo | null>(null)
  const [error, setError] = useState('')
  const [gone, setGone] = useState(false)
  // The unit does not allow OAuth: the page says so instead of offering an approval the server would refuse.
  const [methodOff, setMethodOff] = useState(false)
  const [loading, setLoading] = useState(!!request)
  const [level, setLevel] = useState<McpTokenLevel | ''>('')
  const [busy, setBusy] = useState(false)
  const [leaving, setLeaving] = useState(false)
  const [proofOpen, setProofOpen] = useState(false)
  const [actionError, setActionError] = useState('')

  const load = useCallback(async () => {
    if (!request) return
    try {
      const r = await api.get<OAuthRequestInfo>(`/api/oauth/requests/${encodeURIComponent(request)}`)
      setInfo(r)
      setLevel(r.default_level)
      setError('')
      setLoading(false)
    } catch (e) {
      const status = e instanceof ApiError ? e.status : 0
      if (status === 410) { setGone(true); setLoading(false); return }
      if (e instanceof ApiError && e.code === 'mcp_oauth_method_off') { setMethodOff(true); setLoading(false); return }
      const text = failure(e)
      if (text !== null) { setError(text); setLoading(false) }
    }
  }, [request, failure])
  useEffect(() => { void load() }, [load, retryKey])

  // Resolves to 'proof' when a recent sign-in was not enough and the person has to re-prove.
  const decide = useCallback(async (allow: boolean, proof: string, chosen: McpTokenLevel | '', fresh = false): Promise<'done' | 'proof' | 'failed'> => {
    setBusy(true)
    setActionError('')
    try {
      const url = `/api/oauth/requests/${encodeURIComponent(request)}/decision`
      const r = allow && !fresh
        ? await api.stepUp<OAuthDecisionResult>('POST', url, proof, { allow: true, level: chosen })
        : await api.post<OAuthDecisionResult>(url, allow ? { allow: true, level: chosen } : { allow: false })
      setLeaving(true)
      hardNavigate(r.redirect)
      return 'done'
    } catch (e) {
      const status = e instanceof ApiError ? e.status : 0
      setBusy(false)
      // The server judged the sign-in too old: that is the password prompt's cue, not an error to show.
      if (fresh && status === 403 && e instanceof ApiError && !e.code) return 'proof'
      if (status === 410) setGone(true)
      else setActionError(mcpErrText(e, t))
      return 'failed'
    }
  }, [request, t])

  // Allow: a sign-in from the last few minutes is the proof; otherwise ask for it.
  const allow = async () => {
    keepLevel(level)
    if (info?.recent_signin && (await decide(true, '', level, true)) !== 'proof') { takeLevel(); return }
    setProofOpen(true)
  }

  // The far side of a trip to the identity provider to re-prove: finish the approval that was interrupted.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current || !info) return
    resumed.current = true
    if (takeStepUpResume(RESUME) !== RESUME) { takeLevel(); return }
    const kept = takeLevel()
    if (kept && info.allowed_levels.includes(kept)) void decide(true, '', kept)
  }, [info, decide])

  if (!request) {
    const known = errorCode === 'invalid_client' || errorCode === 'invalid_redirect'
    return (
      <Shell>
        <Result status="warning" title={t(errorCode ? 'oauth.consent.errTitle' : 'oauth.consent.noRequest')}
          subTitle={errorCode ? t(`oauth.consent.err.${known ? errorCode : 'other'}`) : undefined} />
      </Shell>
    )
  }
  if (methodOff) {
    // The app is still waiting for an answer: the button sends it the refusal, as Deny does.
    return (
      <Shell>
        <Result status="warning" title={t('oauth.consent.errTitle')} subTitle={t('oauth.consent.err.oauth_not_allowed')}
          extra={<Button type="primary" loading={busy || leaving} onClick={() => void decide(false, '', '')}>{t('oauth.consent.backToApp')}</Button>} />
      </Shell>
    )
  }
  if (gone) {
    return <Shell><Result status="warning" title={t('oauth.consent.expiredTitle')} subTitle={t('oauth.consent.expired')} /></Shell>
  }

  const blocked = info && (!info.enabled || info.allowed_levels.length === 0)
  const days = info?.lifetime_days ?? 0
  const redirectText = info
    ? t(`oauth.consent.sendBack.${info.redirect.kind || 'web'}`, { host: info.redirect.host })
    : ''

  return (
    <Shell>
      <LoadGate loading={loading} error={error} onRetry={() => void load()} minHeight={200} title={t('oauth.consent.loadFailed')}>
        {info && (
          <Card>
            <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
              <Typography.Title level={4} style={{ margin: 0 }}>{t('oauth.consent.title', { name: info.client.name })}</Typography.Title>
              <Typography.Paragraph style={{ margin: 0 }}>{t('oauth.consent.intro', { name: info.client.name, user })}</Typography.Paragraph>
              <Typography.Text type="secondary">{t('oauth.consent.unverified')}</Typography.Text>
              <Typography.Text>{redirectText}</Typography.Text>

              {!info.enabled && <Alert type="warning" showIcon title={t('oauth.consent.offPortal')} />}
              {info.enabled && info.allowed_levels.length === 0 && <Alert type="warning" showIcon title={t('oauth.consent.offOU')} />}

              {!blocked && (
                <>
                  <div>
                    <Typography.Text strong>{t('oauth.consent.levelLabel')}</Typography.Text>
                    <Radio.Group
                      value={level}
                      onChange={(e) => setLevel(e.target.value as McpTokenLevel)}
                      disabled={busy}
                      style={{ display: 'block', marginTop: 8 }}
                    >
                      <Space orientation="vertical">
                        {info.allowed_levels.map((l) => (
                          <Radio key={l} value={l}>{t(`oauth.consent.level.${l}`)}</Radio>
                        ))}
                      </Space>
                    </Radio.Group>
                  </div>
                  <Typography.Text type="secondary">{days === 0 ? t('oauth.consent.staysForever') : t('oauth.consent.stays', { count: days })}</Typography.Text>
                  <Typography.Text type="secondary">
                    {t('oauth.consent.revokeHint')}{' '}
                    {/* A new tab, so the pending approval on this page is not lost. */}
                    <Typography.Link href="/connect?tab=manage" target="_blank" rel="noopener noreferrer">
                      {[t('nav.workbench'), t('connect.navTitle'), t('connect.tab.manage')].join(' › ')}
                    </Typography.Link>
                  </Typography.Text>
                </>
              )}
              {actionError && <Alert type="error" showIcon title={actionError} />}
              {leaving && <Typography.Text type="secondary">{t('oauth.consent.returning')}</Typography.Text>}
              <Space wrap>
                {!blocked && (
                  <Button type="primary" loading={busy} disabled={!level || busy} onClick={() => void allow()}>
                    {t('oauth.consent.allow')}
                  </Button>
                )}
                <Button disabled={busy} onClick={() => void decide(false, '', '')}>{t('oauth.consent.deny')}</Button>
              </Space>
            </Space>
          </Card>
        )}
      </LoadGate>
      <ProofModal
        open={proofOpen}
        totpEnabled={totpEnabled}
        resume={RESUME}
        onCancel={() => { setProofOpen(false); takeLevel() }}
        onSubmit={async (proof) => { setProofOpen(false); takeLevel(); await decide(true, proof, level) }}
      />
    </Shell>
  )
}

function Shell({ children }: { children: React.ReactNode }) {
  return <div style={{ maxWidth: 560, margin: '24px auto', padding: '0 12px' }}>{children}</div>
}
