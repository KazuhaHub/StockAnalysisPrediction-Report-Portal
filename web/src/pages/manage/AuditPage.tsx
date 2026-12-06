import { Fragment, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { auditTime } from '../../lib/auditTime'
import { formatRegion } from '../../lib/geo'
import {
  Alert,
  Button,
  Card,
  Collapse,
  Empty,
  Grid,
  Input,
  Pagination,
  Select,
  Space,
  Spin,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd'
import type { SelectProps } from 'antd'
import AuditFilterPanel from './AuditFilterPanel'
import AuditTimeRange from './AuditTimeRange'
import AuditSourceSwitch from './AuditSourceSwitch'
import { auditExportInput, auditQueryParams, auditSourceOf, type AuditCondition, type AuditRange, type AuditSource } from '../../lib/auditQuery'
import type { ColumnsType } from 'antd/es/table'
import { useTableView } from '../../components/TableView'
import { ExportOutlined, RightOutlined, SearchOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { api } from '../../api/client'
import { auditDetail, headline, listSeparator, type ChangeMember, type DetailPart } from '../../lib/auditDetail'
import type { AuditEntry, AuditResp } from '../../api/types'
import { clickable } from '../../lib/clickable'
import { auditFilterToTree, exportLink } from '../../lib/exportFilter'
import { clientInfoFromDetail, clientLabel } from '../../lib/clientInfo'
import { useLoadFailure } from '../../lib/useOnReconnect'
import type { Translate } from '../../lib/translate'

// The translate function the detail helpers take: the app's shared shape of i18next's t().
type TFunc = Translate

// Actions recorded BEFORE anybody has authenticated.
//
// An empty actor means two different things, and the column must not fold them together. A token
// holder has no username — that really is a machine. A refused sign-in has no actor at all: nobody
// authenticated, so there is nobody to name, and the account that was TRIED is the only name the row
// carries. Printing "API token" for the second asserts a caller that never existed, and it buries
// the one thing an operator scanning for attacks is looking for — which account somebody tried.
const PRE_AUTH_ACTIONS = new Set(['auth.login_failed', 'auth.lockout'])

function actorOf(r: AuditEntry, t: TFunc): string {
  if (r.actor) return r.actor
  // The attempted account, which the server records as the target for exactly this reason: an
  // account's timeline is one target filter whether the actor was its holder or nobody.
  if (PRE_AUTH_ACTIONS.has(r.action)) return r.target_id || '—'
  try {
    const detail: unknown = JSON.parse(r.detail)
    if (detail && typeof detail === 'object' && 'token_name' in detail &&
        typeof detail.token_name === 'string' && detail.token_name.trim()) return detail.token_name
  } catch { /* Older records may have plain-text details. */ }
  return t('audit.machine')
}

// What a row is about. A share link's row leads to that link's drawer on the Share links page, where its
// history and actions are; every other object is plain text, as before.
function TargetLabel({ r, t }: { r: AuditEntry; t: TFunction }) {
  const label = `${t(`audit.t.${r.target_type}`, r.target_type)} ${r.target_id}`
  if (r.target_type !== 'share' || !r.target_id) return <>{label}</>
  return (
    <Link to={`/manage/shares?share=${encodeURIComponent(r.target_id)}`} onClick={(e) => e.stopPropagation()}>
      {label}
    </Link>
  )
}

function ClientSummaryLine({ detail, fontSize, t }: { detail: string; fontSize: number; t: TFunc }) {
  const client = clientInfoFromDetail(detail)
  const summary = clientLabel(client, client?.device_type ? t(`loginActivity.deviceType.${client.device_type}`) : '')
  if (!summary) return null
  return <Typography.Text type="secondary" style={{ fontSize }}>{summary}</Typography.Text>
}

// A pair of fields that is one change. Read as two fields it has to be diffed by eye — and the
// server stores them in a map, so they arrive alphabetically and "after" comes first.
//
// The direction is a WORD, not a sign. Every admin console worth copying labels it — Google's admin
// log pairs "Old value"/"New value", Entra names the modified property's old and new values — and a
// bare "+extuser" leaves the reader to work out both what changed and which way. The member's kind
// is named with it, because dropping the store's `u:`/`g:` prefix otherwise throws away the only
// thing that said whether "ext-demo" was an account or a unit.
function Change({ part, t }: { part: Extract<DetailPart, { kind: 'change' }>; t: TFunc }) {
  const members = (list: ChangeMember[]) =>
    list.map((m) => (m.type ? `${t(`audit.t.${m.type}`)} ${m.name}` : m.name)).join(listSeparator)
  const groups: ReactNode[] = []
  // Whether either direction was reported. Tracked separately from the group list, because the
  // label is a group too — testing the list for emptiness swallowed the two VALUES of every scalar
  // change and left a bare field label on the line.
  let diffed = false
  if (part.added.length) {
    diffed = true
    groups.push(
      <span>
        <span className="rp-audit-detail__add">{t('audit.diff.added')}</span> {members(part.added)}
      </span>,
    )
  }
  if (part.removed.length) {
    diffed = true
    groups.push(
      <span>
        <span className="rp-audit-detail__del">{t('audit.diff.removed')}</span> {members(part.removed)}
      </span>,
    )
  }
  // Sides that are not lists have no membership to report, so the change is the two values.
  if (!diffed) groups.push(<span>{`${part.from} → ${part.to}`}</span>)
  return (
    <>
      {/* The label names the change, so it is a PREFIX of the line rather than another thing on it —
          "label · was → is" reads as two facts where there is one. */}
      {part.key ? (
        <>
          <code>{part.key}</code>{' '}
        </>
      ) : null}
      {groups.map((g, i) => (
        <Fragment key={i}>
          {i > 0 && ' · '}
          {g}
        </Fragment>
      ))}
    </>
  )
}

// A detail is rendered as parts, not as one sentence: the lead reads as prose, a value from the
// server's closed vocabularies as a phrase, and every other field as an identifier beside its
// value. See lib/auditDetail.ts for why the distinction is the whole point.
//
// The identifier is monospace and dim, the value is not, so a reader's eye lands on the value and
// an unfamiliar field name costs nothing — which is what lets a field the server adds tomorrow be
// readable in every language without a translation table nobody would keep up.
function DetailParts({ parts, full, t }: { parts: DetailPart[]; full?: boolean; t: TFunc }) {
  if (parts.length === 0) return <>{'—'}</>
  return (
    <div className={full ? 'rp-audit-detail rp-audit-detail--full' : 'rp-audit-detail'}>
      {parts.map((p, i) => (
        <Fragment key={i}>
          {/* Spaces rather than margins: this text is also what a copy-and-paste out of the column
              carries, and "before —" glued into "before—" is not what anybody meant to copy. */}
          {i > 0 && <span className="rp-audit-detail__sep"> · </span>}
          {p.kind === 'change' ? (
            <span className="rp-audit-detail__field">
              <Change part={p} t={t} />
            </span>
          ) : p.kind === 'field' ? (
            <span className="rp-audit-detail__field">
              <code>{p.key}</code> {p.value}
            </span>
          ) : (
            <span className="rp-audit-detail__text">{p.text}</span>
          )}
        </Fragment>
      ))}
    </div>
  )
}

// The audit log: who read what, and who changed who can read it.
//
// Two audiences share this table. A client asks the first question and it is the only one the
// portal can answer with evidence rather than assurance; an operator asks the second when something
// is visible that should not be.
//
// Reads are by far the bulk, so the default view leads with everything and lets you narrow — an
// operator arriving here usually knows either the person or the object they are asking about.

// Colour carries the KIND of event, so a wall of rows reads as a shape before it reads as text.
// Anything the portal does not know about renders neutral rather than being hidden.
// Colour by CONSEQUENCE, not by subsystem: a reader scanning a page should see refusals and
// access changes without reading them. Red is "somebody's access changed or somebody was turned
// away", orange is "an account or an OU was edited", purple is configuration, blue is a read,
// green is an ordinary successful sign-in, and everything unlisted is grey.
const ACTION_COLOR: Record<string, string> = {
  'report.read': 'blue',
  'grant.change': 'red',
  'user.change': 'orange',
  'group.change': 'orange',
  'policy.change': 'purple',

  'auth.login': 'green',
  'auth.login_failed': 'red',
  'auth.lockout': 'red',
  'auth.logout': 'default',
  'auth.password_change': 'orange',
  'auth.password_reset': 'orange',
  'auth.mfa_change': 'red',
  'auth.identity_link': 'red',
  'auth.identity_unlink': 'red',

  'user.create': 'orange',
  'user.delete': 'red',
  'group.create': 'orange',
  'group.delete': 'red',

  'report.ingest': 'cyan',
  'report.delete': 'red',

  'run.submit': 'geekblue',
  'run.cancel': 'default',
  'run.change': 'default',
  'run.delete': 'default',

  'token.create': 'red',
  'token.delete': 'default',
  'app.install': 'purple',
  'app.delete': 'default',
  'webhook.create': 'red',
  'webhook.delete': 'default',
  'target.change': 'purple',
}

/**
 * The IP database: what is loaded, where to put one, and where to fetch one from.
 *
 * It lives here rather than in a settings page because this is the only screen that shows an IP
 * address — somebody wondering why a row has no location is looking at the row.
 *
 * The source URL is write-only. Every vendor puts a credential in its query string, so the server
 * reports only WHETHER one is configured; the field starts blank and blank means "leave it alone",
 * the same rule the SMTP password and the SSO client secrets already follow.
 */
// Everything a row carries, in the order an investigation reads it, laid out as label and value under
// the row; the stored payload is folded until asked for. The sentence in the table is a rendering, and
// somebody chasing an incident needs the thing itself to paste into a ticket. At module level so a
// re-render of the page (a poll, a filter) keeps an open record's state.
// The stored payload, indented for reading only when that changes nothing but whitespace: re-serialising
// JSON can reorder integer-like keys, round large numbers and rewrite escapes, and an audit record must
// show what was stored. Anything else is shown exactly as it is.
export function readablePayload(detail: string): string {
  if (!detail) return ''
  try {
    const value: unknown = JSON.parse(detail)
    if (JSON.stringify(value) === withoutLayout(detail)) return JSON.stringify(value, null, 2)
  } catch {
    // Not JSON.
  }
  return detail
}

// JSON text with the whitespace between tokens removed, strings untouched: one pass, no regex.
function withoutLayout(json: string): string {
  let out = ''
  let inString = false
  for (let i = 0; i < json.length; i++) {
    const c = json[i]
    if (inString) {
      out += c
      if (c === '\\') out += json[++i] ?? ''
      else if (c === '"') inString = false
    } else if (c === '"') {
      inString = true
      out += c
    } else if (c !== ' ' && c !== '\n' && c !== '\r' && c !== '\t') {
      out += c
    }
  }
  return out
}

// Everything a row carries, in the order an investigation reads it, laid out as label and value under
// the row; the stored payload is folded until asked for. The sentence in the table is a rendering, and
// somebody chasing an incident needs the thing itself to paste into a ticket. At module level so a
// re-render of the page (a poll, a filter) keeps an open record's state.
//
// `compact` is the phone card's record: the card already shows the time, the actor, the address, the
// action, the object and the sentence, so the record adds only what it does not.
function AuditRecordView({ r, tz, ouNames, locale, compact }: { r: AuditEntry; tz: string; ouNames: Record<string, string>; locale: string; compact?: boolean }) {
  const { t } = useTranslation()
  const client = clientInfoFromDetail(r.detail)
  const region = formatRegion(r.geo, locale)
  const pretty = useMemo(() => readablePayload(r.detail), [r.detail])
  const ou = r.actor_ou > 0 ? (ouNames[String(r.actor_ou)] ?? `OU ${r.actor_ou}`) : ''
  const at = auditTime(r.at, tz).text
  const actionName = t(`audit.a.${r.action}`, r.action)
  const full = auditDetail(r.action, r.detail, t, { ouNames })
  const field = (label: ReactNode, value: ReactNode) => (
    <>
      <dt>{label}</dt>
      <dd>{value}</dd>
    </>
  )
  const clientField =
    client &&
    field(
      t('audit.client'),
      <Space orientation="vertical" size={2} style={{ width: '100%' }}>
        {!compact && (
          <Typography.Text>
            {clientLabel(client, client.device_type ? t(`loginActivity.deviceType.${client.device_type}`) : '') || '—'}
          </Typography.Text>
        )}
        {client.user_agent && (
          <Typography.Text type="secondary" copyable={{ text: client.user_agent }} style={{ fontSize: 12, wordBreak: 'break-all' }}>
            {t('audit.userAgent')}: {client.user_agent}
          </Typography.Text>
        )}
        {client.client_hints && (
          <Typography.Text type="secondary" copyable={{ text: JSON.stringify(client.client_hints) }} style={{ fontSize: 12, wordBreak: 'break-all' }}>
            {t('audit.clientHints')}: {JSON.stringify(client.client_hints)}
          </Typography.Text>
        )}
      </Space>,
    )
  return (
    <section
      className={`rp-audit-record${compact ? ' rp-audit-record--compact' : ''}`}
      role="region"
      // Named after its row, so several open records are told apart in a screen reader's landmarks.
      aria-label={t('audit.recordLabel', { action: actionName, at })}
    >
      <dl className="rp-audit-record__fields">
        {compact ? (
          <>
            {ou && field(t('audit.f.ou'), ou)}
            {field(t('audit.action'), <Typography.Text type="secondary">{r.action}</Typography.Text>)}
            {clientField}
            {/* The card shows the headline; the full detail is worth a line only when it says more. */}
            {JSON.stringify(full) !== JSON.stringify(headline(full)) && field(t('audit.detail'), <DetailParts t={t} parts={full} full />)}
          </>
        ) : (
          <>
            {field(t('audit.at'), at)}
            {field(t('audit.actor'), `${actorOf(r, t)}${ou ? ` · ${ou}` : ''}`)}
            {field(t('audit.ipFilter'), r.ip ? `${r.ip}${region ? ` · ${region}` : ''}` : '—')}
            {clientField}
            {field(
              t('audit.action'),
              <Space size={6} wrap>
                <Tag color={ACTION_COLOR[r.action]} style={{ marginInlineEnd: 0 }}>{actionName}</Tag>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>{r.action}</Typography.Text>
              </Space>,
            )}
            {field(t('audit.target'), <TargetLabel r={r} t={t} />)}
            {field(t('audit.detail'), <DetailParts t={t} parts={full} full />)}
          </>
        )}
      </dl>
      {/* antd's Collapse: its own unfold motion, header semantics and reduced-motion handling. */}
      <Collapse
        ghost
        size="small"
        className="rp-audit-record__raw"
        items={[
          {
            key: 'raw',
            label: t('audit.raw'),
            // Copies the payload byte for byte, whatever the panel shows.
            // antd's copy control stops its own click, so copying never folds the panel.
            extra: r.detail ? <Typography.Text copyable={{ text: r.detail }} /> : null,
            // Bounded and scrollable: a grant change over a large OU carries a long list.
            children: <pre className="rp-code">{pretty || '—'}</pre>,
          },
        ]}
      />
    </section>
  )
}

export default function AuditPage() {
  const { failure, retryKey } = useLoadFailure()
  const { t, i18n } = useTranslation()
  const locale = i18n?.resolvedLanguage || i18n?.language || navigator.language
  // A phone cannot hold six columns. antd does not refuse — it squeezes them until CJK wraps one
  // character per line and a row becomes a column of glyphs, which is worse than not showing the
  // table at all. On a narrow screen the same rows are rendered as cards: one row per card, each
  // field on its own line at full width, and the whole card opens the full record.
  //
  // lg rather than the md this codebase usually switches on, because this table is unusually wide
  // AND this page sits inside the manage layout, which keeps its sidebar from md up: a portrait
  // tablet has about 600px of content for a table that wants 1040, and cards read better there
  // than a table scrolled sideways with the detail column off the edge.
  const mobile = !Grid.useBreakpoint().lg
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  // Who wrote the rows, kept in the address (see auditSourceOf for the rule a deep link follows).
  const source = auditSourceOf(params)
  const changeSource = (next: AuditSource) => {
    setParams(
      (prev) => {
        const out = new URLSearchParams(prev)
        // The default is left out of a clean address; on a deep link the default is All, so People
        // has to be said.
        out.delete('source')
        if (auditSourceOf(out) !== next) out.set('source', next)
        return out
      },
      { replace: true },
    )
    setPage(1)
  }
  const [data, setData] = useState<AuditResp | null>(null)
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')
  // Seed the action condition from `?action=`, so a link from an incident surface (the
  // store-failure line, the ledger-start audit link) opens already filtered.
  // `?target_type=&target_id=` seeds the same way, so a link from one object's own page (a share link's
  // drawer) opens the log narrowed to that object. The type matters: an id alone would also match a
  // group or a token with the same number.
  const [conditions, setConditions] = useState<AuditCondition[]>(() => {
    const seeded: AuditCondition[] = []
    const a = params.get('action')
    if (a) seeded.push({ field: 'action', op: 'is', value: a })
    const type = params.get('target_type')
    if (type) seeded.push({ field: 'target_type', op: 'is', value: type })
    const target = params.get('target_id')
    if (target) seeded.push({ field: 'target', op: 'is', value: target })
    return seeded
  })
  const [category, setCategory] = useState<string | undefined>(() => params.get('category') ?? undefined)
  // Rows expanded in place, below themselves, as Cloudflare's logs do: several can be open at once,
  // to be read side by side, and the list never moves under a dialog.
  // A record that is closing stays mounted until its fold has played (see .rp-expand in index.css).
  const [expanded, setExpanded] = useState<ReadonlyMap<number, 'open' | 'closing'>>(() => new Map())
  const isOpen = (id: number) => expanded.get(id) === 'open'
  const toggle = (id: number) => {
    // Selecting text in a row is reading it, not asking to open it.
    if (typeof window !== 'undefined' && window.getSelection?.()?.toString()) return
    if (!isOpen(id)) {
      setExpanded((m) => new Map(m).set(id, 'open'))
      return
    }
    setExpanded((m) => new Map(m).set(id, 'closing'))
    const still = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
    setTimeout(() => {
      setExpanded((m) => {
        if (m.get(id) !== 'closing') return m
        const next = new Map(m)
        next.delete(id)
        return next
      })
    }, still ? 0 : 180)
  }
  const [q, setQ] = useState('')
  // Like Workspace, the log opens on the last seven days. A link that arrives with filters points at
  // specific events, which may be older, so it opens on all time.
  const [range, setRange] = useState<AuditRange>(() =>
    params.has('action') || params.has('category') || params.has('target_type') || params.has('target_id') ? { preset: 'all' } : { preset: '7d' },
  )
  // The one event the log is narrowed to, if any: what the category has to contain.
  const action = conditions.find((c) => c.field === 'action' && c.op === 'is')?.value
  const [page, setPage] = useState(1)
  // A preset range ends at the moment the filters were last set, not at each request: every page of
  // one result is then read from the same window, so paging cannot skip or repeat rows at its edge.
  // Changing any filter takes a fresh moment (React's adjust-state-during-render pattern).
  const filterKey = JSON.stringify([category, conditions, range, q, source])
  const [anchor, setAnchor] = useState(() => ({ key: filterKey, at: new Date() }))
  if (anchor.key !== filterKey) setAnchor({ key: filterKey, at: new Date() })
  // Another page or another filter is another list: what was open on the last one closes.
  const [openFor, setOpenFor] = useState(`${filterKey}|${page}`)
  if (openFor !== `${filterKey}|${page}`) {
    setOpenFor(`${filterKey}|${page}`)
    setExpanded(new Map())
  }

  const pageSize = 50

  const load = useCallback(() => {
    setLoading(true)
    const qs = auditQueryParams(conditions, range, anchor.at)
    qs.set('limit', String(pageSize))
    qs.set('offset', String((page - 1) * pageSize))
    qs.set('source', source)
    if (category) qs.set('category', category)
    if (q.trim()) qs.set('q', q.trim())
    api
      .get<AuditResp>(`/api/admin/audit?${qs}`)
      // Data and the loading flag land in ONE state transition. Splitting them across .then and
      // .finally puts a render between them where the rows exist but the table is still blurred
      // and inert (antd's Spin sets pointer-events: none), which is a frame nobody sees in a
      // browser and a real race for anything that clicks a row as soon as it appears.
      .then((r) => {
        setData(r)
        setErr('')
        setLoading(false)
      })
      .catch((e) => {
        // A lost connection keeps the rows on screen (or the spinner, before any arrived) and the
        // page asks again when the connection returns.
        const text = failure(e)
        if (text === null) return
        setErr(text)
        setLoading(false)
      })
  }, [category, conditions, range, anchor, q, page, source, t, failure])
  useEffect(load, [load, retryKey])

  // Grouped like the Workspace audit log: an area of the portal, then its events. An older server
  // that sends no grouping still filters, with every event under one list.
  const categories = data?.categories ?? []
  // A category a newer server adds reads as its key until this build learns a word for it.
  const categoryLabel = (key: string) => t(`audit.cat.${key}`, key)
  const categoryOf = (a: string) => categories.find((c) => c.actions.includes(a))?.key
  const categoryActions = categories.find((c) => c.key === category)?.actions
  const actionLabel = (a: string) => ({ value: a, label: t(`audit.a.${a}`, a), title: a })
  const actionOptions: SelectProps['options'] = categoryActions
    ? categoryActions.map(actionLabel)
    : categories.length
      ? categories.map((c) => ({ label: categoryLabel(c.key), title: c.key, options: c.actions.map(actionLabel) }))
      : (data?.actions ?? []).map(actionLabel)

  // A seeded or stale category the server does not offer (a link from an older build, or "other" once
  // nothing undeclared is left) would leave a silently empty log; drop it once the answer says so.
  useEffect(() => {
    if (category && data?.categories && !data.categories.some((c) => c.key === category)) {
      setCategory(undefined)
      setPage(1)
    }
  }, [category, data])

  const ouNames = data?.ou_names ?? {}
  const geo = data?.geo

  const columns: ColumnsType<AuditEntry> = [
    {
      title: t('audit.at'),
      key: 'at', minWidth: 120,
      dataIndex: 'at',
      width: 160,
      // The panel timezone, with the reader's own beneath it only when the two differ — an operator
      // abroad reading a log about a business day elsewhere needs both, and everyone else needs one.
      render: (v: string) => {
        const at = auditTime(v, data?.timezone ?? '')
        return (
          <Space orientation="vertical" size={0}>
            <Typography.Text style={{ fontSize: 12 }}>{at.text}</Typography.Text>
            {at.local && (
              <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                {t('audit.yourTime', { at: at.local })}
              </Typography.Text>
            )}
            {at.legacy && (
              <Tooltip title={t('audit.legacyTimeHint')}>
                <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                  {t('audit.legacyTime')}
                </Typography.Text>
              </Tooltip>
            )}
          </Space>
        )
      },
    },
    {
      title: t('audit.actor'),
      key: 'actor', minWidth: 130,
      width: 170,
      render: (_, r) => (
        <Space orientation="vertical" size={0}>
          {/* A machine caller has no username. Saying so beats an empty cell, which reads as a bug. */}
          <Typography.Text>{actorOf(r, t)}</Typography.Text>
          {r.actor_ou > 0 && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {/* The OU they were in AT THE TIME — not where they are now. */}
              {ouNames[String(r.actor_ou)] ?? `OU ${r.actor_ou}`}
            </Typography.Text>
          )}
          {/* Under the actor, because on a failed sign-in it is the only identity there is: no
              account has authenticated, and the address is who to look at. Click to filter. */}
          {r.ip && (
            <Space orientation="vertical" size={0}>
              <Typography.Link
                style={{ fontSize: 11 }}
                // The address filters the log; the row expands. Without this a click does both.
                {...clickable((e) => {
                  e.stopPropagation()
                  filterByIP(r.ip ?? '')
                })}
              >
                {r.ip}
              </Typography.Link>
              {/* Only when a database resolved it. No database, a LAN address, or an
                  address nobody has mapped all render as the bare address. */}
              {formatRegion(r.geo, locale) && (
                <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                  {formatRegion(r.geo, locale)}
                </Typography.Text>
              )}
              <ClientSummaryLine detail={r.detail} fontSize={11} t={t} />
            </Space>
          )}
        </Space>
      ),
    },
    {
      title: t('audit.action'),
      key: 'action', minWidth: 110,
      width: 135,
      render: (_, r) => <Tag color={ACTION_COLOR[r.action]}>{t(`audit.a.${r.action}`, r.action)}</Tag>,
    },
    {
      // A target_type is a closed vocabulary of our own writing, so it is NAMED rather than shown as
      // the identifier the table happens to store. An unknown one stays as it is, which is how a
      // type this build has not been taught still reads.
      title: t('audit.target'),
      key: 'target', minWidth: 110,
      width: 150,
      render: (_, r) => (
        <Typography.Text type="secondary">
          <TargetLabel r={r} t={t} />
        </Typography.Text>
      ),
    },
    {
      title: t('audit.detail'),
      key: 'summary', minWidth: 150,
      // Rendered, not dumped: somebody reading this column wants "who read what", not the field
      // list a serialiser produced. And it is the HEADLINE only — a run's parameters, a token's
      // expiry and everything else an identifier carries are behind the full-record button, because
      // a page of rows holding every parameter of every submission is a wall nobody reads. The cell
      // is clamped to two lines as well, so one long line cannot stretch its row either.
      render: (_, r) => <DetailParts t={t} parts={headline(auditDetail(r.action, r.detail, t, { ouNames }))} />,
    },
  ]
  const tableView = useTableView('audit', columns, ['at', 'action'])

  const categorySelect = (
    <Select
      allowClear
      style={{ width: 150 }}
      aria-label={t('audit.category')}
      placeholder={t('audit.category')}
      value={category}
      onChange={(v) => {
        setCategory(v)
        // An event outside the new category would match nothing; drop it rather than show an empty log.
        if (action && v && !categories.find((c) => c.key === v)?.actions.includes(action))
          setConditions((cs) => cs.filter((c) => !(c.field === 'action' && c.op === 'is')))
        setPage(1)
      }}
      options={categories.map((c) => ({ value: c.key, label: categoryLabel(c.key), title: categoryLabel(c.key) }))}
    />
  )

  const filterPanel = (
    <AuditFilterPanel
      conditions={conditions}
      onChange={(next) => {
        setConditions(next)
        const picked = next.find((c) => c.field === 'action' && c.op === 'is')?.value
        if (picked && !category) setCategory(categoryOf(picked))
        setPage(1)
      }}
      actionOptions={actionOptions}
    />
  )
  const timeRange = (
    <AuditTimeRange
      value={range}
      tz={data?.timezone ?? ''}
      onChange={(next) => {
        setRange(next)
        setPage(1)
      }}
    />
  )
  // Clicking an address in a row narrows the log to it, replacing any address condition.
  const filterByIP = (value: string) => {
    setConditions((cs) => [...cs.filter((c) => c.field !== 'ip'), { field: 'ip', op: 'is', value }])
    setPage(1)
  }

  const search = (
    <Input
      allowClear
      prefix={<SearchOutlined />}
      className="rp-audit-toolbar__search"
      placeholder={t('audit.search')}
      value={q}
      onChange={(e) => {
        setQ(e.target.value)
        setPage(1)
      }}
    />
  )

  // Hands the current filters to the Export page, which turns them into chips it can edit further.
  // A category the page cannot resolve yet (before the first answer) has no events to hand over, and
  // an event outside the chosen category shows nothing here: Export must never come out wider than
  // the page, so it waits rather than dropping the category.
  const exportBlocked = Boolean(category && (!categoryActions || (action && !categoryActions.includes(action))))
  const exportButton = (
    <Button
      icon={<ExportOutlined />}
      disabled={exportBlocked}
      onClick={() => navigate(exportLink('audit', auditFilterToTree({ ...auditExportInput(conditions, range, anchor.at, source), categoryActions, q })))}
    >
      {t('audit.export')}
    </Button>
  )

  const items = data?.items ?? []
  // On People an empty answer may only mean the matching rows are the system's, so say so and offer All.
  // Only once an answer has arrived, so the hint does not flash under the first spinner.
  const emptyView = (
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={
        source === 'people' && data ? (
          <Space orientation="vertical" size={0}>
            <Typography.Text type="secondary">{t('audit.source.emptyHint')}</Typography.Text>
            <Button type="link" onClick={() => changeSource('all')}>
              {t('audit.source.showAll')}
            </Button>
          </Space>
        ) : undefined
      }
    />
  )
  const pager = (
    <Pagination
      align="center"
      // "1/14" rather than a row of page numbers: the numbered pager wraps to three lines on a
      // phone, and there is nothing on a page of audit rows worth jumping to by number.
      simple={mobile}
      current={page}
      pageSize={pageSize}
      total={data?.total ?? 0}
      showSizeChanger={false}
      onChange={setPage}
      style={{ marginTop: 16 }}
    />
  )

  // One row, as a card. Same fields as the table and in the same order, but each on its own line
  // at full width — the whole point is that nothing has to fit in a 40px column. The card itself
  // is the control that opens the full record; there is no room for a 48px button column, and a
  // tap target the size of the row is the one a thumb hits.
  const rowCard = (r: AuditEntry) => {
    const at = auditTime(r.at, data?.timezone ?? '')
    const region = formatRegion(r.geo, locale)
    // The card is a bigger target than a table cell, not a bigger view: it shows the same headline
    // and opens the same record, so the two layouts cannot drift into telling different stories.
    const detail = headline(auditDetail(r.action, r.detail, t, { ouNames }))
    return (
      <div
        key={r.id}
        className={`rp-audit-row${isOpen(r.id) ? ' is-open' : ''}`}
        // The whole card is the control: a tap anywhere toggles its record, except inside the record,
        // which has buttons of its own, and Enter or Space on the card itself.
        role="button"
        tabIndex={0}
        title={t('audit.details')}
        aria-expanded={isOpen(r.id)}
        onClick={(e) => {
          if (!(e.target as Element).closest('.rp-audit-record')) toggle(r.id)
        }}
        onKeyDown={(e) => {
          if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
            e.preventDefault()
            toggle(r.id)
          }
        }}
      >
        <div className="rp-audit-row__head">
          <Tag color={ACTION_COLOR[r.action]} style={{ marginInlineEnd: 0 }}>
            {t(`audit.a.${r.action}`, r.action)}
          </Tag>
          <Typography.Text type="secondary" className="rp-audit-row__when">
            {at.text}
          </Typography.Text>
        </div>
        <div className="rp-audit-row__meta">
          <Typography.Text style={{ fontSize: 13 }}>{actorOf(r, t)}</Typography.Text>
          {r.actor_ou > 0 && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {ouNames[String(r.actor_ou)] ?? `OU ${r.actor_ou}`}
            </Typography.Text>
          )}
          <div style={{ display: 'flex', flexDirection: 'column', flexBasis: '100%' }}>
            {r.ip && (
              <Typography.Link
                style={{ fontSize: 12 }}
                // The address filters the log; the card expands. Without this, tapping it does both.
                {...clickable((e) => {
                  e.stopPropagation()
                  filterByIP(r.ip ?? '')
                })}
              >
                {r.ip}
              </Typography.Link>
            )}
            {region && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {region}
              </Typography.Text>
            )}
            <ClientSummaryLine detail={r.detail} fontSize={12} t={t} />
          </div>
        </div>
        {detail.length > 0 && (
          <div className="rp-audit-row__detail">
            <DetailParts t={t} parts={detail} />
          </div>
        )}
        <Typography.Text type="secondary" className="rp-audit-row__target">
          <TargetLabel r={r} t={t} />
        </Typography.Text>
        {at.local && (
          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
            {t('audit.yourTime', { at: at.local })}
          </Typography.Text>
        )}
        {at.legacy && (
          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
            {t('audit.legacyTime')}
          </Typography.Text>
        )}
        {expanded.has(r.id) && recordView(r, true)}
      </div>
    )
  }

  // The record unfolds from the row rather than appearing at full height (.rp-expand in index.css).
  const recordView = (r: AuditEntry, compact = false) => (
    <div key={`record-${r.id}`} className={`rp-expand${expanded.get(r.id) === 'closing' ? ' is-closing' : ''}`}>
      <div>
        <AuditRecordView r={r} tz={data?.timezone ?? ''} ouNames={ouNames} locale={locale} compact={compact} />
      </div>
    </div>
  )
  // Leading the row, as in Cloudflare's and Workspace's logs: a small chevron that turns down when open.
  const expandIcon = (r: AuditEntry) => (
    <Button
      size="small"
      type="text"
      className={`rp-audit-expand${isOpen(r.id) ? ' is-open' : ''}`}
      icon={<RightOutlined />}
      title={t('audit.details')}
      aria-label={t('audit.recordLabel', { action: t(`audit.a.${r.action}`, r.action), at: auditTime(r.at, data?.timezone ?? '').text })}
      aria-expanded={isOpen(r.id)}
      // The row expands on click too; this is the keyboard's way in, and must not count twice.
      onClick={(e) => {
        e.stopPropagation()
        toggle(r.id)
      }}
    />
  )

  return (
    <Card
      className="rp-audit-card"
      title={t('audit.title')}
      styles={{ body: { paddingTop: 12 } }}
    >
      {err && <Alert type="error" showIcon title={err} />}
      {/* The filtering controls sit in the body at every width, wrapping as the card narrows, so
          the header never squeezes them; what acts on the results sits with the results. */}
      <div className="rp-audit-toolbar">
        <AuditSourceSwitch value={source} onChange={changeSource} />
        {categorySelect}
        {filterPanel}
        {timeRange}
        {search}
      </div>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
        {t('audit.intro')}
      </Typography.Paragraph>
      <div className="rp-audit-results">
        <Typography.Text type="secondary">{data ? t('audit.total', { n: data.total }) : null}</Typography.Text>
        <Space>
          {exportButton}
        </Space>
      </div>
      {mobile ? (
        <Spin spinning={loading}>
          {items.length === 0 && !loading ? (
            emptyView
          ) : (
            <div className="rp-audit-list">{items.map(rowCard)}</div>
          )}
          {pager}
        </Spin>
      ) : (
        <Table<AuditEntry>
          rowKey="id"
          size="small"
          loading={loading}
          dataSource={items}
          locale={{ emptyText: emptyView }}
          columns={tableView.columns}
          components={tableView.components}
          className={tableView.className}
          // `fixed` is load-bearing, not a preference. Left on auto, the browser sizes the detail
          // column to its content — so ONE row carrying a machine snapshot (a run window, a nested
          // input) widened the column to thousands of pixels, squeezed every other column to its
          // minimum and turned the page into a horizontal scroller showing a wall of JSON. That is
          // the shape the raw column was already failing in.
          tableLayout="fixed"
          // Fit to the visible columns' readable minimum; narrow views retain their card layout.
          // The expand column is antd's, outside the hook's columns.
          scroll={{ x: tableView.scroll.x + 36 }}
          expandable={{
            expandedRowKeys: [...expanded.keys()],
            onExpand: (_, r) => toggle(r.id),
            expandRowByClick: true,
            columnWidth: 36,
            expandIcon: ({ record: r }) => expandIcon(r),
            expandedRowRender: (r) => recordView(r),
          }}
          pagination={{
            current: page,
            pageSize,
            total: data?.total ?? 0,
            showSizeChanger: false,
            onChange: setPage,
          }}
        />
      )}
      {/* A footnote, not a banner: it is reference rather than a problem. Without it, "no IP
          database installed" and "installed, but nothing public has shown up yet" look identical,
          because both render as bare addresses. */}
      {/* Louder than the geo footnote, because it means the column is actively misleading: every
          row shows the proxy's address, and it looks exactly like real data. */}
      {data?.proxy_hint && (
        <Alert
          type="warning"
          showIcon
          title={t('audit.proxyHintTitle')}
          description={t('audit.proxyHintBody')}
        />
      )}
      {/* A footnote only: the controls live in 常规, but this is the page where somebody notices
          a row has no location, so it says what the state is. */}
      {geo && (
        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 12 }}>
          {!geo.enabled
            ? t('audit.geoOff')
            : geo.loaded
              ? t('audit.geoLoaded', {
                  file: geo.file,
                  type: geo.info?.type || '—',
                  built: geo.info?.build_epoch
                    ? new Date(geo.info.build_epoch * 1000).toISOString().slice(0, 10)
                    : '—',
                })
              : t('audit.geoMissingShort')}
        </Typography.Text>
      )}

    </Card>
  )
}
