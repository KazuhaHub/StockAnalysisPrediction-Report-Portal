/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Grid } from 'antd'
import { MemoryRouter, Route, Routes, useNavigate, useLocation } from 'react-router'
import { useState } from 'react'
import { CLOSE_TASKS_EVENT } from '../lib/jobDetailStore'
import AppLayout from './AppLayout'
import ForecastRecordPage from '../pages/ForecastRecordPage'
import { notifyExportsChanged } from '../lib/exportJobs'

// The stylesheet as text. Vite stubs CSS for ?raw in tests, so this reads the file itself.
const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', 'index.css'), 'utf8')

const updateState = vi.hoisted(() => ({ value: {} as unknown }))
// The header's queue badge polls through the conditional-GET helper; `queue` decides whether it has
// a count yet. UNCHANGED is what a 304 looks like — an answer to a tag this mount never sent.
const queueState = vi.hoisted(() => ({ answer: null as unknown }))
const UNCHANGED = vi.hoisted(() => Symbol('unchanged'))
const forgetTags = vi.hoisted(() => vi.fn())
const authState = vi.hoisted(() => ({
  value: { user: 'alice', name: 'Alice', admin: true, showVersion: true, forecast: undefined, can: () => true, logout: () => undefined } as {
    user: string
    name: string
    admin: boolean
    showVersion?: boolean
    mcpAvailable?: boolean
    forecast: { scope: 'all' | 'own' | 'none'; external: boolean } | undefined
    can: (perm: string) => boolean
    logout: () => void
  },
}))
const apiGet = vi.hoisted(() => vi.fn())
const siteState = vi.hoisted(() => ({
  settings: { footerText: '', footerShowInfo: false, versionDisplay: 'hidden' },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    // Interpolate as i18next does, so a test can assert both the string chosen and the value put
    // into it (the version label is the string plus the number).
    t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${Object.values(o).join(',')}` : k),
    i18n: { language: 'en-US' },
  }),
}))
vi.mock('../site', () => ({
  SiteLogo: () => <span data-testid="site-logo" />,
  useSite: () => ({
    title: 'Report Portal',
    settings: siteState.settings,
  }),
}))
vi.mock('../prefs', () => ({
  usePrefs: () => ({ mode: 'light', setMode: vi.fn(), lang: 'en', setLang: vi.fn(), langs: [{ code: 'en', label: 'English' }] }),
}))
vi.mock('../reader', () => ({ useReaderPrefs: () => ({ wide: false }) }))
vi.mock('../auth', () => ({ useAuth: () => authState.value }))
const accessState = vi.hoisted(() => ({ closed: new Set<string>() }))
vi.mock('../appAccess', async (orig) => ({
  ...(await orig<typeof import('../appAccess')>()),
  useAppAccess: () => ({ ready: true, isOpen: (k: string) => !accessState.closed.has(k) }),
}))
vi.mock('../api/client', () => ({
  api: { get: apiGet },
  // The record page is mounted for real in one test below; it needs the client's other exports.
  ApiError: class ApiError extends Error {},
  errText: () => 'failed',
  qs: () => '',
}))
vi.mock('../lib/updateState', async (orig) => {
  const actual = await orig<typeof import('../lib/updateState')>()
  return { ...actual, useUpdateState: () => updateState.value }
})
vi.mock('../lib/conditionalGet', () => ({
  UNCHANGED,
  forgetTags,
  getIfChanged: () => (queueState.answer === null ? new Promise(() => {}) : Promise.resolve(queueState.answer)),
}))
// Shell tests mount route bodies explicitly. Its idle report prefetch must not
// load unrelated page dependency trees after this test environment is destroyed.
vi.mock('../pages/StockPage', () => ({ default: () => null }))
vi.mock('../pages/RunPage', () => ({ default: () => null }))
vi.mock('./Omnibox', () => ({ default: () => <input aria-label="global-search" /> }))
vi.mock('./RunAnalysisModal', () => ({ default: () => null }))
// The drawer itself is covered by QueueDrawer.test.tsx; here only what the shell hands it matters.
vi.mock('./QueueDrawer', () => ({
  default: (p: { open: boolean; tab: string; canRun: boolean; canExport: boolean }) =>
    p.open ? <div data-testid="tasks-drawer" data-tab={p.tab} data-run={String(p.canRun)} data-export={String(p.canExport)} /> : null,
}))
vi.mock('./SiteAnnouncement', () => ({
  AnnouncementStrip: () => null,
  AnnouncementPopup: () => null,
}))

// The build this test bundle "is running", and the state the shared coordinator reports. Both the
// footer label and the banner read from here, so the page identity is stubbed once.
const page = { version: 'v2026.38.1', commit: 'abc1234', buildDate: '2026-08-10T00:00:00Z' }
const noUpdate = { page, target: null, kind: null, policy: 'dismissible', workerReady: false, failed: false }

function renderAt(path: string, state?: unknown) {
  return render(
    <MemoryRouter initialEntries={[state === undefined ? path : { pathname: path, state }]}>
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="chat" element={<div>chat-body</div>} />
          <Route path="apps/v2/:installation" element={<div>application-body</div>} />
          <Route path="apps/manage/:installation" element={<div>application-admin-body</div>} />
          <Route path="forecast" element={<div>forecast-body</div>} />
          <Route path="connect" element={<div>connect-body</div>} />
          <Route path="queue" element={<div>queue-body</div>} />
          <Route path="review" element={<div>review-body</div>} />
          <Route path="apps" element={<div>apps-body</div>} />
          <Route path="apps/batch" element={<div>batch-body</div>} />
          <Route path="apps/recurring" element={<div>recurring-body</div>} />
          <Route path="apps/recurring/new" element={<div>recurring-new-body</div>} />
          <Route path="apps/recurring/:id" element={<div>recurring-edit-body</div>} />
          <Route path="manage/*" element={<div>manage-body</div>} />
          <Route path="report/new" element={<div>write-report-body</div>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  )
}

beforeEach(() => {
  accessState.closed.clear()
  updateState.value = noUpdate
  authState.value = { user: 'alice', name: 'Alice', admin: true, showVersion: true, forecast: undefined, can: () => true, logout: () => undefined }
  apiGet.mockReset().mockImplementation(() => Promise.resolve({ version: 'v2026.38.1', commit: 'abc1234', buildDate: '2026-08-10' }))
  vi.stubEnv('VITE_BUILD_VERSION', page.version)
  vi.stubEnv('VITE_BUILD_COMMIT', page.commit)
  vi.stubEnv('VITE_BUILD_DATE', page.buildDate)
})
afterEach(() => vi.unstubAllEnvs())

// An absent badge is how this header says "nothing is queued". It used to say that before anything
// had been asked, and — on a summary request that keeps failing — for ever.
describe('AppLayout queue badge', () => {
  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    queueState.answer = null
    forgetTags.mockClear()
  })

  // antd keeps a hidden badge in the DOM to animate it out, so "no badge" is data-show="false"
  // rather than an absent node.
  const shown = (c: HTMLElement, sel: string) => c.querySelector(`${sel}[data-show="true"]`)

  it('shows a dot rather than no badge while the count is unknown', async () => {
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(shown(container, '.ant-badge-dot')).not.toBeNull()
    expect(shown(container, '.ant-badge-count')).toBeNull()
  })

  it('drops the badge once the server has actually said the queue is empty', async () => {
    queueState.answer = { running: 0, waiting: 0, scheduled: 0, budget: 3 }
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(shown(container, '.ant-badge-dot')).toBeNull())
    expect(shown(container, '.ant-badge-count')).toBeNull()
  })

  it('counts the runs once it has them', async () => {
    queueState.answer = { running: 2, waiting: 1, scheduled: 0, budget: 3 }
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(shown(container, '.ant-badge-count')?.textContent).toContain('3'))
    expect(shown(container, '.ant-badge-dot')).toBeNull()
  })

  // The queue views poll the same summary URL: the badge must not be told "unchanged" about a
  // count it has never held, so it revalidates against tags of its own and drops them before its
  // first ask.
  it('drops its own summary tag before its first ask', async () => {
    queueState.answer = { running: 0, waiting: 0, scheduled: 0, budget: 3 }
    renderAt('/queue')
    await vi.waitFor(() => expect(forgetTags).toHaveBeenCalledWith('/api/admin/batch/queue', expect.any(Object)))
  })
})

describe('AppLayout desktop navigation', () => {
  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
  })

  it('groups secondary destinations in a single workbench launcher', async () => {
    const user = userEvent.setup()
    renderAt('/queue')

    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'nav.chat' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'nav.review' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'nav.apps' })).toBeNull()

    await user.click(screen.getByRole('button', { name: 'nav.workbench' }))

    expect(screen.getByRole('menu', { name: 'nav.workbench' })).toBeTruthy()
    expect(screen.getByRole('menuitem', { name: 'nav.chat' })).toBeTruthy()
    expect(screen.getByRole('menuitem', { name: 'nav.review' })).toBeTruthy()
    expect(screen.getByRole('menuitem', { name: 'nav.apps' })).toBeTruthy()
    expect(screen.queryByRole('menuitem', { name: 'nav.manage' })).toBeNull()
  })

  // The launcher once had its own, larger size and stood out next to the task tray and the bell.
  it('sizes the launcher like the other header icon buttons', async () => {
    renderAt('/queue')
    const trigger = await screen.findByRole('button', { name: 'nav.workbench' })
    expect(trigger.classList.contains('rp-header-icon')).toBe(true)
  })

  it('navigates from the launcher and closes it', async () => {
    const user = userEvent.setup()
    renderAt('/queue')

    const trigger = await screen.findByRole('button', { name: 'nav.workbench' })
    await user.click(trigger)
    await user.click(screen.getByRole('menuitem', { name: 'nav.review' }))

    expect(await screen.findByText('review-body')).toBeTruthy()
    await vi.waitFor(() => expect(trigger.getAttribute('aria-expanded')).toBe('false'))
  })

  it('keeps management in the account menu at desktop width', async () => {
    const user = userEvent.setup()
    renderAt('/queue')

    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'nav.manage' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Alice' }))

    expect(screen.getByRole('button', { name: 'nav.manage' })).toBeTruthy()
  })

  it('moves write report into the run-analysis dropdown', async () => {
    const user = userEvent.setup()
    renderAt('/queue')

    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'nav.writeReport' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'nav.runActions' }))
    expect(screen.getByRole('menu').closest('.rp-run-actions-menu')).not.toBeNull()
    const batchItem = screen.getByRole('menuitem', { name: 'nav.batch' })
    expect(batchItem.querySelector('.anticon-play-circle')).not.toBeNull()
    expect(batchItem.querySelector('.anticon-table')).toBeNull()
    await user.click(screen.getByRole('menuitem', { name: 'nav.writeReport' }))

    expect(await screen.findByText('write-report-body')).toBeTruthy()
  })

  // Closing the batch app (ADR 0048) takes it out of the header menu as well as the hub.
  it('leaves a closed batch app out of the run-analysis dropdown', async () => {
    accessState.closed.add('builtin:batch')
    const user = userEvent.setup()
    renderAt('/queue')

    await user.click(await screen.findByRole('button', { name: 'nav.runActions' }))
    expect(screen.queryByRole('menuitem', { name: 'nav.batch' })).toBeNull()
    expect(screen.getByRole('menuitem', { name: 'nav.writeReport' })).toBeTruthy()
  })

  it('opens batch execution from the run-analysis dropdown', async () => {
    const user = userEvent.setup()
    renderAt('/queue')

    await user.click(await screen.findByRole('button', { name: 'nav.runActions' }))
    await user.click(screen.getByRole('menuitem', { name: 'nav.batch' }))

    expect(await screen.findByText('batch-body')).toBeTruthy()
  })
})

// Reader report export (ADR 0046): the entry is offered only where the resolved policy allows it, and
// administrators, who have the console, neither ask nor get it.
describe('AppLayout reader export entry', () => {
  const exportPolicy = (allowed: boolean) => ({ allowed, max_reports: 200, daily_quota: 1000, used_today: 0, remaining: 1000, unlimited: false })
  const answerWith = (policy: unknown) =>
    apiGet.mockImplementation((url: string) => (url === '/api/exports/policy' ? Promise.resolve(policy) : Promise.resolve({ version: 'v2026.38.1', commit: 'abc1234', buildDate: '2026-08-10' })))

  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    authState.value = { ...authState.value, admin: false }
  })

  it('shows the export entry in the account menu when the policy allows it', async () => {
    const user = userEvent.setup()
    answerWith(exportPolicy(true))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(screen.getByRole('button', { name: 'nav.tasks' })).toBeTruthy())
    await user.click(screen.getByRole('button', { name: 'Alice' }))
    expect(await screen.findByRole('button', { name: /nav\.exports$/ })).toBeTruthy()
  })

  it('shows the Tasks button to a run_batch holder even where export is off', async () => {
    authState.value = { ...authState.value, admin: false, can: (p) => p === 'run_batch' }
    answerWith(exportPolicy(false))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(screen.getByRole('button', { name: 'nav.tasks' })).toBeTruthy())
  })

  it('shows neither the entry nor the tray when the policy does not allow it and there is no run permission', async () => {
    const user = userEvent.setup()
    authState.value = { ...authState.value, admin: false, can: () => false }
    answerWith(exportPolicy(false))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(apiGet).toHaveBeenCalledWith('/api/exports/policy'))
    await user.click(screen.getByRole('button', { name: 'Alice' }))
    expect(await screen.findByRole('button', { name: /nav\.account$/ })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /nav\.exports$/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'nav.tasks' })).toBeNull()
  })

  it('does not ask an administrator for the reader policy', async () => {
    authState.value = { ...authState.value, admin: true }
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(apiGet).not.toHaveBeenCalledWith('/api/exports/policy')
  })
})

// One Tasks entry replaces the queue button and the hourglass tray (ADR 0047).
describe('AppLayout Tasks entry', () => {
  const exportPolicy = (allowed: boolean) => ({ allowed, max_reports: 200, daily_quota: 1000, used_today: 0, remaining: 1000, unlimited: false })
  const exportTask = (id: string, status = 'running') => ({ kind: 'export', id, name: `Export ${id}`, status, done: 1, total: 4, created_at: 1, finished_at: 0, link: '/exports' })
  let feed: unknown[] = []
  const answer = (policy: unknown) =>
    apiGet.mockImplementation((url: string) => {
      if (url === '/api/exports/policy') return Promise.resolve(policy)
      if (url.startsWith('/api/tasks')) return Promise.resolve({ tasks: feed })
      return Promise.resolve({ version: 'v2026.38.1', commit: 'abc1234', buildDate: '2026-08-10' })
    })
  const shown = (c: HTMLElement, sel: string) => c.querySelector(`${sel}[data-show="true"]`)

  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    queueState.answer = null
    feed = []
  })

  it('has one Tasks button and no hourglass or separate queue button', async () => {
    answer(exportPolicy(true))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.getAllByRole('button', { name: 'nav.tasks' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'tasks.title' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'nav.queue' })).toBeNull()
    expect(document.querySelector('.anticon-hourglass')).toBeNull()
  })

  it('badges in-progress runs plus the caller\'s active exports', async () => {
    queueState.answer = { running: 2, waiting: 1, scheduled: 0, budget: 3 }
    feed = [exportTask('a'), exportTask('b', 'queued'), exportTask('c', 'done')]
    answer(exportPolicy(true))
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(shown(container, '.ant-badge-count')?.textContent).toContain('5'))
  })

  it('gives a reader with export only the button, counting only exports, and opens the drawer on Exports', async () => {
    const user = userEvent.setup()
    authState.value = { ...authState.value, admin: false, can: () => false }
    feed = [exportTask('a')]
    answer(exportPolicy(true))
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(shown(container, '.ant-badge-count')?.textContent).toContain('1'))
    await user.click(screen.getByRole('button', { name: 'nav.tasks' }))
    const drawer = await screen.findByTestId('tasks-drawer')
    expect(drawer.getAttribute('data-run')).toBe('false')
    expect(drawer.getAttribute('data-export')).toBe('true')
    expect(drawer.getAttribute('data-tab')).toBe('exports')
  })

  it('counts exports only where the Exports tab would be shown, and keeps the dot while the run summary is unknown', async () => {
    authState.value = { ...authState.value, admin: false, can: (p) => p === 'run_batch' }
    feed = [exportTask('a')]
    answer(exportPolicy(false))
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(apiGet).toHaveBeenCalledWith('/api/tasks?limit=20'))
    expect(shown(container, '.ant-badge-count')).toBeNull()
    expect(shown(container, '.ant-badge-dot')).not.toBeNull()
  })

  it('keeps the dot, not a firm number, while the run summary is unknown even with active exports', async () => {
    authState.value = { ...authState.value, admin: false, can: () => true }
    feed = [exportTask('a')]
    answer(exportPolicy(true))
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    await vi.waitFor(() => expect(apiGet).toHaveBeenCalledWith('/api/tasks?limit=20'))
    expect(shown(container, '.ant-badge-dot')).not.toBeNull()
    expect(shown(container, '.ant-badge-count')).toBeNull()
  })

  it('opens on Runs for someone who can run', async () => {
    const user = userEvent.setup()
    answer(exportPolicy(true))
    authState.value = { ...authState.value, admin: false, can: (p) => p === 'run_batch' }
    renderAt('/queue')
    await user.click(await screen.findByRole('button', { name: 'nav.tasks' }))
    expect((await screen.findByTestId('tasks-drawer')).getAttribute('data-tab')).toBe('runs')
  })

  it('opens the drawer on the Exports tab when an export is submitted', async () => {
    answer(exportPolicy(true))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.queryByTestId('tasks-drawer')).toBeNull()
    act(() => notifyExportsChanged({ open: true }))
    expect((await screen.findByTestId('tasks-drawer')).getAttribute('data-tab')).toBe('exports')
  })

  it('puts the Tasks drawer away when asked to by a notification', async () => {
    answer(exportPolicy(true))
    renderAt('/queue')
    await screen.findByText('queue-body')
    act(() => notifyExportsChanged({ open: true }))
    await screen.findByTestId('tasks-drawer')
    act(() => {
      window.dispatchEvent(new Event(CLOSE_TASKS_EVENT))
    })
    await vi.waitFor(() => expect(screen.queryByTestId('tasks-drawer')).toBeNull())
  })

  it('keeps the tool buttons quiet and uniform, with a separator before the account', async () => {
    answer(exportPolicy(true))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    const classes = ['nav.tasks', 'nav.workbench', 'inbox.title'].map((n) => screen.getByRole('button', { name: n }).classList.contains('rp-header-icon'))
    expect(classes).toEqual([true, true, true])
    expect(document.querySelector('#rp-app-header .rp-header-sep')).not.toBeNull()
  })

  it('shows the label only at desktop width, and never lets the compact header overflow its button', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    answer(exportPolicy(true))
    renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'nav.tasks' }).textContent).toBe('')
  })

})

it('gives application documents one Portal scroll region while chat retains its own scroll',async()=>{
 const app=renderAt('/apps/v2/00000000-0000-0000-0000-000000000001')
 await screen.findByText('application-body')
 const content=app.container.querySelector<HTMLElement>('.ant-layout-content')!
 expect(content.style.overflow).toBe('auto');expect(content.style.minHeight).toBe('0px')
 app.unmount()
 const chat=renderAt('/chat');await screen.findByText('chat-body')
 expect(chat.container.querySelector<HTMLElement>('.ant-layout-content')!.style.overflow).toBe('hidden')
})

it('treats an app administration page like an application page: one Portal scroll region',async()=>{
 const app=renderAt('/apps/manage/00000000-0000-0000-0000-000000000001')
 await screen.findByText('application-admin-body')
 const content=app.container.querySelector<HTMLElement>('.ant-layout-content')!
 expect(content.style.overflow).toBe('auto');expect(content.style.minHeight).toBe('0px')
})

describe('AppLayout mobile chat focus mode', () => {
  beforeEach(() => {
    updateState.value = noUpdate
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'hidden' }
  })

  it('removes global search, actions, breadcrumbs, and content gutters on mobile chat', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/chat')

    expect(await screen.findByText('chat-body')).toBeTruthy()
    const header = container.querySelector<HTMLElement>('.rp-app-header--chat-focus')
    expect(header).not.toBeNull()
    expect(header?.style.display).toBe('none')
    expect(container.querySelector('.rp-chat-content--mobile')).not.toBeNull()
    expect(screen.queryByLabelText('global-search')).toBeNull()
    expect(screen.queryByTitle('nav.runAnalysis')).toBeNull()
    expect(screen.queryByText('nav.home')).toBeNull()
  })

  it('keeps normal mobile portal chrome away from chat', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')

    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(container.querySelector('.rp-app-header--chat-focus')).toBeNull()
    expect(screen.getByLabelText('global-search')).toBeTruthy()
    expect(screen.getByTitle('nav.runAnalysis')).toBeTruthy()
    expect(screen.getByText('nav.home')).toBeTruthy()
  })

// A phone could not fit the logo, the header version pill and the controls on one row: the controls
// wrapped to a second line under the logo. On a phone the version moves into the account menu.
describe('AppLayout header version on a phone', () => {
  afterEach(() => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'hidden' }
  })

  it('keeps the version pill out of the compact header and offers it in the account menu', async () => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'header' }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    const header = container.querySelector('#rp-app-header') as HTMLElement
    expect(header.querySelector('.rp-version-label')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Alice' }))
    expect(document.querySelector('.ant-popover .rp-version-label')).not.toBeNull()
  })

  it('keeps the version pill in the header at desktop width', async () => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'header' }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(container.querySelector('#rp-app-header .rp-version-label')).not.toBeNull()
  })
})

// The label's audience is resolved per account by the server (show_version, administrators only by
// default): a placement alone must not show it to a reader the portal has not opened it to.
describe('AppLayout version audience', () => {
  afterEach(() => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'hidden' }
    authState.value = { ...authState.value, admin: true, showVersion: true }
  })

  it.each(['header', 'footer'] as const)('hides the %s label from an account the audience excludes', async (placement) => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: placement }
    authState.value = { ...authState.value, admin: false, showVersion: false }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(container.querySelector('.rp-version-label')).toBeNull()
  })

  it('shows the label to a reader once the audience includes them', async () => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'footer' }
    authState.value = { ...authState.value, admin: false, showVersion: true }
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()
    expect(container.querySelector('.rp-version-label')).not.toBeNull()
  })
})

describe('AppLayout header centring', () => {
  beforeEach(() => {
    siteState.settings = { footerText: '', footerShowInfo: false, versionDisplay: 'hidden' }
  })

  // The header's search wrapper is a flex item even when the home page leaves it empty, and an empty
  // item still counts for line breaking: at a phone's CSS width carrying a real version pill the
  // control row came within one gap of full, the empty wrapper wrapped onto a line of its own, and
  // that phantom line's row-gap plus the stretch a single line gets from a taller min-height header
  // centred the visible controls ~6px above the header's middle (measured at 393px in a browser).
  // jsdom has no layout, so what is asserted here is the arrangement that caused it: no empty
  // wrapper in the home header at all.
  it('renders no empty search row on the home header', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/')

    expect(container.querySelector('#rp-app-header .rp-header-search')).toBeNull()
  })

  it('keeps the full-width search row on pages that have a header search', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')
    expect(await screen.findByText('queue-body')).toBeTruthy()

    const wrap = container.querySelector<HTMLElement>('#rp-app-header .rp-header-search')
    expect(wrap).not.toBeNull()
    // Full-width own row below the controls on mobile, not a shrunken leftover beside them.
    expect(wrap!.style.minWidth).toBe('100%')
    expect(wrap!.style.order).toBe('2')
    expect(wrap!.querySelector('input[aria-label="global-search"]')).not.toBeNull()
  })
})

  // The footer's name and version sat at different heights: the name and logo were grouped in an
  // inline-flex box inside a flex row, an inline-flex box takes its baseline from its first flex
  // item (here a replaced <img>), and centring that taller box left its text 1.25px above the
  // version's. jsdom has no layout, so what is asserted here is the arrangement that caused it —
  // one inline flow, no part boxed off in its own flex container. The 1.25px → 0 measurement
  // itself was made in a browser.
  it('lays the whole footer out in one inline flow so its parts share a baseline', async () => {
    siteState.settings = { footerText: '', footerShowInfo: true, versionDisplay: 'footer' }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')

    // The footer shows the product version, not the git tag: 2026.38.1, not v2026.38.1 (ADR 0034),
    // behind a localized "Version" prefix, and as a button so the release notes are keyboard- and
    // touch-reachable rather than hover-only.
    const footer = await screen.findByText('version.label:2026.38.1').then((el) => el.closest('.ant-layout-footer'))
    expect(footer).not.toBeNull()
    expect(footer!.querySelector('.ant-space'), 'a flex row re-splits the baselines').toBeNull()
    const flexed = [...footer!.querySelectorAll<HTMLElement>('*')].filter((el) => el.style.display.includes('flex'))
    expect(flexed.map((el) => el.textContent)).toEqual([])
    expect(container.querySelector('[data-testid="site-logo"]')).not.toBeNull()
  })

  it('places the version beside the site name without also rendering it in the footer', async () => {
    siteState.settings = { footerText: '', footerShowInfo: true, versionDisplay: 'header' }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')

    const label = await screen.findByText('version.label:2026.38.1')
    expect(label.closest('#rp-app-header')).not.toBeNull()
    expect(container.querySelector('.ant-layout-footer .rp-version-label')).toBeNull()
  })

  it('hides the version on management pages when configured as hidden', async () => {
    siteState.settings = { footerText: '', footerShowInfo: true, versionDisplay: 'hidden' }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/manage')

    expect(await screen.findByText('manage-body')).toBeTruthy()
    expect(container.querySelector('#rp-app-header .rp-version-label')).toBeNull()
    expect(container.querySelector('.ant-layout-footer')).toBeNull()
  })

  it('draws the update banner from the shared coordinator, with no close affordance stacked on it', async () => {
    updateState.value = {
      ...noUpdate,
      target: { version: 'v2026.38.2', commit: 'bbbbbbb', buildDate: '2026-08-11T00:00:00Z' },
      kind: 'newer',
    }
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
    const { container } = renderAt('/queue')

    expect(await screen.findByText(/update\.newTitle:2026\.38\.2/)).toBeTruthy()
    const banner = container.querySelector<HTMLElement>('.rp-update-banner')
    expect(banner).not.toBeNull()
    expect(banner?.style.borderBottom).toBe('')
    expect(screen.queryByLabelText('common.cancel')).toBeNull()
  })
})

// The connect-an-assistant tile follows the server's MCP availability flag and nothing else.
describe('AppLayout connect tile', () => {
  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
  })

  it.each([[true, true], [false, false], [undefined, false]])('with mcpAvailable %s the tile shown is %s', async (flag, shown) => {
    authState.value = { user: 'bob', name: 'Bob', admin: false, mcpAvailable: flag, forecast: undefined, can: () => false, logout: () => undefined }
    const user = userEvent.setup()
    renderAt('/queue')
    await user.click(await screen.findByRole('button', { name: 'nav.workbench' }))
    expect(!!screen.queryByRole('menuitem', { name: 'connect.navTitle' })).toBe(shown)
  })

  it('opens the connect page from the launcher, and puts no entry in the account menu', async () => {
    authState.value = { user: 'bob', name: 'Bob', admin: false, mcpAvailable: true, forecast: undefined, can: () => false, logout: () => undefined }
    const user = userEvent.setup()
    renderAt('/queue')
    await user.click(await screen.findByRole('button', { name: 'nav.workbench' }))
    await user.click(screen.getByRole('menuitem', { name: 'connect.navTitle' }))
    expect(await screen.findByText('connect-body')).toBeTruthy()
  })
})

// The record page is a destination for people the model gives access to. The server decides on every
// request; the navigation only has to avoid offering a door that is certain to be refused, and must
// never knock on the forecast routes itself.
describe('AppLayout forecast record navigation', () => {
  const reader = (forecast: { scope: 'all' | 'own' | 'none'; external: boolean } | undefined, admin = false) => {
    authState.value = { user: 'bob', name: 'Bob', admin, forecast, can: () => false, logout: () => undefined }
  }
  const workbench = async () => {
    const user = userEvent.setup()
    renderAt('/queue')
    await screen.findByText('queue-body')
    await user.click(screen.getByRole('button', { name: 'nav.workbench' }))
  }

  beforeEach(() => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: true } as ReturnType<typeof Grid.useBreakpoint>)
  })

  it.each([
    ['an administrator without a hint', undefined, true, true],
    ['an all reader', { scope: 'all' as const, external: false }, false, true],
    ['an own reader', { scope: 'own' as const, external: true }, false, true],
    ['a none reader', { scope: 'none' as const, external: false }, false, false],
    ['a reader with no hint from an older server', undefined, false, false],
  ])('offers the record to %s only when they may read it', async (_who, forecast, admin, shown) => {
    reader(forecast, admin)
    await workbench()
    expect(!!screen.queryByRole('menuitem', { name: 'nav.forecast_record' })).toBe(shown)
  })

  it('opens the record from the launcher', async () => {
    reader({ scope: 'all', external: false })
    const user = userEvent.setup()
    renderAt('/queue')
    await user.click(await screen.findByRole('button', { name: 'nav.workbench' }))
    await user.click(screen.getByRole('menuitem', { name: 'nav.forecast_record' }))
    expect(await screen.findByText('forecast-body')).toBeTruthy()
  })

  // The card used to be a fixed 276px, which holds three tiles; the record made it four. The card
  // grows with its tiles, and a label too long for a tile can be read in full from its title.
  it('puts at most three tiles in a row and wraps the rest, so a fourth tile cannot overhang the card', async () => {
    authState.value = { user: 'bob', name: 'Bob', admin: false, forecast: { scope: 'all', external: false }, can: () => true, logout: () => undefined }
    await workbench()
    const menu = screen.getByRole('menu', { name: 'nav.workbench' })
    const items = within(menu).getAllByRole('menuitem')
    expect(items).toHaveLength(4)
    expect(menu.style.getPropertyValue('--rp-workbench-cols')).toBe('3')
    expect((menu.querySelector('.rp-workbench-menu__grid') as HTMLElement).style.gridTemplateColumns).toContain('repeat(3,')
    for (const item of items) expect(item.getAttribute('title')).toBe(item.getAttribute('aria-label'))
  })

  it('wraps a fifth tile into a second row of the same three columns', async () => {
    authState.value = { user: 'bob', name: 'Bob', admin: false, mcpAvailable: true, forecast: { scope: 'all', external: false }, can: () => true, logout: () => undefined }
    await workbench()
    const menu = screen.getByRole('menu', { name: 'nav.workbench' })
    expect(within(menu).getAllByRole('menuitem')).toHaveLength(5)
    expect(menu.style.getPropertyValue('--rp-workbench-cols')).toBe('3')
  })

  it('lets the card width follow the tile count and a tile label wrap to two lines', () => {
    const rule = (selector: string) => css.match(new RegExp(`${selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*(?:\\.ant-btn\\s*)?\\{([^}]*)\\}`))?.[1] ?? ''
    expect(rule('.rp-workbench-menu')).toMatch(/width:\s*calc\(var\(--rp-workbench-cols,\s*3\)\s*\*\s*92px\s*-\s*4px\)/)
    const label = rule('.rp-workbench-menu__item-label')
    expect(label).toMatch(/-webkit-line-clamp:\s*2/)
    expect(label).not.toMatch(/white-space:\s*nowrap/)
  })

  it('shows the record in the compact account menu on the same condition', async () => {
    vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ md: false } as ReturnType<typeof Grid.useBreakpoint>)
    const user = userEvent.setup()
    reader({ scope: 'own', external: false })
    const first = renderAt('/queue')
    await screen.findByText('queue-body')
    await user.click(screen.getByRole('button', { name: 'Bob' }))
    expect(screen.getByRole('button', { name: /nav\.forecast_record/ })).toBeTruthy()
    first.unmount()

    reader({ scope: 'none', external: false })
    renderAt('/queue')
    await screen.findByText('queue-body')
    await user.click(screen.getByRole('button', { name: 'Bob' }))
    expect(screen.queryByRole('button', { name: /nav\.forecast_record/ })).toBeNull()
  })

  it('gives the record page a breadcrumb back home', async () => {
    reader({ scope: 'all', external: false })
    renderAt('/forecast')
    expect(await screen.findByText('forecast-body')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'nav.home' }).getAttribute('href')).toBe('/')
    expect(screen.getByText('nav.forecast_record').closest('a')).toBeNull()
  })

  it('traces the recurring-task editor pages back through the list', async () => {
    renderAt('/apps/recurring/new')
    expect(await screen.findByText('recurring-new-body')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'nav.home' }).getAttribute('href')).toBe('/')
    expect(screen.getByRole('link', { name: 'nav.apps' }).getAttribute('href')).toBe('/apps')
    expect(screen.getByRole('link', { name: 'nav.recurring' }).getAttribute('href')).toBe('/apps/recurring')
    expect(screen.getByText('recurring.new').closest('a')).toBeNull()
  })

  it('names the task being edited in the breadcrumb when the list passed its name, and the generic title for a deep link', async () => {
    const { unmount } = renderAt('/apps/recurring/7', { crumb: 'Close review' })
    expect(await screen.findByText('recurring-edit-body')).toBeTruthy()
    expect(screen.getByText('Close review').closest('a')).toBeNull()
    expect(screen.getByRole('link', { name: 'nav.recurring' }).getAttribute('href')).toBe('/apps/recurring')
    unmount()
    renderAt('/apps/recurring/7')
    expect(await screen.findByText('recurring-edit-body')).toBeTruthy()
    expect(screen.getByText('recurring.edit').closest('a')).toBeNull()
  })

  it('never asks a forecast or prediction route from the shell, whatever the scope', async () => {
    reader({ scope: 'none', external: false })
    renderAt('/forecast')
    await screen.findByText('forecast-body')
    await new Promise((r) => setTimeout(r, 30))
    for (const [url] of apiGet.mock.calls) expect(String(url)).not.toMatch(/forecast|predictions/)
  })

  // The shell and the real page together: a reader at none opens /forecast by hand. Nothing in
  // either asks a forecast or prediction route, and the page says why instead.
  it('issues no forecast or prediction request when a none reader opens the record page itself', async () => {
    reader({ scope: 'none', external: false })
    render(
      <MemoryRouter initialEntries={['/forecast']}>
        <Routes>
          <Route element={<AppLayout />}>
            <Route path="forecast" element={<ForecastRecordPage />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByText('forecast.record.unavailable')).toBeTruthy()
    await new Promise((r) => setTimeout(r, 30))
    for (const [url] of apiGet.mock.calls) expect(String(url)).not.toMatch(/forecast|predictions/)
  })
})

it.each([['/manage', true], ['/manage/overview', true], ['/manage', false], ['/manage/users', false]] as const)('hides report search and honors header version placement at %s (desktop=%s)', async (path, desktop) => {
  siteState.settings = { footerText:'', footerShowInfo:true, versionDisplay:'header' }
  vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({md:desktop} as ReturnType<typeof Grid.useBreakpoint>)
  const { container } = renderAt(path)
  expect(await screen.findByText('manage-body')).toBeTruthy()
  expect(container.querySelector('#rp-app-header .rp-header-search')).toBeNull()
  expect(screen.queryByLabelText('global-search')).toBeNull()
  if (desktop) {
    expect((await screen.findByText('version.label:2026.38.1')).closest('#rp-app-header')).not.toBeNull()
  } else {
    // A phone keeps the header to one row; the version is in the account menu instead.
    expect(container.querySelector('#rp-app-header .rp-version-label')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Alice' }))
    expect((await screen.findByText('version.label:2026.38.1')).closest('.ant-popover')).not.toBeNull()
  }
})

it('retains an application across its subroutes but retires it for another installation',async()=>{
 const user=userEvent.setup();
 function Application(){
  const [count,setCount]=useState(0),navigate=useNavigate(),location=useLocation();
  return <div><span data-testid="application-count">{count}</span><span data-testid="application-path">{location.pathname}</span>
   <button onClick={()=>setCount(n=>n+1)}>Increment application</button>
   <button onClick={()=>navigate('/apps/v2/first/editor')}>Application editor</button>
   <button onClick={()=>navigate(-1)}>Application back</button>
   <button onClick={()=>navigate('/apps/v2/second')}>Another application</button></div>;
 }
 render(<MemoryRouter initialEntries={['/apps/v2/first']}><Routes><Route element={<AppLayout/>}>
  <Route path="apps/v2/:installation/*" element={<Application/>}/>
 </Route></Routes></MemoryRouter>);
 await user.click(screen.getByRole('button',{name:'Increment application'}));
 await user.click(screen.getByRole('button',{name:'Application editor'}));
 expect(screen.getByTestId('application-path').textContent).toBe('/apps/v2/first/editor');
 expect(screen.getByTestId('application-count').textContent).toBe('1');
 await user.click(screen.getByRole('button',{name:'Application back'}));
 expect(screen.getByTestId('application-count').textContent).toBe('1');
 await user.click(screen.getByRole('button',{name:'Another application'}));
 expect(screen.getByTestId('application-count').textContent).toBe('0');
});
