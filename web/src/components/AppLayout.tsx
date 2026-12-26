import { launcherColumns } from '../lib/launcherGrid'
import { useCrumbTailValue } from '../lib/crumbTail'
import { Suspense, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { Badge, Breadcrumb, Button, Divider, Dropdown, Grid, Layout, Popover, Segmented, Select, Space, theme } from 'antd'
import { ApiOutlined, CodeOutlined, AppstoreOutlined, AuditOutlined, DownOutlined, DownloadOutlined, EditOutlined, GlobalOutlined, LineChartOutlined, LogoutOutlined, MessageOutlined, PlayCircleOutlined, SettingOutlined, ShareAltOutlined, UnorderedListOutlined, UserOutlined } from '@ant-design/icons'
import { Link, Outlet, useLocation, useNavigate } from 'react-router'
import { ConnectionContent, ConnectionNotice } from './ConnectionBoundary'
import { useTranslation } from 'react-i18next'
import { usePrefs } from '../prefs'
import { useReaderPrefs } from '../reader'
import { useAuth } from '../auth'
import { useApiAvailable } from '../lib/useApiAvailable'
import { useMcpAvailable } from '../lib/useMcpAvailable'
import { useAppAccess } from '../appAccess'
import { SiteLogo, useSite } from '../site'
import { sanitizeFooterHtml } from '../lib/footerHtml'
import { QUEUE_EVENT, RUN_ANALYSIS_EVENT } from '../lib/shortcuts'
import { UNCHANGED, forgetTags, getIfChanged, type TagHolder } from '../lib/conditionalGet'
import { prefetch } from '../lib/prefetch'
import { queueOnScreen } from '../lib/queueWatch'
import { useQueueScope, withQueueScope } from '../lib/queueScope'
import { startVisiblePoll } from '../lib/visiblePoll'
import Omnibox from './Omnibox'
import ScrollToTop from './ScrollToTop'
import RunAnalysisModal from './RunAnalysisModal'
import QueueDrawer, { type DrawerTab } from './QueueDrawer'
import JobDetailHost from './JobDetailHost'
import { CLOSE_TASKS_EVENT } from '../lib/jobDetailStore'
import { AnnouncementPopup, AnnouncementStrip } from './SiteAnnouncement'
import { UpdateBanner, UpdateProvider } from './UpdateProvider'
import VersionLabel from './VersionLabel'
import UserAvatar from './UserAvatar'
import LoginActivityNotice from './LoginActivityNotice'
import ReadQuotaNotice from './ReadQuotaNotice'
import NotificationStack from './NotificationStack'
import NotificationBell from './NotificationBell'
import { useExportPolicy } from '../lib/useExportPolicy'
import { useSharePolicy } from '../lib/useSharePolicy'
import { EXPORTS_CHANGED_EVENT, type ExportsChangedDetail } from '../lib/exportJobs'
import { isActiveTask } from '../lib/useMyTasks'
import { useTaskCenter } from '../lib/useTaskCenter'
import type { BatchQueueSummary } from '../api/types'
import { AutoIcon, MoonIcon, SunIcon } from './icons'
import { LoadingPlaceholder } from './LoadGate'

const { Header, Content, Footer } = Layout

// The shell is wrapped in the update coordinator so the banner, the footer's version label and the
// management rail's copy of it all read one piece of state, and so the release-note dialog is
// mounted exactly once for every route — portal and /manage alike.
export default function AppLayout() {
  const { user, showVersion } = useAuth()
  return (
    <UpdateProvider user={user ?? ''} showVersion={showVersion}>
      <AppShell />
    </UpdateProvider>
  )
}

function AppShell() {
  const { t } = useTranslation()
  const { settings, title } = useSite()
  const { mode, setMode, lang, setLang, langs } = usePrefs()
  const { user, name, admin, showVersion, forecast, can, logout } = useAuth()
  const [queueScope] = useQueueScope(admin)
  const navigate = useNavigate()
  const loc = useLocation()
  const { token } = theme.useToken()
  const screens = Grid.useBreakpoint()
  const compact = !screens.md // phone / small tablet
  const onHome = loc.pathname === '/'
  // The admin console runs full-bleed (its own left rail wants the whole width) and
  // suppresses the reader-facing announcement banner, which is noise for an operator.
  const onManage = loc.pathname === '/manage' || loc.pathname.startsWith('/manage/')
  // Reading routes are roomier than the default 1240 cap so the reader can center a
  // comfortably-wide column with the timeline in the left gutter; "wide" mode widens more.
  const { wide } = useReaderPrefs()
  const onReader = /^\/(stock|run)\//.test(loc.pathname)
  // The chat page is a fixed full-height app (like a messenger): it fills the viewport
  // below the header, has no page footer, and only its message thread scrolls — so there's
  // a single scrollbar, not one for the page plus one for the thread.
  const onChat = loc.pathname === '/chat'
  // An app's own page and its administration page are the same sandboxed document in the same shell.
  const onAppV2 = loc.pathname.startsWith('/apps/v2/') || loc.pathname.startsWith('/apps/manage/')
  const boundedSurface = onChat || onAppV2
  // Mobile chat is a focused, messenger-like surface: collapse global navigation chrome so
  // the thread and composer get nearly the full viewport. Desktop keeps the full portal header.
  const chatFocus = compact && onChat
  const contentMaxWidth = onReader ? (wide ? 1760 : 1440) : 1240
  // A back-navigation breadcrumb under the header. Shown on the main pages (apps + children, queue,
  // chat, reader) but not on the home page (nothing to trace) or /manage (it has its own left rail).
  // Ancestors are links; the current page is plain text. Third-party app pages (/apps/x/:id) show
  // Home > Apps with both linked, since the app's own name isn't available in the layout.
  const crumbTail = useCrumbTailValue()
  const crumbs = useMemo<{ label: string; to?: string }[]>(() => {
    const p = loc.pathname
    const home = { label: t('nav.home'), to: '/' }
    const apps = { label: t('nav.apps'), to: '/apps' }
    if (p === '/apps') return [home, { label: t('nav.apps') }]
    if (p === '/apps/recurring') return [home, apps, { label: t('nav.recurring') }]
    // The editor pages sit under the list. The list passes the task's name as router state; a deep
    // link has only the id, so it gets the generic title.
    if (p === '/apps/recurring/new' || /^\/apps\/recurring\/[^/]+$/.test(p)) {
      const named = typeof (loc.state as { crumb?: unknown } | null)?.crumb === 'string' ? (loc.state as { crumb: string }).crumb : ''
      const label = p === '/apps/recurring/new' ? t('recurring.new') : named || t('recurring.edit')
      return [home, apps, { label: t('nav.recurring'), to: '/apps/recurring' }, { label }]
    }
    if (p === '/apps/batch') return [home, apps, { label: t('nav.batch') }]
    if (p.startsWith('/apps/x/')) return [home, apps]
    // An app's page names its own last item once its data is in (useCrumbTail): until then there is no trail, so the
    // breadcrumb appears with the page, whole, and is never the shorter one grown later.
    if (p.startsWith('/apps/v2/') || p.startsWith('/apps/manage/')) return crumbTail === undefined ? [] : crumbTail ? [home, apps, { label: crumbTail }] : [home, apps]
    if (p === '/queue') return [home, { label: t('nav.queue') }]
    if (p === '/notifications') return [home, { label: t('inbox.title') }]
    if (p === '/chat') return [home, { label: t('nav.chat') }]
    if (p === '/forecast') return [home, { label: t('nav.forecast_record') }]
    if (p.startsWith('/stock/') || p.startsWith('/run/')) return [home, { label: decodeURIComponent(p.split('/')[2] || '') }]
    return []
  }, [loc.pathname, loc.state, t, crumbTail])
  const showCrumbs = crumbs.length > 0 && !onManage && !chatFocus
  // Reset the routed Suspense boundary when the top-level page changes, so navigating to a not-yet-
  // loaded chunk shows the spinner at once instead of freezing on the previous page (React 19 + RR7
  // keep the old UI during the transition otherwise). /manage/* collapses to one key — its tabs are
  // nested under ManageLayout, which owns its own Suspense, so its shell must not remount per tab.
  // App subroutes share one mounted document; a different installation retires it.
  const suspenseKey = loc.pathname.startsWith('/manage') ? '/manage'
    : onAppV2 ? loc.pathname.split('/').slice(0, 4).join('/') : loc.pathname
  const [runOpen, setRunOpen] = useState(false)
  const [runTargetId, setRunTargetId] = useState<number | undefined>() // pinned workflow from an entry-button shortcut
  // The Tasks drawer (runs and exports) and the tab it is on.
  const [queueOpen, setQueueOpen] = useState(false)
  const [drawerTab, setDrawerTab] = useState<DrawerTab>('runs')
  const [queue, setQueue] = useState<BatchQueueSummary | null>(null)
  // The badge's own revalidation tags, apart from the queue views that poll the same URL: a 304
  // they earned must not answer "nothing changed" about a count the badge has never had — an
  // absent badge is how this header says "nothing queued".
  const [queueTags] = useState<TagHolder>(() => ({}))
  useEffect(() => () => forgetTags(undefined, queueTags), [queueTags])
  // The summary URL whose answer the badge holds: it keeps one count, so a scope change drops it.
  const heldQueue = useRef<string | null>(null)
  const [workbenchOpen, setWorkbenchOpen] = useState(false)
  const [accountOpen, setAccountOpen] = useState(false)
  const canRun = can('run_batch')
  const canWrite = can('report_edit')
  const appAccess = useAppAccess()
  // Related run surfaces share a menu. A closed batch app (ADR 0048) is not offered in it, and a menu
  // with nothing left in it is not drawn.
  const runMenuItems = [
    ...(appAccess.isOpen('builtin:batch') ? [{ key: 'batch', icon: <PlayCircleOutlined aria-hidden="true" />, label: t('nav.batch') }] : []),
    ...(canWrite ? [{ key: 'write-report', icon: <EditOutlined aria-hidden="true" />, label: t('nav.writeReport') }] : []),
  ]
  // The record is offered to whoever the model gives some access to. This is a navigation hint, not
  // a gate: the server decides on every request, and an absent hint (an older server) offers nothing.
  // Reader report export (ADR 0046): offered only where the resolved OU policy allows it. Administrators
  // have the console instead.
  const { policy: exportPolicy } = useExportPolicy(!admin && !!user)
  const canExport = !admin && !!exportPolicy?.allowed
  // Report share links (ADR 0049): "My shares" is offered wherever sharing is (an administrator always).
  const { policy: sharePolicy } = useSharePolicy(!!user)
  const canShare = !!sharePolicy?.allowed
  // One Tasks entry for whoever can submit runs or exports (ADR 0047). Its feed also drives the
  // completion toasts, so it runs wherever the header does.
  const showTasks = canRun || canExport
  const { tasks: myTasks, active: myActive, refresh: refreshTasks } = useTaskCenter(showTasks)
  // Counted only where the drawer would show the Exports tab, so badge and drawer agree.
  const activeExports = canExport || admin ? myActive.filter((x) => x.kind === 'export' && isActiveTask(x)).length : 0
  // The connect-an-assistant tile follows MCP availability alone (one shared hook, server-resolved).
  const mcpAvailable = useMcpAvailable()
  // The REST API page has its own switch, separate from MCP's.
  const apiAvailable = useApiAvailable()
  const canForecast = admin || forecast?.scope === 'all' || forecast?.scope === 'own'

  // "New version" prompt: once a deploy lands under this open tab, the shared coordinator says so
  // with a persistent inline banner (not a floating notification that overlaps content) and the
  // actions the administrator's policy allows. Two ways to learn a new build exists — the server
  // reports a different one, or a service worker has installed beside us — and ONE way to act on it,
  // so the user is never told twice or, worse, reloaded without being asked.

  // Warm the report-viewing chunks shortly after the shell mounts. StockPage/RunPage statically pull
  // the heavy Markdown chunk, so pre-loading them makes clicking a report navigate near-instantly
  // instead of waiting on a chunk download (paired with the keyed Suspense below, which shows a
  // spinner if a click still races the download).
  //
  // It is a bet that the visit will open a report, and it costs a few hundred KB. Where the browser
  // says that bet is a bad one — the user asked for reduced data, or the connection is 2G — the
  // chunks stay lazy and load on the click that actually needs them.
  useEffect(() => {
    const conn = (navigator as { connection?: { saveData?: boolean; effectiveType?: string } }).connection
    if (conn?.saveData || (conn?.effectiveType ?? '').includes('2g')) return
    const timer = window.setTimeout(() => {
      void import('../pages/StockPage')
      void import('../pages/RunPage')
      // Same idea one level up: 运行分析 is a header button on every page, and the two answers
      // its dialog cannot open without are small and rarely change. Fetching them while the
      // shell sits idle is what turns that dialog's first second from a spinner into a form.
      // Only for someone who can actually run — otherwise it is two 403s per page load.
      if (canRun) {
        void prefetch('/api/admin/batch/targets')
        void prefetch('/api/admin/batch/presets')
      }
    }, 1000)
    return () => window.clearTimeout(timer)
  }, [canRun])
  // Publish the real (wrap-aware) header height so the /manage sticky rail offsets by it
  // instead of assuming a fixed 64px. A ResizeObserver (not just a window-resize listener)
  // keeps it accurate whenever the header itself changes height — wrap/unwrap, font load,
  // content change — so the rail's top never drifts from a stale value.
  useEffect(() => {
    const el = document.getElementById('rp-app-header')
    if (!el) return
    const set = () => document.documentElement.style.setProperty('--rp-header-h', `${el.offsetHeight}px`)
    set()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', set)
      return () => window.removeEventListener('resize', set)
    }
    const ro = new ResizeObserver(set)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  // Route changes always dismiss the launcher, including navigation started from inside its
  // portal. Relying only on the tile's click handler lets the popover trigger's document-level
  // click handling race the state update and leave the old menu floating over the next page.
  useEffect(() => {
    setWorkbenchOpen(false)
  }, [loc.pathname])
  // Light poll for the header queue badge (the drawer refreshes faster when open).
  useEffect(() => {
    if (!canRun || queueOpen) return
    const load = () => {
      // Nothing to add while a queue view is open: it polls the same endpoint four times as often
      // and shows the queue itself, so this would be a slower, staler copy of what is on screen.
      if (queueOnScreen()) return Promise.resolve()
      // The badge counts what the queue views would list: an administrator's mine/all pick applies.
      const url = withQueueScope('/api/admin/batch/queue', queueScope, admin)
      if (heldQueue.current !== url) forgetTags(url, queueTags)
      return getIfChanged<BatchQueueSummary>(url, queueTags)
        .then((r) => {
          if (r === UNCHANGED) return
          setQueue(r)
          heldQueue.current = url
        })
        .catch(() => {})
    }
    return startVisiblePoll(load, 12000)
  }, [canRun, queueOpen, queueScope, admin, queueTags])

  // Run Analysis + the queue live here as a modal/drawer, but an entry-link shortcut (from
  // the home page) needs to open them — it fires a window event we listen for.
  useEffect(() => {
    const openRun = (e: Event) => {
      const detail = (e as CustomEvent).detail as { targetId?: number } | undefined
      setRunTargetId(detail?.targetId)
      setRunOpen(true)
    }
    const openQueue = () => {
      setDrawerTab(canRun ? 'runs' : 'exports')
      setQueueOpen(true)
    }
    // A page that just submitted an export asks the shell to show it.
    const openExports = (e: Event) => {
      if (!(e as CustomEvent<ExportsChangedDetail>).detail?.open) return
      setDrawerTab('exports')
      setQueueOpen(true)
    }
    const closeTasks = () => setQueueOpen(false)
    window.addEventListener(CLOSE_TASKS_EVENT, closeTasks)
    window.addEventListener(EXPORTS_CHANGED_EVENT, openExports)
    window.addEventListener(RUN_ANALYSIS_EVENT, openRun)
    window.addEventListener(QUEUE_EVENT, openQueue)
    return () => {
      window.removeEventListener(RUN_ANALYSIS_EVENT, openRun)
      window.removeEventListener(QUEUE_EVENT, openQueue)
      window.removeEventListener(CLOSE_TASKS_EVENT, closeTasks)
      window.removeEventListener(EXPORTS_CHANGED_EVENT, openExports)
    }
  }, [canRun])
  const footerText = settings.footerText || title
  const footerHtml = settings.footerText ? sanitizeFooterHtml(settings.footerText) : ''
  const showFooterInfo = settings.footerShowInfo
  // The reader-facing version is the build THIS page is running, which the bundle always knows —
  // unlike before, when the footer waited on a server answer and a portal whose /api/version failed
  // showed no version at all. The configured placement applies to management routes as well.
  // Placement is site-wide; whether this account sees the label at all is its audience.
  const showHeaderVersion = showVersion && settings.versionDisplay === 'header'
  const showFooterVersion = showVersion && settings.versionDisplay === 'footer'
  const showFooter = showFooterInfo || showFooterVersion
  const workbenchItems = [
    ...(canRun
      ? [{ key: 'chat', label: t('nav.chat'), path: '/chat', icon: <MessageOutlined />, color: token.colorPrimary, background: token.colorPrimaryBg }]
      : []),
    { key: 'review', label: t('nav.review'), path: '/review', icon: <AuditOutlined />, color: token.colorWarning, background: token.colorWarningBg },
    ...(canForecast
      ? [{ key: 'forecast', label: t('nav.forecast_record'), path: '/forecast', icon: <LineChartOutlined />, color: token.colorInfo, background: token.colorInfoBg }]
      : []),
    { key: 'apps', label: t('nav.apps'), path: '/apps', icon: <AppstoreOutlined />, color: token.colorSuccess, background: token.colorSuccessBg },
    ...(mcpAvailable
      ? [{ key: 'connect', label: t('connect.navTitle'), path: '/connect', icon: <ApiOutlined />, color: token.colorPrimary, background: token.colorPrimaryBg }]
      : []),
    ...(apiAvailable
      ? [{ key: 'api-access', label: t('apiAccess.navTitle'), path: '/api-access', icon: <CodeOutlined />, color: token.colorPrimary, background: token.colorPrimaryBg }]
      : []),
  ]

  return (
    <Layout style={{ minHeight: boundedSurface ? undefined : '100vh', height: boundedSurface ? '100dvh' : undefined, background: token.colorBgLayout }}>
      {user && <LoginActivityNotice user={user} />}
      {user && <ReadQuotaNotice key={user} user={user} />}
      <Header
        id="rp-app-header"
        aria-hidden={chatFocus}
        className={chatFocus ? 'rp-app-header rp-app-header--chat-focus' : 'rp-app-header'}
        style={{
          position: 'sticky',
          top: 0,
          zIndex: 20,
          display: chatFocus ? 'none' : 'flex',
          alignItems: 'center',
          flexWrap: chatFocus ? 'nowrap' : 'wrap',
          rowGap: chatFocus ? 0 : 8,
          gap: compact ? 8 : 16,
          height: 'auto',
          minHeight: chatFocus ? 48 : 64,
          // antd's Header sets line-height:64px, which children inherit as a 64px line
          // box — that stretched the wrapped mobile rows and the search box, adding
          // uneven whitespace. Reset it so items size to their content.
          lineHeight: 'normal',
          padding: chatFocus ? '6px 10px' : compact ? '8px 12px' : '0 20px',
          background: token.colorBgContainer,
          borderBottom: `1px solid ${token.colorBorderSecondary}`,
        }}
      >
        <Link
          to="/"
          style={{
            fontSize: 18,
            fontWeight: 700,
            color: token.colorText,
            whiteSpace: 'nowrap',
            display: 'inline-flex',
            alignItems: 'center',
            gap: 8,
          }}
        >
          <SiteLogo size={22} color={token.colorPrimary} />
          {!compact ? title : chatFocus ? t('nav.chat') : null}
        </Link>
        {/* On a phone the logo, this pill and the controls did not fit one row and the controls
            wrapped under the logo; there the version lives in the account menu instead. */}
        {showHeaderVersion && !compact && (
          <VersionLabel
            size={11}
            style={{
              padding: '1px 7px',
              borderRadius: 999,
              lineHeight: 1.7,
              background: token.colorFillTertiary,
            }}
          />
        )}

        {/* On mobile the search drops to its own full-width row (order:2) below the controls.
            Home and management pages have no header search, and this wrapper is not rendered there: an empty
            flex item still counts for line breaking, so once the control row came within one gap
            of full — a phone at 393px carrying a real version pill does exactly that — the empty
            wrapper wrapped onto a line of its own, and that phantom line's row-gap plus the
            stretch a single line gets from a taller min-height header pulled the visible controls
            ~6px above the header's middle. */}
        {!onHome && !onManage && !chatFocus && (
          <div
            className="rp-header-search"
            style={{
              flex: 1,
              minWidth: compact ? '100%' : 0,
              order: compact ? 2 : 0,
              display: 'flex',
            }}
          >
            <div style={{ width: '100%', maxWidth: compact ? undefined : 420 }}>
              <Omnibox size="middle" />
            </div>
          </div>
        )}

        {/* Vertical gap (14) clears the queue badge's overhang so a 2-digit count (10+)
            doesn't collide with the button on the wrapped row above it. */}
        <Space size={compact ? [8, 14] : 10} wrap style={{ flexShrink: 0, marginLeft: 'auto' }}>
          {canRun && !chatFocus && (
            // Keep the primary run action direct. Related run surfaces share a compact menu,
            // so single-run execution remains one click away.
            <Space.Compact>
              <Button
                type="primary"
                icon={<PlayCircleOutlined />}
                onClick={() => {
                  setRunTargetId(undefined) // The header button is the generic entry and must not inherit a pinned target.
                  setRunOpen(true)
                }}
                title={t('nav.runAnalysis')}
              >
                {t('nav.runAnalysis')}
              </Button>
              {runMenuItems.length > 0 && (
              <Dropdown
                trigger={['click']}
                placement="bottomRight"
                classNames={{ root: 'rp-run-actions-menu' }}
                menu={{
                  items: runMenuItems,
                  onClick: ({ key }) => {
                    if (key === 'batch') navigate('/apps/batch')
                    if (key === 'write-report') navigate('/report/new')
                  },
                }}
              >
                <Button
                  type="primary"
                  icon={<DownOutlined />}
                  aria-label={t('nav.runActions')}
                  title={t('nav.runActions')}
                />
              </Dropdown>
              )}
            </Space.Compact>
          )}
          {canWrite && !canRun && !chatFocus && (
            // Manual report creation becomes the primary action when running is unavailable.
            <Button
              type="primary"
              icon={<EditOutlined />}
              onClick={() => navigate('/report/new')}
              title={t('nav.writeReport')}
            >
              {t('nav.writeReport')}
            </Button>
          )}
          {/* The quiet tool group: Tasks, the apps launcher and notifications share one button
              style (.rp-header-icon); only Run analysis keeps the accent. */}
          <div className="rp-header-tools">
          {showTasks && !chatFocus && (
            // Tasks glance with a live badge: the runs not yet done (running + waiting +
            // scheduled, following an administrator's mine/all pick) plus the caller's own
            // active exports. Icon-only on mobile.
            //
            // A run count of 0 draws no badge, and so did a count nobody had asked for yet — which
            // made "nothing is queued" and "the summary has not arrived" the same picture, and on
            // a summary that never arrives it is the first of those, permanently. Until the count
            // is real the badge is a muted dot: enough that the header is not claiming zero, quiet
            // enough not to read as an alert. (Only for someone who can run; an export-only reader
            // has no summary to wait for.)
            <Badge
              {...(canRun && !queue
                ? { dot: true, color: token.colorTextQuaternary }
                : { count: (canRun && queue ? queue.running + queue.waiting + queue.scheduled : 0) + activeExports })}
              size="small"
              overflowCount={99}
              offset={[-4, 3]}
            >
              <Button
                type="text"
                className={compact ? 'rp-header-icon' : 'rp-header-icon rp-header-icon--label'}
                icon={<UnorderedListOutlined />}
                aria-label={t('nav.tasks')}
                onClick={() => {
                  setDrawerTab(canRun ? 'runs' : 'exports')
                  setQueueOpen(true)
                }}
                title={canRun && !queue ? `${t('nav.tasks')} · ${t('common.loading')}` : t('nav.tasks')}
              >
                {!compact && t('nav.tasks')}
              </Button>
            </Badge>
          )}
          {/* Secondary destinations share one app-style launcher on desktop. On mobile they
              fold into the account menu below so the first row stays usable at phone width. */}
          {!compact && (
            <Popover
              trigger="click"
              placement="bottomRight"
              open={workbenchOpen}
              onOpenChange={setWorkbenchOpen}
              destroyOnHidden
              styles={{ container: { padding: 12, borderRadius: token.borderRadiusLG } }}
              content={
                // At most three tiles per row; further tiles wrap, and the card is as wide as its columns (see .rp-workbench-menu).
                <div
                  className="rp-workbench-menu"
                  role="menu"
                  aria-label={t('nav.workbench')}
                  style={{ '--rp-workbench-cols': launcherColumns(workbenchItems.length) } as CSSProperties}
                >
                  <div className="rp-workbench-menu__title">{t('nav.workbench')}</div>
                  <div
                    className="rp-workbench-menu__grid"
                    style={{ gridTemplateColumns: `repeat(${launcherColumns(workbenchItems.length)}, minmax(88px, 1fr))` }}
                  >
                    {workbenchItems.map((item) => (
                      <Button
                        key={item.key}
                        type="text"
                        role="menuitem"
                        aria-label={item.label}
                        // A label too long for its tile wraps to two lines and then clips; this keeps
                        // the whole of it readable.
                        title={item.label}
                        className="rp-workbench-menu__item"
                        onClick={(event) => {
                          event.stopPropagation()
                          setWorkbenchOpen(false)
                          navigate(item.path)
                        }}
                      >
                        <span
                          className="rp-workbench-menu__icon"
                          aria-hidden="true"
                          style={{ color: item.color, background: item.background }}
                        >
                          {item.icon}
                        </span>
                        <span className="rp-workbench-menu__item-label">{item.label}</span>
                      </Button>
                    ))}
                  </div>
                </div>
              }
            >
              <Button
                type="text"
                className="rp-header-icon"
                icon={<AppstoreOutlined />}
                aria-label={t('nav.workbench')}
                aria-haspopup="menu"
                aria-expanded={workbenchOpen}
                title={t('nav.workbench')}
              />
            </Popover>
          )}
          {user && <NotificationBell key={user} user={user} />}
          </div>
          <span className="rp-header-sep" role="separator" aria-orientation="vertical" />
          <Popover
            trigger="click"
            placement="bottomRight"
            open={accountOpen}
            onOpenChange={setAccountOpen}
            styles={{ container: { padding: 8 } }}
            content={
              <div style={{ width: 240, maxWidth: '80vw' }}>
                {/* Account security (password, 2FA, passkeys) is reachable at every width — it is
                    not part of the primary nav, so it must not fold away with it. */}
                <Button
                  type="text"
                  block
                  icon={<UserOutlined />}
                  style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                  onClick={() => {
                    setAccountOpen(false)
                    navigate('/account/preferences')
                  }}
                >
                  {t('nav.account')}
                </Button>
                {canExport && (
                  <Button
                    type="text"
                    block
                    icon={<DownloadOutlined />}
                    style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                    onClick={() => {
                      setAccountOpen(false)
                      navigate('/exports')
                    }}
                  >
                    {t('nav.exports')}
                  </Button>
                )}
                {canShare && (
                  <Button
                    type="text"
                    block
                    icon={<ShareAltOutlined />}
                    style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                    onClick={() => {
                      setAccountOpen(false)
                      navigate('/shares')
                    }}
                  >
                    {t('nav.shares')}
                  </Button>
                )}
                {admin && (
                  <Button
                    type="text"
                    block
                    icon={<SettingOutlined />}
                    aria-label={t('nav.manage')}
                    style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                    onClick={() => {
                      setAccountOpen(false)
                      navigate('/manage')
                    }}
                  >
                    {t('nav.manage')}
                  </Button>
                )}
                <Divider style={{ margin: '8px 0' }} />
                {/* On mobile the primary nav folds in here (the header buttons are hidden). */}
                {compact && (
                  <>
                    {canRun && (
                      <Button
                        type="text"
                        block
                        icon={<MessageOutlined />}
                        style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                        onClick={() => {
                          setAccountOpen(false)
                          navigate('/chat')
                        }}
                      >
                        {t('nav.chat')}
                      </Button>
                    )}
                    <Button
                      type="text"
                      block
                      icon={<AuditOutlined />}
                      style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                      onClick={() => {
                        setAccountOpen(false)
                        navigate('/review')
                      }}
                    >
                      {t('nav.review')}
                    </Button>
                    {canForecast && (
                      <Button
                        type="text"
                        block
                        icon={<LineChartOutlined />}
                        style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                        onClick={() => {
                          setAccountOpen(false)
                          navigate('/forecast')
                        }}
                      >
                        {t('nav.forecast_record')}
                      </Button>
                    )}
                    <Button
                      type="text"
                      block
                      icon={<AppstoreOutlined />}
                      style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                      onClick={() => {
                        setAccountOpen(false)
                        navigate('/apps')
                      }}
                    >
                      {t('nav.apps')}
                    </Button>
                    {mcpAvailable && (
                      <Button
                        type="text"
                        block
                        icon={<ApiOutlined />}
                        style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                        onClick={() => {
                          setAccountOpen(false)
                          navigate('/connect')
                        }}
                      >
                        {t('connect.navTitle')}
                      </Button>
                    )}
                    {apiAvailable && (
                      <Button
                        type="text"
                        block
                        icon={<CodeOutlined />}
                        style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                        onClick={() => {
                          setAccountOpen(false)
                          navigate('/api-access')
                        }}
                      >
                        {t('apiAccess.navTitle')}
                      </Button>
                    )}
                    <Divider style={{ margin: '8px 0' }} />
                  </>
                )}
                <div style={{ fontSize: 12, color: token.colorTextTertiary, margin: '2px 4px 6px' }}>{t('nav.theme')}</div>
                <Segmented
                  block
                  className="rp-theme-segmented"
                  value={mode}
                  onChange={(v) => setMode(v as 'light' | 'dark' | 'auto')}
                  options={[
                    { value: 'light', label: t('theme.light'), icon: <SunIcon /> },
                    { value: 'dark', label: t('theme.dark'), icon: <MoonIcon /> },
                    { value: 'auto', label: t('theme.auto'), icon: <AutoIcon /> },
                  ]}
                />
                <div style={{ fontSize: 12, color: token.colorTextTertiary, margin: '12px 4px 6px' }}>
                  <GlobalOutlined style={{ marginInlineEnd: 6 }} />
                  {t('nav.language')}
                </div>
                <Select
                  value={lang}
                  onChange={(v) => setLang(v)}
                  style={{ width: '100%' }}
                  // Render the dropdown inside the popover so picking an option doesn't
                  // count as an outside click and close the account panel.
                  getPopupContainer={(trigger) => trigger.parentElement as HTMLElement}
                  options={langs.map((l) => ({ value: l.code, label: l.label }))}
                />
                {showHeaderVersion && compact && (
                  <div style={{ marginTop: 10 }}>
                    <VersionLabel size={12} />
                  </div>
                )}
                <Divider style={{ margin: '10px 0 8px' }} />
                <Button
                  type="text"
                  block
                  danger
                  icon={<LogoutOutlined />}
                  style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start' }}
                  onClick={async () => {
                    setAccountOpen(false)
                    await logout()
                    navigate('/login')
                  }}
                >
                  {t('nav.logout')}
                </Button>
              </div>
            }
          >
            <Button
              type="text"
              // The account's own avatar rather than a generic bust: the same name-derived letters and
              // colour the user list draws, so the header says which account is signed in at a glance
              // and matches the row that account appears in under 账号管理.
              icon={<UserAvatar size="small" name={name || user || ''} seed={user || undefined} />}
              aria-label={name || user || t('nav.account')}
              title={name || user || undefined}
            >
              {!compact && (name || user)}
            </Button>
          </Popover>
        </Space>
      </Header>

      {/* After the header in DOM order so the first Tab lands in the header; it is position: fixed. */}
      <NotificationStack />

      {/* Connection lost: a strip pinned under the header, above the update banner. */}
      <ConnectionNotice />

      {/* New-version banner: sticky right under the header, driven by the shared coordinator. The
          info-colored bar spans full width while the notice itself — icon, text, actions — is one
          centred group. Dialog policies hide it initially; closing the dialog turns it into the
          persistent site-wide fallback. */}
      <UpdateBanner maxWidth={onChat ? 'none' : contentMaxWidth} compact={compact} />

      {/* Announcements: one strip under the header holding every in-scope row — app-scoped
          everywhere, home-scoped on the home page — in the operator's order, each painted its own
          level colour. This follows the reader onto every page, so folding is how it stays
          chrome-sized. Deliberately in normal flow rather than sticky: sticky at the header offset
          would collide with the update banner and cover the console rail, and a normal-flow element
          is what the chat page's 100dvh + overflow:hidden layout can absorb while keeping one
          scrollbar.

          It and the popup are suppressed on mobile chat and on the admin console whatever a row
          says, because both are deliberately stripped layouts: chat hides the header entirely to
          give the thread and composer the viewport, and the console is full-bleed with a rail
          positioned off the header height, so a band above it adds a scrollbar with nothing to
          scroll and pushes the rail's footer off-screen. */}
      {!chatFocus && !onManage && (
        <AnnouncementStrip compact={compact} maxWidth={onChat ? 'none' : contentMaxWidth} />
      )}

      {/* Back-navigation breadcrumb band, aligned to the content column (full-bleed on chat). */}
      {showCrumbs && (
        <div style={{ maxWidth: onChat ? 'none' : contentMaxWidth, width: '100%', margin: '0 auto', padding: compact ? '10px 12px 0' : '14px 20px 0' }}>
          <Breadcrumb items={crumbs.map((c) => ({ title: c.to ? <Link to={c.to}>{c.label}</Link> : c.label }))} />
        </div>
      )}

      {!chatFocus && !onManage && <AnnouncementPopup />}

      <Content
        className={chatFocus ? 'rp-chat-content rp-chat-content--mobile' : onChat ? 'rp-chat-content' : undefined}
        style={{
          // Phones get a slimmer side gutter so reading/content fills more of the narrow
          // screen; desktop keeps the roomier padding.
          padding: chatFocus ? 0 : onChat ? '16px 16px 12px' : onManage ? 0 : compact ? '16px 12px' : '24px 20px',
          // Chat (like the admin console) runs full-bleed — it's a fixed-height app that should
          // use the entire screen width, not the reader's centered 1240 column.
          maxWidth: onManage || onChat ? 'none' : contentMaxWidth,
          width: '100%',
          margin: '0 auto',
          // Chat fills the remaining viewport height and owns its own (single) scroll.
          ...(boundedSurface ? { flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: onAppV2 ? 'auto' : 'hidden' } : {}),
        }}
      >
        {/* Keyed by suspenseKey (above) so a cross-page navigation to a not-yet-loaded chunk shows the
            spinner immediately instead of freezing on the old page. A cached/prefetched route resolves
            synchronously, so this never flashes a spinner for an already-loaded page. */}
        <Suspense key={suspenseKey} fallback={<LoadingPlaceholder minHeight="40vh" />}>
          <ConnectionContent><Outlet /></ConnectionContent>
        </Suspense>
      </Content>

      {canRun && (
        <RunAnalysisModal
          open={runOpen}
          onClose={() => {
            setRunOpen(false)
            setRunTargetId(undefined)
          }}
          initialTargetId={runTargetId}
        />
      )}
      {showTasks && (
        <QueueDrawer
          open={queueOpen}
          onClose={() => setQueueOpen(false)}
          canRun={canRun}
          canExport={canExport}
          tasks={myTasks}
          refreshTasks={refreshTasks}
          tab={drawerTab}
          onTabChange={setDrawerTab}
        />
      )}
      {/* The run detail opened in place from a Tasks row or a notification; after the Tasks drawer so it stacks over it. */}
      {showTasks && <JobDetailHost onNavigate={() => setQueueOpen(false)} />}

      {!onChat && <ScrollToTop routeKey={loc.pathname + loc.search} />}

      {showFooter && !onManage && !boundedSurface && (
        <Footer style={{ textAlign: 'center', background: 'transparent', color: token.colorTextTertiary, fontSize: 12 }}>
          {/* One inline flow, deliberately not a flex row. Grouping the logo and the site name in
              an inline-flex box put the two halves of this line at different heights: an inline-flex
              box takes its baseline from its first flex item, which here is a replaced <img>, so
              that box measured taller than the version beside it and centering it left the name
              riding above the version. Inline text shares one baseline by construction, still wraps
              on a narrow screen, and lets the logo keep its own optical nudge (vertical-align). */}
          {showFooterInfo && (
            <>
              <SiteLogo size={14} style={{ marginInlineEnd: 6 }} />
              {settings.footerText ? <span dangerouslySetInnerHTML={{ __html: footerHtml }} /> : footerText}
            </>
          )}
          {showFooterInfo && showFooterVersion && <span style={{ margin: '0 6px' }}>·</span>}
          {showFooterVersion && <VersionLabel />}
        </Footer>
      )}
    </Layout>
  )
}
