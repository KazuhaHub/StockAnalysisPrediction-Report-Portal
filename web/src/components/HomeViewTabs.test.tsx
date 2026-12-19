import { describe, it, expect, vi, afterEach } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import HomeViewTabs, { type ViewAction, type ViewTab } from './HomeViewTabs'
import { DEFAULT_VIEW } from '../lib/homeView'
import { BUILTIN_VIEW_ID } from '../lib/homeViews'

// The saved views are tabs, one per view, at the start of the home bar (ADR 0055). A tab's label is
// its name (and at most a default's icon); a changed view's tab carries a dot. Everything done with a
// view sits outside the labels: revert and save while changed, "+" (save as) and the ⋯ "manage views"
// menu, which lists the shared views and the reader's own with the defaults tagged.
//
// What each reader may do with a saved view (ADR 0055 steps 2 and 3). The site's views belong to
// administrators: a reader can open one, change it on screen and keep the change only under a new
// name in "my views". The site default can never be deleted, and the built-in view never changed.

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))

afterEach(cleanup)

const tab = (id: string, scope: ViewTab['scope'], name = id): ViewTab => ({ id, name, scope, view: DEFAULT_VIEW })
const TABS = [tab(BUILTIN_VIEW_ID, 'shared', 'All'), tab('s1', 'shared', 'Site'), tab('m1', 'mine', 'Mine')]

function show(current: string, opts: { admin?: boolean; dirty?: boolean; siteDefault?: string; myDefault?: string | null } = {}) {
  const onAction = vi.fn<(a: ViewAction) => void>()
  render(
    <AntApp>
      <HomeViewTabs
        tabs={TABS}
        current={current}
        dirty={opts.dirty ?? false}
        admin={opts.admin ?? false}
        siteDefault={opts.siteDefault ?? 's1'}
        myDefault={opts.myDefault ?? null}
        liveDays={90}
        onAction={onAction}
        extra={<button type="button">Filters</button>}
      />
    </AntApp>,
  )
  return onAction
}

// The menu acts on the open view; the name is only there to read the tests by.
async function openMenu(_name: string) {
  await userEvent.click(screen.getByRole('button', { name: 'homeView.views.manage' }))
  return screen.findByRole('menu')
}
async function openSaveAs(name: string) {
  await userEvent.click(within(await openMenu(name)).getByText('homeView.views.saveAs'))
}
const item = (menu: HTMLElement, key: string) => within(menu).getByText(key).closest('li') as HTMLElement
async function pressEnter(input: HTMLElement) {
  const form = input.closest('form') as HTMLFormElement
  fireEvent.keyDown(input, { key: 'Enter', code: 'Enter', keyCode: 13 })
  await new Promise((r) => setTimeout(r, 20))
  fireEvent.submit(form)
}
const disabled = (li: HTMLElement) => li.getAttribute('aria-disabled') === 'true'

