import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import RequireMcp from './RequireMcp'

const auth = vi.hoisted(() => ({ value: { mcpAvailable: true } }))
vi.mock('../auth', () => ({ useAuth: () => auth.value }))

const mount = () => render(
  <MemoryRouter initialEntries={['/connect']}>
    <Routes>
      <Route path="/" element={<div>home</div>} />
      <Route path="/connect" element={<RequireMcp><div>connect page</div></RequireMcp>} />
    </Routes>
  </MemoryRouter>,
)

describe('RequireMcp', () => {
  afterEach(cleanup)

  it('shows the page where MCP is available', () => {
    auth.value = { mcpAvailable: true }
    mount()
    expect(screen.getByText('connect page')).toBeTruthy()
  })

  it('leads home, like an unknown route, where it is not', () => {
    auth.value = { mcpAvailable: false }
    mount()
    expect(screen.getByText('home')).toBeTruthy()
    expect(screen.queryByText('connect page')).toBeNull()
  })
})
