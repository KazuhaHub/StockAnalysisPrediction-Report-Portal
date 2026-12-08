import { describe, it, expect } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { Tag } from 'antd'
import TagOverflow from './TagOverflow'

const tags = (n: number) => Array.from({ length: n }, (_, i) => <Tag key={i}>{`v${i}`}</Tag>)

describe('TagOverflow', () => {
  it('shows every tag when at most one would be folded', () => {
    render(<TagOverflow max={3}>{tags(4)}</TagOverflow>)
    expect(screen.getAllByText(/^v\d$/)).toHaveLength(4)
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('folds the rest behind a +N control that unfolds and folds them again', () => {
    render(<TagOverflow max={3}>{tags(8)}</TagOverflow>)
    expect(screen.getAllByText(/^v\d$/)).toHaveLength(3)
    const more = screen.getByRole('button', { name: /common\.showAllCount/ })
    expect(more.textContent).toBe('+5')
    expect(more.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(more)
    expect(screen.getAllByText(/^v\d$/)).toHaveLength(8)
    const less = screen.getByRole('button', { name: /common\.showLess/ })
    expect(less.getAttribute('aria-expanded')).toBe('true')
    fireEvent.click(less)
    expect(screen.getAllByText(/^v\d$/)).toHaveLength(3)
  })
})

// antd 6 tags carry no trailing margin, so a row of them needs a column gap of its own.
describe('tag rows', () => {
  it('never zeroes the column gap of a flex row', () => {
    const css = readFileSync(join(__dirname, '..', 'index.css'), 'utf8')
    expect(css).not.toMatch(/gap:\s*\d+px\s+0\s*;/)
  })
})
