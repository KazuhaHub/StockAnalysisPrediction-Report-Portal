import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { Alert, Button, Card, Input, Result, Space, Typography } from 'antd'
import { LockOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'
import Markdown from '../components/Markdown'
import { LoadingPlaceholder } from '../components/LoadGate'
import { MermaidCacheContext } from '../lib/mermaidCacheContext'
import type { SharedReport } from '../api/shares'

// The page a share link opens (ADR 0049). It is mounted as its own root beside the application, outside
// the providers that call /api/site and /api/me, and it makes exactly one kind of request: POST
// /api/share/open. It talks to the server with a plain fetch rather than the API client, because the
// client reports lost sessions and connection state to the rest of the application, and this page has
// none. Charts are rendered but never handed to the session-only chart cache.

const TOKEN_KEY = 'rp-share-token'

// The shape the server issues: 32 random bytes as raw base64url, 43 characters (validShareTokenShape in
// the Go handlers). Any other fragment is an in-page anchor (a footnote, a heading) and not a token.
const TOKEN_SHAPE = /^[A-Za-z0-9_-]{43}$/
const fragmentToken = () => {
  const fragment = window.location.hash.replace(/^#/, '').trim()
  return TOKEN_SHAPE.test(fragment) ? fragment : ''
}

/**
 * Moves the token out of the address bar. The link is `/s#<token>`: a fragment never reaches a server,
 * and the page keeps it for the life of the tab in sessionStorage and replaces the address with a bare
 * `/s`, so it is not left in the browser's history and a reload still works.
 */
export function takeShareToken(): string {
  const fragment = fragmentToken()
  if (fragment) {
    try { sessionStorage.setItem(TOKEN_KEY, fragment) } catch { /* storage may be blocked: the token is then used once */ }
    window.history.replaceState(null, '', '/s')
    return fragment
  }
  try { return sessionStorage.getItem(TOKEN_KEY) ?? '' } catch { return '' }
}

type View =
  | { kind: 'loading' }
  | { kind: 'ready'; report: SharedReport; openedAt: Date }
  | { kind: 'passcode'; invalid: boolean }
  | { kind: 'locked'; until: Date | null }
  | { kind: 'unavailable' }
  | { kind: 'busy' }
  | { kind: 'failed' }

async function openShare(token: string, passcode?: string): Promise<View> {
  let res: Response
  try {
    res = await fetch('/api/share/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      // No cookie and no referrer: the answer is the same for everyone, and nothing here is theirs.
      credentials: 'omit',
      referrerPolicy: 'no-referrer',
      cache: 'no-store',
      body: JSON.stringify(passcode === undefined ? { token } : { token, passcode }),
    })
  } catch {
    return { kind: 'failed' }
  }
  let body: { code?: string } & Partial<SharedReport> = {}
  try { body = await res.json() } catch { /* an unreadable body is judged by its status */ }
  if (res.ok) return { kind: 'ready', report: body as SharedReport, openedAt: new Date() }
  if (res.status === 404) return { kind: 'unavailable' }
  if (body.code === 'passcode_required') return { kind: 'passcode', invalid: false }
  if (body.code === 'passcode_invalid') return { kind: 'passcode', invalid: true }
  if (body.code === 'passcode_locked') {
    const seconds = Number(res.headers.get('Retry-After'))
    return { kind: 'locked', until: Number.isFinite(seconds) && seconds > 0 ? new Date(Date.now() + seconds * 1000) : null }
  }
  if (res.status === 429) return { kind: 'busy' }
  return { kind: 'failed' }
}

export default function SharedReportPage() {
  const { t } = useTranslation()
  const [view, setView] = useState<View>({ kind: 'loading' })
  const [passcode, setPasscode] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const token = useRef<string | null>(null)
  const started = useRef(false)
  const request = useRef(0)

  const open = useCallback(async (code?: string) => {
    if (!token.current) {
      setView({ kind: 'unavailable' })
      return
    }
    const seq = ++request.current
    setSubmitting(true)
    const next = await openShare(token.current, code)
    if (seq !== request.current) return // a newer link was opened meanwhile; this answer is for the old one
    setSubmitting(false)
    setView(next)
  }, [])

  useEffect(() => {
    // Once per mount: a second effect run (StrictMode) must not read the address again or ask twice.
    if (started.current) return
    started.current = true
    token.current = takeShareToken()
    void open()
  }, [open])

  useEffect(() => {
    // A second link pasted into this tab changes only the fragment, which loads nothing: start over with
    // the new token, or the old report would stay on screen under the new address.
    const onHash = () => {
      // Not a token: an in-page anchor. Leave the address and the page alone so the browser can scroll.
      if (!fragmentToken()) return
      token.current = takeShareToken()
      setPasscode('')
      setView({ kind: 'loading' })
      void open()
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [open])

  useEffect(() => {
    if (view.kind === 'ready' && view.report.title) document.title = view.report.title
  }, [view])

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (passcode && !submitting) void open(passcode)
  }

  return (
    <MermaidCacheContext.Provider value={false}>
      <main className="rp-share-page">
        {view.kind === 'loading' && <LoadingPlaceholder minHeight="60vh" />}
        {view.kind === 'unavailable' && (
          <Result status="404" title={t('share.page.unavailableTitle')} subTitle={t('share.page.unavailableBody')} />
        )}
        {view.kind === 'failed' && (
          <Result status="warning" title={t('share.page.failedTitle')} subTitle={t('share.page.failedBody')}
            extra={<Button onClick={() => void open(passcode || undefined)}>{t('common.retry')}</Button>} />
        )}
        {view.kind === 'busy' && <Result status="warning" title={t('share.page.busyTitle')} subTitle={t('share.page.busyBody')} />}
        {view.kind === 'locked' && (
          <Result status="warning" icon={<LockOutlined />} title={t('share.page.lockedTitle')}
            subTitle={view.until ? t('share.page.lockedUntil', { time: dayjs(view.until).format('HH:mm') }) : t('share.page.lockedLater')} />
        )}
        {view.kind === 'passcode' && (
          <Card className="rp-share-passcode">
            <form onSubmit={submit}>
              <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                <Typography.Title level={4} style={{ margin: 0 }}>{t('share.page.passcodeTitle')}</Typography.Title>
                <Typography.Text type="secondary">{t('share.page.passcodeBody')}</Typography.Text>
                {view.invalid && <Alert type="error" showIcon title={t('share.page.passcodeInvalid')} />}
                <Input.Password autoFocus autoComplete="off" aria-label={t('share.passcode')} value={passcode}
                  onChange={(e) => setPasscode(e.target.value)} />
                <Button type="primary" htmlType="submit" loading={submitting} disabled={!passcode}>{t('share.page.passcodeOpen')}</Button>
              </Space>
            </form>
          </Card>
        )}
        {view.kind === 'ready' && <SharedBody report={view.report} openedAt={view.openedAt} />}
      </main>
    </MermaidCacheContext.Provider>
  )
}

function SharedBody({ report, openedAt }: { report: SharedReport; openedAt: Date }) {
  const { t } = useTranslation()
  const sharer = report.shared_by || t('share.page.sharedByColleague')
  const opened = dayjs(openedAt).format('YYYY-MM-DD HH:mm')
  const mark = `${sharer} · #${report.share_id} · ${opened}`
  const subject = [report.name, report.symbol].filter(Boolean).join(' ')
  return (
    <>
      <div className="rp-share-watermark" aria-hidden>
        {Array.from({ length: 60 }, (_, i) => <span key={i}>{mark}</span>)}
      </div>
      <Card className="rp-doc-card" title={report.title}>
        <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
          {[subject, report.date, report.version_label].filter(Boolean).join(' · ')}
        </Typography.Paragraph>
        <Markdown md={report.body} />
      </Card>
      <Typography.Paragraph type="secondary" className="rp-share-foot">
        {report.shared_by ? t('share.page.sharedBy', { name: report.shared_by }) : sharer}
        {' · '}
        {report.expires_at ? t('share.page.expires', { time: dayjs(report.expires_at).format('YYYY-MM-DD HH:mm') }) : t('share.page.noExpiry')}
        {' · '}
        {t('share.page.watermark', { id: report.share_id, time: opened })}
      </Typography.Paragraph>
    </>
  )
}
