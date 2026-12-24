import { useEffect, useRef, type RefObject } from 'react'
import { useOptionalPrefs } from '../prefs'
import { useSiteEffect } from '../lib/siteEffects'
import { COLUMN, createSnowScene, dunes, pushSnow, stepSnow, touchesSnow, type SnowScene } from '../lib/snowScene'

// The Christmas site effect: snow falls behind the page and settles on `target`, where a passing pointer
// rolls it into snowballs. Put it first inside an element with the `rp-snow-host` class. Flakes fall
// behind the page; the drift and the snowballs lie in front of it and can bury a title, but never take a
// click.

const FRAME_MS = 1000 / 30

interface Palette {
  flake: string
  snow: string
  /** Grains of shade. The drift is shaded by grain alone, denser away from the light. */
  grain: string
  edge: string
}
const LIGHT: Palette = { flake: 'rgba(112,160,222,0.72)', snow: '#ffffff', grain: '150,184,232', edge: 'rgba(150,184,232,0.4)' }
const DARK: Palette = { flake: 'rgba(214,230,250,0.6)', snow: '#e6eefa', grain: '104,138,190', edge: 'rgba(255,255,255,0.3)' }

/** Repeatable noise, so the grain is the same on every visit. */
const noise = (n: number) => {
  const v = Math.sin(n * 127.1) * 43758.5453
  return v - Math.floor(v)
}

const TILE = 240

/** A tile of fine grains, drawn at the screen's own resolution. */
function grainPattern(ctx: CanvasRenderingContext2D, colour: string, ratio: number): CanvasPattern | null {
  const tile = document.createElement('canvas')
  tile.width = tile.height = Math.round(TILE * ratio)
  const g = tile.getContext('2d')
  if (!g) return null
  g.scale(ratio, ratio)
  for (let i = 0; i < 26000; i++) {
    g.fillStyle = `rgba(${colour},${0.1 + 0.3 * noise(i + 0.7)})`
    g.fillRect(noise(i) * TILE, noise(i + 0.3) * TILE, 0.8, 0.8)
  }
  const pattern = ctx.createPattern(tile, 'repeat')
  pattern?.setTransform(new DOMMatrix().scale(1 / ratio))
  return pattern
}

function drawFlakes(ctx: CanvasRenderingContext2D, s: SnowScene, p: Palette): void {
  ctx.clearRect(0, 0, s.width, s.height)
  ctx.strokeStyle = p.flake
  ctx.lineCap = 'round'
  for (const f of s.flakes) {
    const tilt = Math.sin(f.phase) * 0.9
    const half = f.size * 0.6
    ctx.lineWidth = f.size * 1.25
    ctx.beginPath()
    ctx.moveTo(f.x - Math.cos(tilt) * half, f.y - Math.sin(tilt) * half)
    ctx.lineTo(f.x + Math.cos(tilt) * half, f.y + Math.sin(tilt) * half)
    ctx.stroke()
  }
}

function drawDrift(ctx: CanvasRenderingContext2D, s: SnowScene, p: Palette, grain: CanvasPattern | null): void {
  const { shelf, pile } = s
  const xAt = (i: number) => shelf.x + (i + 0.5) * COLUMN
  // Deep snow hangs a little over the edge it lies on, unevenly.
  const foot = (i: number) => shelf.y + Math.min(1, pile[i] / 8) * (2.5 + 1.5 * Math.sin(i / 12))
  // The area from `share` of the way down the snow (0 is the surface) to its foot.
  const below = (share: (i: number) => number) => {
    const path = new Path2D()
    for (let i = 0; i < pile.length; i++) path.lineTo(xAt(i), shelf.y - pile[i] * (1 - share(i)))
    for (let i = pile.length - 1; i >= 0; i--) path.lineTo(xAt(i), foot(i))
    path.closePath()
    return path
  }
  ctx.fillStyle = p.snow
  ctx.fill(below(() => 0))
  if (grain) {
    // Light comes from the left: slopes facing it stay white further down than those facing away.
    const lit = new Float32Array(pile.length)
    const span = 14
    for (let i = 0; i < pile.length; i++) {
      const rise = pile[Math.min(pile.length - 1, i + span)] - pile[Math.max(0, i - span)]
      lit[i] = 0.5 + 0.5 * Math.tanh(rise / 7)
    }
    // Each layer starts deeper than the last, so the shade thickens grain by grain over a faint tint.
    for (const layer of [0.08, 0.25, 0.42, 0.6, 0.8]) {
      const area = below((i) => Math.min(0.97, layer * (0.15 + 1.35 * lit[i])))
      ctx.fillStyle = `rgba(${p.grain},0.06)`
      ctx.fill(area)
      ctx.fillStyle = grain
      ctx.globalAlpha = 0.6
      ctx.fill(area)
      ctx.globalAlpha = 1
    }
  }
  ctx.strokeStyle = p.edge
  ctx.lineWidth = 0.75
  ctx.beginPath()
  for (let i = 0; i < pile.length; i++) ctx.lineTo(xAt(i), shelf.y - pile[i])
  ctx.stroke()
}

