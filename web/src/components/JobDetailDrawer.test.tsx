import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App, Grid } from 'antd'
import { MemoryRouter } from 'react-router'
import type { BatchItem, BatchJob, BatchJobDetail } from '../api/types'
import { mockNarrowViewport } from '../test/narrow'
import JobDetailDrawer, { JOB_DRAWER_WIDTH } from './JobDetailDrawer'

const store = vi.hoisted(() => ({ detail: null as unknown, admin: true, user: 'alice' }))
const apiMock = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
const poll = vi.hoisted(() => ({ stops: 0, fn: null as null | (() => unknown) }))
vi.mock('../api/client', () => ({ api: apiMock, errText: (e: unknown) => String(e) }))
vi.mock('../lib/visiblePoll', () => ({ startVisiblePoll: (fn: () => unknown) => { poll.fn = fn; void fn(); return () => { poll.stops++ } } }))
vi.mock('../auth', () => ({ useAuth: () => ({ admin: store.admin, user: store.user }) }))
vi.mock('react-i18next', () => {
  const t = (k: string, o?: unknown) => {
    const unit = /^tasks\.elapsed\.([hms])$/.exec(k)
    if (unit) return `${(o as { n: number }).n}${unit[1]}`
    return typeof o === 'string' || o === undefined ? k : `${k}:${JSON.stringify(o)}`
  }
  return { useTranslation: () => ({ t, i18n: { language: 'en-US' } }) }
})

const job = (over: Partial<BatchJob> = {}): BatchJob => ({
  id: 7, target_id: 9, status: 'running', concurrency: 1, max_retries: 0, total: 1, succeeded: 0, partial: 0, failed: 0,
  created_by: 'alice', created_at: '2026-10-29 09:00:00', started_at: '2026-10-29 09:01:00', finished_at: '', inputs: '', ...over,
})
const item = (over: Partial<BatchItem> = {}): BatchItem => ({
  id: 70, row_index: 0, inputs: JSON.stringify({ symbol: '002432', depth: 'full' }), status: 'running', attempts: 1, run_id: '', conversation_id: '',
  task_id: '', error: '', started_at: '2026-10-29 09:01:00', finished_at: '', ...over,
})
const detail = (j: Partial<BatchJob> = {}, items: BatchItem[] = [item()]): BatchJobDetail => ({
  job: job(j), counts: { queued: 0, running: 1, succeeded: 0, partial: 0, failed: 0, cancelled: 0 }, running_in_process: true, items,
})
const mount = (props: Partial<React.ComponentProps<typeof JobDetailDrawer>> = {}) =>
  render(
    <App>
      <MemoryRouter>
        <JobDetailDrawer jobId={7} onClose={() => {}} {...props} />
      </MemoryRouter>
    </App>,
  )

beforeEach(() => {
  store.admin = true
  store.user = 'alice'
  poll.stops = 0
  apiMock.get.mockReset().mockImplementation(async (url: string) => {
    if (url.includes('/targets')) return { targets: [{ id: 9, name: 'Deep Research' }] }
    return store.detail
  })
  apiMock.post.mockReset().mockResolvedValue({})
  store.detail = detail()
})

// The confirmation's action-named button, found inside the open popover (the opener can share its name).
const confirmBtn = async (name: string) =>
  within(await waitFor(() => {
    const p = document.querySelector('.ant-popover:not(.ant-popover-hidden)')
    if (!p) throw new Error('no confirmation open')
    return p as HTMLElement
  })).getByRole('button', { name })

