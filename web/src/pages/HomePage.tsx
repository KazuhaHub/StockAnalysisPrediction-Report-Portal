import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Alert,
  App,
  Button,
  Col,
  Empty,
  Modal,
  Pagination,
  Popover,
  Result,
  Row,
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
import HolidayHat from '../components/HolidayHat'
import HolidaySnow from '../components/HolidaySnow'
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
import { notifyError } from '../lib/notify'
import { versionLabel } from '../lib/versionLabel'
import { useFavorites } from '../favorites'
import HomeViewBar from '../components/HomeViewBar'
import { HomeList, HomeTable } from '../components/HomeResults'
import HomeViewTabs, { type ViewAction, type ViewTab } from '../components/HomeViewTabs'
import HomeEmpty from '../components/HomeEmpty'
import {
  DEFAULT_SORT,
  DEFAULT_VIEW,
  LEGACY_FAV_PARAM,
  NO_FILTERS,
  VIEW_PARAMS,
  activeFilterCount,
  homeViewFromSearch,
  homeViewQuery,
  homeViewToSearch,
  sortKeyIsLive,
  viewKey as keyOfView,
  type HomeView,
} from '../lib/homeView'
import { quoteKey, sortGroupsLive } from '../lib/homeSort'
import { condIsLive, filterGroupsLive } from '../lib/homeConds'
import { BUILTIN_VIEW_ID, SharedViewsConflict, newViewId, openingViewId, readSharedViews, saveMyViews, setMyDefault, useMyViews, useMyViewsSettled, useSharedViews, type SavedView, type SharedViews } from '../lib/homeViews'
import { useIsAdmin } from '../auth'
import type { PreparedCards } from '../lib/cardFields'

/** The cards with the view's own choice of items (ADR 0055 step 2): a subset of the site's, reordered. */
function withItems(cards: PreparedCards, items: string[] | null): PreparedCards {
  if (!items) return cards
  const chosen = items.map((id) => cards.items.find((p) => p.item.id === id)).filter((p) => !!p)
  return { ...cards, items: chosen }
}

// The most codes a live sort asks the quote vendor about: the server's live range (ADR 0055).
const LIVE_QUOTES_MAX = 500

