import { App as AntdApp, ConfigProvider } from 'antd'
import { PrefsProvider, usePrefs } from './prefs'
import { portalTheme } from './theme/portal'
import ErrorBoundary from './components/ErrorBoundary'
import SpinRing from './components/SpinRing'
import SharedReportPage from './pages/SharedReportPage'

// The root a share link opens (ADR 0049). It sits beside App, not inside it: App wraps every route in
// SiteProvider and AuthProvider, which call /api/site and /api/me on mount, and a shared page inside them
// would send a signed-in visitor's session to the portal and behave differently for them. This root takes
// language and light or dark from the browser, and the site effect from the page itself (main.tsx), and has no router: the page is one view.
export default function SharedApp() {
  return (
    <PrefsProvider>
      <Themed />
    </PrefsProvider>
  )
}

function Themed() {
  const { dark, antd } = usePrefs()
  return (
    <ConfigProvider locale={antd} spin={{ indicator: <SpinRing /> }} theme={portalTheme(dark)}>
      <AntdApp style={{ height: '100%' }}>
        <ErrorBoundary>
          <SharedReportPage />
        </ErrorBoundary>
      </AntdApp>
    </ConfigProvider>
  )
}
