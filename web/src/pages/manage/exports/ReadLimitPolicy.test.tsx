import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, ConfigProvider } from 'antd'
import type { ExportPolicyResult, ReadQuotaPolicyEntry, UserGroupRow } from '../../../api/types'
import ReadLimitPolicy from './ReadLimitPolicy'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('../../../api/client', () => ({ api: apiMock, errText: (e: unknown) => String(e) }))
vi.mock('react-i18next', () => {
  const t = (k: string, o?: unknown) => (typeof o === 'string' || o === undefined ? k : `${k}:${JSON.stringify(o)}`)
  const hook = { t, i18n: { language: 'en-US' } }
  return { useTranslation: () => hook }
})
vi.mock('../AdminDraftBoundary', () => ({ usePendingSettings: () => {} }))

const res = (own: number | null, effective: number, source_ou: number): ExportPolicyResult<number> => ({ own, effective, source_ou, inherited: own === null, available: true })
const groups = [
  { id: 1, name: 'Default', is_default: true, members: 0, weight: 0, parent_id: 0 },
  { id: 2, name: 'Research', is_default: false, members: 3, weight: null, parent_id: 1 },
] as unknown as UserGroupRow[]
const entries: ReadQuotaPolicyEntry[] = [
  { id: 1, name: 'Default', parent_id: 0, is_default: true, daily_quota: res(300, 300, 1) },
  { id: 2, name: 'Research', parent_id: 1, is_default: false, daily_quota: res(null, 300, 1) },
]

beforeEach(() => {
  apiMock.get.mockReset()
  apiMock.put.mockReset()
  apiMock.get.mockImplementation(async (url: string) => {
    if (url === '/api/admin/groups') return { groups }
    if (url === '/api/admin/read-quota/policy') return { groups: entries }
    throw new Error(`unexpected ${url}`)
  })
  apiMock.put.mockResolvedValue({})
})

const mount = () => render(<ConfigProvider theme={{ token: { motion: false } }}><App><ReadLimitPolicy /></App></ConfigProvider>)
const save = () => screen.getByRole('button', { name: 'common.save' }) as HTMLButtonElement
const number = () => screen.getByRole('spinbutton', { name: 'readLimit.field' }) as HTMLInputElement
const pickResearch = async (user: ReturnType<typeof userEvent.setup>) => {
  await screen.findByRole('heading', { name: 'Default' })
  await user.click(await screen.findByText('Research'))
  await screen.findByRole('heading', { name: 'Research' })
}

describe('ReadLimitPolicy', () => {
  it('sets a number on the Default OU, which cannot inherit, within 10..100000', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByRole('heading', { name: 'Default' })
    expect(screen.queryByRole('button', { name: 'ou.override' })).toBeNull()
    expect(save().disabled).toBe(true)
    await user.clear(number())
    await user.type(number(), '5')
    expect(save().disabled).toBe(true)
    await user.clear(number())
    await user.type(number(), '500')
    await user.click(save())
    await waitFor(() => expect(apiMock.put).toHaveBeenCalledWith('/api/admin/read-quota/policy/1', { daily_quota: 500 }))
  })

  it('saves no limit as 0', async () => {
    const user = userEvent.setup()
    mount()
    await screen.findByRole('heading', { name: 'Default' })
    await user.click(screen.getByRole('switch', { name: 'readLimit.noLimit' }))
    expect(number().disabled).toBe(true)
    await user.click(save())
    await waitFor(() => expect(apiMock.put).toHaveBeenCalledWith('/api/admin/read-quota/policy/1', { daily_quota: 0 }))
  })

  it('shows where a child inherits from, overrides it, and goes back to inheriting with null', async () => {
    const user = userEvent.setup()
    mount()
    await pickResearch(user)
    const inherited = 'ou.inheritedAs:{"from":"Default","value":"300"}'
    expect(screen.getByText(inherited)).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'ou.override' }))
    await user.clear(number())
    await user.type(number(), '20')
    await user.click(save())
    await waitFor(() => expect(apiMock.put).toHaveBeenCalledWith('/api/admin/read-quota/policy/2', { daily_quota: 20 }))
  })

  it('reads an effective 0 as no limit, and sends null to inherit again', async () => {
    apiMock.get.mockImplementation(async (url: string) =>
      url === '/api/admin/groups' ? { groups } : { groups: [{ ...entries[0], daily_quota: res(0, 0, 1) }, { ...entries[1], daily_quota: res(40, 40, 2) }] })
    const user = userEvent.setup()
    mount()
    await pickResearch(user)
    await user.click(screen.getByRole('button', { name: 'ou.inheritedAs:{"from":"Default","value":"readLimit.noLimit"}' }))
    await user.click(save())
    await waitFor(() => expect(apiMock.put).toHaveBeenCalledWith('/api/admin/read-quota/policy/2', { daily_quota: null }))
  })
})
