import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SharedReportPage, { takeShareToken } from './SharedReportPage'

const { renderMermaid, cacheMermaidSVG, apiGet } = vi.hoisted(() => ({
  renderMermaid: vi.fn(async (id: string) => ({ svg: `<svg data-chart-id="${id}"><text>chart</text></svg>` })),
  cacheMermaidSVG: vi.fn(async () => undefined),
  apiGet: vi.fn(),
}))
vi.mock('../lib/mermaid', () => ({
  loadMermaid: async () => ({ default: { initialize: vi.fn(), parse: async () => true, render: renderMermaid, detectType: () => 'flowchart-v2' } }),
}))
vi.mock('../lib/mermaidCache', () => ({ cacheMermaidSVG }))
vi.mock('../lib/flattenSvg', () => ({ flattenMermaidSVG: () => '<svg><text>flattened</text></svg>' }))
// The portal's API client reports sessions and connection state; the shared page must never touch it.
vi.mock('../api/client', () => ({ api: { get: apiGet, post: apiGet, put: apiGet, patch: apiGet, del: apiGet }, errText: String }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: Record<string, unknown>) => (v ? `${key} ${JSON.stringify(v)}` : key) }) }))

// A token has the exact shape the server issues: 32 random bytes as raw base64url, 43 characters.
const TOKEN = 'A'.repeat(43)
const OTHER = 'B'.repeat(43)

const REPORT = {
  title: 'Quarterly view', symbol: '600519', name: 'Maotai', date: '2026-11-20', version_label: 'External',
  body: '# Heading\n\n```mermaid\ngraph TD; A-->B\n```\n', shared_by: 'Li Wei', expires_at: '2026-12-31T00:00:00Z', share_id: 42,
}

function answer(status: number, body: unknown, headers: Record<string, string> = {}) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } }))
}

let fetchMock: ReturnType<typeof vi.fn>
beforeEach(() => {
  fetchMock = vi.fn()
  vi.stubGlobal('fetch', fetchMock)
  sessionStorage.clear()
  window.history.replaceState(null, '', `/s#${TOKEN}`)
  renderMermaid.mockClear(); cacheMermaidSVG.mockClear(); apiGet.mockClear()
})
afterEach(() => { vi.unstubAllGlobals() })