function drawBalls(ctx: CanvasRenderingContext2D, s: SnowScene, p: Palette, grain: CanvasPattern | null): void {
  // A ball going into another is drawn behind it.
  for (const b of [...s.balls].sort((a, z) => a.r - z.r)) {
    ctx.save()
    ctx.globalAlpha = Math.max(0, b.alpha)
    // A ball that was run into gives sideways and springs back, standing on the same spot.
    const give = 0.13 * b.hit * Math.exp(-5 * b.hitAge) * Math.sin(15 * b.hitAge)
    ctx.translate(b.x, b.y + b.r)
    ctx.scale(1 - give, 1 + give)
    ctx.translate(0, -b.r)
    const disc = new Path2D()
    disc.arc(0, 0, b.r, 0, Math.PI * 2)
    ctx.fillStyle = p.snow
    ctx.fill(disc)
    const shade = ctx.createRadialGradient(-b.r * 0.35, -b.r * 0.4, b.r * 0.2, -b.r * 0.1, -b.r * 0.1, b.r * 1.15)
    shade.addColorStop(0, `rgba(${p.grain},0)`)
    shade.addColorStop(1, `rgba(${p.grain},0.55)`)
    ctx.fillStyle = shade
    ctx.fill(disc)
    ctx.strokeStyle = p.edge
    ctx.stroke(disc)
    // The grain turns with the ball, so it is seen to roll rather than slide.
    if (grain) {
      ctx.rotate(b.angle)
      ctx.fillStyle = grain
      ctx.fill(disc)
      ctx.beginPath()
      ctx.arc(b.r * 0.3, b.r * 0.25, b.r * 0.55, 0, Math.PI * 2)
      ctx.fill()
    }
    ctx.restore()
  }
}

