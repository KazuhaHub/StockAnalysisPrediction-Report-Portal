import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { MemoryRouter, Route, RouterProvider, Routes, createMemoryRouter, useLocation } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TokenEditorPage from './TokenEditorPage'
import AdminDraftBoundary from './AdminDraftBoundary'
import { ApiError } from '../../api/client'
import { findFailure } from '../../test/notifications'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', async (orig) => ({ ...(await orig<typeof import('../../api/client')>()), api, errText: () => 'Offline' }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o && typeof o === 'object' && !('defaultValue' in o) ? `${key}:${JSON.stringify(o)}` : key) }) }))

const res = (name: string, over: Record<string, unknown> = {}) => ({ name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over })
const SCOPES = {
  levels: ['read', 'write'],
  resources: [res('reports'), res('tracking'), res('predictions', { levels: ['read'], machine: 'read' }), res('runs', { machine: '' }), res('schedules', { machine: '' }), res('notifications', { levels: ['write'], machine: '' }), res('extensions', { machine: '' })],
  machine_presets: [
    { key: 'ingest', scopes: ['reports:write', 'tracking:write'] },
    { key: 'read_only', scopes: ['reports:read', 'tracking:read', 'predictions:read'] },
    { key: 'everything', scopes: ['reports:write', 'tracking:write', 'predictions:read'] },
  ],
  account: { level: 'account', enabled: true, grantable: [] },
}
const TOKENS = [
  { id: 1, name: 'Warehouse', prefix: 'abc', scope: 'custom', scopes: ['reports:write', 'tracking:write'], expires: '2099-01-02 23:59:59', lastUsed: '' },
  { id: 3, name: 'Old ingest', prefix: 'ghi', scope: 'ingest', scopes: ['reports:write', 'tracking:write'], legacy_write_only: true, expires: '', lastUsed: '' },
  { id: 4, name: 'Publisher', prefix: 'jkl', scope: 'notify:crm', scopes: [], expires: '', lastUsed: '' },
]

function Where() { const l = useLocation(); return <div data-testid="where">{l.pathname}</div> }
const mount = (path: string) => render(
  <App>
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/manage/tokens/new" element={<TokenEditorPage />} />
        <Route path="/manage/tokens/:id/edit" element={<TokenEditorPage />} />
        <Route path="/manage/tokens" element={<div>the list</div>} />
      </Routes>
      <Where />
    </MemoryRouter>
  </App>,
)
const resourceSelects = () => screen.queryAllByRole('combobox', { name: 'tokens.perm.resource' })
const levelSelects = () => screen.queryAllByRole('combobox', { name: 'tokens.perm.level' })
const optionOf = (title: string) => document.querySelector(`.ant-select-item-option[title="${title}"]`) as HTMLElement | null
const choose = async (select: HTMLElement, title: string) => {
  fireEvent.mouseDown(select)
  await waitFor(() => { if (!optionOf(title)) throw new Error(`no option ${title}`) })
  fireEvent.click(optionOf(title)!)
}
const shown = (select: HTMLElement) => select.closest('.ant-select')!.querySelector('.ant-select-content-has-value')?.getAttribute('title')
const useTemplate = async (key: string) => {
  const entry = await screen.findByTestId(`token-template-${key}`)
  fireEvent.click(within(entry).getByRole('button', { name: 'tokens.template.use' }))
}
const reachSummary = async () => {
  fireEvent.click(screen.getByRole('button', { name: 'tokens.continue' }))
  await screen.findByText('tokens.summary.title')
}

beforeEach(() => {
  api.get.mockReset().mockImplementation((url: string) => Promise.resolve(url === '/api/scopes' ? SCOPES : { tokens: TOKENS }))
  api.post.mockReset().mockResolvedValue({ ok: true, token: 'rp_secret_value' })
  api.patch.mockReset().mockResolvedValue({ ok: true })
})

describe('Create: the template step', () => {
  it('lists the templates with a line each, and Custom last', async () => {
    mount('/manage/tokens/new')
    await screen.findByTestId('token-template-ingest')
    const entries = Array.from(document.querySelectorAll('[data-testid^="token-template-"]')).map((e) => e.getAttribute('data-testid'))
    expect(entries).toEqual(['token-template-ingest', 'token-template-read_only', 'token-template-everything', 'token-template-notify', 'token-template-custom'])
    expect(within(screen.getByTestId('token-template-ingest')).getByText('tokens.template.ingest.desc')).toBeTruthy()
  })
  it('fills the permission rows from the chosen template', async () => {
    mount('/manage/tokens/new')
    await useTemplate('read_only')
    await screen.findByText('tokens.section.permissions')
    expect(resourceSelects().map(shown)).toEqual(['scopes.resource.reports', 'scopes.resource.tracking', 'scopes.resource.predictions'])
    expect(levelSelects().map(shown)).toEqual(['scopes.level.read', 'scopes.level.read', 'scopes.level.read'])
  })
  it('starts a custom token with no rows, and refuses to continue without a permission', async () => {
    mount('/manage/tokens/new')
    await useTemplate('custom')
    await screen.findByText('tokens.section.permissions')
    expect(resourceSelects()).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'tokens.continue' }))
    await screen.findByText('scopes.pickOne')
    expect(screen.queryByText('tokens.summary.title')).toBeNull()
  })
})

