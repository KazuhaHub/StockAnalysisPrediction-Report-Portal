import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import PrincipalSearchSelect from './PrincipalSearchSelect'
import { usePrincipalNames } from './useRecipientDirectory'

const { apiMock } = vi.hoisted(() => ({ apiMock: { get: vi.fn(), post: vi.fn() } }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
vi.mock('../api/client', async (orig) => ({ ...(await orig<typeof import('../api/client')>()), api: apiMock }))

const ou = (id: number, name: string, isDefault = false) => ({ id, principal: `g:${id}`, name, parentId: 0, restricted: false, isDefault, directMembers: 0, headcount: 0, path: [name] })

beforeEach(() => {
  apiMock.get.mockReset()
  apiMock.post.mockReset()
})

describe('PrincipalSearchSelect', () => {
  it('searches the directory as the person types and reports the chosen principal', async () => {
    apiMock.get.mockResolvedValue({
      ous: [ou(1, 'Default', true), ou(7, 'East')],
      users: [{ principal: 'u:ann', username: 'ann', display: 'Ann Lee', ouId: 7, ouPath: ['East'], restricted: false, active: true }],
      usersTruncated: false,
    })
    const onChange = vi.fn()
    render(<PrincipalSearchSelect placeholder="pick" onChange={onChange} />)
    await userEvent.type(screen.getByRole('combobox'), 'e')
    expect(await screen.findByTitle('Ann Lee (ann)')).toBeTruthy()
    expect(apiMock.get).toHaveBeenCalledWith(expect.stringContaining('/api/directory/search?q=e'))
    // The Default OU is not offered unless asked for.
    expect(screen.queryByTitle('Default')).toBeNull()
    await userEvent.click(await screen.findByTitle('East'))
    expect(onChange).toHaveBeenCalledWith('g:7')
  })
})

describe('usePrincipalNames', () => {
  it('names principals in one batch and falls back to the raw string for an unknown one', async () => {
    apiMock.post.mockResolvedValue({
      items: [
        { principal: 'g:7', kind: 'group', name: 'East', display: 'East', path: [], restricted: false, missing: false },
        { principal: 'u:ann', kind: 'user', name: 'ann', display: 'Ann Lee', path: [], restricted: false, missing: false },
        { principal: 'g:99', kind: 'group', name: 'g:99', display: 'g:99', path: [], restricted: false, missing: true },
      ],
    })
    const { result } = renderHook(() => usePrincipalNames(['g:7', 'u:ann', 'g:99', 'g:7']))
    expect(result.current('g:7')).toBe('g:7')
    await waitFor(() => expect(result.current('g:7')).toBe('East'))
    expect(result.current('u:ann')).toBe('Ann Lee')
    expect(result.current('g:99')).toBe('g:99')
    expect(apiMock.post).toHaveBeenCalledTimes(1)
    expect(apiMock.post).toHaveBeenCalledWith('/api/directory/resolve', { principals: ['g:7', 'u:ann', 'g:99'] })
  })

  it('asks again after a failed lookup instead of leaving the raw principal until reload', async () => {
    vi.useFakeTimers()
    try {
      apiMock.post
        .mockRejectedValueOnce(new Error('boom'))
        .mockResolvedValue({ items: [{ principal: 'g:7', kind: 'group', name: 'East', display: 'East', path: [], restricted: false, missing: false }] })
      const { result } = renderHook(() => usePrincipalNames(['g:7']))
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      expect(apiMock.post).toHaveBeenCalledTimes(1)
      expect(result.current('g:7')).toBe('g:7')
      await act(async () => { await vi.advanceTimersByTimeAsync(2500) })
      expect(apiMock.post).toHaveBeenCalledTimes(2)
      expect(result.current('g:7')).toBe('East')
    } finally {
      vi.useRealTimers()
    }
  })
})