describe('single-run layout', () => {
  it('shows key-value inputs and times instead of the row table', async () => {
    mount()
    expect(await screen.findByText('Deep Research')).toBeTruthy()
    expect(screen.getByText('symbol')).toBeTruthy()
    expect(screen.getByText('002432')).toBeTruthy()
    expect(screen.getByText('depth')).toBeTruthy()
    for (const k of ['queue.detail.submitted', 'queue.startedAt', 'queue.finishedAt', 'queue.detail.duration']) expect(screen.getByText(k)).toBeTruthy()
    expect(document.querySelector('.ant-table')).toBeNull()
    expect(document.querySelector('.ant-checkbox')).toBeNull()
    expect(document.querySelector('.ant-pagination')).toBeNull()
  })

  it('shows the error of a failed run and links the report of a succeeded one', async () => {
    store.detail = detail({ status: 'finished', failed: 1 }, [item({ status: 'failed', error: 'model timeout', finished_at: '2026-10-29 09:05:00' })])
    const first = mount()
    expect(await screen.findByText('model timeout')).toBeTruthy()
    first.unmount()
    store.detail = detail({ status: 'finished', succeeded: 1 }, [item({ status: 'succeeded', finished_at: '2026-10-29 09:05:00' })])
    mount()
    const link = await screen.findByRole('link', { name: 'queue.viewReport' })
    expect(link.getAttribute('href')).toBe('/stock/002432')
  })

  it('measures duration between instants, not the zoneless wall-clock strings', async () => {
    // 09:00:00 server time is 01:00:00Z; the browser's own zone must not matter.
    const t0 = Date.UTC(2026, 9, 29, 1, 0, 0)
    store.detail = detail({ status: 'finished', started_at: '2026-10-29 09:00:00', started_at_ms: t0, finished_at_ms: t0 + 133_000 }, [
      item({ status: 'succeeded', started_at: '2026-10-29 09:00:00', finished_at: '2026-10-29 09:02:13', started_at_ms: t0, finished_at_ms: t0 + 133_000 }),
    ])
    mount()
    expect(await screen.findByText('2m 13s')).toBeTruthy()
  })

  it('measures a running run against now from its start instant', async () => {
    const t0 = Date.UTC(2026, 9, 29, 1, 0, 0)
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(t0 + 65_000)
    try {
      store.detail = detail({ started_at: '2026-10-29 09:00:00', started_at_ms: t0 }, [item({ started_at: '2026-10-29 09:00:00', started_at_ms: t0 })])
      mount()
      expect(await screen.findByText('1m 5s')).toBeTruthy()
    } finally {
      vi.useRealTimers()
    }
  })

  it('says how many are ahead of a queued run', async () => {
    store.detail = detail({ status: 'queued', ahead: 2 }, [item({ status: 'queued', started_at: '' })])
    mount()
    expect(await screen.findByText('tasks.queuedAhead:{"n":2}')).toBeTruthy()
  })

  it('says a run held by an avoided window is waiting for it, not next in line', async () => {
    store.detail = detail({ status: 'queued', ahead: 0, window_blocked: true }, [item({ status: 'queued', started_at: '' })])
    mount()
    expect(await screen.findByText('queue.avoidingWindow')).toBeTruthy()
    expect(screen.getByText('queue.windowWaitHint')).toBeTruthy()
    expect(screen.queryByText('tasks.next')).toBeNull()
  })

  it('says a half-done batch is waiting for its avoided window, and nothing once it runs again', async () => {
    const items = [item({ id: 70, status: 'succeeded' }), item({ id: 71, row_index: 1, status: 'queued', started_at: '' })]
    store.detail = detail({ total: 2, window_blocked: true }, items)
    const first = mount()
    expect(await screen.findByText('queue.avoidingWindow')).toBeTruthy()
    expect(screen.getByText('queue.windowWaitHint')).toBeTruthy()
    first.unmount()
    store.detail = detail({ total: 2, run_mode: 'preset', avoid_window: true }, items)
    mount()
    await screen.findByText('queue.mode.preset')
    expect(screen.queryByText('queue.avoidingWindow')).toBeNull()
  })

  it('cancels the run after confirming, through the existing endpoint', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /tasks\.cancel/ }))
    expect(apiMock.post).not.toHaveBeenCalled()
    fireEvent.click(await confirmBtn('queue.cancelJob'))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/admin/batch/jobs/7/cancel'))
    expect(apiMock.post).not.toHaveBeenCalledWith(expect.stringContaining('/items/cancel'), expect.anything())
  })

  it('offers no cancel to a reader who does not own the run', async () => {
    store.admin = false
    store.user = 'bob'
    mount()
    await screen.findByText('Deep Research')
    expect(screen.queryByRole('button', { name: /tasks\.cancel/ })).toBeNull()
  })

  it('reconciles a failed run with a Dify handle, for an administrator', async () => {
    store.detail = detail({ status: 'finished', failed: 1 }, [item({ status: 'failed', run_id: 'r1', finished_at: '2026-10-29 09:05:00' })])
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /queue\.reconcile/ }))
    fireEvent.click(await confirmBtn('queue.reconcileAction'))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/admin/batch/items/70/reconcile'))
  })
})

