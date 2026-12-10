import { useState } from 'react'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DirectoryMember, DirectoryOu } from '../api/types'
import RecipientPicker from './RecipientPicker'

const { narrow, apiMock } = vi.hoisted(() => ({
  narrow: { current: false },
  apiMock: { get: vi.fn(), post: vi.fn() },
}))

// Interpolated values are appended so a test can see what a sentence was filled with.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o && typeof o === 'object' ? `${key}:${Object.values(o).join('/')}` : key) }),
}))
vi.mock('../api/client', async (orig) => ({ ...(await orig<typeof import('../api/client')>()), api: apiMock }))
vi.mock('../lib/useNarrow', () => ({ useNarrow: () => narrow.current }))

const ou = (id: number, name: string, parentId = 0, extra: Partial<DirectoryOu> = {}): DirectoryOu => ({
  id, principal: `g:${id}`, name, parentId, restricted: false, isDefault: false, directMembers: 0, headcount: 0, ...extra,
})
const member = (username: string, ouId: number, ouPath: string[], extra: Partial<DirectoryMember> = {}): DirectoryMember => ({
  principal: `u:${username}`, username, display: username.toUpperCase(), ouId, ouPath, restricted: false, active: true, ...extra,
})

const OUS = [
  ou(1, 'Default', 0, { isDefault: true, directMembers: 1, headcount: 1 }),
  ou(2, 'Research', 1, { directMembers: 1, headcount: 3 }),
  ou(3, 'Macro', 2, { directMembers: 1, headcount: 1 }),
  ou(4, 'Sales', 1, { restricted: true, directMembers: 1, headcount: 1 }),
]
const MEMBERS: Record<number, DirectoryMember[]> = {
  1: [member('nick', 1, ['Default'])],
  2: [member('ann', 2, ['Research'])],
  3: [member('bob', 3, ['Research', 'Macro'])],
  4: [member('cy', 4, ['Sales'])],
}

function route(over: { members?: (ou: number, offset: number) => { members: DirectoryMember[]; total: number } } = {}) {
  apiMock.get.mockImplementation(async (url: string) => {
    const u = new URL(url, 'http://x')
    if (u.pathname === '/api/directory/ous') return { ous: OUS }
    if (u.pathname === '/api/directory/members') {
      const id = Number(u.searchParams.get('ou'))
      const offset = Number(u.searchParams.get('offset') ?? 0)
      if (over.members) return over.members(id, offset)
      const all = MEMBERS[id] ?? []
      return { members: all, total: all.length }
    }
    if (u.pathname === '/api/directory/search') {
      const q = (u.searchParams.get('q') ?? '').toLowerCase()
      const withUsers = u.searchParams.get('users') === '1'
      return {
        ous: OUS.filter((o) => o.name.toLowerCase().includes(q)).map((o) => ({ ...o, path: o.parentId === 2 ? ['Research'] : [] })),
        users: withUsers ? Object.values(MEMBERS).flat().filter((m) => m.username.includes(q)) : [],
        usersTruncated: false,
      }
    }
    throw new Error('unexpected GET ' + url)
  })
  apiMock.post.mockImplementation(async (url: string, body: { principals: string[] }) => {
    if (url === '/api/directory/resolve') {
      return {
        items: body.principals.map((p) => {
          const o = OUS.find((x) => x.principal === p)
          if (o) return { principal: p, kind: 'group', name: o.name, display: o.name, path: [], restricted: o.restricted, missing: false }
          const m = Object.values(MEMBERS).flat().find((x) => x.principal === p)
          if (m) return { principal: p, kind: 'user', name: m.username, display: m.display, path: m.ouPath, ouId: m.ouId, restricted: m.restricted, missing: false }
          return { principal: p, kind: 'group', name: '', display: '', path: [], restricted: false, missing: true }
        }),
      }
    }
    if (url === '/api/directory/reach') return { count: body.principals.length * 10 }
    throw new Error('unexpected POST ' + url)
  })
}

function Harness(props: Partial<React.ComponentProps<typeof RecipientPicker>> & { initial?: string[]; spy?: (v: string[]) => void }) {
  const { initial = [], spy, ...rest } = props
  const [v, setV] = useState<string[]>(initial)
  return <RecipientPicker mode="union" {...rest} value={v} onChange={(n) => { spy?.(n); setV(n) }} />
}

