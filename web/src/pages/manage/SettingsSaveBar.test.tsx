import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import SettingsSaveBar from './SettingsSaveBar'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))

describe('SettingsSaveBar', () => {
  it('renders nothing and reserves no space when clean', () => {
    const { container } = render(<SettingsSaveBar dirty={false} saving={false} onSave={vi.fn()} onDiscard={vi.fn()} />)
    expect(container.innerHTML).toBe('')
  })

  it('shows the summary with Discard and Save when dirty', () => {
    const onSave = vi.fn()
    const onDiscard = vi.fn()
    render(<SettingsSaveBar dirty saving={false} scope="Quotes" onSave={onSave} onDiscard={onDiscard} />)
    expect(screen.getByRole('status').textContent).toContain('Quotes')
    expect(screen.getByRole('status').textContent).toContain('manage.unsavedChanges')
    fireEvent.click(screen.getByRole('button', { name: /manage\.discard/ }))
    fireEvent.click(screen.getByRole('button', { name: /common\.save/ }))
    expect(onDiscard).toHaveBeenCalledTimes(1)
    expect(onSave).toHaveBeenCalledTimes(1)
  })

  it('disables Discard while saving', () => {
    render(<SettingsSaveBar dirty saving onSave={vi.fn()} onDiscard={vi.fn()} />)
    expect((screen.getByRole('button', { name: /manage\.discard/ }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('marks the body while shown so floating buttons can clear it', () => {
    const { rerender } = render(<SettingsSaveBar dirty saving={false} onSave={vi.fn()} onDiscard={vi.fn()} />)
    expect(document.body.classList.contains('rp-has-save-dock')).toBe(true)
    rerender(<SettingsSaveBar dirty={false} saving={false} onSave={vi.fn()} onDiscard={vi.fn()} />)
    expect(document.body.classList.contains('rp-has-save-dock')).toBe(false)
  })
})

// The bar is as wide as the page's scroll area, which cuts off whatever is drawn outside it. The shadow has to
// fit in the room left around the bar, or it ends in a hard line beside it.
describe('the save bar shadow', () => {
  const css = readFileSync(join(__dirname, '../../index.css'), 'utf8')
  const px = (rule: string, prop: string) => Number(rule.match(new RegExp(`${prop}:\\s*(-?\\d+)px`))?.[1] ?? NaN)

  it('fits between the bar and the edges of the scroll area', () => {
    const shadow = css.match(/\.rp-settings-save-bar \{[^}]*box-shadow: 0 (\d+)px (\d+)px (-?\d+)px /)
    expect(shadow).toBeTruthy()
    const [y, blur, spread] = shadow!.slice(1).map(Number)
    const body = css.match(/^\.rp-admin-page-body \{[^}]*\}/m)![0]
    expect(blur + spread).toBeLessThanOrEqual(px(body, 'padding-inline-start'))
    expect(blur + spread).toBeLessThanOrEqual(px(body, 'padding-inline-end'))
    // The room on the left is borrowed from the page's own padding: the content does not move.
    expect(px(body, 'margin-inline-start')).toBe(-px(body, 'padding-inline-start'))
    const dock = css.match(/^\.rp-settings-save-dock \{[^}]*\}/m)![0]
    expect(y + blur + spread).toBeLessThanOrEqual(px(dock, 'padding-bottom'))
  })
})
