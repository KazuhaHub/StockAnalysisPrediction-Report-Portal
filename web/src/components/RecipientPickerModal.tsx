import { Fragment, useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { Alert, Avatar, Breadcrumb, Button, Checkbox, Empty, Input, Modal, Space, Spin, Tag, Typography } from 'antd'
import { ApartmentOutlined, SearchOutlined, UserOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api, qs } from '../api/client'
import type { DirectoryMember, DirectoryMembersResp, DirectoryOu, DirectorySearchResp } from '../api/types'
import { useNarrow } from '../lib/useNarrow'
import { LoadingPlaceholder } from './LoadGate'
import {
  addPrincipal,
  ancestorPath,
  childrenOf,
  coveringOu,
  hasChildren,
  infoFromMember,
  infoFromOu,
  isOuPrincipal,
  ouIdOf,
  rootChildren,
  shownChain,
  type InfoMap,
  type RecipientInfo,
  type RecipientMode,
} from './recipientPickerLogic'
import { useReach, type DirectoryOus } from './useRecipientDirectory'

const PAGE = 50
const SEARCH_DEBOUNCE_MS = 250

interface Props {
  open: boolean
  value: string[]
  mode: RecipientMode
  ouOnly: boolean
  allowDefaultOU: boolean
  showReach: boolean
  note?: ReactNode
  dir: DirectoryOus
  infos: InfoMap
  learn: (items: RecipientInfo[]) => void
  onCancel: () => void
  onCommit: (value: string[]) => void
  afterClose: () => void
}

function Highlight({ text, q }: { text: string; q: string }) {
  const i = q ? text.toLowerCase().indexOf(q.toLowerCase()) : -1
  if (i < 0) return <>{text}</>
  return (
    <>
      {text.slice(0, i)}
      <mark className="rp-recipient-mark">{text.slice(i, i + q.length)}</mark>
      {text.slice(i + q.length)}
    </>
  )
}

function State({ children }: { children: ReactNode }) {
  return <div className="rp-recipient-state">{children}</div>
}

// The members of one OU, a page at a time. Pages are appended; changing the unit starts over.
function useMembers(ouId: number | null, learn: (items: RecipientInfo[]) => void) {
  const [st, setSt] = useState<{ ouId: number | null; items: DirectoryMember[]; total: number; loading: boolean; more: boolean; error: boolean }>({
    ouId: null, items: [], total: 0, loading: false, more: false, error: false,
  })
  const [nonce, setNonce] = useState(0)
  const seq = useRef(0)
  const fetchPage = useCallback(
    (id: number, offset: number, append: boolean) => {
      const mine = ++seq.current
      setSt((s) => ({ ...(append && s.ouId === id ? s : { ouId: id, items: [], total: 0 }), ouId: id, loading: !append, more: append, error: false }))
      api
        .get<DirectoryMembersResp>(`/api/directory/members${qs({ ou: id, offset, limit: PAGE })}`)
        .then((r) => {
          if (mine !== seq.current) return
          learn(r.members.map(infoFromMember))
          setSt((s) => ({ ouId: id, items: append ? [...s.items, ...r.members] : r.members, total: r.total, loading: false, more: false, error: false }))
        })
        .catch(() => {
          if (mine === seq.current) setSt((s) => ({ ...s, ouId: id, loading: false, more: false, error: true }))
        })
    },
    [learn],
  )
  useEffect(() => {
    if (ouId === null) {
      seq.current++
      return
    }
    fetchPage(ouId, 0, false)
  }, [ouId, nonce, fetchPage])
  const cur = st.ouId === ouId && ouId !== null ? st : null
  return {
    items: cur?.items ?? [],
    total: cur?.total ?? 0,
    loading: ouId !== null && (!cur || cur.loading),
    loadingMore: !!cur?.more,
    error: !!cur?.error,
    loadMore: () => ouId !== null && fetchPage(ouId, cur?.items.length ?? 0, true),
    retry: () => setNonce((n) => n + 1),
  }
}

export default function RecipientPickerModal({ open, value, mode, ouOnly, allowDefaultOU, showReach, note, dir, infos, learn, onCancel, onCommit, afterClose }: Props) {
  const { t } = useTranslation()
  const full = useNarrow()
  const uid = useId()
  const subId = (p: string) => `${uid}-sub-${p.replace(/[^A-Za-z0-9_-]/g, '_')}`
  const { ous, byId } = dir
  const [draft, setDraft] = useState<string[]>(value)
  const [at, setAt] = useState(0)
  const [q, setQ] = useState('')
  const [debounced, setDebounced] = useState('')
  const query = q.trim()
  const reach = useReach(draft, showReach && open)

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(query), SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [query])

  // ---- search -------------------------------------------------------------------------------
  const [search, setSearch] = useState<{ q: string; ous: Array<DirectoryOu & { path: string[] }>; users: DirectoryMember[]; truncated: boolean; error: boolean } | null>(null)
  const [searchNonce, setSearchNonce] = useState(0)
  useEffect(() => {
    if (!debounced) return
    const ctl = new AbortController()
    api
      .get<DirectorySearchResp>(`/api/directory/search${qs({ q: debounced, users: ouOnly ? 0 : 1 })}`, { signal: ctl.signal })
      .then((r) => {
        learn(r.users.map(infoFromMember))
        setSearch({ q: debounced, ous: r.ous, users: ouOnly ? [] : r.users, truncated: r.usersTruncated, error: false })
      })
      .catch(() => {
        if (!ctl.signal.aborted) setSearch({ q: debounced, ous: [], users: [], truncated: false, error: true })
      })
    return () => ctl.abort()
  }, [debounced, ouOnly, learn, searchNonce])
  const searching = query !== ''
  const searchReady = searching && search?.q === query

  // ---- browse -------------------------------------------------------------------------------
  const defaultOu = ous.find((o) => o.isDefault)
  // The root view is the Default OU's level: its direct members are the unassigned accounts.
  const memberOu = ouOnly ? null : at !== 0 ? at : (defaultOu?.id ?? null)
  const members = useMembers(searching ? null : memberOu, learn)
  const crumbs = at ? shownChain(at, byId) : []
  const shown = at ? childrenOf(at, ous) : rootChildren(ous)
  const everyoneRow = at === 0 && allowDefaultOU ? defaultOu : undefined

  // ---- selection ----------------------------------------------------------------------------
  const ctx = { mode, byId, infos }
  const toggle = (p: string) => setDraft((d) => (d.includes(p) ? d.filter((x) => x !== p) : addPrincipal(d, p, ctx)))
  const includedBy = (p: string) => (mode === 'union' ? coveringOu(p, draft, byId, infos) : null)

  const ouRow = (o: DirectoryOu, opts: { path?: string[]; drill: boolean; hl: string}) => {
    const by = includedBy(o.principal)
    const on = draft.includes(o.principal)
    const sub = by
      ? t('recipient.includedBy', { name: by.name })
      : [...(opts.path && opts.path.length ? [opts.path.join(' / ')] : []), t('recipient.headcount', { count: o.headcount })].join(' · ')
    const everyone = o.isDefault
    const canDrill = opts.drill && (hasChildren(o.id, ous) || (!ouOnly && o.directMembers > 0))
    return (
      <div key={o.principal} className="rp-recipient-row">
        <Checkbox checked={on || !!by} disabled={!!by} onChange={() => toggle(o.principal)} aria-label={o.name} aria-describedby={by ? subId(o.principal) : undefined}>
          <span className="rp-recipient-row-body">
            <Avatar shape="square" size={24} icon={<ApartmentOutlined />} />
            <span className="rp-recipient-row-main">
              <span className="rp-recipient-row-title">
                <Highlight text={o.name} q={opts.hl} />
                {everyone && <Tag className="rp-recipient-chip-tag">{t('recipient.everyone')}</Tag>}
                {o.restricted && <Tag color="volcano" className="rp-recipient-chip-tag">{t('recipient.restricted')}</Tag>}
              </span>
              <span className="rp-recipient-row-sub" id={by ? subId(o.principal) : undefined}>{sub}</span>
            </span>
          </span>
        </Checkbox>
        {canDrill && (
          <Button
            type="link"
            size="small"
            className="rp-recipient-drill"
            aria-label={t('recipient.drillInto', { name: o.name })}
            disabled={mode === 'union' && (on || !!by)}
            onClick={() => setAt(o.id)}
          >
            {t('recipient.drill')}
          </Button>
        )}
      </div>
    )
  }

  const userRow = (m: DirectoryMember, hl: string) => {
    const by = includedBy(m.principal)
    const on = draft.includes(m.principal)
    const where = m.ouPath.join(' / ')
    return (
      <div key={m.principal} className="rp-recipient-row">
        <Checkbox checked={on || !!by} disabled={!!by} onChange={() => toggle(m.principal)} aria-label={m.display || m.username} aria-describedby={by ? subId(m.principal) : undefined}>
          <span className="rp-recipient-row-body">
            <Avatar size={24} icon={<UserOutlined />} />
            <span className="rp-recipient-row-main">
              <span className="rp-recipient-row-title">
                <Highlight text={m.display || m.username} q={hl} />
                {!m.active && <Tag className="rp-recipient-chip-tag">{t('recipient.inactive')}</Tag>}
                {m.restricted && <Tag color="volcano" className="rp-recipient-chip-tag">{t('recipient.restricted')}</Tag>}
              </span>
              <span className="rp-recipient-row-sub" id={by ? subId(m.principal) : undefined}>
                {by ? t('recipient.includedBy', { name: by.name }) : (
                  <>
                    <Highlight text={m.username} q={hl} />
                    {where && ` · ${where}`}
                  </>
                )}
              </span>
            </span>
          </span>
        </Checkbox>
      </div>
    )
  }

  const directoryGate = (body: ReactNode) => {
    if (dir.error) {
      return (
        <State>
          <Alert type="error" showIcon title={t('recipient.loadFailed')} action={<Button size="small" onClick={dir.reload}>{t('common.retry')}</Button>} />
        </State>
      )
    }
    if (dir.loading) return <LoadingPlaceholder minHeight={200} />
    return body
  }

  const browser = directoryGate(
    searching ? (
      !searchReady ? (
        <State><Spin size="small" /> <Typography.Text type="secondary">{t('common.loading')}</Typography.Text></State>
      ) : search!.error ? (
        <State><Alert type="error" showIcon title={t('recipient.loadFailed')} action={<Button size="small" onClick={() => { setSearch(null); setSearchNonce((n) => n + 1) }}>{t('common.retry')}</Button>} /></State>
      ) : search!.ous.filter((o) => allowDefaultOU || !o.isDefault).length + search!.users.length === 0 ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('recipient.noMatches')} />
      ) : (
        <>
          {search!.ous.some((o) => allowDefaultOU || !o.isDefault) && <div className="rp-recipient-sect">{t('recipient.sectionOus')}</div>}
          {search!.ous.filter((o) => allowDefaultOU || !o.isDefault).map((o) => ouRow(o, { path: ancestorPath(o.path, o.name), drill: false, hl: query }))}
          {search!.users.length > 0 && <div className="rp-recipient-sect">{t('recipient.sectionAccounts')}</div>}
          {search!.users.map((m) => userRow(m, query))}
          {search!.truncated && <div className="rp-recipient-sect">{t('recipient.searchTruncated')}</div>}
        </>
      )
    ) : (
      <>
        {(shown.length > 0 || everyoneRow) && <div className="rp-recipient-sect">{t('recipient.sectionOus')}</div>}
        {everyoneRow && ouRow(everyoneRow, { drill: false, hl: '' })}
        {shown.map((o) => ouRow(o, { drill: true, hl: '' }))}
        {memberOu !== null && (members.items.length > 0 || members.loading) && (
          <div className="rp-recipient-sect">{t(at ? 'recipient.directMembers' : 'recipient.unassigned')}</div>
        )}
        {members.items.map((m) => userRow(m, ''))}
        {members.loading && <State><Spin size="small" /> <Typography.Text type="secondary">{t('common.loading')}</Typography.Text></State>}
        {members.error && (
          <State><Alert type="error" showIcon title={t('recipient.loadFailed')} action={<Button size="small" onClick={members.retry}>{t('common.retry')}</Button>} /></State>
        )}
        {!members.loading && !members.error && members.items.length < members.total && (
          <div className="rp-recipient-more">
            <Button size="small" loading={members.loadingMore} onClick={members.loadMore}>
              {t('recipient.loadMore', { loaded: members.items.length, total: members.total })}
            </Button>
          </div>
        )}
        {shown.length === 0 && !everyoneRow && !members.loading && !members.error && members.items.length === 0 && (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('recipient.emptyUnit')} />
        )}
      </>
    ),
  )

  // ---- the selected side ----------------------------------------------------------------------
  const selectedRows = useMemo(() => {
    const ordered = [...draft.filter(isOuPrincipal), ...draft.filter((p) => !isOuPrincipal(p))]
    return ordered.map((p) => {
      if (isOuPrincipal(p)) {
        const o = byId.get(ouIdOf(p))
        const info = o ? infoFromOu(o, byId) : infos[p]
        return { p, ou: true, name: info?.name || p, sub: [...(info?.path.length ? [info.path.join(' / ')] : []), ...(o ? [t('recipient.headcount', { count: o.headcount })] : [])].join(' · '), sub2: o && mode === 'union' && hasChildren(o.id, ous), restricted: !!info?.restricted }
      }
      const info = infos[p]
      return { p, ou: false, name: info?.display || info?.name || p, sub: [p.slice(2), ...(info?.path.length ? [info.path.join(' / ')] : [])].join(' · '), sub2: false, restricted: !!info?.restricted }
    })
  }, [draft, byId, infos, ous, mode, t])

  const rule = (
    <>
      <div>{note ?? t(mode === 'union' ? 'recipient.noteUnion' : 'recipient.noteNearest')}</div>
      {ouOnly && <div>{t('recipient.noteOuOnly')}</div>}
    </>
  )

  const cls = ['rp-recipient-modal', full ? 'rp-recipient-modal--full' : ''].filter(Boolean).join(' ')
  return (
    <Modal
      open={open}
      title={t(ouOnly ? 'recipient.modalTitleOu' : 'recipient.modalTitle')}
      width={full ? '100%' : 760}
      centered={!full}
      className={cls}
      style={full ? { top: 0, margin: 0, maxWidth: '100%', paddingBottom: 0 } : undefined}
      styles={
        full
          ? { container: { height: '100dvh', borderRadius: 0, display: 'flex', flexDirection: 'column' }, body: { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', padding: 0 } }
          : { body: { padding: 0 } }
      }
      destroyOnHidden
      onCancel={onCancel}
      afterClose={afterClose}
      footer={
        <div className="rp-recipient-footer">
          <Typography.Text type="secondary">
            {showReach && draft.length > 0 && !reach.failed ? t('recipient.reachApprox', { count: reach.count ?? '…' }) : ''}
          </Typography.Text>
          <Space>
            <Button onClick={onCancel}>{t('common.cancel')}</Button>
            <Button type="primary" onClick={() => onCommit(draft)}>{t('common.ok')}</Button>
          </Space>
        </div>
      }
    >
      <div className={`rp-recipient-body${full ? ' rp-recipient-body--stacked' : ''}`}>
        <div className="rp-recipient-browser">
          <div className="rp-recipient-search">
            <Input
              type="search"
              allowClear
              autoFocus={!full}
              prefix={<SearchOutlined />}
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder={t(ouOnly ? 'recipient.searchPlaceholderOu' : 'recipient.searchPlaceholder')}
              aria-label={t(ouOnly ? 'recipient.searchPlaceholderOu' : 'recipient.searchPlaceholder')}
            />
          </div>
          {!searching && dir.loaded && (
            <Breadcrumb
              className="rp-recipient-crumbs"
              items={[
                ...(crumbs.length ? [{ title: <Button type="link" size="small" onClick={() => setAt(0)}>{t('recipient.allOrgs')}</Button> }] : [{ title: <span aria-current="page">{t('recipient.allOrgs')}</span> }]),
                ...crumbs.map((o, i) =>
                  i === crumbs.length - 1
                    ? { title: <span aria-current="page">{o.name}</span> }
                    : { title: <Button type="link" size="small" onClick={() => setAt(o.id)}>{o.name}</Button> },
                ),
              ]}
            />
          )}
          {searching && <div className="rp-recipient-crumbs"><Typography.Text type="secondary">{t('recipient.searchResults')}</Typography.Text></div>}
          <div className="rp-recipient-list">
            {browser}
          </div>
        </div>
        <div className="rp-recipient-selected">
          <div className="rp-recipient-selected-head">
            <Typography.Text strong>{t('recipient.selected', { count: draft.length })}</Typography.Text>
            <Button type="link" size="small" disabled={draft.length === 0} onClick={() => setDraft([])}>{t('recipient.clear')}</Button>
          </div>
          <div className="rp-recipient-list">
            {selectedRows.length === 0 ? (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('recipient.selectedEmpty')} />
            ) : (
              selectedRows.map((r) => (
                <Fragment key={r.p}>
                  <div className="rp-recipient-row">
                    <span className="rp-recipient-row-body">
                      <Avatar shape={r.ou ? 'square' : 'circle'} size={24} icon={r.ou ? <ApartmentOutlined /> : <UserOutlined />} />
                      <span className="rp-recipient-row-main">
                        <span className="rp-recipient-row-title">
                          {r.name}
                          {r.sub2 && <Tag className="rp-recipient-chip-tag">{t('recipient.includesSub')}</Tag>}
                          {r.restricted && <Tag color="volcano" className="rp-recipient-chip-tag">{t('recipient.restricted')}</Tag>}
                        </span>
                        <span className="rp-recipient-row-sub">{r.sub}</span>
                      </span>
                    </span>
                    <Button
                      type="text"
                      size="small"
                      aria-label={t('recipient.remove', { name: r.name })}
                      onClick={() => setDraft((d) => d.filter((x) => x !== r.p))}
                    >
                      ×
                    </Button>
                  </div>
                </Fragment>
              ))
            )}
          </div>
          <div className="rp-recipient-note"><Typography.Text type="secondary">{rule}</Typography.Text></div>
        </div>
      </div>
    </Modal>
  )
}