async function open(initial: string[] = []) {
  await waitFor(() => expect(screen.getByRole('button', { name: /recipient\.add/ })).toBeTruthy())
  await waitFor(() => expect(screen.queryByTestId('recipient-chips-loading')).toBeNull())
  void initial
  await userEvent.click(screen.getByRole('button', { name: /recipient\.add/ }))
  return await screen.findByRole('dialog')
}
const box = (name: string) => screen.getByRole('checkbox', { name })

beforeEach(() => {
  apiMock.get.mockReset()
  apiMock.post.mockReset()
  narrow.current = false
  route()
})

describe('RecipientPicker field', () => {
  it('shows chips from resolve, with a sub-units tag, a restricted tag and a warning for a missing recipient', async () => {
    render(<Harness initial={['g:2', 'g:4', 'u:ann', 'g:99']} hint="rule text" />)
    expect(await screen.findByText('Research')).toBeTruthy()
    expect(screen.getByText('Sales')).toBeTruthy()
    expect(screen.getByText('ANN')).toBeTruthy()
    expect(screen.getAllByText('recipient.includesSub')).toHaveLength(1) // only Research has children
    expect(screen.getAllByText('recipient.restricted').length).toBeGreaterThan(0)
    expect(screen.getByTestId('recipient-chip-missing-g:99')).toBeTruthy()
    expect(screen.getByText('rule text')).toBeTruthy()
    expect(apiMock.post).toHaveBeenCalledWith('/api/directory/resolve', { principals: ['g:2', 'g:4', 'u:ann', 'g:99'] })
  })

  it('summarises counts and the reach from the server', async () => {
    render(<Harness initial={['g:2', 'u:ann']} />)
    expect(await screen.findByText('recipient.summary:1/1/20')).toBeTruthy()
    expect(apiMock.post).toHaveBeenCalledWith('/api/directory/reach', { principals: ['g:2', 'u:ann'] })
  })

  it('leaves the account part out of the summary for an OU-only field', async () => {
    render(<Harness ouOnly initial={['g:2']} />)
    expect(await screen.findByText('recipient.summaryOu:1/10')).toBeTruthy()
  })

  it('asks for no reach when told not to', async () => {
    render(<Harness mode="nearest" initial={['g:2']} />)
    expect(await screen.findByText('recipient.summaryNoReach:1/0')).toBeTruthy()
    expect(apiMock.post).not.toHaveBeenCalledWith('/api/directory/reach', expect.anything())
  })

  it('removes a chip', async () => {
    const spy = vi.fn()
    render(<Harness initial={['g:2', 'g:4']} spy={spy} />)
    await screen.findByText('Sales')
    await userEvent.click(screen.getByRole('button', { name: 'recipient.remove:Sales' }))
    expect(spy).toHaveBeenCalledWith(['g:2'])
  })

  it('says so, with a retry, when labels cannot be loaded', async () => {
    apiMock.post.mockRejectedValueOnce(new Error('boom'))
    render(<Harness initial={['g:2']} />)
    const retry = await screen.findByRole('button', { name: 'common.retry' })
    await userEvent.click(retry)
    expect(await screen.findByText('Research')).toBeTruthy()
  })
})

