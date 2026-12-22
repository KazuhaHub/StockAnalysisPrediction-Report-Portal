import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { mockNarrowViewport } from '../test/narrow'
import SideDrawer from './SideDrawer'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))

const width = () => (document.querySelector('.ant-drawer-content-wrapper') as HTMLElement).style.width

describe('SideDrawer', () => {
  const view = mockNarrowViewport(false)

  it('keeps its own width and the close cross on a wide window', () => {
    render(<SideDrawer open title="Tasks" size={420} />)
    expect(width()).toBe('420px')
    expect(screen.queryByLabelText('common.back')).toBeNull()
  })

  it('fills a narrow window, with a back arrow that closes it', () => {
    view.set(true)
    const onClose = vi.fn()
    render(<SideDrawer open title="Tasks" size={420} onClose={onClose} />)
    expect(width()).toBe('100%')
    fireEvent.click(screen.getByLabelText('common.back'))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('follows the window while it is open', () => {
    render(<SideDrawer open title="Tasks" size={420} />)
    act(() => view.set(true))
    expect(width()).toBe('100%')
  })
})

// A right-hand drawer with a fixed width leaves a strip of the page beside it on a narrow window while
// another fills the screen, so moving between two of them jumps. All of them go through SideDrawer;
// antd's Drawer is used directly only for a bottom sheet or the left navigation.
describe('right-hand drawers', () => {
  const root = resolve(__dirname, '..')
  const sources = (dir: string): string[] =>
    readdirSync(dir).flatMap((name) => {
      const path = join(dir, name)
      if (statSync(path).isDirectory()) return sources(path)
      return /\.tsx$/.test(name) && !/\.test\.tsx$/.test(name) ? [path] : []
    })

  it('all use SideDrawer', () => {
    const direct = sources(root)
      .filter((path) => !path.endsWith('SideDrawer.tsx'))
      .flatMap((path) =>
        readFileSync(path, 'utf8')
          .split(/<Drawer(?=[\s>])/)
          .slice(1)
          .filter((props) => !/^[^<]*?placement="(bottom|left)"/.test(props))
          .map(() => relative(root, path)),
      )
    expect(direct).toEqual([])
  })
})
