import { useCallback, useEffect, useRef, useState } from 'react'
import { Alert, Button, Card, Checkbox, Radio, Result, Space, Tooltip, Typography } from 'antd'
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
import { defaultScopesFor, expandScopes, gridFromScopes, sameScopes, scopeSentence, scopesFromGrid } from '../lib/scopes'
import { useScopes } from '../lib/useScopes'

// The page an MCP client sends a person to (ADR 0050, phase 3): who is asking, what it may do, and Allow or
// Deny. It is written for someone who has never heard of OAuth: the app's name, where it will be sent back
// to (so a name an app made up for itself can be checked against its address), the level in plain words and
// how long it stays connected.
//
// The page only ever acts on a request the server holds (the `request` in the address); the app, the
// redirect and the code challenge are the server's, never taken from this page's own address.
const RESUME = 'oauth-consent'
const LEVEL_KEY = 'rp_oauth_level'

// The choice is kept across the trip to an identity provider: the level and, when the boxes were changed, the
// scopes left ticked. Never a secret.
const SCOPES_KEY = 'rp_oauth_scopes'
const keepLevel = (level: string, scopes: string[] | null = null) => {
  try {
    sessionStorage.setItem(LEVEL_KEY, level)
    if (scopes) sessionStorage.setItem(SCOPES_KEY, JSON.stringify(scopes)); else sessionStorage.removeItem(SCOPES_KEY)
  } catch { /* the trip still works; it just will not resume itself */ }
}
const takeLevel = (): McpTokenLevel | '' => {
  try {
    const v = sessionStorage.getItem(LEVEL_KEY)
    sessionStorage.removeItem(LEVEL_KEY)
    return v === 'read' || v === 'account' ? v : ''
  } catch { return '' }
}
const takeScopes = (): string[] | null => {
  try {
    const raw = sessionStorage.getItem(SCOPES_KEY)
    sessionStorage.removeItem(SCOPES_KEY)
    const v = raw ? JSON.parse(raw) : null
    return Array.isArray(v) && v.every((x) => typeof x === 'string') ? v : null
  } catch { return null }
}