describe('RecipientPicker modal', () => {
  it('commits the draft on confirm', async () => {
    const spy = vi.fn()
    render(<Harness spy={spy} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Research' }))
    expect(spy).not.toHaveBeenCalled()
    await userEvent.click(within(dlg).getByRole('button', { name: 'common.ok' }))
    expect(spy).toHaveBeenCalledWith(['g:2'])
    expect(await within(document.querySelector('.rp-recipient-field') as HTMLElement).findByText('Research')).toBeTruthy()
  })

  it('discards the draft on cancel', async () => {
    const spy = vi.fn()
    render(<Harness spy={spy} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Research' }))
    await userEvent.click(within(dlg).getByRole('button', { name: 'common.cancel' }))
    expect(spy).not.toHaveBeenCalled()
  })

  it('starts from the current value and lists it, with a remove and a clear', async () => {
    const spy = vi.fn()
    render(<Harness initial={['g:2', 'g:4']} spy={spy} />)
    const dlg = await open()
    await within(dlg).findByRole('checkbox', { name: 'Research' })
    expect(within(dlg).getByText('recipient.selected:2')).toBeTruthy()
    await userEvent.click(within(dlg).getByRole('button', { name: 'recipient.clear' }))
    expect(within(dlg).getByText('recipient.selected:0')).toBeTruthy()
    await userEvent.click(within(dlg).getByRole('button', { name: 'common.ok' }))
    expect(spy).toHaveBeenCalledWith([])
  })

  it('shows the reach of the draft in the footer', async () => {
    render(<Harness />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Research' }))
    expect(await within(dlg).findByText('recipient.reachApprox:10')).toBeTruthy()
  })

  it('lists the Default OU members as unassigned accounts and hides the Default OU', async () => {
    render(<Harness />)
    const dlg = await open()
    await within(dlg).findByRole('checkbox', { name: 'Research' })
    expect(within(dlg).queryByRole('checkbox', { name: 'Default' })).toBeNull()
    expect(within(dlg).getByText('recipient.unassigned')).toBeTruthy()
    expect(await within(dlg).findByRole('checkbox', { name: 'NICK' })).toBeTruthy()
  })

  it('offers the Default OU as a selectable "everyone" row above the units, with no drill button', async () => {
    render(<Harness allowDefaultOU />)
    const dlg = await open()
    const boxes = await within(dlg).findAllByRole('checkbox')
    expect(boxes.map((b) => b.getAttribute('aria-label'))).toEqual(['Default', 'Research', 'Sales', 'NICK'])
    expect(within(dlg).getByText('recipient.everyone')).toBeTruthy()
    expect(within(dlg).queryByRole('button', { name: 'recipient.drillInto:Default' })).toBeNull()
    expect(within(dlg).getByText('recipient.unassigned')).toBeTruthy()
  })

  it('lists units before the unassigned accounts and never shows a Default crumb', async () => {
    render(<Harness />)
    const dlg = await open()
    const boxes = await within(dlg).findAllByRole('checkbox')
    expect(boxes.map((b) => b.getAttribute('aria-label'))).toEqual(['Research', 'Sales', 'NICK'])
    await userEvent.click(within(dlg).getByRole('button', { name: 'recipient.drillInto:Research' }))
    await within(dlg).findByRole('checkbox', { name: 'Macro' })
    const crumbs = dlg.querySelector('.rp-recipient-crumbs') as HTMLElement
    expect(within(crumbs).queryByText('Default')).toBeNull()
    expect(within(crumbs).getByText('Research')).toBeTruthy()
  })

  it('shows a legacy parentless unit at the root too', async () => {
    const legacy = ou(9, 'Legacy', 0)
    apiMock.get.mockImplementationOnce(async () => ({ ous: [...OUS, legacy] }))
    render(<Harness />)
    const dlg = await open()
    expect(await within(dlg).findByRole('checkbox', { name: 'Legacy' })).toBeTruthy()
  })

  it('drills down with a breadcrumb that leads back', async () => {
    render(<Harness />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('button', { name: 'recipient.drillInto:Research' }))
    expect(await within(dlg).findByRole('checkbox', { name: 'Macro' })).toBeTruthy()
    expect(await within(dlg).findByRole('checkbox', { name: 'ANN' })).toBeTruthy()
    expect(within(dlg).queryByRole('checkbox', { name: 'Sales' })).toBeNull()
    expect(within(dlg).getByText('recipient.allOrgs')).toBeTruthy()
    await userEvent.click(within(dlg).getByRole('button', { name: 'recipient.allOrgs' }))
    expect(await within(dlg).findByRole('checkbox', { name: 'Sales' })).toBeTruthy()
  })

  it('pages members with a load-more button', async () => {
    const page = (offset: number) => Array.from({ length: offset === 0 ? 50 : 20 }, (_, i) => member(`m${offset + i}`, 2, ['Research']))
    route({ members: (id, offset) => (id === 2 ? { members: page(offset), total: 70 } : { members: [], total: 0 }) })
    render(<Harness />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('button', { name: 'recipient.drillInto:Research' }))
    await within(dlg).findByRole('checkbox', { name: 'M0' })
    expect(within(dlg).queryByRole('checkbox', { name: 'M60' })).toBeNull()
    await userEvent.click(within(dlg).getByRole('button', { name: /recipient\.loadMore/ }))
    expect(await within(dlg).findByRole('checkbox', { name: 'M60' })).toBeTruthy()
    expect(within(dlg).queryByRole('button', { name: /recipient\.loadMore/ })).toBeNull()
  })

  it('says so, with a retry, when members cannot be loaded', async () => {
    let fail = true
    route({ members: (id) => { if (fail) { fail = false; throw new Error('boom') } return { members: MEMBERS[id] ?? [], total: (MEMBERS[id] ?? []).length } } })
    render(<Harness />)
    const dlg = await open()
    // The first members request (the unassigned accounts at the root) fails.
    await userEvent.click(await within(dlg).findByRole('button', { name: 'common.retry' }))
    expect(await within(dlg).findByRole('checkbox', { name: 'NICK' })).toBeTruthy()
  })

  it('searches OUs and accounts with the match marked and the account path shown', async () => {
    render(<Harness />)
    const dlg = await open()
    await userEvent.type(within(dlg).getByRole('searchbox'), 'b')
    const row = await within(dlg).findByRole('checkbox', { name: 'BOB' })
    expect(row).toBeTruthy()
    expect(within(dlg).getByText('Research / Macro', { exact: false })).toBeTruthy()
    expect(dlg.querySelector('mark')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith('/api/directory/search?q=b&users=1', expect.anything())
    await userEvent.click(row)
    expect(within(dlg).getByText('recipient.selected:1')).toBeTruthy()
  })

  it('says when a search finds nothing', async () => {
    render(<Harness />)
    const dlg = await open()
    await userEvent.type(within(dlg).getByRole('searchbox'), 'zzz')
    expect(await within(dlg).findByText('recipient.noMatches')).toBeTruthy()
  })

  it('union: a selected OU includes its descendants and members, which show as included and locked', async () => {
    render(<Harness initial={['g:2']} />)
    const dlg = await open()
    // Nothing is left to pick beneath a selected unit, so its drill button is disabled; the
    // descendants are still reachable by search, where they show as included.
    expect((await within(dlg).findByRole('button', { name: 'recipient.drillInto:Research' })).hasAttribute('disabled')).toBe(true)
    await userEvent.type(within(dlg).getByRole('searchbox'), 'Macro')
    const macro = await within(dlg).findByRole('checkbox', { name: 'Macro' })
    expect((macro as HTMLInputElement).checked).toBe(true)
    expect((macro as HTMLInputElement).disabled).toBe(true)
    expect(within(dlg).getByText('recipient.includedBy:Research')).toBeTruthy()
    // The reason a box is locked is part of its accessible description.
    const reason = macro.getAttribute('aria-describedby')
    expect(reason).toBeTruthy()
    expect(document.getElementById(reason as string)?.textContent).toBe('recipient.includedBy:Research')
  })

  it('union: checking an OU drops the descendants already chosen', async () => {
    const spy = vi.fn()
    render(<Harness initial={['g:3', 'u:bob']} spy={spy} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Research' }))
    expect(within(dlg).getByText('recipient.selected:1')).toBeTruthy()
    await userEvent.click(within(dlg).getByRole('button', { name: 'common.ok' }))
    expect(spy).toHaveBeenCalledWith(['g:2'])
  })

  it('union with the Default OU: selecting it includes every other unit and account, and drops them', async () => {
    const spy = vi.fn()
    render(<Harness allowDefaultOU initial={['g:3', 'u:bob']} spy={spy} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Default' }))
    expect(within(dlg).getByText('recipient.selected:1')).toBeTruthy()
    const research = await within(dlg).findByRole('checkbox', { name: 'Research' })
    expect((research as HTMLInputElement).checked).toBe(true)
    expect((research as HTMLInputElement).disabled).toBe(true)
    expect(within(dlg).getAllByText('recipient.includedBy:Default').length).toBeGreaterThan(0)
    await userEvent.click(within(dlg).getByRole('button', { name: 'common.ok' }))
    expect(spy).toHaveBeenCalledWith(['g:1'])
  })

  it('nearest: units and accounts stay independent of each other', async () => {
    render(<Harness mode="nearest" initial={['g:2']} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('button', { name: 'recipient.drillInto:Research' }))
    const macro = await within(dlg).findByRole('checkbox', { name: 'Macro' })
    expect((macro as HTMLInputElement).disabled).toBe(false)
    expect((macro as HTMLInputElement).checked).toBe(false)
    await userEvent.click(macro)
    expect(within(dlg).getByText('recipient.selected:2')).toBeTruthy()
    expect(within(dlg).queryByText('recipient.includedBy:Research')).toBeNull()
    expect(within(dlg).getByText('recipient.noteNearest')).toBeTruthy()
  })

  it('ouOnly: no accounts in the browser, no account search, no unassigned section', async () => {
    render(<Harness ouOnly />)
    const dlg = await open()
    await within(dlg).findByRole('checkbox', { name: 'Research' })
    expect(within(dlg).queryByText('recipient.unassigned')).toBeNull()
    expect(within(dlg).queryByRole('checkbox', { name: 'NICK' })).toBeNull()
    await userEvent.click(within(dlg).getByRole('button', { name: 'recipient.drillInto:Research' }))
    await within(dlg).findByRole('checkbox', { name: 'Macro' })
    expect(within(dlg).queryByRole('checkbox', { name: 'ANN' })).toBeNull()
    await userEvent.type(within(dlg).getByRole('searchbox'), 'a')
    await waitFor(() => expect(apiMock.get).toHaveBeenCalledWith('/api/directory/search?q=a&users=0', expect.anything()))
  })

  it('closes on Escape without committing', async () => {
    const spy = vi.fn()
    render(<Harness spy={spy} />)
    const dlg = await open()
    await userEvent.click(await within(dlg).findByRole('checkbox', { name: 'Research' }))
    fireEvent.keyDown(dlg, { key: 'Escape', keyCode: 27 })
    expect(spy).not.toHaveBeenCalled()
  })

  it('says so, with a retry, when the directory cannot be loaded', async () => {
    apiMock.get.mockRejectedValueOnce(new Error('boom'))
    render(<Harness />)
    // The field's own load failed; the modal offers the retry.
    await waitFor(() => expect(screen.getByRole('button', { name: /recipient\.add/ })).toBeTruthy())
    await userEvent.click(screen.getByRole('button', { name: /recipient\.add/ }))
    const dlg = await screen.findByRole('dialog')
    await userEvent.click(await within(dlg).findByRole('button', { name: 'common.retry' }))
    expect(await within(dlg).findByRole('checkbox', { name: 'Research' })).toBeTruthy()
  })
})

describe('RecipientPicker resolving', () => {
  it('asks /resolve in chunks of at most 500 principals', async () => {
    const many = Array.from({ length: 1100 }, (_, i) => `u:user${i}`)
    render(<Harness initial={many} showReach={false} />)
    await waitFor(() => expect(apiMock.post.mock.calls.filter((c) => c[0] === '/api/directory/resolve')).toHaveLength(3))
    const sizes = apiMock.post.mock.calls.filter((c) => c[0] === '/api/directory/resolve').map((c) => c[1].principals.length)
    expect(sizes.sort((a, b) => b - a)).toEqual([500, 500, 100])
  })

  it('still shows every submitted value, raw, with a retry when resolving fails, and clears the failure on a new set', async () => {
    const base = apiMock.post.getMockImplementation()!
    apiMock.post.mockImplementation(async (url: string, body: { principals: string[] }) => {
      if (url === '/api/directory/resolve' && body.principals.includes('g:2')) throw new Error('boom')
      return base(url, body)
    })
    render(<Harness initial={['g:2', 'u:ann']} />)
    expect(await screen.findByTestId('recipient-chip-unresolved-g:2')).toBeTruthy()
    expect(screen.getByTestId('recipient-chip-unresolved-u:ann').textContent).toContain('u:ann')
    expect(screen.getByText('recipient.resolveFailed', { exact: false })).toBeTruthy()
    // Removing a value is a different set: the failure state resets and the rest resolves.
    await userEvent.click(screen.getByRole('button', { name: 'recipient.remove:g:2' }))
    expect(await screen.findByText('ANN')).toBeTruthy()
    expect(screen.queryByText('recipient.resolveFailed', { exact: false })).toBeNull()
  })
})

describe('RecipientPicker on a phone', () => {
  it('is a full-screen dialog with the panes stacked', async () => {
    narrow.current = true
    render(<Harness />)
    const dlg = await open()
    expect(document.querySelector('.rp-recipient-modal--full')).toBeTruthy()
    expect(dlg.querySelector('.rp-recipient-body--stacked')).toBeTruthy()
    expect(dlg.querySelector('.rp-recipient-selected')).toBeTruthy()
  })

  it('is a centred two-pane dialog on a wide screen', async () => {
    render(<Harness />)
    const dlg = await open()
    expect(document.querySelector('.rp-recipient-modal--full')).toBeNull()
    expect(dlg.querySelector('.rp-recipient-body--stacked')).toBeNull()
  })
})