// Where a row's detail unfolds: antd's expanded row on a wide screen, inside the card on a phone.
const detailRow = () => document.querySelector('.ant-table-expanded-row:not(.rp-card-detail-host), td.rp-card-detail:not(:empty)') as HTMLElement | null

describe('who and how', () => {
  it('names who started a single run and how', async () => {
    store.detail = detail({ created_by: 'wfeixu', via: 'mcp' })
    mount()
    expect(await screen.findByText('wfeixu')).toBeTruthy()
    expect(screen.getByText('batch.col.createdBy')).toBeTruthy()
    expect(screen.getByText('queue.via.mcp')).toBeTruthy()
  })

  it('shows no origin for a job recorded before the origin was', async () => {
    store.detail = detail({ via: undefined })
    mount()
    expect(await screen.findByText('Deep Research')).toBeTruthy()
    expect(document.body.textContent).not.toContain('queue.via.')
  })

  it('names who started a batch job and how', async () => {
    store.detail = detail({ total: 2, created_by: 'wfeixu', via: 'web' }, [item(), item({ id: 71, row_index: 1 })])
    mount()
    expect(await screen.findByText('queue.startedBy:{"user":"wfeixu"}')).toBeTruthy()
    expect(screen.getByText('queue.via.web')).toBeTruthy()
  })

  it('does not repeat a schedule origin the source tag beside it already says', async () => {
    store.detail = detail({ via: 'schedule', surface: 'recurring' })
    mount()
    expect(await screen.findByText('queue.source.recurring')).toBeTruthy()
    expect(screen.queryByText('queue.via.schedule')).toBeNull()
  })
})

// A single run is a short record; only a batch's row table needs the wide drawer. A phone keeps full width.
describe('drawer width', () => {
  const view = mockNarrowViewport(false)
  const wrapperWidth = () => (document.querySelector('.ant-drawer-content-wrapper') as HTMLElement | null)?.style.width
  const wide = () => vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ xs: true, sm: true, md: true, lg: true } as ReturnType<typeof Grid.useBreakpoint>)

  it('is narrow for a single run and while loading', async () => {
    const bp = wide()
    try {
      let answer: (v: unknown) => void = () => {}
      apiMock.get.mockImplementation((url: string) =>
        url.includes('/targets') ? Promise.resolve({ targets: [] }) : new Promise((r) => { answer = r }))
      mount()
      await waitFor(() => expect(wrapperWidth()).toBe(`${JOB_DRAWER_WIDTH.run}px`))
      await act(async () => answer(detail()))
      await waitFor(() => expect(document.querySelector('.ant-descriptions')).not.toBeNull())
      expect(wrapperWidth()).toBe(`${JOB_DRAWER_WIDTH.run}px`)
    } finally {
      bp.mockRestore()
    }
  })

  // A caller that already knows the job has several rows opens it wide, so the drawer does not widen on load.
  it('opens wide while loading when told the job has several rows', async () => {
    const bp = wide()
    try {
      apiMock.get.mockImplementation((url: string) =>
        url.includes('/targets') ? Promise.resolve({ targets: [] }) : new Promise(() => {}))
      mount({ rows: 3 })
      await waitFor(() => expect(wrapperWidth()).toBe(`${JOB_DRAWER_WIDTH.batch}px`))
    } finally {
      bp.mockRestore()
    }
  })

  it('is wide for a batch job', async () => {
    const bp = wide()
    try {
      store.detail = detail({ total: 2 }, [item(), item({ id: 71, row_index: 1 })])
      mount()
      await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
      expect(wrapperWidth()).toBe(`${JOB_DRAWER_WIDTH.batch}px`)
    } finally {
      bp.mockRestore()
    }
  })

  it('fills a narrow window', async () => {
    view.set(true)
    mount()
    await waitFor(() => expect(document.querySelector('.ant-descriptions')).not.toBeNull())
    expect(wrapperWidth()).toBe('100%')
  })

  it('keeps the single-run width narrower than the batch width', () => {
    expect(JOB_DRAWER_WIDTH.run).toBeLessThan(JOB_DRAWER_WIDTH.batch)
  })
})

