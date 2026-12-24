import { describe, expect, it } from 'vitest'
import { COLUMN, createSnowScene, pushSnow, stepSnow, touchesSnow, type SnowScene } from './snowScene'

// A repeatable random source, so a run that passes keeps passing.
function seeded(seed = 7) {
  let s = seed
  return () => {
    s = (s * 16807) % 2147483647
    return s / 2147483647
  }
}

const shelf = { x: 200, y: 160, w: 400 }
const scene = () => createSnowScene({ width: 800, height: 600, shelf, random: seeded() })
const run = (s: SnowScene, seconds: number, each?: () => void) => {
  for (let t = 0; t < seconds; t += 1 / 30) {
    stepSnow(s, 1 / 30)
    each?.()
  }
}
const mean = (s: SnowScene) => s.pile.reduce((a, b) => a + b, 0) / s.pile.length

describe('snow scene', () => {
  it('starts with some snow already settled, so a short visit sees it', () => {
    expect(mean(scene())).toBeGreaterThan(1)
  })

  it('piles up where flakes land and never above the cap', () => {
    const s = scene()
    const before = mean(s)
    run(s, 10, () => {
      s.pile.forEach((h, i) => expect(h).toBeLessThanOrEqual(s.cap[i] + 1e-4))
    })
    expect(mean(s)).toBeGreaterThan(before)
  })

  // A pointer drag in small moves, as the browser reports it.
  const drag = (s: SnowScene, from: number, to: number) => {
    const step = from < to ? 6 : -6
    for (let x = from; (to - x) * step > 0; x += step) pushSnow(s, x, x + step)
  }
  const between = (s: SnowScene, from: number, to: number) =>
    Array.from(s.pile.slice((from - shelf.x) / COLUMN, (to - shelf.x) / COLUMN))

  it('builds deep dunes if left alone, and stops at the cap', () => {
    const s = scene()
    run(s, 260)
    const top = Math.max(...s.pile)
    expect(top).toBeGreaterThan(45)
    expect(top).toBeLessThanOrEqual(72)
    // Dunes, not a slab: the crest stands clearly above the dips between the shoulders.
    expect(top - Math.min(...between(s, 300, 500))).toBeGreaterThan(8)
  })

  it('sets no limit on the ball: the more snow, the larger it gets', () => {
    const s = scene()
    run(s, 260)
    drag(s, 210, 400)
    const once = s.balls[0].r
    drag(s, 400, 540)
    expect(once).toBeGreaterThan(20)
    expect(s.balls[0].r).toBeGreaterThan(once)
  })

  it('counts a pointer in deep snow or in a ball as touching it, and one in the air as not', () => {
    const s = scene()
    expect(touchesSnow(s, 400, 120)).toBe(false)
    run(s, 260)
    expect(touchesSnow(s, 400, 125)).toBe(true)
    expect(touchesSnow(s, 400, 60)).toBe(false)
    expect(touchesSnow(s, 400, 200)).toBe(false)
  })

  it('makes no snowball by itself', () => {
    const s = scene()
    run(s, 120)
    expect(s.balls).toHaveLength(0)
  })

  it.each([['right', 300, 480], ['left', 480, 300]])('pushed to the %s, gathers into one growing ball and bares the shelf', (_d, from, to) => {
    const s = scene()
    const untouched = between(s, 540, 580)
    const half = (from + to) / 2
    drag(s, from, half)
    const early = s.balls[0].r
    drag(s, half, to)
    expect(s.balls).toHaveLength(1)
    expect(s.balls[0].r).toBeGreaterThan(early)
    expect(Math.abs(s.balls[0].x - to)).toBeLessThan(s.balls[0].r + 10)
    expect(Math.max(...between(s, 310, 470))).toBeLessThan(1)
    expect(between(s, 540, 580)).toEqual(untouched)
  })

  // Two balls resting apart on the shelf, the right one larger, with little snow left between them.
  const pair = () => {
    const s = scene()
    run(s, 120)
    drag(s, 380, 500)
    drag(s, 210, 300)
    expect(s.balls).toHaveLength(2)
    const [big, small] = [...s.balls].sort((a, b) => b.r - a.r)
    return { s, big, small }
  }
  /** Pushes the small ball until the two touch. */
  const meet = ({ s, small }: ReturnType<typeof pair>) => {
    for (let x = 300; x < 500 && !small.merge; x += 4) pushSnow(s, x, x + 4)
    expect(small.merge).toBeTruthy()
  }

  it('starts merging two balls when they touch, not when the pointer reaches the second', () => {
    const p = pair()
    meet(p)
    const gap = Math.hypot(p.big.x - p.small.x, p.big.y - p.small.y) - p.big.r - p.small.r
    expect(Math.abs(gap)).toBeLessThan(8)
    expect(p.small.merge!.into).toBe(p.big)
  })

  it('merges them over several frames without a jump in size or place', () => {
    const p = pair()
    meet(p)
    const { s, big, small } = p
    const area = big.r ** 2 + small.r ** 2
    const step = small.r + big.r
    let frames = 0
    while (s.balls.length > 1 && frames < 120) {
      const was = { r: big.r, small: small.r, x: small.x }
      stepSnow(s, 1 / 60)
      frames++
      expect(big.r).toBeGreaterThanOrEqual(was.r)
      expect(big.r - was.r).toBeLessThan(big.r * 0.05)
      expect(Math.abs(small.x - was.x)).toBeLessThan(step * 0.12)
    }
    expect(frames).toBeGreaterThan(20)
    expect(frames).toBeLessThan(60)
    // No snow is lost on the way.
    expect(big.r ** 2).toBeCloseTo(area, 0)
  })

  it('drops the ball off the end of the shelf', () => {
    const s = scene()
    drag(s, 400, 610)
    expect(s.balls[0].falling).toBe(true)
    run(s, 2)
    expect(s.balls).toHaveLength(0)
  })

  it('melts a ball left alone, and snow covers the bare shelf again', () => {
    const s = scene()
    drag(s, 300, 400)
    run(s, 3)
    expect(s.balls).toHaveLength(1)
    run(s, 30)
    expect(s.balls).toHaveLength(0)
    expect(Math.min(...between(s, 310, 390))).toBeGreaterThan(1)
  })

  it('keeps every flake inside the scene, also after a long pause between frames', () => {
    const s = scene()
    stepSnow(s, 30)
    run(s, 20)
    for (const f of s.flakes) {
      expect(f.x).toBeGreaterThanOrEqual(-20)
      expect(f.x).toBeLessThanOrEqual(820)
      expect(f.y).toBeLessThanOrEqual(610)
    }
  })

  it('draws fewer flakes on a phone', () => {
    const phone = createSnowScene({ width: 375, height: 700, shelf: { x: 12, y: 150, w: 350 }, random: seeded() })
    const desk = createSnowScene({ width: 1440, height: 900, shelf, random: seeded() })
    expect(phone.flakes.length).toBeLessThan(desk.flakes.length)
    expect(desk.flakes.length).toBeLessThanOrEqual(260)
  })
})
