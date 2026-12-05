import { useEffect, useState } from 'react'
import { App, Button, Input } from 'antd'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, Link, Route, RouterProvider, Routes, useNavigate } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary, { usePendingSettings } from './AdminDraftBoundary'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

function Editor() {
  const [value, setValue] = useState('')
  const [saving, setSaving] = useState(false)
  usePendingSettings(!!value, saving)
  return <><Input aria-label="draft" value={value} onChange={(event) => setValue(event.target.value)} />
    <Button onClick={() => setValue('')}>Save draft</Button>
    <Button onClick={() => setSaving(true)}>Start save</Button><Link to="/other">Other page</Link></>
}

// An editor that leaves for another page the moment its save succeeds: the draft is cleared and the
// navigation starts in the same commit, so the boundary must already know the draft is gone.
function SavingEditor() {
  const [value, setValue] = useState('')
  const [saved, setSaved] = useState(false)
  const navigate = useNavigate()
  usePendingSettings(!!value && !saved)
  useEffect(() => {
    if (saved) navigate('/other')
  }, [saved, navigate])
  return <><Input aria-label="draft" value={value} onChange={(event) => setValue(event.target.value)} />
    <Button onClick={() => setSaved(true)}>Save and leave</Button></>
}

// An editor beside a list that keeps its own state in the address: those keys are not navigation away.
function ListEditor() {
  const [value, setValue] = useState('')
  usePendingSettings(!!value, false, { ignoreQuery: ['page', 'q'] })
  return <Input aria-label="draft" value={value} onChange={(event) => setValue(event.target.value)} />
}

function mount(initialEntries = ['/editor']) {
  const router = createMemoryRouter([{ path: '*', element: <App><Routes>
    <Route path="/editor" element={<AdminDraftBoundary><Editor /></AdminDraftBoundary>} />
    <Route path="/listing" element={<AdminDraftBoundary><ListEditor /></AdminDraftBoundary>} />
    <Route path="/saving" element={<AdminDraftBoundary><SavingEditor /></AdminDraftBoundary>} />
    <Route path="/other" element={<div>Other page content</div>} />
  </Routes></App> }], { initialEntries })
  render(<RouterProvider router={router} />)
  return router
}

describe('pending administration drafts', () => {
  it('lets the query keys a draft declares change without asking, while it is dirty', async () => {
    const router = mount(['/listing'])
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Pending' } })
    await act(async () => { await router.navigate('/listing?page=2&q=maotai') })
    expect(router.state.location.search).toBe('?page=2&q=maotai')
    expect(screen.queryByRole('button', { name: 'manage.stay' })).toBeNull()
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('Pending')
  })

  it('still asks when a key the draft did not declare changes, or the page is left', async () => {
    const router = mount(['/listing?page=2'])
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Pending' } })
    await act(async () => { await router.navigate('/listing?page=2&scope=ou&ou=7') })
    fireEvent.click(await screen.findByRole('button', { name: 'manage.stay' }))
    expect(router.state.location.search).toBe('?page=2')
    await act(async () => { await router.navigate('/other') })
    await screen.findByRole('button', { name: 'manage.leave' })
    expect(router.state.location.pathname).toBe('/listing')
  })

  it('guards changing the organizational scope on the same settings page', async () => {
    const router = mount()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Pending scope' } })
    await act(async () => { await router.navigate('/editor?scope=ou&ou=7') })
    await screen.findByRole('button', { name: 'manage.stay' })
    expect(router.state.location.search).toBe('')
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('Pending scope')
  })
  it('keeps the editor and its values when navigation is canceled', async () => {
    mount()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Keep this' } })
    fireEvent.click(screen.getByRole('link'))
    fireEvent.click(await screen.findByRole('button', { name: 'manage.stay' }))
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('Keep this')
    expect(screen.queryByText('Other page content')).toBeNull()
  })

  it('handles browser back as well as links, and leaves only after an explicit choice', async () => {
    const router = mount(['/other', '/editor'])
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Pending' } })
    await act(async () => { await router.navigate(-1) })
    fireEvent.click(await screen.findByRole('button', { name: 'manage.leave' }))
    expect(await screen.findByText('Other page content')).toBeTruthy()
  })

  it('does not ask about a draft after it has been saved or discarded', async () => {
    mount()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Saved' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save draft' }))
    fireEvent.click(screen.getByRole('link'))
    expect(await screen.findByText('Other page content')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('prevents refresh while a draft is pending and releases the handler when clean', () => {
    mount()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Pending' } })
    const pending = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(pending)
    expect(pending.defaultPrevented).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Save draft' }))
    const clean = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(clean)
    expect(clean.defaultPrevented).toBe(false)
  })

  it('does not let navigation detach an in-flight save', async () => {
    mount()
    fireEvent.click(screen.getByRole('button', { name: 'Start save' }))
    fireEvent.click(screen.getByRole('link'))
    await waitFor(() => expect((screen.getByRole('button', { name: 'manage.leave' }) as HTMLButtonElement).disabled).toBe(true))
  })

  it('lets a page leave in the same commit that clears its draft after a save', async () => {
    mount(['/saving'])
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Unsaved' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save and leave' }))
    expect(await screen.findByText('Other page content')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'manage.stay' })).toBeNull()
  })
})
