import { Navigate, Outlet, Route, Routes, useLocation } from 'react-router'
import { App as AntdApp, ConfigProvider, Spin } from 'antd'
import { PrefsProvider, usePrefs } from './prefs'
import { AuthProvider, useAuth } from './auth'
import { SiteProvider } from './site'
import { AnnouncementsProvider } from './announcements'
import { FavoritesProvider } from './favorites'
import { AppAccessProvider, RequireAppOpen } from './appAccess'
import { lazyRetry } from './lib/lazyRetry'
import RequireMcp from './components/RequireMcp'
import RequireApi from './components/RequireApi'
import { appsRoutes } from './pages/manage/appsRoutes'
import { portalTheme } from './theme/portal'
import AppLayout from './components/AppLayout'
import { CrumbTailProvider } from './lib/crumbTail'
import ErrorBoundary from './components/ErrorBoundary'
import ConnectionBoundary, { ConnectionContent, ConnectionNotice } from './components/ConnectionBoundary'
import LoginPage from './pages/LoginPage'
import { loginPathFor } from './lib/returnTo'
import ResetPasswordPage from './pages/ResetPasswordPage'
import RegisterPage from './pages/RegisterPage'
import ForgotPage from './pages/ForgotPage'
import VerifyEmailPage from './pages/VerifyEmailPage'
import SpinRing from './components/SpinRing'

// Route pages are lazy-loaded (Suspense boundary lives in AppLayout), so the first
// paint only ships the shell + landing page; admin / batch / webhook code and the
// markdown renderer load on demand. lazyRetry (not React.lazy directly) recovers
// from a stale chunk — the dist is wiped clean on every build, so a tab left open
// across a deploy can 404 on a route it hasn't loaded yet; see lib/lazyRetry.ts.
const HomePage = lazyRetry(() => import('./pages/HomePage'))
const AccountPage = lazyRetry(() => import('./pages/AccountPage'))
const StockPage = lazyRetry(() => import('./pages/StockPage'))
const RunPage = lazyRetry(() => import('./pages/RunPage'))
const ReviewPage = lazyRetry(() => import('./pages/ReviewPage'))
const ReaderExportPage = lazyRetry(() => import('./pages/ReaderExportPage'))
const MySharesPage = lazyRetry(() => import('./pages/MySharesPage'))
const SharesPage = lazyRetry(() => import('./pages/manage/SharesPage'))
const McpPage = lazyRetry(() => import('./pages/manage/McpPage'))
const OAuthConsentPage = lazyRetry(() => import('./pages/OAuthConsentPage'))
const ConnectPage = lazyRetry(() => import('./pages/ConnectPage'))
const ApiAccessPage = lazyRetry(() => import('./pages/ApiAccessPage'))
const ReportEditorPage = lazyRetry(() => import('./pages/ReportEditorPage'))
const ManageLayout = lazyRetry(() => import('./pages/manage/ManageLayout'))
const AdminDraftBoundary = lazyRetry(() => import('./pages/manage/AdminDraftBoundary'))
const StatisticsPage = lazyRetry(() => import('./pages/manage/StatisticsPage'))
const AdminOverviewPage = lazyRetry(() => import('./pages/manage/AdminOverviewPage'))
const LinksPage = lazyRetry(() => import('./pages/manage/LinksPage'))
const CardFieldsPage = lazyRetry(() => import('./pages/manage/CardFieldsPage'))
const ReportFieldsPage = lazyRetry(() => import('./pages/manage/ReportFieldsPage'))
const TypesPage = lazyRetry(() => import('./pages/manage/TypesPage'))
const UsersPage = lazyRetry(() => import('./pages/manage/UsersPage'))
const UserDetailPage = lazyRetry(() => import('./pages/manage/UserDetailPage'))
const SSOPage = lazyRetry(() => import('./pages/manage/SSOPage'))
const SecurityPage = lazyRetry(() => import('./pages/manage/SecurityPage'))
const VersionsPage = lazyRetry(() => import('./pages/manage/VersionsPage'))
const SiteSettingsPage = lazyRetry(() => import('./pages/manage/SiteSettingsPage'))
const AnnouncementPage = lazyRetry(() => import('./pages/manage/AnnouncementPage'))
const EmailPage = lazyRetry(() => import('./pages/manage/EmailPage'))
const TokensPage = lazyRetry(() => import('./pages/manage/TokensPage'))
const TokenEditorPage = lazyRetry(() => import('./pages/manage/TokenEditorPage'))
const ApiDocPage = lazyRetry(() => import('./pages/manage/ApiDocPage'))
const BatchAdminPage = lazyRetry(() => import('./pages/manage/BatchAdminPage'))
const RunQueueSettingsPage = lazyRetry(() => import('./pages/manage/RunQueueSettingsPage'))
const RunDefaultsPage = lazyRetry(() => import('./pages/manage/RunDefaultsPage'))
const ChatAdminPage = lazyRetry(() => import('./pages/manage/ChatAdminPage'))
const WebhooksPage = lazyRetry(() => import('./pages/manage/WebhooksPage'))
const NotificationsPage = lazyRetry(() => import('./pages/manage/NotificationsPage'))
const InboxPage = lazyRetry(() => import('./pages/NotificationsPage'))
const StoragePage = lazyRetry(() => import('./pages/manage/StoragePage'))
const ExportPage = lazyRetry(() => import('./pages/manage/exports/ExportPage'))
const AuditPage = lazyRetry(() => import('./pages/manage/AuditPage'))
const QuoteSourcesPage = lazyRetry(() => import('./pages/manage/QuoteSourcesPage'))
const ForecastPage = lazyRetry(() => import('./pages/manage/ForecastPage'))
const ForecastRecordPage = lazyRetry(() => import('./pages/ForecastRecordPage'))
const QuotesApp = lazyRetry(() => import('./pages/QuotesApp'))
const AppsHub = lazyRetry(() => import('./pages/AppsHub'))
const AppView = lazyRetry(() => import('./pages/AppView'))
const AppViewV2 = lazyRetry(() => import('./pages/AppViewV2'))
const AppManageV2 = lazyRetry(() => import('./pages/AppManageV2'))
const BatchConsole = lazyRetry(() => import('./pages/BatchConsole'))
const RecurringConsole = lazyRetry(() => import('./pages/RecurringConsole'))
const RecurringEditor = lazyRetry(() => import('./pages/RecurringEditor'))
const QueuePage = lazyRetry(() => import('./pages/QueuePage'))
const ChatPage = lazyRetry(() => import('./pages/ChatPage'))