function SnowCanvas({ target }: { target: RefObject<HTMLElement | null> }) {
  const dark = !!useOptionalPrefs()?.dark
  const ref = useRef<HTMLCanvasElement>(null)
  const frontRef = useRef<HTMLCanvasElement>(null)
  const palette = useRef(LIGHT)
  const grain = useRef<CanvasPattern | null>(null)
  const redraw = useRef<() => void>(() => {})

  useEffect(() => {
    palette.current = dark ? DARK : LIGHT
    grain.current = null
    redraw.current()
  }, [dark])

  useEffect(() => {
    const canvas = ref.current
    const host = canvas?.parentElement
    const el = target.current
    const ctx = canvas?.getContext('2d')
    const front = frontRef.current
    const frontCtx = front?.getContext('2d')
    if (!canvas || !host || !el || !ctx || !front || !frontCtx) return

    let scene: SnowScene | null = null
    let frame = 0
    let last = 0
    let onScreen = true
    let ratio = 1
    const still = window.matchMedia('(prefers-reduced-motion: reduce)')

    redraw.current = () => {
      if (!scene) return
      grain.current ??= grainPattern(frontCtx, palette.current.grain, ratio)
      drawFlakes(ctx, scene, palette.current)
      frontCtx.clearRect(0, 0, scene.width, scene.height)
      drawDrift(frontCtx, scene, palette.current, grain.current)
      drawBalls(frontCtx, scene, palette.current, grain.current)
    }

    // Both canvases cover the first screen of the page, from the page's own top-left corner, and scrolls
    // away with it.
    const measure = () => {
      const width = document.documentElement.clientWidth
      const height = window.innerHeight
      const hostBox = host.getBoundingClientRect()
      const box = el.getBoundingClientRect()
      const top = hostBox.top + window.scrollY
      for (const c of [canvas, front]) {
        c.style.left = `${-hostBox.left}px`
        c.style.top = `${-top}px`
      }
      const shelf = {
        x: box.left,
        y: box.top + window.scrollY,
        w: box.width,
      }
      const sharp = Math.min(window.devicePixelRatio || 1, 2)
      if (!scene || scene.width !== width || scene.height !== height || ratio !== sharp) {
        if (ratio !== sharp) grain.current = null
        ratio = sharp
        for (const [c, g] of [[canvas, ctx], [front, frontCtx]] as const) {
          c.width = Math.round(width * ratio)
          c.height = Math.round(height * ratio)
          c.style.width = `${width}px`
          c.style.height = `${height}px`
          g.setTransform(ratio, 0, 0, ratio, 0, 0)
        }
      }
      if (!scene || scene.width !== width || scene.shelf.w !== shelf.w) {
        const settled = scene?.shelf.w === shelf.w ? scene.pile : null
        scene = createSnowScene({ width, height, shelf })
        if (settled) scene.pile = settled
      } else {
        // A phone's address bar changes the height while scrolling: the snow carries on as it was.
        scene.height = height
        // Something above moved the target (an announcement opened): the snow moves with it.
        for (const b of scene.balls) {
          b.x += shelf.x - scene.shelf.x
          b.y += shelf.y - scene.shelf.y
        }
        // How deep it may get depends on the room above it.
        if (shelf.y !== scene.shelf.y) scene.cap = dunes(shelf)
        scene.shelf = shelf
      }
      redraw.current()
    }

    const tick = (now: number) => {
      frame = requestAnimationFrame(tick)
      // Falling snow needs few frames; a ball under the pointer has to keep up with it.
      if (!scene?.balls.length && now - last < FRAME_MS - 2) return
      // No observer reports that the target only moved, as when a banner above it opens or closes.
      if (scene) {
        const box = el.getBoundingClientRect()
        const moved = Math.abs(box.top + window.scrollY - scene.shelf.y) + Math.abs(box.left - scene.shelf.x)
        if (moved > 0.5) measure()
      }
      if (scene) stepSnow(scene, (now - last) / 1000)
      last = now
      redraw.current()
    }
    // Nothing runs while the snow cannot be seen, or for a reader who asked for less motion: they get
    // the settled snow as a still picture.
    const update = () => {
      cancelAnimationFrame(frame)
      if (still.matches || document.hidden || !onScreen) return
      last = performance.now()
      frame = requestAnimationFrame(tick)
    }

    // Listened for on the window: the canvas lies behind the page and takes no events of its own.
    let from: number | null = null
    const onPointer = (e: PointerEvent) => {
      if (!scene || still.matches) return
      const touching = touchesSnow(scene, e.clientX, e.clientY + window.scrollY)
      if (touching && from !== null) pushSnow(scene, from, e.clientX)
      from = touching ? e.clientX : null
    }

    // A new touch, or a mouse coming back into the window, starts a new push: the snow between stays.
    const onBreak = () => { from = null }

    const sizes = new ResizeObserver(measure)
    sizes.observe(el)
    sizes.observe(host)
    const seen = new IntersectionObserver(([entry]) => {
      onScreen = entry.isIntersecting
      update()
    })
    seen.observe(canvas)
    window.addEventListener('resize', measure)
    window.addEventListener('pointermove', onPointer, { passive: true })
    window.addEventListener('pointerdown', onBreak, { passive: true })
    document.documentElement.addEventListener('pointerleave', onBreak)
    document.addEventListener('visibilitychange', update)
    still.addEventListener('change', update)
    measure()
    update()
    return () => {
      cancelAnimationFrame(frame)
      sizes.disconnect()
      seen.disconnect()
      window.removeEventListener('resize', measure)
      window.removeEventListener('pointermove', onPointer)
      window.removeEventListener('pointerdown', onBreak)
      document.documentElement.removeEventListener('pointerleave', onBreak)
      document.removeEventListener('visibilitychange', update)
      still.removeEventListener('change', update)
      redraw.current = () => {}
    }
  }, [target])

  return (
    <>
      <canvas ref={ref} className="rp-snow" aria-hidden="true" />
      <canvas ref={frontRef} className="rp-snow-front" aria-hidden="true" />
    </>
  )
}

export default function HolidaySnow({ target }: { target: RefObject<HTMLElement | null> }) {
  return useSiteEffect() === 'christmas' ? <SnowCanvas target={target} /> : null
}