describe('the shared page', () => {
  it('sends exactly one request, to the open endpoint, and never the chart cache or the session', async () => {
    fetchMock.mockImplementation(() => answer(200, REPORT))
    render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    await waitFor(() => expect(renderMermaid).toHaveBeenCalled())
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/share/open')
    expect(init.method).toBe('POST')
    expect(init.credentials).toBe('omit')
    expect(init.referrerPolicy).toBe('no-referrer')
    expect(JSON.parse(init.body)).toEqual({ token: TOKEN })
    // The API client carries /api/me, /api/site and every other call; none was made.
    expect(apiGet).not.toHaveBeenCalled()
    expect(fetchMock.mock.calls.map(([u]) => String(u)).some((u) => /\/api\/(me|site)\b/.test(u))).toBe(false)
    expect(cacheMermaidSVG).not.toHaveBeenCalled()
  })

  it('moves the token out of the address bar and keeps it for a reload', async () => {
    fetchMock.mockImplementation(() => answer(200, REPORT))
    render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    expect(window.location.pathname).toBe('/s')
    expect(window.location.hash).toBe('')
    expect(window.location.href).not.toContain(TOKEN)
    expect(sessionStorage.getItem('rp-share-token')).toBe(TOKEN)
    // A reload has no fragment any more and still finds the token.
    expect(takeShareToken()).toBe(TOKEN)
  })

  it('opens the new link when another one is pasted into the same tab', async () => {
    // Pasting a second /s#<token> into a tab already on /s changes only the fragment: the browser does
    // not load the page again, so the page must notice the change itself or keep showing the old report.
    fetchMock.mockImplementation((_url: string, init: RequestInit) =>
      JSON.parse(String(init.body)).token === TOKEN
        ? answer(200, REPORT)
        : answer(200, { ...REPORT, title: 'Second report', share_id: 43 }))
    render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    window.history.replaceState(null, '', `/s#${OTHER}`)
    window.dispatchEvent(new HashChangeEvent('hashchange'))
    await screen.findByText('Second report')
    expect(screen.queryByText('Quarterly view')).toBeNull()
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ token: OTHER })
    expect(window.location.hash).toBe('')
    expect(sessionStorage.getItem('rp-share-token')).toBe(OTHER)
  })

  it('ignores a fragment that is not a token, so in-page anchors keep the report and the stored token', async () => {
    // remark-gfm footnotes and heading anchors are fragments too; none of them may replace the token.
    fetchMock.mockImplementation(() => answer(200, REPORT))
    render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    window.history.replaceState(null, '', '/s#user-content-fn-1')
    window.dispatchEvent(new HashChangeEvent('hashchange'))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.getByText('Quarterly view')).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(sessionStorage.getItem('rp-share-token')).toBe(TOKEN)
    // The anchor stays in the address so the browser can scroll to it.
    expect(window.location.hash).toBe('#user-content-fn-1')
    // And a reload with no token-shaped fragment still finds the stored one.
    expect(takeShareToken()).toBe(TOKEN)
  })

  it('shows the sharer, a visible watermark with the share id, and no way into the portal', async () => {
    fetchMock.mockImplementation(() => answer(200, REPORT))
    const { container } = render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    expect(screen.getByText(/share\.page\.sharedBy/).textContent).toContain('Li Wei')
    expect(container.querySelector('.rp-share-watermark')?.textContent).toContain('42')
    expect(container.querySelectorAll('a[href]:not([href^="#"])').length).toBe(0)
  })

  it('names a generic colleague when the sharer is unknown', async () => {
    fetchMock.mockImplementation(() => answer(200, { ...REPORT, shared_by: '' }))
    render(<SharedReportPage />)
    await screen.findByText('Quarterly view')
    // The generic line is a whole sentence; wrapped in "Shared by {{name}}" it read "Shared by Shared by …".
    const foot = document.querySelector('.rp-share-foot')?.textContent ?? ''
    expect(foot.startsWith('share.page.sharedByColleague')).toBe(true)
    expect(foot).not.toContain('share.page.sharedBy {')
  })

  it('shows one message for every unavailable link', async () => {
    fetchMock.mockImplementation(() => answer(404, { code: 'share_unavailable' }))
    render(<SharedReportPage />)
    expect(await screen.findByText('share.page.unavailableTitle')).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('is unavailable without asking when there is no token at all', async () => {
    window.history.replaceState(null, '', '/s')
    render(<SharedReportPage />)
    expect(await screen.findByText('share.page.unavailableTitle')).toBeTruthy()
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('asks for the passcode, sends it, and says when it was wrong', async () => {
    fetchMock
      .mockImplementationOnce(() => answer(401, { code: 'passcode_required' }))
      .mockImplementationOnce(() => answer(401, { code: 'passcode_invalid' }))
      .mockImplementationOnce(() => answer(200, REPORT))
    render(<SharedReportPage />)
    const input = await screen.findByLabelText('share.passcode')
    expect(screen.queryByText('share.page.passcodeInvalid')).toBeNull()
    fireEvent.change(input, { target: { value: 'wrong-one' } })
    fireEvent.click(screen.getByRole('button', { name: /share\.page\.passcodeOpen/ }))
    expect(await screen.findByText('share.page.passcodeInvalid')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('share.passcode'), { target: { value: 'right-one' } })
    fireEvent.click(screen.getByRole('button', { name: /share\.page\.passcodeOpen/ }))
    await screen.findByText('Quarterly view')
    expect(fetchMock).toHaveBeenCalledTimes(3)
    expect(JSON.parse(fetchMock.mock.calls[2][1].body)).toEqual({ token: TOKEN, passcode: 'right-one' })
  })

  it('says when a link is locked, with the time it opens again', async () => {
    fetchMock.mockImplementation(() => answer(429, { code: 'passcode_locked' }, { 'Retry-After': '600' }))
    render(<SharedReportPage />)
    expect(await screen.findByText('share.page.lockedTitle')).toBeTruthy()
    expect(screen.getByText(/share\.page\.lockedUntil/)).toBeTruthy()
  })

  it('says to wait when the server is rate limiting, and offers a retry when it cannot be reached', async () => {
    fetchMock.mockImplementationOnce(() => answer(429, { code: 'rate_limited' }))
    const { unmount } = render(<SharedReportPage />)
    expect(await screen.findByText('share.page.busyTitle')).toBeTruthy()
    unmount()
    fetchMock.mockImplementationOnce(() => Promise.reject(new TypeError('offline')))
    render(<SharedReportPage />)
    expect(await screen.findByText('share.page.failedTitle')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'common.retry' })).toBeTruthy()
  })
})
