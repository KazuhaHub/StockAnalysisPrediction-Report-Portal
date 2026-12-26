import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntdApp } from 'antd'
import { MemoryRouter, Route, Routes } from 'react-router'
import ReportEditorPage from './ReportEditorPage'

// What is worth pinning here is not the form — it is which of three things a click on "edit"
// turns into, because the author cannot tell them apart and getting it wrong is not visible until
// the save fails on the identity index (or, worse, quietly makes a second hand-written report).

const state: { form: Record<string, unknown>; posted: unknown; putTo: string } = {
  form: {},
  posted: null,
  putTo: '',
}
const perms = { can: true }

vi.mock('../api/client', () => ({
  api: {
    get: () => Promise.resolve(state.form),
    post: (_u: string, b: unknown) => {
      state.posted = b
      return Promise.resolve({ id: 99 })
    },
    put: (u: string, b: unknown) => {
      state.putTo = u
      state.posted = b
      return Promise.resolve({ updated_at: 'later' })
    },
    del: () => Promise.resolve({ ok: true }),
  },
  errText: (_e: unknown, t: (k: string) => string) => t('common.error'),
  ApiError: class ApiError extends Error {
    status: number
    code?: string
    data?: unknown
    constructor(status: number, message: string, code?: string, data?: unknown) {
      super(message)
      this.status = status
      this.code = code
      this.data = data
    }
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o?.count ? `${k}:${o.count}` : k) }),
}))

vi.mock('../auth', () => ({ useAuth: () => ({ can: () => perms.can }) }))

// The real one pulls in react-markdown, KaTeX and mermaid; the preview pane's job here is only to
// show the text it was given.
vi.mock('../components/Markdown', () => ({
  default: ({ md }: { md?: string }) => <div data-testid="preview">{md}</div>,
}))

// The recipient picker has its own tests; here it is a stub that shows how it was configured and
// picks one OU and one account when asked.
vi.mock('../components/RecipientPicker', () => ({
  default: ({ value = [], onChange, mode, allowDefaultOU, showReach }: { value?: string[]; onChange?: (v: string[]) => void; mode: string; allowDefaultOU?: boolean; showReach?: boolean }) => (
    <div data-testid="recipient-picker" data-mode={mode} data-default={String(!!allowDefaultOU)} data-reach={String(showReach)}>
      <span data-testid="recipient-value">{value.join(',')}</span>
      <button type="button" onClick={() => onChange?.(['g:3', 'u:alice'])}>pick-two</button>
    </div>
  ),
}))

const baseForm = {
  subtypes: ['深度分析'],
  today: '2026-09-02',
  audience: 'grant',
  viewers: [],
}

function renderEditor(path: string) {
  return render(
    <AntdApp>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/report/new" element={<ReportEditorPage />} />
          <Route path="/report/:id/edit" element={<ReportEditorPage />} />
        </Routes>
      </MemoryRouter>
    </AntdApp>,
  )
}

beforeEach(() => {
  state.form = { ...baseForm }
  state.posted = null
  state.putTo = ''
  perms.can = true
})

describe('which of three things "edit" means', () => {
  it('seeds a NEW report from a machine one, and says so before the author types', async () => {
    state.form = { ...baseForm, from: 7, manual: false, symbol: '600519', date: '2026-09-02',
      subtype: '深度分析', title: '工作流产出', body_md: '机器正文', audience: 'grant' }
    renderEditor('/report/new?from=7')

    // The heading and the note both name what is about to happen: a second report, not a change
    // to the one being read. This is the moment to say it — after saving is too late.
    expect(await screen.findByText('reportEditor.titleFork')).toBeTruthy()
    expect(screen.getByText('reportEditor.forkNote')).toBeTruthy()
    expect((screen.getByLabelText('reportEditor.body') as HTMLTextAreaElement).value).toBe('机器正文')
  })

  it('edits in place when the report opened from is already hand-written', async () => {
    // Reached by clicking "edit" on a hand-written report: the button cannot know the version, so
    // the server says, and the editor turns the create into an edit. Without this the save collides
    // with the very report it was seeded from.
    state.form = { ...baseForm, from: 12, manual: true, id: 12, updated_at: 'tok',
      symbol: '600519', date: '2026-09-02', subtype: '深度分析', title: '手工补充', body_md: '正文' }
    renderEditor('/report/new?from=12')
    expect(await screen.findByText('reportEditor.titleEdit')).toBeTruthy()
  })

  it('opens the existing hand-written form rather than making a second one', async () => {
    state.form = { ...baseForm, from: 7, manual: false, manualId: 34, title: 't', body_md: 'x' }
    renderEditor('/report/new?from=7')
    // Redirected to /report/34/edit — which the router renders as the in-place editor.
    expect(await screen.findByText('reportEditor.titleEdit')).toBeTruthy()
  })

  it('is a blank form with no source report', async () => {
    renderEditor('/report/new')
    expect(await screen.findByText('reportEditor.titleNew')).toBeTruthy()
    expect((screen.getByLabelText('reportEditor.body') as HTMLTextAreaElement).value).toBe('')
  })
})

