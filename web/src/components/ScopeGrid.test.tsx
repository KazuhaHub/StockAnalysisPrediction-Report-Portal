import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ConfigProvider } from 'antd'
import ScopeGrid from './ScopeGrid'
import { machineLimits, type ScopeGridValue, type ScopeResource } from '../lib/scopes'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const res = (name: string, over: Partial<ScopeResource> = {}): ScopeResource => ({
  name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over,
})
const RESOURCES = [res('reports'), res('predictions', { levels: ['read'], machine: 'read' }), res('runs', { machine: '' })]
const cell = (resource: string, level: string) => screen.getByLabelText(`scopes.resource.${resource} scopes.level.${level}`) as HTMLInputElement
const mount = (value: ScopeGridValue, onChange = vi.fn()) => {
  render(<ConfigProvider theme={{ token: { motion: false } }}><ScopeGrid resources={RESOURCES} value={value} onChange={onChange} limits={machineLimits(RESOURCES)} /></ConfigProvider>)
  return onChange
}

describe('ScopeGrid', () => {
  afterEach(() => cleanup())

  it('shows one radio per resource and level, checked by the value, none when the resource is absent', () => {
    mount({ reports: 'write' })
    expect(cell('reports', 'write').checked).toBe(true)
    expect(cell('reports', 'read').checked).toBe(false)
    expect(cell('predictions', 'none').checked).toBe(true)
  })

  it('reports the chosen level of one resource and leaves the others', () => {
    const onChange = mount({ reports: 'read', predictions: 'read' })
    fireEvent.click(cell('reports', 'write'))
    expect(onChange).toHaveBeenCalledWith({ reports: 'write', predictions: 'read' })
  })

  it('removes a resource from the grant when none is chosen', () => {
    const onChange = mount({ reports: 'write' })
    fireEvent.click(cell('reports', 'none'))
    expect(onChange).toHaveBeenCalledWith({})
  })

  it('disables the levels a resource does not have and the ones the credential cannot hold', () => {
    mount({})
    expect(cell('predictions', 'write').disabled).toBe(true)
    expect(cell('runs', 'read').disabled).toBe(true)
    expect(cell('runs', 'write').disabled).toBe(true)
    expect(cell('runs', 'none').disabled).toBe(false)
    expect(cell('reports', 'write').disabled).toBe(false)
  })

  it('says why a cell is disabled in a tooltip', async () => {
    mount({})
    fireEvent.mouseEnter(cell('runs', 'write').closest('span.rp-scope-cell')!)
    expect(await screen.findByText('scopes.reason.machine')).toBeTruthy()
    fireEvent.mouseEnter(cell('predictions', 'write').closest('span.rp-scope-cell')!)
    await waitFor(() => expect(screen.getByText('scopes.reason.noWrite')).toBeTruthy())
  })

  it('names each resource with a one-line description', () => {
    mount({})
    expect(screen.getByText('scopes.resource.reports')).toBeTruthy()
    expect(screen.getByText('scopes.resourceHint.reports')).toBeTruthy()
  })
})
