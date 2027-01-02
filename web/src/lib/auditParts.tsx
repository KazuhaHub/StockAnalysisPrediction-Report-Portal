import { Fragment, type ReactNode } from 'react'
import type { AuditEntry } from '../api/types'
import { listSeparator, type ChangeMember, type DetailPart } from './auditDetail'
import type { Translate } from './translate'

// How an audit row is drawn, shared by the audit log and an account's own trail.

type TFunc = Translate

// Actions recorded BEFORE anybody has authenticated.
//
// An empty actor means two different things, and the column must not fold them together. A token
// holder has no username — that really is a machine. A refused sign-in has no actor at all: nobody
// authenticated, so there is nobody to name, and the account that was TRIED is the only name the row
// carries. Printing "API token" for the second asserts a caller that never existed, and it buries
// the one thing an operator scanning for attacks is looking for — which account somebody tried.
const PRE_AUTH_ACTIONS = new Set(['auth.login_failed', 'auth.lockout'])

export function actorOf(r: AuditEntry, t: TFunc): string {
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
export function DetailParts({ parts, full, t }: { parts: DetailPart[]; full?: boolean; t: TFunc }) {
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

// Colour carries the KIND of event, so a wall of rows reads as a shape before it reads as text.
// Anything the portal does not know about renders neutral rather than being hidden.
// Colour by CONSEQUENCE, not by subsystem: a reader scanning a page should see refusals and
// access changes without reading them. Red is "somebody's access changed or somebody was turned
// away", orange is "an account or an OU was edited", purple is configuration, blue is a read,
// green is an ordinary successful sign-in, and everything unlisted is grey.
export const ACTION_COLOR: Record<string, string> = {
  'report.read': 'blue',
  'read.quota_near': 'blue',
  'read.quota_reached': 'red',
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

  'schedule.create': 'geekblue',
  'schedule.update': 'default',
  'schedule.enable': 'default',
  'schedule.disable': 'default',
  'schedule.run': 'geekblue',
  'schedule.delete': 'default',
  'schedule.skip': 'orange',

  'token.create': 'red',
  'token.update': 'default',
  'token.rotate': 'red',
  'token.delete': 'default',
  'app.install': 'purple',
  'app.delete': 'default',
  'webhook.create': 'red',
  'webhook.delete': 'default',
  'target.change': 'purple',
}