const isRead = (scope: string) => scope.endsWith(':read')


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
  // The scopes ticked. Empty and unlisted when the server sent none (an older server): the level then stands alone.
  const [ticked, setTicked] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [leaving, setLeaving] = useState(false)
  const [proofOpen, setProofOpen] = useState(false)
  const [actionError, setActionError] = useState('')
  const registry = useScopes(!!request).info

  const load = useCallback(async () => {
    if (!request) return
    try {
      const r = await api.get<OAuthRequestInfo>(`/api/oauth/requests/${encodeURIComponent(request)}`)
      setInfo(r)
      setLevel(r.default_level)
      setTicked(r.default_scopes ?? [])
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
  const decide = useCallback(async (allow: boolean, proof: string, chosen: McpTokenLevel | '', fresh = false, scopes: string[] | null = null): Promise<'done' | 'proof' | 'failed'> => {
    setBusy(true)
    setActionError('')
    try {
      const url = `/api/oauth/requests/${encodeURIComponent(request)}/decision`
      // A client that named scopes is approved by scopes alone; otherwise the level stands, with scopes only when
      // the person changed the boxes.
      const body = { allow: true, ...(info?.scopes_named ? {} : { level: chosen }), ...(scopes ? { scopes } : {}) }
      const r = allow && !fresh
        ? await api.stepUp<OAuthDecisionResult>('POST', url, proof, body)
        : await api.post<OAuthDecisionResult>(url, allow ? body : { allow: false })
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
  }, [request, t, info])

  // Allow: a sign-in from the last few minutes is the proof; otherwise ask for it.
  const allow = async () => {
    keepLevel(level, grant)
    if (info?.recent_signin && (await decide(true, '', level, true, grant)) !== 'proof') { takeLevel(); takeScopes(); return }
    setProofOpen(true)
  }

  // The far side of a trip to the identity provider to re-prove: finish the approval that was interrupted.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current || !info) return
    resumed.current = true
    if (takeStepUpResume(RESUME) !== RESUME) { takeLevel(); takeScopes(); return }
    const kept = takeLevel()
    const keptScopes = takeScopes()
    if (kept && info.allowed_levels.includes(kept)) void decide(true, '', kept, false, keptScopes)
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

  // The scopes the form lists: what the client named, or everything the account may grant when it named none.
  const named = !!info?.scopes_named
  const listed = info ? expandScopes(named ? (info.requested_scopes ?? []) : (info.allowed_scopes ?? [])) : []
  const allowedSet = new Set(info?.allowed_scopes ?? [])
  // What the backend issues at a level when no grant is named: GET /api/scopes carries it. The page holds no
  // default of its own, so what is ticked is what the approval gets.
  const levelDefault = (l: McpTokenLevel | ''): string[] => {
    if (!info) return []
    if (l === info.default_level) return info.default_scopes ?? []
    if (registry && l) return defaultScopesFor(registry, l)
    return (info.allowed_scopes ?? []).filter((s) => l === 'account' || isRead(s))
  }
  // The scopes to send: always for a named request, otherwise only once the person changed what is ticked.
  const grant: string[] | null = listed.length === 0 ? null
    : named || !sameScopes(ticked, levelDefault(level)) ? scopesFromGrid(gridFromScopes(ticked)) : null
  const toggle = (scope: string, on: boolean) => {
    const [name, lvl] = [scope.slice(0, scope.lastIndexOf(':')), scope.slice(scope.lastIndexOf(':') + 1)]
    setTicked((cur) => {
      const next = new Set(cur)
      if (on) { next.add(scope); if (lvl === 'write') next.add(`${name}:read`) }
      else { next.delete(scope); if (lvl === 'read') next.delete(`${name}:write`) }
      return [...next]
    })
  }
  const chooseLevel = (l: McpTokenLevel) => { setLevel(l); if (listed.length > 0 && !named) setTicked(levelDefault(l)) }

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
                  {!named && <div>
                    <Typography.Text strong>{t('oauth.consent.levelLabel')}</Typography.Text>
                    <Radio.Group
                      value={level}
                      onChange={(e) => chooseLevel(e.target.value as McpTokenLevel)}
                      disabled={busy}
                      style={{ display: 'block', marginTop: 8 }}
                    >
                      <Space orientation="vertical">
                        {info.allowed_levels.map((l) => (
                          <Radio key={l} value={l}>{t(`oauth.consent.level.${l}`)}</Radio>
                        ))}
                      </Space>
                    </Radio.Group>
                  </div>}
                  {listed.length > 0 && (
                    <div>
                      <Typography.Text strong>{t('oauth.consent.scopesLabel')}</Typography.Text>
                      <Typography.Paragraph type="secondary" style={{ margin: '4px 0 8px' }}>{t(named ? 'oauth.consent.scopesNamed' : 'oauth.consent.scopesHint')}</Typography.Paragraph>
                      <Space orientation="vertical" size={4}>
                        {listed.map((scope) => {
                          const lvl = scope.slice(scope.lastIndexOf(':') + 1)
                          const lacking = !allowedSet.has(scope)
                          const overLevel = !named && lvl === 'write' && level === 'read'
                          const reason = lacking ? 'scopes.reason.account' : overLevel ? 'scopes.reason.level' : ''
                          return (
                            <Tooltip key={scope} title={reason ? t(reason) : undefined}>
                              <span>
                                <Checkbox checked={ticked.includes(scope) && !lacking} disabled={busy || lacking || overLevel} onChange={(e) => toggle(scope, e.target.checked)}>
                                  {scopeSentence(t, scope)}
                                </Checkbox>
                              </span>
                            </Tooltip>
                          )
                        })}
                      </Space>
                    </div>
                  )}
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
                  <Button type="primary" loading={busy} disabled={!level || busy || (listed.length > 0 && ticked.filter((x) => allowedSet.has(x)).length === 0)} onClick={() => void allow()}>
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
        onCancel={() => { setProofOpen(false); takeLevel(); takeScopes() }}
        onSubmit={async (proof) => { setProofOpen(false); takeLevel(); takeScopes(); await decide(true, proof, level, false, grant) }}
      />
    </Shell>
  )
}

function Shell({ children }: { children: React.ReactNode }) {
  return <div style={{ maxWidth: 560, margin: '24px auto', padding: '0 12px' }}>{children}</div>
}
