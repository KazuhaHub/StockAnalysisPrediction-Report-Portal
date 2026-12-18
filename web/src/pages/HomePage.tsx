import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Alert,
  Button,
  Col,
  Empty,
  Modal,
  Pagination,
  Popover,
  Result,
  Row,
  Segmented,
  Space,
  Spin,
  theme,
  Typography,
} from 'antd'
import { DownOutlined, FolderOutlined } from '@ant-design/icons'
import { useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import type { HomeResp, LinkItem } from '../api/types'
import { SiteLogo, useSite } from '../site'
import { useAuth } from '../auth'
import Omnibox from '../components/Omnibox'
import ReportCard from '../components/ReportCard'
import { EntryIcon, linkIconComponent } from '../components/linkIcons'
import { PLATFORM_PIN_PREFIX, platformPinId, linkDisplayLabel, shortcutAppKey, shortcutOfUrl, shortcutPerm, triggerShortcut } from '../lib/shortcuts'
import { useAppDirectory } from '../lib/appDirectoryV2'
import { appDisplayText } from '../lib/appDisplayV2'
import { useAppAccess } from '../appAccess'
import { startVisiblePoll } from '../lib/visiblePoll'
import { useLoadFailure } from '../lib/useOnReconnect'
import { loadFailure, settleOnAnswer } from '../lib/loadFailure'
import { useHomeQuoteBatch } from '../lib/useHomeQuotes'
import { prepareCards } from '../lib/cardFields'
import { useNarrow } from '../lib/useNarrow'
import { versionLabel } from '../lib/versionLabel'
import { useFavorites } from '../favorites'
import FavoritesGrid from '../components/FavoritesGrid'
import HomeViewBar from '../components/HomeViewBar'
import { HomeList, HomeTable } from '../components/HomeResults'
import { NoMatches } from '../components/CardTable'
import {
  DEFAULT_VIEW,
  NO_FILTERS,
  VIEW_PARAMS,
  activeFilterCount,
  homeViewFromSearch,
  homeViewQuery,
  homeViewToSearch,
  rememberHomeView,
  useRememberedHomeView,
  type HomeView,
} from '../lib/homeView'
import { quoteKey, sortGroupsLive } from '../lib/homeSort'

// The most codes a live sort asks the quote vendor about: the server's live range (ADR 0055).
const LIVE_QUOTES_MAX = 500

export default function HomePage() {
  const { t, i18n } = useTranslation()
  const { catchLoad } = useLoadFailure()
  const { title } = useSite()
  const { token } = theme.useToken()
  const navigate = useNavigate()
  const { can, user } = useAuth()
  const appAccess = useAppAccess()
  const [sp, setSp] = useSearchParams()
  const [data, setData] = useState<HomeResp | null>(null)
  const dataRef = useRef(data)
  dataRef.current = data
  // An entry pinned to a platform installation shows only while the app can be opened, which the access list
  // alone cannot say once it is gone; so the hub's own directory is read. It is asked for alongside the home
  // page rather than after it, since that button waits for it and a second round trip in series made it appear
  // seconds after the rest of the strip on a slow link. Once the home page shows no such pin, it is dropped.
  const hasPlatformPin = (data?.links ?? []).some((l) => {
    const res = shortcutOfUrl(l.url)
    return !!res && !!shortcutAppKey(res)?.startsWith(PLATFORM_PIN_PREFIX)
  })
  const directory = useAppDirectory(user ?? null, !data || hasPlatformPin)
  const platformNames = useMemo(
    () => Object.fromEntries(directory.items.map((i) => [PLATFORM_PIN_PREFIX + i.installationId, appDisplayText(i.applicationId, i.display, i18n?.language || 'en-US').name])),
    [directory.items, i18n?.language],
  )
  // The installed apps' own icons, by pin key: an entry pinned to one with no icon chosen shows its icon.
  const platformDisplays = useMemo(
    () => Object.fromEntries(directory.items.map((i) => [PLATFORM_PIN_PREFIX + i.installationId, i.display])),
    [directory.items],
  )
  const [loading, setLoading] = useState(true)
  const [loadErr, setLoadErr] = useState('')
  const [openGroups, setOpenGroups] = useState<Record<number, boolean>>({}) // per-group reveal state (expand/modal/popover)
  const favorites = useFavorites()
  const favoriteMode = sp.get('view') === 'favorites'

  // The view (ADR 0055): the address bar names it; a plain address opens the one last used.
  const remembered = useRememberedHomeView()
  const urlView = useMemo(() => homeViewFromSearch(sp), [sp])
  const view: HomeView = urlView ?? remembered ?? DEFAULT_VIEW
  const keyword = sp.get('q') || ''
  const size = sp.get('size') || '30'
  const page = sp.get('page') || '1'
  const query = useMemo(() => {
    const q = homeViewQuery(view)
    if (keyword) q.set('q', keyword)
    q.set('size', size)
    q.set('page', page)
    return q.toString()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [JSON.stringify(view.filters), view.sort.key, view.sort.dir, keyword, size, page])

  // The address keeps the keyword, size and favourites tab of the page it replaces; the page restarts.
  const writeView = (next: HomeView, extra: Record<string, string | null> = {}) => {
    const out = homeViewToSearch(next)
    const keep: Record<string, string | null> = { q: keyword || null, size: sp.get('size'), view: sp.get('view'), ...extra }
    for (const [k, v] of Object.entries(keep)) if (v) out.set(k, v)
    // A view equal to the default still has to win over a remembered one, so it names its mode.
    if (![...out.keys()].some((k) => (VIEW_PARAMS as readonly string[]).includes(k))) out.set('mode', next.mode)
    setSp(out)
  }
  // The latest view asked for, ahead of the address bar catching up: a second change made before the
  // page re-renders builds on the first instead of on the view the page last drew.
  // It follows the address bar only when the address names a different view, so a render in between
  // (a feed refresh) cannot take back a change still on its way to the address bar.
  const latestView = useRef(view)
  const viewKey = JSON.stringify(view)
  const syncedKey = useRef(viewKey)
  if (syncedKey.current !== viewKey) {
    syncedKey.current = viewKey
    latestView.current = view
  }
  const updateView = (update: (v: HomeView) => HomeView) => {
    const prev = latestView.current
    const next = update(prev)
    latestView.current = next
    rememberHomeView(next)
    // A change of display mode alone keeps the page: the same cards, drawn another way.
    const sameResults = JSON.stringify(next.filters) === JSON.stringify(prev.filters) && next.sort.key === prev.sort.key && next.sort.dir === prev.sort.dir
    writeView(next, sameResults ? { page: sp.get('page') } : {})
  }
  const setView = (next: HomeView) => updateView(() => next)
  const clearKeyword = () => writeView(latestView.current, { q: null })

  const load = () => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<HomeResp>(`/api/home?${query}`)
      .then((r) => {
        setData(r)
        setLoadErr('')
      })
      // Without this the rejection was dropped and the page settled on a blank strip where the
      // reports go — no cards, no message, nothing to retry. The `data &&` guard below meant it
      // did not claim "no matching reports", but it did not say anything at all either.
      // A lost connection is not an answer: the page keeps what it has (or its spinner), and the
      // poll below runs again the moment the connection returns.
      .then(...settleOnAnswer(() => setLoading(false)))
      .catch(catchLoad(setLoadErr))
  }
  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query])

  // Auto-refresh: silently refetch the current view (no spinner) on a gentle interval while
  // the tab is visible, and the moment it becomes visible again — new reports appear without a
  // manual reload. skipLeading because the effect above already fetched this exact view on
  // mount. The hand-rolled version this replaces listened for focus AND visibilitychange, which
  // both fire on a tab switch, and had no in-flight guard: returning to the tab sent two
  // identical /api/home requests, and a slow answer could be overtaken by the next tick.
  useEffect(() => {
    // Clearing loadErr matters: the warning above the cards describes a request that has since
    // been superseded, and left alone it would sit over a list that is once again current.
    const refetch = () =>
      api
        .get<HomeResp>(`/api/home?${query}`)
        .then((r) => {
          setData(r)
          setLoadErr('')
          setLoading(false)
        })
        // A background refetch stays silent while the page has something to show; before the first
        // answer it settles the page like the initial load would (a connection loss still waits).
        .catch((e) => {
          const text = loadFailure(e, t)
          if (text === null) return
          setLoading(false)
          if (!dataRef.current) setLoadErr(text)
        })
    return startVisiblePoll(refetch, 60000, { skipLeading: true })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query])

  const changePage = (next: number, nextSize: number) => {
    const out = new URLSearchParams(sp)
    out.set('page', String(next))
    out.set('size', String(nextSize))
    if (!urlView) for (const [k, v] of homeViewToSearch(view)) out.append(k, v)
    if (![...out.keys()].some((k) => (VIEW_PARAMS as readonly string[]).includes(k))) out.set('mode', view.mode)
    setSp(out)
  }

  // The codes on THIS page of cards, not the whole feed: the feed is paginated and a filter change
  // replaces it, so asking about anything but what is rendered would send a third-party vendor a
  // list of symbols nobody is looking at. Memo-free, like the group buttons above — a fresh array
  // per render is cheap, and it is not what keeps the request from repeating: the silent 60s
  // refetch replaces `data` even when the cards are identical, so the hook keys its request on the
  // SYMBOLS rather than on the identity of whatever array it was handed.
  //
  // Nothing below waits on the result. `quotes` starts empty and the cards render from `data`
  // alone, so a vendor outage or a switched-off feature costs the grid a price and nothing else:
  // every card that names a code holds an EMPTY reserved line, 22px of it, forever. That is not
  // free and it is the better trade — the line is reserved from the report list alone precisely so
  // a late answer drops into a hole that is already the right size instead of re-flowing the whole
  // grid under somebody who has started reading (ReportCard's QUOTE_LINE_H says the rest). Paying
  // it while the feature is off is the price of never paying it while the feature works.
  //
  // Which lines a card shows is the administrator's configuration (ADR 0052). With the price line
  // hidden and nothing computed against it, the page asks the vendor for nothing at all.
  // Parsed once per feed, not once per card.
  const cards = useMemo(() => prepareCards(data?.cards), [data?.cards])
  const phone = useNarrow()
  // A live sort (ADR 0055 section 3): the server answers the live range, every card a price can
  // sort, and this page's share of the rest. The range is quoted whole and sorted here.
  const liveRange = data?.liveRange
  const quoteGroups = favoriteMode ? [] : liveRange ? liveRange.groups : data?.groups || []
  const { quotes, answered: quotesAnswered } = useHomeQuoteBatch(
    quoteGroups.map((g) => (g.market && g.symbol ? `${g.market}:${g.symbol}` : '')).filter(Boolean),
    cards.needsQuotes || !!liveRange,
    liveRange ? LIVE_QUOTES_MAX : undefined,
  )
  // The size the server paged by (it accepts 15, 30 or 50), so the live slice matches its share of the rest.
  const sizeN = data?.size || Number(size)
  const pageN = data?.page ?? 1
  const { rows, outsideLive } = useMemo(() => {
    if (!data) return { rows: [], outsideLive: undefined }
    if (!data.liveRange) return { rows: data.groups, outsideLive: undefined }
    const sorted = sortGroupsLive(data.liveRange.groups, view.sort, cards, quotes, quotesAnswered)
    const lo = (pageN - 1) * sizeN
    const inPage = sorted.slice(lo, lo + sizeN)
    return { rows: [...inPage, ...data.groups], outsideLive: new Set(data.groups.map((g) => g.key)) }
  }, [data, view.sort, cards, quotes, quotesAnswered, pageN, sizeN])
  const filtered = activeFilterCount(view) > 0 || !!keyword
  const clearFilters = () => {
    const next = { ...latestView.current, filters: NO_FILTERS }
    latestView.current = next
    rememberHomeView(next)
    writeView(next, { q: null })
  }

  // The server sends nothing here until a second written form exists, so the filter appears the day
  // one does and never before.
  const versionOptions = (data?.versions || []).map((v) => ({ value: v.name, label: versionLabel(v.name, v.label, t) }))

  // Render one entry button. A shortcut link (url = "rp:<action>[:<target>]") triggers an
  // internal action, optionally pre-selected on a specific target; a shortcut whose target the
  // viewer lacks permission for (run-analysis without run_batch, or an entry pinned to a
  // permission-gated built-in app) is hidden (returns null).
  const renderLink = (l: LinkItem) => {
    const icon = <EntryIcon icon={l.icon} url={l.url} displays={platformDisplays} />
    const res = shortcutOfUrl(l.url)
    if (res) {
      const perm = shortcutPerm(res)
      if (perm && !can(perm)) return null
      // An entry button pinned to an app the reader's OU has closed (ADR 0048) is hidden like one
      // pinned to an app the reader lacks the permission for.
      const appKey = shortcutAppKey(res)
      if (appKey && !appAccess.isOpen(appKey)) return null
      const installation = platformPinId(appKey)
      if (installation) {
        // Until the directory answers nothing is shown (no flash of a button that may vanish); if it cannot be
        // read the access list alone decides. A page of the directory that does not hold the app proves nothing.
        if (directory.loading) return null
        if (!directory.failed) {
          const entry = directory.items.find((i) => i.installationId === installation)
          if (entry ? !entry.openable : !directory.nextCursor) return null
        }
      }
      return (
        <Button key={l.id} icon={icon} onClick={() => triggerShortcut(res.shortcut, navigate, res.param)}>
          {linkDisplayLabel(l, t, platformNames)}
        </Button>
      )
    }
    const newTab = l.newTab !== false // default: open in a new tab
    return (
      <Button key={l.id} icon={icon} href={l.url} target={newTab ? '_blank' : undefined} rel={newTab ? 'noreferrer' : undefined}>
        {linkDisplayLabel(l, t)}
      </Button>
    )
  }
  const allLinks = data?.links || []
  const linkGroups = [...(data?.linkGroups || [])].sort((a, b) => a.ord - b.ord)
  const topLinks = allLinks.filter((l) => !(l.groupId && l.groupId > 0))
  // A group's buttons (run-batch-gated ones dropped), memo-free: recomputed per render is cheap.
  const groupButtons = (gid: number) =>
    allLinks
      .filter((l) => l.groupId === gid)
      .sort((a, b) => a.ord - b.ord)
      .map(renderLink)
      .filter(Boolean)
  const toggleGroup = (id: number) => setOpenGroups((o) => ({ ...o, [id]: !o[id] }))
  // A folded group (expand/popover/modal) shows one trigger button: its admin-chosen icon (or a
  // folder by default) + name, with a small down caret to signal it opens more. The caret points
  // down and the popover opens downward (placement="bottom") so the two agree.
  const renderTrigger = (g: (typeof linkGroups)[number]) => {
    const buttons = groupButtons(g.id)
    if (buttons.length === 0) return null
    const label = g.name || t('home.more')
    const GroupIcon = g.icon ? linkIconComponent(g.icon) : FolderOutlined
    const inner = (
      <>
        {label} <DownOutlined style={{ fontSize: 11 }} />
      </>
    )
    if (g.mode === 'popover') {
      return (
        <Popover
          key={g.id}
          trigger="click"
          placement="bottom"
          open={!!openGroups[g.id]}
          onOpenChange={(v) => setOpenGroups((o) => ({ ...o, [g.id]: v }))}
          content={
            <Space size={[8, 8]} wrap style={{ maxWidth: 320 }} onClickCapture={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))}>
              {buttons}
            </Space>
          }
        >
          <Button icon={<GroupIcon />}>{inner}</Button>
        </Popover>
      )
    }
    return (
      <Button key={g.id} icon={<GroupIcon />} onClick={() => toggleGroup(g.id)}>
        {inner}
      </Button>
    )
  }

  // Folding-group trigger buttons (popover / expand / modal groups — 'row' groups render their
  // own line below), computed once so the triggers row only renders when there is at least one.
  const groupTriggers = linkGroups.filter((g) => g.mode !== 'row').map(renderTrigger).filter(Boolean)

  return (
    <Space orientation="vertical" size={24} style={{ width: '100%' }}>
      {/* Hero: main search */}
      <div style={{ textAlign: 'center', paddingTop: 24 }}>
        <Typography.Title
          level={3}
          style={{ marginBottom: 20, display: 'inline-flex', alignItems: 'center', gap: 10 }}
        >
          <SiteLogo size={28} color={token.colorPrimary} />
          {title}
        </Typography.Title>
        <div className="rp-home-search-row">
          <div className="rp-home-search-row__input">
            <Omnibox initial={keyword} />
          </div>
        </div>
      </div>

      {/* Quick links: ungrouped buttons inline + admin-defined groups, each shown per its
          own mode (own row / inline expand / floating popover / modal dialog). */}
      {(topLinks.length > 0 || linkGroups.length > 0) && (
        <div style={{ textAlign: 'center' }}>
          <Space orientation="vertical" size={12} style={{ width: '100%' }}>
            {/* Row 1: the ungrouped top-level entry buttons. */}
            {topLinks.length > 0 && (
              <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                {topLinks.map(renderLink)}
              </Space>
            )}
            {/* Row 2: the folding-group triggers on their own line, so groups can grow and wrap
                independently without crowding the entry buttons above. */}
            {groupTriggers.length > 0 && (
              <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                {groupTriggers}
              </Space>
            )}
            {/* Own-row groups, and inline-expand groups when open — each on its own line. */}
            {linkGroups.map((g) => {
              const buttons = groupButtons(g.id)
              if (buttons.length === 0) return null
              if (g.mode === 'row')
                return (
                  <Space key={g.id} size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                    {g.showLabel && g.name && (
                      <Typography.Text type="secondary" style={{ marginInlineEnd: 4 }}>
                        {g.name}
                      </Typography.Text>
                    )}
                    {buttons}
                  </Space>
                )
              if (g.mode === 'expand' && openGroups[g.id])
                return (
                  <div key={g.id} className="rp-reveal" style={{ textAlign: 'center' }}>
                    <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                      {buttons}
                    </Space>
                  </div>
                )
              return null
            })}
          </Space>
        </div>
      )}

      {/* Modal-mode groups open their buttons in a centered dialog. */}
      {linkGroups
        .filter((g) => g.mode === 'modal')
        .map((g) => (
          <Modal key={g.id} open={!!openGroups[g.id]} onCancel={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))} footer={null} title={g.name || t('home.more')}>
            <Space size={[8, 8]} wrap onClickCapture={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))}>
              {groupButtons(g.id)}
            </Space>
          </Modal>
        ))}

      <div style={{ display: 'flex', justifyContent: 'center' }}>
        <Segmented
          value={favoriteMode ? 'favorites' : 'reports'}
          options={[
            { label: t('favorite.reports'), value: 'reports' },
            { label: `${t('favorite.title')} (${favorites.items.length})`, value: 'favorites' },
          ]}
          onChange={(value) => {
            // A copy of the whole address: a repeated parameter (several report types) keeps every value.
            const next = new URLSearchParams(sp)
            if (value === 'favorites') next.set('view', 'favorites')
            else next.delete('view')
            setSp(next)
          }}
        />
      </div>

      {/* Card list */}
      {favoriteMode ? (
        <FavoritesGrid
          items={favorites.items}
          loading={!favorites.loaded || favorites.loading}
          error={favorites.error}
          reordering={favorites.reordering}
          onRetry={() => void favorites.ensureLoaded(true).catch(() => {})}
          onReorder={favorites.reorder}
        />
      ) : <>
      <HomeViewBar
        view={view}
        onChange={updateView}
        types={data?.types || []}
        kinds={data?.kinds || []}
        versions={versionOptions}
        cards={cards}
        keyword={keyword}
        onClearKeyword={clearKeyword}
        onClearAll={clearFilters}
        liveRange={liveRange ? { count: liveRange.groups.length, days: liveRange.days, max: liveRange.max } : null}
        narrow={phone}
        total={data?.totalRuns}
      />
      {/* A live sort is not an order until the prices answer: the range waits rather than jumping. */}
      <Spin spinning={loading || (!!liveRange && !quotesAnswered)}>
        {/* A filter change that fails leaves the PREVIOUS answer on screen, which under the new
            filters is the wrong one. Say so above it rather than passing it off as the result. */}
        {loadErr && data && (
          <Alert
            type="warning"
            showIcon
            title={t('common.loadFailedContent')}
            description={loadErr}
            action={<Button size="small" onClick={load}>{t('common.retry')}</Button>}
          />
        )}
        {loadErr && !data ? (
          <Result
            status="warning"
            title={t('common.loadFailedContent')}
            subTitle={loadErr}
            extra={<Button onClick={load}>{t('common.retry')}</Button>}
          />
        ) : data && rows.length === 0 && !filtered ? (
          <Empty description={t('home.empty')} style={{ padding: '60px 0' }} />
        ) : data && rows.length === 0 && view.mode !== 'table' ? (
          <NoMatches onClear={clearFilters} />
        ) : (
          // Keyed by mode, so a switch fades the new layout in rather than snapping (guidelines: motion).
          <div key={view.mode} className="rp-home-results">
            {view.mode === 'table' ? (
              <HomeTable
                groups={rows}
                cards={cards}
                quotes={quotes}
                quotesAnswered={quotesAnswered}
                outsideLive={outsideLive}
                kindColors={data?.kindColors}
                sort={view.sort}
                onSort={(sort) => updateView((v) => ({ ...v, sort }))}
                loading={!data}
                filtered={filtered}
                onClearFilters={clearFilters}
              />
            ) : view.mode === 'list' ? (
              <HomeList groups={rows} cards={cards} quotes={quotes} quotesAnswered={quotesAnswered} outsideLive={outsideLive} />
            ) : (
              <Row gutter={[16, 16]}>
                {rows.map((g) => (
                  <Col key={g.key} xs={24} sm={12} lg={8} xl={6}>
                    <ReportCard
                      g={g}
                      kindColors={data?.kindColors}
                      quote={outsideLive?.has(g.key) ? undefined : quotes.get(quoteKey(g))}
                      cards={cards}
                      quotesAnswered={quotesAnswered}
                      phone={phone}
                      outsideLive={!!outsideLive?.has(g.key)}
                    />
                  </Col>
                ))}
              </Row>
            )}
          </div>
        )}
      </Spin>
      </>}

      {/* Pagination — flex-centered (textAlign doesn't center antd's flex Pagination) */}
      {!favoriteMode && !!data && data.totalRuns > 0 && (
        <div style={{ display: 'flex', justifyContent: 'center', paddingTop: 8 }}>
          <Pagination
            current={data.page}
            pageSize={sizeN}
            total={data.totalRuns}
            showSizeChanger
            pageSizeOptions={['15', '30', '50']}
            onChange={changePage}
            showTotal={(total) => `${total} ${t('home.reports')}`}
          />
        </div>
      )}
    </Space>
  )
}