describe('Create: the permission rows', () => {
  it('adds a row, lets a resource appear once, and says why a choice is off', async () => {
    mount('/manage/tokens/new')
    await useTemplate('ingest')
    await screen.findByText('tokens.section.permissions')
    fireEvent.click(screen.getByRole('button', { name: /tokens.perm.add/ }))
    await waitFor(() => expect(resourceSelects()).toHaveLength(3))
    fireEvent.mouseDown(resourceSelects()[2])
    await waitFor(() => { if (!optionOf('scopes.resource.predictions')) throw new Error('closed') })
    // Already on another row, and a resource an API token cannot hold, are both off with their reason shown.
    expect(optionOf('scopes.resource.reports')!.className).toContain('ant-select-item-option-disabled')
    expect(within(optionOf('scopes.resource.reports')!).getByText('tokens.why.used')).toBeTruthy()
    expect(optionOf('scopes.resource.runs')!.className).toContain('ant-select-item-option-disabled')
    expect(within(optionOf('scopes.resource.runs')!).getByText('tokens.why.machine')).toBeTruthy()
    expect(optionOf('scopes.resource.predictions')!.className).not.toContain('disabled')
  })
  it('disables a level the resource does not have, with its reason', async () => {
    mount('/manage/tokens/new')
    await useTemplate('read_only')
    await screen.findByText('tokens.section.permissions')
    fireEvent.mouseDown(levelSelects()[2]) // predictions: read only
    await waitFor(() => { if (!optionOf('scopes.level.write')) throw new Error('closed') })
    expect(optionOf('scopes.level.write')!.className).toContain('ant-select-item-option-disabled')
    expect(within(optionOf('scopes.level.write')!).getByText('tokens.why.noWrite')).toBeTruthy()
  })
  it('removes a row', async () => {
    mount('/manage/tokens/new')
    await useTemplate('ingest')
    await screen.findByText('tokens.section.permissions')
    fireEvent.click(screen.getAllByRole('button', { name: 'tokens.perm.remove' })[0])
    await waitFor(() => expect(resourceSelects()).toHaveLength(1))
    expect(shown(resourceSelects()[0])).toBe('scopes.resource.tracking')
  })
})

describe('Create: summary and the created page', () => {
  it('reviews in words, goes back to edit, and creates with the grant', async () => {
    mount('/manage/tokens/new')
    await useTemplate('ingest')
    fireEvent.change(await screen.findByPlaceholderText('tokens.name.placeholder'), { target: { value: 'etl' } })
    await reachSummary()
    expect(screen.getByText('tokens.summary.write:{"resource":"scopes.resource.reports"}')).toBeTruthy()
    expect(screen.getByText('tokens.summary.write:{"resource":"scopes.resource.tracking"}')).toBeTruthy()
    expect(screen.getByText('etl')).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
    // Back keeps what was entered.
    fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
    expect((await screen.findByPlaceholderText('tokens.name.placeholder') as HTMLInputElement).value).toBe('etl')
    expect(resourceSelects()).toHaveLength(2)
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.createAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/tokens', { name: 'etl', scopes: ['reports:write', 'tracking:write'], expires: '' }))
  })
  it('shows the token once with copy, the warning and a test command, then leads back to the list', async () => {
    const write = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: write }, configurable: true })
    mount('/manage/tokens/new')
    await useTemplate('read_only')
    await screen.findByText('tokens.section.permissions')
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.createAction' }))
    await screen.findByText('settings.tokenCreated')
    expect((screen.getByDisplayValue('rp_secret_value') as HTMLInputElement).readOnly).toBe(true)
    expect(screen.getByText('settings.tokenCreatedHint')).toBeTruthy()
    // Built from parts so the secret scanner does not read a fixture as a pasted credential.
    const header = ['Authorization:', 'Bearer', 'rp_secret_value'].join(' ')
    const cmd = `curl -H "${header}" ${window.location.origin}/api/v1/now`
    expect(document.querySelector('pre.rp-code')!.textContent).toBe(cmd)
    fireEvent.click(screen.getByRole('button', { name: /tokens.copyCommand/ }))
    await waitFor(() => expect(write).toHaveBeenCalledWith(cmd))
    fireEvent.click(screen.getByRole('link', { name: /tokens.backToList/ }))
    await screen.findByText('the list')
  })
  it('keeps the form and says why when the server refuses the grant', async () => {
    api.post.mockRejectedValue(new ApiError(400, 'no', 'scope_not_allowed', { scopes: ['runs:write'] }))
    mount('/manage/tokens/new')
    await useTemplate('ingest')
    await screen.findByText('tokens.section.permissions')
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.createAction' }))
    await findFailure('err.scope_not_allowed:{"scopes":"scopes.resource.runs·scopes.levelShort.write"}')
    expect(screen.getByText('tokens.summary.title')).toBeTruthy()
  })
  it('creates a notification publisher by its service name', async () => {
    mount('/manage/tokens/new')
    await useTemplate('notify')
    await screen.findByText('tokens.section.notify')
    expect(resourceSelects()).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'tokens.continue' }))
    await waitFor(() => expect(document.querySelector('.ant-form-item-explain-error')).not.toBeNull())
    fireEvent.change(screen.getByLabelText('notify.publisher'), { target: { value: 'crm' } })
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.createAction' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/tokens', { name: '', scope: 'notify:crm', expires: '' }))
    await screen.findByText('settings.tokenCreated')
    expect(document.querySelector('pre.rp-code')!.textContent).toContain('/api/v1/notifications/publisher')
  })
})

