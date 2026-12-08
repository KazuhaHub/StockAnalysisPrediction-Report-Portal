import { describe, it, expect, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import RowExpandChevron from './RowExpandChevron'

describe('RowExpandChevron', () => {
  it('reports its state, toggles without letting the row see the click', () => {
    const onToggle = vi.fn()
    const row = vi.fn()
    const { rerender } = render(
      <div onClick={row}>
        <RowExpandChevron open={false} label="Open record" onToggle={onToggle} />
      </div>,
    )
    const b = screen.getByRole('button', { name: 'Open record' })
    expect(b.getAttribute('aria-expanded')).toBe('false')
    expect(b.classList.contains('is-open')).toBe(false)
    fireEvent.click(b)
    expect(onToggle).toHaveBeenCalledTimes(1)
    expect(row).not.toHaveBeenCalled()
    rerender(<RowExpandChevron open label="Open record" onToggle={onToggle} />)
    expect(screen.getByRole('button').getAttribute('aria-expanded')).toBe('true')
    expect(screen.getByRole('button').classList.contains('is-open')).toBe(true)
  })
})