describe('batch layout', () => {
  const two = () => detail({ total: 2 }, [item(), item({ id: 71, row_index: 1 })])

  it('keeps the row table for a job with several rows', async () => {
    store.detail = two()
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(document.querySelector('.ant-checkbox')).not.toBeNull()
  })

  // The suite's matchMedia never matches, so everything else runs the phone path; this pins the wide one.
  it('unfolds a row under it on a wide screen, padding inside the fold', async () => {
    const bp = vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ xs: true, sm: true, md: true, lg: true } as ReturnType<typeof Grid.useBreakpoint>)
    try {
      store.detail = two()
      mount()
      await waitFor(() => expect(document.querySelectorAll('.rp-row-chevron').length).toBe(2))
      expect(document.querySelector('.rp-card-table--cards')).toBeNull()
      fireEvent.click(document.querySelectorAll('.rp-row-chevron')[0])
      await waitFor(() => expect(document.querySelector('tr.ant-table-expanded-row .rp-fold .rp-job-row-detail')).not.toBeNull())
      expect(document.querySelector('td.rp-card-detail')).toBeNull()
      // The audit log's record template (as in Cloudflare's log): a plain label/value list on the
      // row's own surface, not a bordered table with a shaded label column.
      const detailEl = document.querySelector('.rp-job-row-detail')!
      expect(detailEl.querySelector('dl.rp-audit-record__fields')).not.toBeNull()
      expect(detailEl.querySelector('.ant-descriptions-bordered')).toBeNull()
    } finally {
      bp.mockRestore()
    }
  })

  it('drops the selection when the last cancellable row finishes', async () => {
    store.detail = two()
    mount()
    await waitFor(() => expect(document.querySelectorAll('.ant-table-tbody .ant-checkbox-input').length).toBe(2))
    fireEvent.click(document.querySelectorAll('.ant-table-tbody .ant-checkbox-input')[0])
    expect(await screen.findByText(/queue\.cancelSelected/)).toBeTruthy()
    store.detail = detail({ status: 'finished', total: 2, succeeded: 2 }, [item({ status: 'succeeded' }), item({ id: 71, row_index: 1, status: 'succeeded' })])
    await act(async () => { await poll.fn?.() })
    await waitFor(() => expect(document.querySelector('.ant-table-tbody .ant-checkbox')).toBeNull())
    expect(screen.queryByText(/queue\.cancelSelected/)).toBeNull()
  })

  it('offers no row selection once no row can be cancelled', async () => {
    store.detail = detail({ status: 'finished', total: 2, succeeded: 1, failed: 1 }, [
      item({ status: 'succeeded' }),
      item({ id: 71, row_index: 1, status: 'failed' }),
    ])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(document.querySelector('.ant-checkbox')).toBeNull()
  })

  it('draws the per-row cancel as a close-circle, never the forbidden-looking stop icon', async () => {
    store.detail = two()
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(document.querySelector('.anticon-close-circle')).not.toBeNull()
    expect(document.querySelector('.anticon-stop')).toBeNull()
  })

  it('cancels the whole job from the footer after confirming, through the queue endpoint', async () => {
    store.detail = two()
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /queue\.cancelJob/ }))
    expect(apiMock.post).not.toHaveBeenCalled()
    fireEvent.click(await confirmBtn('queue.cancelJob'))
    await waitFor(() => expect(apiMock.post).toHaveBeenCalledWith('/api/admin/batch/jobs/7/cancel'))
  })

  it('offers no job cancel on a finished job or to a reader who does not own it', async () => {
    store.detail = detail({ total: 2, status: 'finished' }, [item({ status: 'succeeded' }), item({ id: 71, row_index: 1, status: 'succeeded' })])
    const first = mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(screen.queryByRole('button', { name: /queue\.cancelJob/ })).toBeNull()
    first.unmount()
    store.admin = false
    store.user = 'bob'
    store.detail = two()
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(screen.queryByRole('button', { name: /queue\.cancelJob/ })).toBeNull()
  })

  it('says so when the job is unknown', async () => {
    apiMock.get.mockImplementation(async (url: string) => {
      if (url.includes('/targets')) return { targets: [] }
      throw Object.assign(new Error('nf'), { status: 404 })
    })
    mount()
    expect(await screen.findByText('batch.jobNotFound')).toBeTruthy()
  })
})