describe('Edit', () => {
  const edit = async (id: number) => {
    mount(`/manage/tokens/${id}/edit`)
    await screen.findByText('tokens.section.permissions', {}, { timeout: 3000 }).catch(() => undefined)
  }
  it('opens prefilled on the configure step, with no template step', async () => {
    await edit(1)
    expect((await screen.findByPlaceholderText('tokens.name.placeholder') as HTMLInputElement).value).toBe('Warehouse')
    expect(screen.queryByTestId('token-template-ingest')).toBeNull()
    expect(resourceSelects().map(shown)).toEqual(['scopes.resource.reports', 'scopes.resource.tracking'])
    expect(levelSelects().map(shown)).toEqual(['scopes.level.write', 'scopes.level.write'])
  })
  it('sends only the name when the grant and expiry are untouched', async () => {
    await edit(1)
    await screen.findByPlaceholderText('tokens.name.placeholder')
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/1', { name: 'Warehouse' }))
    expect(api.post).not.toHaveBeenCalled()
    await screen.findByText('the list')
  })
  it('sends the grant when a row was changed', async () => {
    await edit(1)
    await screen.findByPlaceholderText('tokens.name.placeholder')
    await choose(levelSelects()[1], 'scopes.level.read')
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/1', { name: 'Warehouse', scopes: ['reports:write', 'tracking:read'] }))
  })
  it('keeps a legacy write-only token legacy until the grant box is ticked', async () => {
    await edit(3)
    await screen.findByText('tokens.legacyRegrant')
    const box = screen.getByRole('checkbox', { name: 'tokens.legacyRegrantAction' }) as HTMLInputElement
    expect(box.checked).toBe(false)
    await reachSummary()
    // The review does not show a grant the token will not get.
    expect(screen.getByText('tokens.summary.legacyKept')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest' }))
  })
  it('re-grants a legacy token with what the rows show when the box is ticked', async () => {
    await edit(3)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'tokens.legacyRegrantAction' }))
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/3', { name: 'Old ingest', scopes: ['reports:write', 'tracking:write'] }))
  })
  it('edits only the name and expiry of a publisher token', async () => {
    await edit(4)
    await screen.findByText('tokens.notifyGrantFixed')
    expect(resourceSelects()).toHaveLength(0)
    expect(screen.queryByLabelText('notify.publisher')).toBeNull()
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith('/api/admin/tokens/4', { name: 'Publisher' }))
  })
  it('says so when the token does not exist', async () => {
    mount('/manage/tokens/99/edit')
    await screen.findByText('tokens.notFound')
  })
  it('refuses an empty grant when editing, as when creating', async () => {
    await edit(1)
    await screen.findByPlaceholderText('tokens.name.placeholder')
    fireEvent.click(screen.getAllByRole('button', { name: 'tokens.perm.remove' })[0])
    await waitFor(() => expect(resourceSelects()).toHaveLength(1))
    fireEvent.click(screen.getAllByRole('button', { name: 'tokens.perm.remove' })[0])
    await waitFor(() => expect(resourceSelects()).toHaveLength(0))
    fireEvent.click(screen.getByRole('button', { name: 'tokens.continue' }))
    await screen.findByText('scopes.pickOne')
    expect(api.patch).not.toHaveBeenCalled()
  })
})

describe('Leaving with edits', () => {
  const mountGuarded = (path: string) => {
    const tree = createMemoryRouter([
      { path: '/manage/tokens', element: <div>the list</div> },
      { path: '/manage/tokens/:id/edit', element: <AdminDraftBoundary><TokenEditorPage /></AdminDraftBoundary> },
    ], { initialEntries: [path] })
    return { tree, ...render(<App><RouterProvider router={tree} /></App>) }
  }
  it('asks before leaving a changed form, but not after a successful save', async () => {
    const { tree } = mountGuarded('/manage/tokens/1/edit')
    fireEvent.change(await screen.findByPlaceholderText('tokens.name.placeholder'), { target: { value: 'Renamed' } })
    await tree.navigate('/manage/tokens')
    await screen.findByText('manage.leaveTitle')
    fireEvent.click(screen.getByRole('button', { name: 'manage.stay' }))
    await reachSummary()
    fireEvent.click(screen.getByRole('button', { name: 'tokens.saveChanges' }))
    await screen.findByText('the list')
    expect(screen.queryByText('manage.leaveTitle')).toBeNull()
  })
})
