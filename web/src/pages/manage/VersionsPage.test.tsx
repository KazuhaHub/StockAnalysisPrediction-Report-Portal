import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from 'antd'
import { MemoryRouter } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import VersionsPage from './VersionsPage'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), del: vi.fn() }))
vi.mock('../../api/client', () => ({ api, errText: (error: unknown) => String(error) }))

// The recipient picker has its own tests; here it is a stub that shows how it was configured.
vi.mock('../../components/RecipientPicker', () => ({
  default: ({ value = [], onChange, mode, allowDefaultOU, hint, modalNote }: { value?: string[]; onChange?: (v: string[]) => void; mode: string; allowDefaultOU?: boolean; hint?: React.ReactNode; modalNote?: React.ReactNode }) => (
    <div data-testid="recipient-picker" data-mode={mode} data-default={String(!!allowDefaultOU)}>
      <span data-testid="recipient-value">{value.join(',')}</span>
      <div data-testid="recipient-hint">{hint}</div>
      <div data-testid="recipient-note">{modalNote}</div>
      <button type="button" onClick={() => onChange?.([...value, 'u:solo'])}>add-solo</button>
    </div>
  ),
}))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o ? `${key}:${JSON.stringify(o)}` : key) }) }))
const listing = { versions: [
  { name: 'default', label: 'Internal', ord: 0, visibility: 'all', grants: ['g:1'], is_default: true, reports: 9 },
  { name: 'client', label: 'Client', ord: 1, visibility: 'owner', grants: ['g:2'], is_default: false, reports: 3 },
], groups: [{ principal: 'g:1', name: 'Default' }, { principal: 'g:2', name: 'Customers' }] }

beforeEach(() => {
  api.get.mockReset().mockResolvedValue(structuredClone(listing))
  api.post.mockReset().mockResolvedValue({})
  api.del.mockReset().mockResolvedValue({})
})
const mount = () => render(<MemoryRouter><App><VersionsPage /></App></MemoryRouter>)

describe('report-version editing', () => {
  it('renders and opens an edition when the server returns null for an empty grant list', async () => {
    api.get.mockResolvedValueOnce({ versions: [{ ...listing.versions[1], grants: null }], groups: null })
    mount()
    expect(await screen.findByText('versions.noGrants')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
    expect(screen.getByRole('textbox', { name: 'versions.label' })).toHaveProperty('value', 'Client')
  })
  it('opens one version in an editor and writes only on explicit save, never on blur', async () => {
    mount()
    const row = (await screen.findByText('Client')).closest('tr')!
    fireEvent.click(within(row).getByRole('button', { name: 'common.edit' }))
    const dialog = await screen.findByRole('dialog')
    const label = within(dialog).getByRole('textbox', { name: 'versions.label' })
    fireEvent.change(label, { target: { value: 'Client edition' } })
    fireEvent.blur(label)
    expect(api.post).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/versions', {
      name: 'client', label: 'Client edition', ord: 1, visibility: 'owner', grants: ['g:2'],
    }))
  })

  it('keeps creation inputs on a server failure', async () => {
    api.post.mockRejectedValueOnce(new Error('Not available'))
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'versions.add' }))
    const dialog = await screen.findByRole('dialog')
    const name = within(dialog).getByRole('textbox', { name: 'versions.name' })
    fireEvent.change(name, { target: { value: 'brief' } })
    fireEvent.click(within(dialog).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.post).toHaveBeenCalled())
    expect((name as HTMLInputElement).value).toBe('brief')
    expect(screen.getByRole('dialog')).toBeTruthy()
  })

  it('shows a failed load with a retry instead of claiming there are no versions', async () => {
    api.get.mockRejectedValueOnce(new Error('Offline'))
    mount()
    expect(await screen.findByText(/Offline/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'versions.add' })).toBeNull()
  })

  // A grant on an OU reaches the units beneath it unless one has a grant of its own; the editor
  // says which, from the draft, so the admin does not have to know the nearest-wins rule.
  it('picks OUs from the tree and says which sub-units inherit the grant', async () => {
    api.get.mockResolvedValueOnce({
      versions: [
        { name: 'default', label: 'Internal', ord: 0, visibility: 'all', grants: [], is_default: true, reports: 9 },
        { name: 'client', label: 'Client', ord: 1, visibility: 'owner', grants: ['g:2'], is_default: false, reports: 3 },
        { name: 'brief', label: 'Brief', ord: 2, visibility: 'owner', grants: ['g:4'], is_default: false, reports: 0 },
      ],
      groups: [
        { principal: 'g:1', name: 'Default', parent_id: 0 },
        { principal: 'g:2', name: 'Customers', parent_id: 1 },
        { principal: 'g:3', name: 'Acme', parent_id: 2 },
        { principal: 'g:4', name: 'Beta', parent_id: 2 },
      ],
    })
    mount()
    const row = (await screen.findByText('Client')).closest('tr')!
    fireEvent.click(within(row).getByRole('button', { name: 'common.edit' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/versions\.inheritsTo:\{"list":"Acme"\}/)).toBeTruthy()
    expect(within(dialog).getByText(/versions\.ownGrantStops:\{"list":"Beta"\}/)).toBeTruthy()
    // A grant resolves at the nearest unit that has one, so choosing an OU implies nothing: mode
    // "nearest". The Default OU is grantable here (it is the root of the chain).
    const picker = within(dialog).getByTestId('recipient-picker')
    expect(picker.getAttribute('data-mode')).toBe('nearest')
    expect(picker.getAttribute('data-default')).toBe('true')
    expect(within(dialog).getByTestId('recipient-value').textContent).toBe('g:2')
    expect(within(dialog).getByTestId('recipient-note').textContent).toContain('versions.grantOUsHint')
  })

  it('saves OU and account grants as one list', async () => {
    mount()
    const row = (await screen.findByText('Client')).closest('tr')!
    fireEvent.click(within(row).getByRole('button', { name: 'common.edit' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'add-solo' }))
    fireEvent.click(within(dialog).getByRole('button', { name: /common.save/ }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/api/admin/versions', expect.objectContaining({ grants: ['g:2', 'u:solo'] })))
  })
})