describe('switching jobs', () => {
  const tree = (id: number) => (
    <App>
      <MemoryRouter>
        <JobDetailDrawer jobId={id} onClose={() => {}} />
      </MemoryRouter>
    </App>
  )
  const setup = () => {
    const late: { resolve: (v: unknown) => void; reject: (e: unknown) => void } = { resolve: () => {}, reject: () => {} }
    apiMock.get.mockImplementation((url: string) => {
      if (url.includes('/targets')) return Promise.resolve({ targets: [{ id: 9, name: 'Deep Research' }] })
      if (url.endsWith('/jobs/7')) return new Promise((resolve, reject) => { late.resolve = resolve; late.reject = reject })
      return Promise.resolve(detail({ id: 8 }, [item({ id: 80 })]))
    })
    return late
  }

  it('ignores a late answer for the job it was showing before', async () => {
    const late = setup()
    const view = render(tree(7))
    view.rerender(tree(8))
    expect(await screen.findByText('batch.jobTitle:{"id":8}')).toBeTruthy()
    await act(async () => late.resolve(detail({ id: 7 }, [item({ id: 70 })])))
    expect(screen.getByText('batch.jobTitle:{"id":8}')).toBeTruthy()
    expect(screen.queryByText('batch.jobTitle:{"id":7}')).toBeNull()
  })

  it("does not let the previous job's late 403 stop the new job's polling or hide it", async () => {
    const late = setup()
    const view = render(tree(7))
    view.rerender(tree(8))
    await screen.findByText('batch.jobTitle:{"id":8}')
    const stops = poll.stops
    await act(async () => late.reject(Object.assign(new Error('forbidden'), { status: 403 })))
    expect(poll.stops).toBe(stops)
    expect(screen.queryByText('batch.jobNotFound')).toBeNull()
    expect(screen.getByText('batch.jobTitle:{"id":8}')).toBeTruthy()
  })
})

describe('a job that is being cancelled', () => {
  it('offers no Cancel job on a batch that is already cancelling', async () => {
    store.detail = detail({ total: 2, status: 'cancelling' }, [item(), item({ id: 71, row_index: 1 })])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(screen.queryByRole('button', { name: /queue\.cancelJob/ })).toBeNull()
  })

  it('offers no Cancel on a single run that is already cancelling', async () => {
    store.detail = detail({ status: 'cancelling' })
    mount()
    await screen.findByText('Deep Research')
    expect(screen.queryByRole('button', { name: /tasks\.cancel/ })).toBeNull()
  })
})