export default function HomePage() {
  const searchBox = useRef<HTMLDivElement>(null)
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

  // The view (ADR 0055). Saved views are the site's (with the built-in one first) and the reader's own;
  // `v` in the address names the open one, and a plain address opens the reader's default, else the
  // site's. View parameters in the address are the view on screen when it differs from the saved one.
  const { message } = App.useApp()
  const admin = useIsAdmin()
  const my = useMyViews()
  const { shared: sharedOrNull, save: saveShared } = useSharedViews()
  const shared: SharedViews = sharedOrNull ?? readSharedViews(null)
  // Which view opens depends on the site's views and the reader's own default: until both are known
  // the page neither asks for the feed nor writes a view, so its first answer is already the right view's.
  // The tabs and the bar are drawn meanwhile and may move to the reader's default when it arrives.
  const mySettled = useMyViewsSettled()
  const viewsReady = sharedOrNull !== null && mySettled
  const tabs: ViewTab[] = useMemo(
    () => [
      { id: BUILTIN_VIEW_ID, name: t('homeView.views.all'), view: DEFAULT_VIEW, scope: 'shared' as const },
      ...shared.views.map((v) => ({ ...v, scope: 'shared' as const })),
      ...my.views.map((v) => ({ ...v, scope: 'mine' as const })),
    ],
    [shared.views, my.views, t],
  )
  const currentId = (() => {
    const named = sp.get('v')
    if (named && tabs.some((x) => x.id === named)) return named
    const opening = openingViewId(my, shared)
    return tabs.some((x) => x.id === opening) ? opening : BUILTIN_VIEW_ID
  })()
  const currentTab = tabs.find((x) => x.id === currentId) ?? tabs[0]
  const urlView = useMemo(() => homeViewFromSearch(sp), [sp])
  const view: HomeView = urlView ?? currentTab.view
  const dirty = !!urlView && keyOfView(urlView) !== keyOfView(currentTab.view)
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
  }, [JSON.stringify(view.filters), JSON.stringify(view.conds), view.sort.key, view.sort.dir, keyword, size, page])

  // The address keeps the keyword, size and favourites tab of the page it replaces; the page restarts.
  const writeView = (next: HomeView, extra: Record<string, string | null> = {}, base: SavedView = currentTab) => {
    // Before the site's views are known the saved view on screen may not be the one that opens.
    if (!viewsReady) return
    // The saved view itself is just its id; a view that differs from it is written out in full.
    const same = keyOfView(next) === keyOfView(base.view)
    const out = same ? new URLSearchParams() : homeViewToSearch(next)
    const keep: Record<string, string | null> = { v: base.id, q: keyword || null, size: sp.get('size'), ...extra }
    for (const [k, v] of Object.entries(keep)) if (v) out.set(k, v)
    // A changed view equal to the built-in one still has to win over the saved one, so it names its mode.
    if (!same && ![...out.keys()].some((k) => (VIEW_PARAMS as readonly string[]).includes(k))) out.set('mode', next.mode)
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
    if (!viewsReady) return
    const prev = latestView.current
    const next = update(prev)
    latestView.current = next
    // A change of display mode or of the items shown keeps the page: the same cards, drawn another way.
    const sameResults =
      JSON.stringify(next.filters) === JSON.stringify(prev.filters) &&
      JSON.stringify(next.conds) === JSON.stringify(prev.conds) &&
      next.sort.key === prev.sort.key &&
      next.sort.dir === prev.sort.dir
    writeView(next, sameResults ? { page: sp.get('page') } : {})
  }
  const setView = (next: HomeView) => updateView(() => next)
  // The released address of the removed favourites tab opens the feed with "only favourites" on
  // (homeViewFromSearch reads it); here it is rewritten once to the filter's own form, in place.
  useEffect(() => {
    if (sp.get(LEGACY_FAV_PARAM) !== 'favorites') return
    const out = new URLSearchParams(sp)
    out.delete(LEGACY_FAV_PARAM)
    out.set('fav', '1')
    setSp(out, { replace: true })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sp])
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
    if (viewsReady) load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, viewsReady])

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
    if (!viewsReady) return
    return startVisiblePoll(refetch, 60000, { skipLeading: true })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, viewsReady])

  const changePage = (next: number, nextSize: number) => {
    if (!viewsReady) return
    const out = new URLSearchParams(sp)
    out.set('page', String(next))
    out.set('size', String(nextSize))
    if (!out.has('v')) out.set('v', currentTab.id)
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
  const siteCards = useMemo(() => prepareCards(data?.cards), [data?.cards])
  const cards = useMemo(() => withItems(siteCards, view.items), [siteCards, view.items])
  const phone = useNarrow()
  // A live sort (ADR 0055 section 3): the server answers the live range, every card a price can
  // sort, and this page's share of the rest. The range is quoted whole and sorted here.
  const liveRange = data?.liveRange
  const quoteGroups = liveRange ? liveRange.groups : data?.groups || []
  const { quotes, answered: quotesAnswered } = useHomeQuoteBatch(
    quoteGroups.map((g) => (g.market && g.symbol ? `${g.market}:${g.symbol}` : '')).filter(Boolean),
    cards.needsQuotes || !!liveRange,
    liveRange ? LIVE_QUOTES_MAX : undefined,
  )
  // The size the server paged by (it accepts 15, 30 or 50), so the live slice matches its share of the rest.
  const sizeN = data?.size || Number(size)
  const pageN = data?.page ?? 1
  const liveConds = view.conds.some((c) => condIsLive(c, siteCards))
  const { rows, outsideLive, total, shownPage } = useMemo(() => {
    if (!data) return { rows: [], outsideLive: undefined, total: 0, shownPage: 1 }
    if (!data.liveRange) return { rows: data.groups, outsideLive: undefined, total: data.totalRuns, shownPage: data.page }
    // The live range: narrowed by the live conditions, sorted by a live column (the server already
    // ordered it by a stored one), paged here. Under a live condition nothing outside it can match.
    let range = filterGroupsLive(data.liveRange.groups, view.conds, siteCards, quotes, quotesAnswered)
    if (sortKeyIsLive(view.sort.key, siteCards)) range = sortGroupsLive(range, view.sort, siteCards, quotes, quotesAnswered)
    // The server paged by the range before the browser narrowed it: a page past what the live
    // conditions kept shows their last page, not an empty one.
    const p = liveConds ? Math.min(pageN, Math.max(1, Math.ceil(range.length / sizeN))) : pageN
    const lo = (p - 1) * sizeN
    const inPage = range.slice(lo, lo + sizeN)
    return {
      rows: [...inPage, ...data.groups],
      outsideLive: new Set(data.groups.map((g) => g.key)),
      total: liveConds ? range.length : data.totalRuns,
      shownPage: p,
    }
  }, [data, view.sort, view.conds, siteCards, quotes, quotesAnswered, pageN, sizeN, liveConds])
  const filterCount = activeFilterCount(view) + (keyword ? 1 : 0)
  const filtered = filterCount > 0
  const clearFilters = () => {
    const next = { ...latestView.current, filters: NO_FILTERS, conds: [] }
    latestView.current = next
    writeView(next, { q: null })
  }
  // The chip line's "clear all" also clears a changed sort, whose chip sits on that line; an empty
  // result's "clear filters" leaves the sort, which never hid anything.
  const clearAll = () => {
    const next = { ...latestView.current, filters: NO_FILTERS, conds: [], sort: DEFAULT_SORT }
    latestView.current = next
    writeView(next, { q: null })
  }

  // The server sends nothing here until a second written form exists, so the filter appears the day
  // one does and never before.
  // ---- saved views (ADR 0055 steps 2 and 3) ----
  const goTo = (id: string) => {
    const out = new URLSearchParams()
    out.set('v', id)
    if (keyword) out.set('q', keyword)
    if (sp.get('size')) out.set('size', sp.get('size') as string)
    setSp(out)
  }
  const writeMine = (list: SavedView[]) => {
    if (!saveMyViews(list)) {
      message.warning(t('homeView.views.tooMany'))
      return false
    }
    return true
  }
  const writeShared = async (next: SharedViews) => {
    try {
      await saveShared(next)
      return true
    } catch (e) {
      notifyError(e instanceof SharedViewsConflict ? t('homeView.views.conflict') : t('common.error'))
      return false
    }
  }
  const onViewAction = async (a: ViewAction) => {
    const working = latestView.current
    const find = (id: string) => tabs.find((x) => x.id === id)
    switch (a.kind) {
      case 'select': {
        if (a.id === currentTab.id) return
        if (dirty) message.info(t('homeView.views.discarded'))
        goTo(a.id)
        return
      }
      case 'revert':
        goTo(currentTab.id)
        message.success(t('homeView.views.reverted'))
        return
      case 'save': {
        const v = currentTab
        const ok =
          v.scope === 'mine'
            ? writeMine(my.views.map((x) => (x.id === v.id ? { ...x, view: working } : x)))
            : await writeShared({ ...shared, views: shared.views.map((x) => (x.id === v.id ? { ...x, view: working } : x)) })
        if (!ok) return
        goTo(v.id)
        message.success(t(v.scope === 'shared' ? 'homeView.views.savedShared' : 'homeView.views.saved', { name: v.name }))
        return
      }
      case 'saveAs': {
        const nv: SavedView = { id: newViewId(), name: a.name, view: working }
        const ok = a.scope === 'shared' ? await writeShared({ ...shared, views: [...shared.views, nv] }) : writeMine([...my.views, nv])
        if (!ok) return
        goTo(nv.id)
        message.success(t('homeView.views.savedAs', { name: a.name }))
        return
      }
      case 'rename': {
        const v = find(a.id)
        if (!v) return
        const ok =
          v.scope === 'mine'
            ? writeMine(my.views.map((x) => (x.id === a.id ? { ...x, name: a.name } : x)))
            : await writeShared({ ...shared, views: shared.views.map((x) => (x.id === a.id ? { ...x, name: a.name } : x)) })
        if (ok) message.success(t('homeView.views.renamed'))
        return
      }
      case 'copy': {
        const v = find(a.id)
        if (!v) return
        const nv: SavedView = { id: newViewId(), name: t('homeView.views.copyName', { name: v.name }).slice(0, 30), view: v.id === currentTab.id ? working : v.view }
        if (!writeMine([...my.views, nv])) return
        goTo(nv.id)
        message.success(t('homeView.views.copied'))
        return
      }
      case 'delete': {
        const v = find(a.id)
        if (!v) return
        const ok = v.scope === 'mine' ? writeMine(my.views.filter((x) => x.id !== a.id)) : await writeShared({ ...shared, views: shared.views.filter((x) => x.id !== a.id) })
        if (!ok) return
        if (my.defaultId === a.id) setMyDefault(null)
        if (currentTab.id === a.id) {
          const out = new URLSearchParams()
          if (keyword) out.set('q', keyword)
          setSp(out)
        }
        message.success(t('homeView.views.deleted'))
        return
      }
      case 'myDefault':
        setMyDefault(a.id)
        message.success(t(a.id ? 'homeView.views.myDefaultSet' : 'homeView.views.myDefaultUnset'))
        return
      case 'siteDefault':
        if (await writeShared({ ...shared, default: a.id === BUILTIN_VIEW_ID ? '' : a.id })) message.success(t('homeView.views.siteDefaultSet'))
        return
      case 'share': {
        const v = my.views.find((x) => x.id === a.id)
        if (!v || !(await writeShared({ ...shared, views: [...shared.views, v] }))) return
        writeMine(my.views.filter((x) => x.id !== a.id))
        message.success(t('homeView.views.sharedDone'))
        return
      }
      case 'unshare': {
        const v = shared.views.find((x) => x.id === a.id)
        if (!v || !writeMine([...my.views, v])) return
        if (!(await writeShared({ ...shared, views: shared.views.filter((x) => x.id !== a.id) }))) {
          saveMyViews(my.views)
          return
        }
        message.success(t('homeView.views.unsharedDone'))
        return
      }
      case 'liveDays':
        if (await writeShared({ ...shared, liveDays: a.days })) {
          message.success(t('homeView.views.liveDaysSet', { days: a.days }))
          load()
        }
        return
    }
  }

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
    <div className="rp-snow-host">
      <HolidaySnow target={searchBox} />
      <Space orientation="vertical" size={24} style={{ width: '100%' }}>
        {/* Hero: main search */}
        <div style={{ textAlign: 'center', paddingTop: 24 }}>
          <Typography.Title
            level={3}
            style={{ marginBottom: 20, display: 'inline-flex', alignItems: 'center', gap: 10 }}
          >
            <HolidayHat><SiteLogo size={28} color={token.colorPrimary} /></HolidayHat>
            {title}
          </Typography.Title>
          <div className="rp-home-search-row">
            <div ref={searchBox} className="rp-home-search-row__input">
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

        {/* The report feed: the saved views' tabs, the bar's controls beside them, editing the view on
            screen. Favourites are a filter of the feed ("only favourites"), not a view of their own. */}
        <div className="rp-home-feedhead">
        <HomeViewBar
          tabs={(extra) => (
            <HomeViewTabs
              tabs={tabs}
              current={currentTab.id}
              dirty={dirty}
              admin={admin}
              siteDefault={shared.default}
              myDefault={my.defaultId}
              liveDays={shared.liveDays}
              onAction={(a) => void onViewAction(a)}
              compact={phone}
              extra={extra}
            />
          )}
          view={view}
          onChange={updateView}
          types={data?.types || []}
          kinds={data?.kinds || []}
          versions={versionOptions}
          cards={siteCards}
          today={siteCards.today}
          keyword={keyword}
          onClearKeyword={clearKeyword}
          onClearAll={clearAll}
          favCount={favorites.loaded ? favorites.items.length : undefined}
          liveRange={liveRange ? { count: liveRange.groups.length, days: liveRange.days, max: liveRange.max } : null}
          narrow={phone}
          total={data ? total : undefined}
        />
        {data && total > 0 && (
          <div className="rp-home-resbar">
            <span>{t('homeView.count', { count: total })}</span>
            {view.mode === 'table' && <span>{t('homeView.tableHint')}</span>}
            {view.mode === 'list' && cards.items.length > 0 && (
              <span>{t('homeView.listHint', { items: cards.items.slice(0, 2).map((p) => p.item.label ?? p.item.id).join(t('common.listSeparator')) })}</span>
            )}
          </div>
        )}
        </div>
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
          ) : data && rows.length === 0 ? (
            <HomeEmpty filters={filterCount} onClear={clearFilters} />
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

        {/* Pagination — flex-centered (textAlign doesn't center antd's flex Pagination) */}
        {!!data && total > 0 && (
          <div style={{ display: 'flex', justifyContent: 'center', paddingTop: 8 }}>
            <Pagination
              current={shownPage}
              pageSize={sizeN}
              total={total}
              showSizeChanger
              pageSizeOptions={['15', '30', '50']}
              onChange={changePage}
              showTotal={(total) => `${total} ${t('home.reports')}`}
            />
          </div>
        )}
      </Space>
    </div>
  )
}