describe('HomeViewTabs', () => {
  it('is one tab per view, each label its name, with the defaults tagged in the menu only', async () => {
    const onAction = show('m1', { siteDefault: 's1', myDefault: 'm1' })
    const tabs = screen.getAllByRole('tab')
    expect(tabs.map((x) => x.textContent)).toEqual(['All', 'Site', 'Mine'])
    expect(screen.getByRole('tab', { name: /Mine/ }).getAttribute('aria-selected')).toBe('true')
    // A default may carry an icon, its meaning named; never a text badge.
    expect(within(screen.getByRole('tablist')).queryByText('homeView.views.siteDefault')).toBeNull()
    expect(within(screen.getByRole('tab', { name: /Site/ })).getByLabelText('homeView.views.siteDefault')).toBeTruthy()
    expect(within(screen.getByRole('tab', { name: /Mine/ })).getByLabelText('homeView.views.myDefault')).toBeTruthy()
    // Nothing to press inside a label: the actions sit beside the tabs.
    for (const x of tabs) expect(within(x).queryByRole('button')).toBeNull()
    expect(screen.getByRole('button', { name: 'Filters' })).toBeTruthy()
    await userEvent.click(screen.getByRole('tab', { name: /Site/ }))
    expect(onAction).toHaveBeenCalledWith({ kind: 'select', id: 's1' })
    const menu = await openMenu('Mine')
    for (const k of ['homeView.views.shared', 'homeView.views.mine', 'homeView.views.siteDefault', 'homeView.views.myDefault']) {
      expect(within(menu).getByText(k)).toBeTruthy()
    }
  })

  it('marks a changed view with a dot on its tab and offers revert and save beside the tabs only then', async () => {
    show('m1')
    expect(document.querySelector('.rp-home-vtab__dot')).toBeNull()
    expect(screen.queryByRole('button', { name: 'homeView.views.revert' })).toBeNull()
    cleanup()
    const onAction = show('m1', { dirty: true })
    const active = screen.getByRole('tab', { selected: true })
    expect(active.querySelector('.rp-home-vtab__dot')).toBeTruthy()
    expect(active.textContent).toContain('homeView.views.dirty')
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.save' }))
    expect(onAction).toHaveBeenCalledWith({ kind: 'save' })
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.revert' }))
    expect(onAction).toHaveBeenCalledWith({ kind: 'revert' })
    const menu = await openMenu('Mine')
    for (const k of ['homeView.views.save', 'homeView.views.saveAs', 'homeView.views.revert']) expect(disabled(item(menu, k))).toBe(false)
  })

  it('saves as a new view from the "+" beside the tabs', async () => {
    const onAction = show('m1')
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.saveAs' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'homeView.views.save' }))
    await waitFor(() => expect(onAction).toHaveBeenCalledWith(expect.objectContaining({ kind: 'saveAs' })))
  })

  it('lets a reader rename, copy, delete and default their own view', async () => {
    const onAction = show('m1')
    const menu = await openMenu('Mine')
    for (const k of ['homeView.views.rename', 'homeView.views.copy', 'homeView.views.setMyDefault', 'homeView.views.delete']) {
      expect(disabled(item(menu, k))).toBe(false)
    }
    expect(within(menu).queryByText('homeView.views.adminGroup')).toBeNull()
    await userEvent.click(within(menu).getByText('homeView.views.setMyDefault'))
    expect(onAction).toHaveBeenCalledWith({ kind: 'myDefault', id: 'm1' })
  })

  it('lets a reader only copy or default a shared view, never change it', async () => {
    show('s1', { siteDefault: '' })
    const menu = await openMenu('Site')
    expect(disabled(item(menu, 'homeView.views.rename'))).toBe(true)
    expect(disabled(item(menu, 'homeView.views.delete'))).toBe(true)
    expect(disabled(item(menu, 'homeView.views.copy'))).toBe(false)
    expect(disabled(item(menu, 'homeView.views.setMyDefault'))).toBe(false)
  })

  it('keeps a reader to "save as" into their own views when a shared view changed', async () => {
    const onAction = show('s1', { dirty: true })
    expect(screen.queryByRole('button', { name: 'homeView.views.save' })).toBeNull()
    expect(disabled(item(await openMenu('Site'), 'homeView.views.save'))).toBe(true)
    await userEvent.keyboard('{Escape}')
    // Beside the tabs only revert and "+" (save as new view), which says why there is no save.
    expect(screen.getByRole('button', { name: 'homeView.views.revert' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.saveAs' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).queryByText('homeView.views.scopeShared')).toBeNull()
    expect(within(dialog).getByText('homeView.views.mineHint')).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'homeView.views.save' }))
    await waitFor(() => expect(onAction).toHaveBeenCalledWith({ kind: 'saveAs', name: 'homeView.views.copyName', scope: 'mine' }))
  })

  it('lets an administrator save a shared view in place, share their own and set the site default', async () => {
    const onAction = show('m1', { admin: true })
    let menu = await openMenu('Mine')
    await userEvent.click(within(menu).getByText('homeView.views.share'))
    expect(onAction).toHaveBeenCalledWith({ kind: 'share', id: 'm1' })
    cleanup()
    const onShared = show('s1', { admin: true, siteDefault: BUILTIN_VIEW_ID, dirty: true })
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.save' }))
    expect(onShared).toHaveBeenCalledWith({ kind: 'save' })
    menu = await openMenu('Site')
    expect(disabled(item(menu, 'homeView.views.rename'))).toBe(false)
    await userEvent.click(within(menu).getByText('homeView.views.setSiteDefault'))
    expect(onShared).toHaveBeenCalledWith({ kind: 'siteDefault', id: 's1' })
  })

  it('offers the administrator the choice of my views or the shared ones when saving as new', async () => {
    const onAction = show('m1', { admin: true, dirty: true })
    await openSaveAs('Mine')
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByText('homeView.views.scopeShared'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'homeView.views.save' }))
    await waitFor(() => expect(onAction).toHaveBeenCalledWith(expect.objectContaining({ kind: 'saveAs', scope: 'shared' })))
  })

  it('never deletes or unshares the site default, even for an administrator', async () => {
    show('s1', { admin: true, siteDefault: 's1' })
    const menu = await openMenu('Site')
    expect(disabled(item(menu, 'homeView.views.delete'))).toBe(true)
    expect(disabled(item(menu, 'homeView.views.unshare'))).toBe(true)
    expect(disabled(item(menu, 'homeView.views.isSiteDefault'))).toBe(true)
  })

  it('never renames or deletes the built-in view', async () => {
    show(BUILTIN_VIEW_ID, { admin: true, siteDefault: 's1', dirty: true })
    const menu = await openMenu('All')
    expect(disabled(item(menu, 'homeView.views.rename'))).toBe(true)
    expect(disabled(item(menu, 'homeView.views.delete'))).toBe(true)
    expect(screen.queryByRole('button', { name: 'homeView.views.save' })).toBeNull()
    expect(screen.getByRole('button', { name: 'homeView.views.saveAs' })).toBeTruthy()
  })

  // Enter in the name field submitted the form natively AND through onPressEnter: the view was
  // renamed (or saved as new) twice. jsdom does not submit a form on Enter, so the browser's two
  // events are sent by hand: the key press, then the form's own submit.
  it('renames once when Enter is pressed in the name field', async () => {
    const onAction = show('m1')
    const menu = await openMenu('Mine')
    await userEvent.click(within(menu).getByText('homeView.views.rename'))
    const input = within(await screen.findByRole('dialog')).getByRole('textbox')
    await userEvent.clear(input)
    await userEvent.type(input, 'New')
    await pressEnter(input)
    await waitFor(() => expect(onAction).toHaveBeenCalledWith({ kind: 'rename', id: 'm1', name: 'New' }))
    await new Promise((r) => setTimeout(r, 50))
    expect(onAction.mock.calls.filter(([a]) => a.kind === 'rename')).toHaveLength(1)
  })

  it('saves as new once when Enter is pressed in the name field', async () => {
    const onAction = show('m1', { dirty: true })
    await openSaveAs('Mine')
    const input = within(await screen.findByRole('dialog')).getByRole('textbox')
    await pressEnter(input)
    await waitFor(() => expect(onAction).toHaveBeenCalledWith(expect.objectContaining({ kind: 'saveAs' })))
    await new Promise((r) => setTimeout(r, 50))
    expect(onAction.mock.calls.filter(([a]) => a.kind === 'saveAs')).toHaveLength(1)
  })

  it('acts once when OK is pressed twice in a row', async () => {
    const onAction = show('m1', { dirty: true })
    await openSaveAs('Mine')
    const ok = within(await screen.findByRole('dialog')).getByRole('button', { name: 'homeView.views.save' })
    fireEvent.click(ok)
    await new Promise((r) => setTimeout(r, 20))
    fireEvent.click(ok)
    await waitFor(() => expect(onAction).toHaveBeenCalledWith(expect.objectContaining({ kind: 'saveAs' })))
    await new Promise((r) => setTimeout(r, 50))
    expect(onAction.mock.calls.filter(([a]) => a.kind === 'saveAs')).toHaveLength(1)
  })

  it('keeps the dialog open and does nothing when the name is empty', async () => {
    const onAction = show('m1', { dirty: true })
    await openSaveAs('Mine')
    const dialog = await screen.findByRole('dialog')
    await userEvent.clear(within(dialog).getByRole('textbox'))
    await userEvent.click(within(dialog).getByRole('button', { name: 'homeView.views.save' }))
    await new Promise((r) => setTimeout(r, 50))
    expect(onAction).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog')).toBeTruthy()
  })
})