describe('loading and failure', () => {
  const detailCalls = () => apiMock.get.mock.calls.filter((c) => /jobs\/\d+$/.test(c[0])).length

  it('says it is loading until the first reply', async () => {
    apiMock.get.mockImplementation((url: string) => (url.includes('/targets') ? Promise.resolve({ targets: [] }) : new Promise(() => {})))
    mount()
    expect(await screen.findByText('common.loading')).toBeTruthy()
    expect(screen.queryByText('batch.jobNotFound')).toBeNull()
  })

  it('treats a 403 like a 404 and stops polling', async () => {
    apiMock.get.mockImplementation(async (url: string) => {
      if (url.includes('/targets')) return { targets: [] }
      throw Object.assign(new Error('forbidden'), { status: 403 })
    })
    mount()
    expect(await screen.findByText('batch.jobNotFound')).toBeTruthy()
    expect(poll.stops).toBeGreaterThan(0)
    expect(document.querySelector('.ant-spin')).toBeNull()
  })

  it('shows an error with a retry for any other failure', async () => {
    let fail = true
    apiMock.get.mockImplementation(async (url: string) => {
      if (url.includes('/targets')) return { targets: [{ id: 9, name: 'Deep Research' }] }
      if (fail) throw Object.assign(new Error('boom'), { status: 500 })
      return store.detail
    })
    mount()
    const retry = await screen.findByRole('button', { name: /common\.retry/ })
    const before = detailCalls()
    fail = false
    fireEvent.click(retry)
    expect(await screen.findByText('Deep Research')).toBeTruthy()
    expect(detailCalls()).toBeGreaterThan(before)
  })

  it('keeps loading, with no red error, when the connection is down', async () => {
    apiMock.get.mockImplementation(async (url: string) => {
      if (url.includes('/targets')) return { targets: [] }
      throw Object.assign(new Error('offline'), { code: 'network_unavailable' })
    })
    mount()
    await waitFor(() => expect(apiMock.get.mock.calls.some((c) => /jobs\/\d+$/.test(c[0]))).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('button', { name: /common\.retry/ })).toBeNull()
    expect(screen.getByText('common.loading')).toBeTruthy()
  })
})

describe('footer', () => {
  it('offers Open in queue only when the host asks for it', async () => {
    const onOpen = vi.fn()
    const first = mount()
    await screen.findByText('Deep Research')
    expect(screen.queryByText('queue.openInQueue')).toBeNull()
    first.unmount()
    mount({ onOpenInQueue: onOpen })
    fireEvent.click(await screen.findByRole('button', { name: /queue\.openInQueue/ }))
    expect(onOpen).toHaveBeenCalled()
  })
})