function FullSpin() {
  return (
    <div style={{ height: '100vh', display: 'grid', placeItems: 'center' }}>
      <Spin size="large" />
    </div>
  )
}

function Protected({ children }: { children: React.ReactNode }) {
  const { user, loading, mustEnroll } = useAuth()
  const loc = useLocation()
  if (loading) return <FullSpin />
  if (!user) return <Navigate to={loginPathFor(loc.pathname, loc.search)} replace />
  // The enrolment wall. The server refuses everything else, so the alternative to sending them here
  // is a portal where every page answers 403 — which reads as broken rather than as "do this one
  // thing". The account page says why, and what to do about it.
  if (mustEnroll && loc.pathname !== '/account' && loc.pathname !== '/account/security') return <Navigate to="/account" replace />
  // The announcement feed lives here rather than beside SiteProvider because it is per-reader and
  // needs the session: SiteProvider is mounted above AuthProvider so /login can paint the brand.
  // key={user} so signing in as somebody else on a shared machine builds a fresh provider instead
  // of inheriting the previous account's items.
  return (
    <FavoritesProvider key={user} user={user}>
      <AnnouncementsProvider user={user}>
        <AppAccessProvider key={user} user={user}>
          {children}
        </AppAccessProvider>
      </AnnouncementsProvider>
    </FavoritesProvider>
  )
}

function AdminOnly({ children }: { children: React.ReactNode }) {
  const { admin } = useAuth()
  if (!admin) return <Navigate to="/" replace />
  return <>{children}</>
}

function RequirePerm({ perm, children }: { perm: string; children: React.ReactNode }) {
  const { can } = useAuth()
  if (!can(perm)) return <Navigate to="/" replace />
  return <>{children}</>
}

function PasswordResetRoute() {
  const { search } = useLocation()
  return new URLSearchParams(search).has('token') ? <ResetPasswordPage /> : <ForgotPage />
}

