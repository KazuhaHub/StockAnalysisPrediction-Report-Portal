import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useFoldingRows } from './useFoldingRows'

afterEach(() => vi.useRealTimers())

describe('useFoldingRows', () => {
  it('mounts a row closed, then opens it; folds it, then unmounts it', () => {
    vi.useFakeTimers()
    const { result } = renderHook(() => useFoldingRows<number>())
    act(() => result.current.toggle(true, 1))
    expect(result.current).toMatchObject({ wanted: [1], rendered: [1], open: [] })
    act(() => { vi.advanceTimersByTime(30) })
    expect(result.current.open).toEqual([1])
    act(() => result.current.toggle(false, 1))
    expect(result.current).toMatchObject({ wanted: [], rendered: [1], open: [] })
    act(() => { vi.advanceTimersByTime(450) })
    expect(result.current.rendered).toEqual([])
  })

  // The review case: a reopen tap while the row is still folding shut must keep its detail.
  it('keeps the detail of a row reopened while it was folding shut', () => {
    vi.useFakeTimers()
    const { result } = renderHook(() => useFoldingRows<number>())
    act(() => result.current.toggle(true, 1))
    act(() => { vi.advanceTimersByTime(30) })
    act(() => result.current.toggle(false, 1))
    act(() => { vi.advanceTimersByTime(200) })
    act(() => result.current.toggle(true, 1))
    act(() => { vi.advanceTimersByTime(1000) })
    expect(result.current).toMatchObject({ wanted: [1], rendered: [1], open: [1] })
  })
})