describe('run details shown in place', () => {
  const ids = { run_id: 'run-0123456789abcdef', conversation_id: 'conv-0123456789abcdef', task_id: 'task-0123456789abcdef' }
  const manyLines = Array.from({ length: 30 }, (_, i) => `line ${i}`).join('\n')
  // jsdom has no layout: a clamped box "overflows" when the test says its content is taller than the box.
  const measure = (scroll: number, client: number) => {
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(scroll)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(client)
  }
  afterEach(() => vi.restoreAllMocks())
  const noModal = () => {
    expect(document.querySelector('.ant-modal')).toBeNull()
    // The drawer is the only dialog; no second one (a modal over it) opens.
    expect(document.querySelectorAll('[role="dialog"]').length).toBeLessThanOrEqual(1)
  }

  it('opens nothing modal from a single run', async () => {
    mount()
    await screen.findByText('Deep Research')
    for (const b of screen.getAllByRole('button')) {
      if (b.getAttribute('aria-haspopup') === 'dialog') throw new Error('a button opens a dialog')
    }
    noModal()
  })

  it('keeps technical details collapsed until opened, then shows attempts and the three ids through LongId', async () => {
    store.detail = detail({}, [item({ attempts: 3, ...ids })])
    mount()
    await screen.findByText('Deep Research')
    expect(screen.getByText('queue.detail.technical')).toBeTruthy()
    expect(screen.queryByText('queue.attempts')).toBeNull()
    expect(document.querySelector('.rp-id')).toBeNull()
    fireEvent.click(screen.getByText('queue.detail.technical'))
    expect(await screen.findByText('queue.attempts')).toBeTruthy()
    expect(screen.getByText('3')).toBeTruthy()
    for (const k of ['run_id', 'conversation_id', 'task_id']) expect(screen.getByText(k)).toBeTruthy()
    const shown = Array.from(document.querySelectorAll('.rp-id .rp-id__value')).map((n) => n.getAttribute('title'))
    expect(shown).toEqual([ids.run_id, ids.conversation_id, ids.task_id])
  })

  it('does not repeat the row index in a single run', async () => {
    store.detail = detail({}, [item({ row_index: 0 })])
    mount()
    await screen.findByText('Deep Research')
    expect(screen.queryByText('batch.col.row')).toBeNull()
    fireEvent.click(screen.getByText('queue.detail.technical'))
    await screen.findByText('queue.attempts')
    expect(screen.queryByText('batch.col.row')).toBeNull()
  })

  it('offers the toggle only when the clamped value really overflows, and wires it for assistive tech', async () => {
    measure(300, 80)
    store.detail = detail({}, [item({ inputs: JSON.stringify({ query: manyLines }) })])
    mount()
    expect(await screen.findByText('batch.col.inputs')).toBeTruthy()
    const toggle = await screen.findByRole('button', { name: /queue\.detail\.showAll.*query/ })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    const value = document.querySelector('.rp-run-inputs__value') as HTMLElement
    expect(value.classList.contains('rp-run-inputs__value--clamped')).toBe(true)
    expect(value.classList.contains('rp-run-inputs__value--overflowing')).toBe(true)
    expect(toggle.getAttribute('aria-controls')).toBe(value.id)
    expect(value.id).not.toBe('')
    fireEvent.click(toggle)
    const less = screen.getByRole('button', { name: /queue\.detail\.showLess.*query/ })
    expect(less.getAttribute('aria-expanded')).toBe('true')
    expect(value.classList.contains('rp-run-inputs__value--clamped')).toBe(false)
    noModal()
  })

  it('does not offer the toggle for many short lines that fit, nor for a short input', async () => {
    measure(80, 80)
    store.detail = detail({}, [item({ inputs: JSON.stringify({ query: manyLines }) })])
    mount()
    await screen.findByText('line 0', { exact: false })
    expect(screen.queryByRole('button', { name: /queue\.detail\.showAll/ })).toBeNull()
    // Nothing is cut off, so nothing fades.
    expect(document.querySelector('.rp-run-inputs__value--overflowing')).toBeNull()
  })

  it('offers no expand toggle for a short input', async () => {
    mount()
    await screen.findByText('002432')
    expect(screen.queryByRole('button', { name: /queue\.detail\.showAll/ })).toBeNull()
  })

  it('makes batch rows expandable in place, with times, outcome and technical rows, animated', async () => {
    store.detail = detail({ total: 2 }, [
      item({ attempts: 2, error: 'row blew up', started_at: '2026-10-29 09:02:11', finished_at: '2026-10-29 09:05:42', status: 'failed', ...ids }),
      item({ id: 71, row_index: 1, inputs: JSON.stringify({ query: manyLines }) }),
    ])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(document.querySelectorAll('.rp-row-chevron').length).toBe(2)
    fireEvent.click(document.querySelectorAll('.rp-row-chevron')[0])
    const row = await waitFor(() => {
      const r = detailRow()
      if (!r || !r.querySelector('.rp-fold')) throw new Error('not expanded')
      return r
    })
    expect(within(row).getByText('queue.attempts')).toBeTruthy()
    expect(row.querySelectorAll('.rp-id').length).toBe(3)
    expect(within(row).getByText('row blew up')).toBeTruthy()
    expect(within(row).getByText('batch.col.inputs')).toBeTruthy()
    expect(within(row).getByText('queue.startedAt')).toBeTruthy()
    expect(within(row).getByText('2026-10-29 09:02:11')).toBeTruthy()
    expect(within(row).getByText('queue.finishedAt')).toBeTruthy()
    expect(within(row).getByText('2026-10-29 09:05:42')).toBeTruthy()
    // Opened through the shared fold, so it animates and honours reduced motion.
    expect(row.querySelector('.rp-fold')).not.toBeNull()
    noModal()
  })

  it('shows a dash for a row that has not started or finished', async () => {
    store.detail = detail({ total: 2 }, [
      item({ started_at: '', finished_at: '', status: 'queued' }),
      item({ id: 71, row_index: 1 }),
    ])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    fireEvent.click(document.querySelectorAll('.rp-row-chevron')[0])
    const row = await waitFor(() => {
      const r = detailRow()
      if (!r || !r.querySelector('.rp-fold')) throw new Error('not expanded')
      return r
    })
    expect(within(row).getByText('queue.startedAt')).toBeTruthy()
    // started, finished, run_id, conversation_id, task_id all empty -> same dash styling as the single run's section
    expect(row.querySelectorAll('.ant-typography-secondary').length).toBeGreaterThanOrEqual(5)
  })

  it('expands from the shared leading chevron, not antd\'s plus/minus', async () => {
    store.detail = detail({ total: 2 }, [item(), item({ id: 71, row_index: 1 })])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    expect(document.querySelector('.ant-table-row-expand-icon')).toBeNull()
    const chevrons = document.querySelectorAll('.rp-row-chevron')
    expect(chevrons.length).toBe(2)
    expect(chevrons[0].getAttribute('aria-expanded')).toBe('false')
    expect(chevrons[0].getAttribute('aria-label')).toBeTruthy()
    fireEvent.click(chevrons[0])
    expect(document.querySelectorAll('.rp-row-chevron')[0].getAttribute('aria-expanded')).toBe('true')
    await waitFor(() => expect(document.querySelector('.ant-table-expanded-row .rp-fold, td.rp-card-detail .rp-fold')).not.toBeNull())
    fireEvent.click(document.querySelectorAll('.rp-row-chevron')[0])
    expect(document.querySelectorAll('.rp-row-chevron')[0].getAttribute('aria-expanded')).toBe('false')
  })

  it('captions the outcome column neutrally, since a success row shows a report link there', async () => {
    store.detail = detail({ total: 2 }, [
      item({ status: 'succeeded' }),
      item({ id: 71, row_index: 1, status: 'failed', error: 'boom' }),
    ])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    const heads = Array.from(document.querySelectorAll('.ant-table-thead th')).map((h) => h.textContent)
    expect(heads).toContain('batch.col.result')
    expect(heads).not.toContain('batch.col.error')
  })

  it('closes an expanded row again', async () => {
    store.detail = detail({ total: 2 }, [item(), item({ id: 71, row_index: 1 })])
    mount()
    await waitFor(() => expect(document.querySelector('.ant-table')).not.toBeNull())
    const t0 = document.querySelectorAll('.rp-row-chevron')[0]
    fireEvent.click(t0)
    await waitFor(() => expect(document.querySelector('.ant-table-expanded-row .rp-fold, td.rp-card-detail .rp-fold')).not.toBeNull())
    fireEvent.click(document.querySelectorAll('.rp-row-chevron')[0])
    await waitFor(() => expect(document.querySelector('.rp-fold.is-closing') ?? document.querySelector('.ant-table-expanded-row')).toBeTruthy())
  })
})
