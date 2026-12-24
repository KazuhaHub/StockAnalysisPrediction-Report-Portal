import { createRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from '@testing-library/react'
import { SITE_EFFECTS, SiteEffectContext, type SiteEffect } from '../lib/siteEffects'
import HolidayHat from './HolidayHat'
import HolidaySnow from './HolidaySnow'

const show = (effect: SiteEffect) => {
  const target = createRef<HTMLDivElement>()
  return render(
    <SiteEffectContext.Provider value={effect}>
      <HolidaySnow target={target} />
      <div ref={target} />
      <HolidayHat><i data-testid="logo" /></HolidayHat>
    </SiteEffectContext.Provider>,
  )
}

describe('the Christmas effect', () => {
  // jsdom has no canvas; the scene must cope with a browser that gives it no context.
  beforeEach(() => { vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null) })
  afterEach(() => { vi.restoreAllMocks() })

  it('shows the snow and the hat as decoration nothing can read', () => {
    const { container, getByTestId } = show('christmas')
    const layers = [...container.querySelectorAll('canvas, .rp-hat')]
    expect(layers).toHaveLength(3)
    for (const l of layers) expect(l.getAttribute('aria-hidden')).toBe('true')
    expect(getByTestId('logo')).toBeTruthy()
  })

  it.each(SITE_EFFECTS.filter((e) => e !== 'christmas'))('shows neither while the effect is %s', (effect) => {
    const { container, getByTestId } = show(effect)
    expect(container.querySelector('canvas, .rp-hat')).toBeNull()
    expect(getByTestId('logo')).toBeTruthy()
  })
})

describe('the running snow', () => {
  // Just enough of a canvas for the scene to run; what it draws is checked by eye.
  const context = new Proxy({}, {
    get: (_, key) => (key === 'createPattern' ? () => null : () => ({ addColorStop: () => {} })),
    set: () => true,
  }) as CanvasRenderingContext2D
  let frames: FrameRequestCallback[] = []
  let top = 200
  const tick = () => {
    const now = performance.now() + 100
    const due = frames
    frames = []
    due.forEach((f) => f(now))
  }

  beforeEach(() => {
    frames = []
    top = 200
    vi.stubGlobal('IntersectionObserver', class { observe() {} disconnect() {} })
    vi.stubGlobal('Path2D', class { lineTo() {} closePath() {} arc() {} })
    vi.stubGlobal('requestAnimationFrame', (f: FrameRequestCallback) => frames.push(f))
    vi.stubGlobal('cancelAnimationFrame', () => { frames = [] })
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as never)
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(() => new DOMRect(100, top, 400, 40))
  })
  afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

  it('follows a target that only moved, which no observer reports', () => {
    const { container } = show('christmas')
    const drift = container.querySelector<HTMLElement>('.rp-snow-front')!
    expect(drift.style.top).toBe('-200px')
    top = 260
    tick()
    expect(drift.style.top).toBe('-260px')
  })

  it('leaves nothing running once it is gone', () => {
    const { unmount } = show('christmas')
    expect(frames).toHaveLength(1)
    const removed = vi.spyOn(window, 'removeEventListener')
    unmount()
    expect(frames).toHaveLength(0)
    expect(removed.mock.calls.map(([type]) => type)).toEqual(expect.arrayContaining(['pointermove', 'pointerdown', 'resize']))
  })
})