describe('saving', () => {
  it('sends the body, the date and the audience the form was filled with', async () => {
    state.form = { ...baseForm, from: 12, manual: true, id: 12, updated_at: 'tok',
      symbol: '600519', date: '2026-09-02', subtype: '深度分析', title: '手工补充',
      body_md: '正文', audience: 'all', viewers: [] }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    await userEvent.click(screen.getByText('common.save'))
    await waitFor(() => expect(state.putTo).toBe('/api/reports/12'))
    const sent = state.posted as Record<string, unknown>
    expect(sent.body_md).toBe('正文')
    expect(sent.date).toBe('2026-09-02')
    expect(sent.audience).toBe('all')
    // Everyone means everyone: an audience list left over from a previous choice must not ride
    // along, or the server would store recipients for a report addressed to all of them.
    expect(sent.viewers).toEqual([])
    // The concurrency token loaded with the form goes back with the save.
    expect(sent.updated_at).toBe('tok')
  })

  it('addresses a report through the recipient picker: union, and no Default OU (that is "everyone")', async () => {
    state.form = { ...baseForm, from: 12, manual: true, id: 12, updated_at: 'tok',
      symbol: '600519', date: '2026-09-02', subtype: '深度分析', title: 't', body_md: '正文',
      audience: 'grant', viewers: ['g:9'] }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')
    const picker = await screen.findByTestId('recipient-picker')
    expect(picker.getAttribute('data-mode')).toBe('union')
    expect(picker.getAttribute('data-default')).toBe('false')
    // Viewers only limit restricted accounts (unrestricted ones and admins read every report), so a
    // union headcount would overstate who is held back: the picker must not show one.
    expect(picker.getAttribute('data-reach')).toBe('false')
    expect(screen.getByTestId('recipient-value').textContent).toBe('g:9')

    await userEvent.click(screen.getByRole('button', { name: 'pick-two' }))
    await userEvent.click(screen.getByText('common.save'))
    await waitFor(() => expect(state.putTo).toBe('/api/reports/12'))
    expect((state.posted as Record<string, unknown>).viewers).toEqual(['g:3', 'u:alice'])
  })

  it('sends the token the last save returned, not the one the page loaded with', async () => {
    // Otherwise the second save of one sitting always conflicts with the first — with itself.
    state.form = { ...baseForm, from: 12, manual: true, id: 12, updated_at: 'tok',
      symbol: '600519', date: '2026-09-02', subtype: '深度分析', title: 't',
      body_md: '正文', audience: 'all' }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    await userEvent.click(screen.getByText('common.save'))
    await waitFor(() => expect((state.posted as Record<string, unknown>).updated_at).toBe('tok'))
    await userEvent.click(screen.getByText('common.save'))
    await waitFor(() => expect((state.posted as Record<string, unknown>).updated_at).toBe('later'))
  })
})

// The editor is the one page in the portal where a wrong click loses work that exists nowhere else:
// the draft is only in the textarea until a save. These pin the two exits an author actually takes
// mid-draft.
describe('unsaved work', () => {
  const loaded = {
    ...baseForm,
    from: 12,
    manual: true,
    id: 12,
    updated_at: 'tok',
    symbol: '600519',
    date: '2026-09-02',
    subtype: '深度分析',
    title: '手工补充',
    body_md: '原文',
    audience: 'all',
  }

  // beforeunload is the browser's guard: preventDefault is the whole API, so that is what is
  // asserted — that the page asks to be asked.
  const leavingIsBlocked = () => {
    const e = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(e)
    return e.defaultPrevented
  }

  it('lets a clean page go without a word', async () => {
    state.form = { ...loaded }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    expect(leavingIsBlocked()).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: /common.back/ }))
    // No dialog: nothing was typed, so there is nothing to lose.
    expect(screen.queryByText('reportEditor.discardTitle')).toBeNull()
  })

  it('asks before a back button throws away a draft', async () => {
    state.form = { ...loaded }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    await userEvent.type(screen.getByLabelText('reportEditor.body'), '又写了一段')
    expect(leavingIsBlocked()).toBe(true)

    await userEvent.click(screen.getByRole('button', { name: /common.back/ }))
    // findAllByText: antd renders the modal title in both the heading and the aria label.
    expect((await screen.findAllByText('reportEditor.discardTitle')).length).toBeGreaterThan(0)
  })

  it('stops asking once the work is saved', async () => {
    state.form = { ...loaded }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    await userEvent.type(screen.getByLabelText('reportEditor.body'), '改一句')
    expect(leavingIsBlocked()).toBe(true)

    await userEvent.click(screen.getByText('common.save'))
    await waitFor(() => expect(state.putTo).toBe('/api/reports/12'))
    // The saved snapshot moved with the save; leaving now loses nothing.
    await waitFor(() => expect(leavingIsBlocked()).toBe(false))
  })

  it('notices a changed title, not only a changed body', async () => {
    state.form = { ...loaded }
    renderEditor('/report/12/edit')
    await screen.findByText('reportEditor.titleEdit')

    await userEvent.type(screen.getByLabelText('reportEditor.reportTitle'), '（补充）')
    expect(leavingIsBlocked()).toBe(true)
  })
})

describe('the reading limit', () => {
  it('shows the blocked panel instead of an empty editor', async () => {
    const { api } = await import('../api/client')
    const spy = vi.spyOn(api, 'get').mockRejectedValue(Object.assign(new Error('read_quota'), { status: 429, code: 'read_quota', data: { limit: 300, used: 300, resets_at: '2026-12-27T00:00:00Z', export_allowed: false } }))
    renderEditor('/report/12/edit')
    expect(await screen.findByText('readQuota.title')).toBeTruthy()
    expect(screen.queryByLabelText('reportEditor.body')).toBeNull()
    spy.mockRestore()
  })
})