function AppRoutes() {
  return (
    <Routes>
      <Route element={<><ConnectionNotice top={0} /><ConnectionContent><Outlet /></ConnectionContent></>}>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/reset" element={<PasswordResetRoute />} />
        <Route path="/register" element={<RegisterPage />} />
        <Route path="/forgot-password" element={<Navigate to="/reset" replace />} />
        <Route path="/forgot" element={<Navigate to="/reset" replace />} />
        <Route path="/verify" element={<VerifyEmailPage />} />
      </Route>
      <Route
        element={
          <Protected>
            <CrumbTailProvider><AppLayout /></CrumbTailProvider>
          </Protected>
        }
      >
        <Route path="/" element={<HomePage />} />
        <Route path="/account" element={<AccountPage />} />
        <Route path="/oauth/consent" element={<OAuthConsentPage />} />
        <Route path="/account/security" element={<AccountPage />} />
        <Route path="/account/preferences" element={<AccountPage />} />
        <Route path="/account/login-activity" element={<AccountPage />} />
        {/* Connect an AI assistant (ADR 0050). Where MCP is unavailable to the account the route behaves like an
            unknown one and leads home; the gate reads the same server flag as every other MCP surface. */}
        <Route path="/connect" element={<RequireMcp><ConnectPage /></RequireMcp>} />
        <Route path="/api-access" element={<RequireApi><ApiAccessPage /></RequireApi>} />
        <Route path="/stock/:symbol" element={<StockPage />} />
        <Route path="/run/:key" element={<RunPage />} />
        <Route path="/review" element={<ReviewPage />} />
        {/* Reader report export (ADR 0046). The page checks the resolved policy itself and says so when
            export is not allowed for the reader's OU. */}
        <Route path="/exports" element={<ReaderExportPage />} />
        {/* The reader's own share links (ADR 0049); the page lists whatever the account made. */}
        <Route path="/shares" element={<MySharesPage />} />
        {/* The forecast record is for readers the access model admits, not only administrators. The
            page asks the reader routes and shows the server's refusal itself, so a stale hint ends in
            a message rather than a redirect loop. */}
        <Route path="/forecast" element={<ForecastRecordPage />} />
        {/* Writing a report by hand (ADR 0026). Both entrances land on one page: /report/new
            optionally carries ?from=<id> to seed the text from a report the author was reading,
            which still CREATES rather than modifies — a machine report is not editable at all. */}
        <Route
          path="/report/new"
          element={
            <RequirePerm perm="report_edit">
              <ReportEditorPage />
            </RequirePerm>
          }
        />
        <Route
          path="/report/:id/edit"
          element={
            <RequirePerm perm="report_edit">
              <ReportEditorPage />
            </RequirePerm>
          }
        />
        {/* The apps hub and installed iframe apps are open to any logged-in user;
            the built-in batch console stays permission-gated. */}
        <Route path="/apps" element={<AppsHub />} />
        <Route path="/notifications" element={<InboxPage />} />
        <Route path="/apps/x/:id" element={<AppView />} />
        <Route path="/apps/v2/:installation/*" element={<AppViewV2 />} />
        {/* The administration page of an app, for a user an administrator delegated it to. The server decides who may
            launch it; Portal administrators reach the same page as a tab of the apps console. */}
        <Route path="/apps/manage/:installation/*" element={<AppManageV2 />} />
        {/* Quotes is ungated on purpose: it reads market data and nothing about this portal, and
            every signed-in user can already see a price on a reading page. Its `perm` in
            lib/builtinApps.ts is '' to match — that file's own note asks for the two to agree. */}
        <Route
          path="/apps/quotes"
          element={
            <RequireAppOpen appKey="builtin:quotes">
              <QuotesApp />
            </RequireAppOpen>
          }
        />
        <Route
          path="/apps/batch"
          element={
            <RequirePerm perm="run_batch">
              <RequireAppOpen appKey="builtin:batch">
                <BatchConsole />
              </RequireAppOpen>
            </RequirePerm>
          }
        />
        {/* The list and the task editor pages share one gate and one draft boundary: the editor
            registers its unsaved edits, and the boundary carries that to route changes (Back, a
            breadcrumb link, the browser's back button). */}
        <Route
          path="/apps/recurring"
          element={
            <RequirePerm perm="run_batch">
              <RequireAppOpen appKey="builtin:recurring">
                <AdminDraftBoundary>
                  <Outlet />
                </AdminDraftBoundary>
              </RequireAppOpen>
            </RequirePerm>
          }
        >
          <Route index element={<RecurringConsole />} />
          <Route path="new" element={<RecurringEditor />} />
          <Route path=":id" element={<RecurringEditor />} />
        </Route>
        <Route
          path="/queue"
          element={
            <RequirePerm perm="run_batch">
              <QueuePage />
            </RequirePerm>
          }
        />
        <Route
          path="/chat"
          element={
            <RequirePerm perm="run_batch">
              <ChatPage />
            </RequirePerm>
          }
        />
        <Route
          path="/manage"
          element={
            <AdminOnly>
              <AdminDraftBoundary>
              <ManageLayout />
              </AdminDraftBoundary>
            </AdminOnly>
          }
        >
          <Route index element={<Navigate to="overview" replace />} />
          <Route path="overview" element={<AdminOverviewPage />} />
          <Route path="statistics" element={<StatisticsPage />} />
          <Route path="site" element={<SiteSettingsPage />} />
          <Route path="announcement" element={<AnnouncementPage />} />
          <Route path="email" element={<EmailPage />} />
          <Route path="links" element={<LinksPage />} />
          <Route path="cards" element={<CardFieldsPage />} />
          <Route path="fields" element={<ReportFieldsPage />} />
          <Route path="types" element={<TypesPage />} />
          <Route path="versions" element={<VersionsPage />} />
          <Route path="forecast" element={<ForecastPage />} />
          <Route path="users" element={<UsersPage />} />
          <Route path="users/:username" element={<UserDetailPage />} />
          <Route path="sso" element={<SSOPage />} />
          <Route path="security" element={<SecurityPage />} />
          <Route path="tokens" element={<TokensPage />} />
          <Route path="tokens/new" element={<TokenEditorPage />} />
          <Route path="tokens/:id/edit" element={<TokenEditorPage />} />
          <Route path="shares" element={<SharesPage />} />
          <Route path="mcp" element={<McpPage />} />
          <Route path="batch" element={<BatchAdminPage />} />
          <Route path="runqueue" element={<RunQueueSettingsPage />} />
          <Route path="rundefaults" element={<RunDefaultsPage />} />
          <Route path="assistant" element={<ChatAdminPage />} />
          {appsRoutes}
          <Route path="webhooks" element={<WebhooksPage />} />
          <Route path="notifications" element={<NotificationsPage />} />
          <Route path="quotes" element={<QuoteSourcesPage />} />
          <Route path="exports" element={<ExportPage />} />
          <Route path="storage" element={<StoragePage />} />
          <Route path="audit" element={<AuditPage />} />
          <Route path="apidoc" element={<ApiDocPage />} />
          {/* Back-compat: the old catch-all Settings tab split into these pages. */}
          <Route path="settings" element={<Navigate to="/manage/site" replace />} />
        </Route>
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}

function Themed() {
  const { dark, antd } = usePrefs()

  return (
    <ConfigProvider
      locale={antd}
      // One loading spinner everywhere: the same ring as the boot splash (index.html),
      // instead of antd's default 4-dot spinner. Sizing tracks Spin's size (antd's ant-spin-dot
      // class, which SpinRing keeps); SpinRing also keeps every ring in phase, so one replacing
      // another does not restart its turn.
      spin={{ indicator: <SpinRing /> }}
      theme={portalTheme(dark)}
    >
      <AntdApp style={{ height: '100%' }}>
        <AuthProvider>
          {/* Inside AntdApp so the fallback has the theme, and around the routes rather than around
              one of them: a render error anywhere below used to unmount the app and leave a blank
              page with nothing to act on. */}
          <ErrorBoundary>
            <ConnectionBoundary><AppRoutes /></ConnectionBoundary>
          </ErrorBoundary>
        </AuthProvider>
      </AntdApp>
    </ConfigProvider>
  )
}

export default function App() {
  return (
    <PrefsProvider>
      <SiteProvider>
        <Themed />
      </SiteProvider>
    </PrefsProvider>
  )
}
