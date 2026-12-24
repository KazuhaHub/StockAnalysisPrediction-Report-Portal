import React from 'react'
import ReactDOM from 'react-dom/client'
import { createBrowserRouter, RouterProvider } from 'react-router'
import App from './App'
import SharedApp from './SharedApp'
import './i18n'
import './index.css'
import { readBootstrap } from './site'
import { applySiteEffect } from './lib/siteEffects'

// After a new deploy the hashed chunk filenames change. A long-open tab, a stale
// service-worker shell, or a brief proxy/upstream mismatch during rollout can make a
// lazy import() request a chunk that is no longer served — which would otherwise leave
// a blank page (a route chunk failed, nothing rendered). Vite fires `vite:preloadError`
// when a dynamic import fails; reload to fetch the fresh index.html (served no-cache) and
// the current chunks. Throttle via sessionStorage so a genuinely persistent failure
// (e.g. offline) reloads once instead of looping.
window.addEventListener('vite:preloadError', () => {
  const KEY = 'rp-chunk-reload-at'
  const last = Number(sessionStorage.getItem(KEY) || '0')
  if (Date.now() - last < 10_000) return
  try {
    sessionStorage.setItem(KEY, String(Date.now()))
  } catch {
    /* storage disabled — still attempt the reload below */
  }
  window.location.reload()
})

// A data router supplies navigation blocking for pending administration drafts, including Back.
// App retains the existing declarative route tree and all of its permission gates.

// A share link (ADR 0049) opens a page of its own: a separate root, with no router and none of the
// providers that talk to /api/site or /api/me, so it makes no request but the one that opens the link.
const shared = window.location.pathname === '/s' || window.location.pathname === '/s/'
// It still wears the site-wide effect, which the server embedded in the shell.
if (shared) applySiteEffect(readBootstrap()?.siteEffect ?? 'none')
const router = shared ? null : createBrowserRouter([{ path: '*', element: <App /> }])

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    {router ? <RouterProvider router={router} /> : <SharedApp />}
  </React.StrictMode>,
)
