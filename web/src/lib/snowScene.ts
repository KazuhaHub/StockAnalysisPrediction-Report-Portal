// The holiday snow behind the home page and the sign-in page, as plain numbers: flakes fall, settle on
// a shelf (the top edge of the search box or the sign-in card). A pointer passing through the settled
// snow pushes it along: it gathers into a snowball and leaves the shelf bare behind it. HolidaySnow
// draws it.

/** The element snow settles on, in canvas coordinates. */
export interface Shelf {
  x: number
  y: number
  w: number
}

interface Flake {
  x: number
  y: number
  vx: number
  vy: number
  size: number
  phase: number
}

interface Ball {
  x: number
  y: number
  r: number
  angle: number
  /** Direction of the last push: 1 to the right, -1 to the left. */
  dir: number
  vy: number
  /** Seconds since it was last pushed; one left alone melts. */
  idle: number
  /** Past the end of the shelf: dropping and fading out. */
  falling: boolean
  alpha: number
  /** Set while this ball is being taken up by a larger one. `t` runs from 0 to 1. */
  merge?: { into: Ball; t: number; r: number; dx: number }
  /** How hard the last ball ran into this one (0 to 1), and the seconds since: it gives, then settles. */
  hit: number
  hitAge: number
}

export interface SnowScene {
  width: number
  height: number
  shelf: Shelf
  flakes: Flake[]
  /** Depth of the settled snow, one entry per COLUMN pixels of the shelf. */
  pile: Float32Array
  /** The most each column holds: a line of dunes. */
  cap: Float32Array
  balls: Ball[]
  random: () => number
}

/** Width of one pile column, in CSS pixels. */
export const COLUMN = 2
/** The deepest the snow gets, given room above the shelf. Deep enough to bury a title standing there. */
const MAX_DEPTH = 72
/** How long bare ground takes to fill up, in seconds. */
const FILL_TIME = 200
/** The share of the cap already on the ground at the start. */
const FIRST_SNOW = 0.24
/** The steepest a drift stands, in pixels per column, before it slumps. */
const REPOSE = 2.6
const BALL_MIN = 3.5
/** The share of the pushed snow's area that ends up in the ball: snow packs as it rolls. */
const PACKING = 0.25
/** What a push leaves on the shelf. */
const SWEPT_DEPTH = 0.4
/** How long a ball rests before it melts, in seconds. */
const REST = 6
/** How long one ball takes to sink into another, in seconds. */
const MERGE_TIME = 0.55
/** Longest step simulated at once: a tab coming back from the background continues, never jumps. */
const MAX_STEP = 0.05

/** The dunes the snow builds towards: uneven along the shelf and rounded off at both ends. */
export function dunes(shelf: Shelf): Float32Array {
  // Room between the shelf and the top of the page, less the page header.
  const depth = Math.max(12, Math.min(MAX_DEPTH, (shelf.y - 64) * 0.65))
  const shoulder = Math.max(1, Math.min(100, shelf.w * 0.22))
  return Float32Array.from({ length: Math.max(1, Math.floor(shelf.w / COLUMN)) }, (_, i) => {
    const at = (i + 0.5) * COLUMN
    const t = Math.min(1, Math.max(0, Math.min(at, shelf.w - at)) / shoulder)
    const wave = 0.72 + 0.17 * Math.sin(at / 72 + 3.4) + 0.11 * Math.sin(at / 170 + 4.4)
    return depth * wave * Math.sqrt(1 - (1 - t) * (1 - t))
  })
}

export function createSnowScene(o: { width: number; height: number; shelf: Shelf; random?: () => number }): SnowScene {
  const random = o.random ?? Math.random
  const count = Math.max(40, Math.min(260, Math.round((o.width * o.height) / 5200)))
  const cap = dunes(o.shelf)
  const flakes = Array.from({ length: count }, () => {
    const f = newFlake(o.width, random)
    f.y = random() * o.height
    return f
  })
  return { width: o.width, height: o.height, shelf: o.shelf, flakes, pile: cap.map((c) => c * FIRST_SNOW), cap, balls: [], random }
}

function newFlake(width: number, random: () => number): Flake {
  const near = random() // nearer flakes are larger and faster
  return {
    x: random() * width,
    y: -8 - random() * 40,
    vx: -5 + random() * 10,
    vy: 26 + near * 34,
    size: 1.1 + near * 1.5,
    phase: random() * Math.PI * 2,
  }
}

function settle(s: SnowScene, x: number, size: number): void {
  const centre = Math.floor((x - s.shelf.x) / COLUMN)
  for (let d = -14; d <= 14; d++) {
    const i = centre + d
    if (i < 0 || i >= s.pile.length) continue
    s.pile[i] = Math.min(s.cap[i], s.pile[i] + size * 0.3 * Math.exp((-d * d) / 60))
  }
}

export function stepSnow(s: SnowScene, seconds: number): void {
  const dt = Math.max(0, Math.min(seconds, MAX_STEP))
  const { shelf, pile, cap } = s
  for (let n = 0; n < s.flakes.length; n++) {
    const f = s.flakes[n]
    const before = f.y
    f.phase += dt * 1.3
    f.x += (f.vx + Math.sin(f.phase) * 9) * dt
    f.y += f.vy * dt
    if (f.x < -10) f.x = s.width + 10
    else if (f.x > s.width + 10) f.x = -10
    const i = Math.floor((f.x - shelf.x) / COLUMN)
    if (i >= 0 && i < pile.length) {
      const surface = shelf.y - pile[i]
      if (before <= surface && f.y > surface) {
        settle(s, f.x, f.size)
        s.flakes[n] = newFlake(s.width, s.random)
        continue
      }
    }
    if (f.y > s.height + 8) s.flakes[n] = newFlake(s.width, s.random)
  }

  // Finer snow than the flakes drawn: the drift keeps building between them, in the shape of the dunes.
  for (let i = 0; i < pile.length; i++) pile[i] = Math.min(cap[i], pile[i] + (cap[i] * dt) / FILL_TIME)
  // Steep edges slump, and small bumps smooth out.
  const ease = Math.min(0.2, dt * 3)
  for (let i = 1; i < pile.length; i++) {
    const slope = pile[i] - pile[i - 1]
    const over = Math.abs(slope) > REPOSE ? (slope - Math.sign(slope) * REPOSE) * 0.25 : 0
    const move = over + (slope - (cap[i] - cap[i - 1]) * (pile[i] / (cap[i] || 1))) * ease * 0.5
    pile[i] = Math.min(cap[i], Math.max(0, pile[i] - move))
    pile[i - 1] = Math.min(cap[i - 1], Math.max(0, pile[i - 1] + move))
  }

  for (const b of s.balls) {
    b.hitAge += dt
    if (b.merge) {
      sink(s, b, b.merge, dt)
    } else if (b.falling) {
      b.vy += 520 * dt
      b.x += b.dir * 50 * dt
      b.y += b.vy * dt
      b.angle += (b.dir * 50 * dt) / b.r
      b.alpha -= dt * 1.3
    } else {
      b.idle += dt
      if (b.idle > REST) {
        b.alpha -= dt * 0.5
        b.r = Math.max(1, b.r * (1 - dt * 0.4))
        b.y = shelf.y - b.r
      }
    }
  }
  s.balls = s.balls.filter((b) => b.alpha > 0 && !(b.merge && b.merge.t >= 1))
}

const smooth = (t: number) => t * t * (3 - 2 * t)

/** One frame of a ball going into a larger one: it slides in while its snow passes over, area for area. */
function sink(s: SnowScene, b: Ball, m: NonNullable<Ball['merge']>, dt: number): void {
  const before = smooth(m.t)
  m.t = Math.min(1, m.t + dt / MERGE_TIME)
  const done = smooth(m.t)
  const into = m.into
  into.r = Math.sqrt(into.r * into.r + m.r * m.r * (done - before))
  if (!into.falling) into.y = s.shelf.y - into.r
  b.r = Math.max(1, m.r * Math.sqrt(1 - done))
  const x = into.x + m.dx * (1 - done)
  b.angle += (x - b.x) / m.r
  b.x = x
  b.y = (into.falling ? into.y + into.r : s.shelf.y) - b.r - (into.r - b.r) * done
  b.alpha = into.alpha
}

/** Two balls touch: the larger takes up the smaller. Returns the larger. */
function join(s: SnowScene, a: Ball, b: Ball): Ball {
  const [into, small] = a.r >= b.r ? [a, b] : [b, a]
  // Balls still going into the smaller one go into the larger instead, from where they are.
  for (const other of s.balls) {
    if (other.merge?.into !== small) continue
    other.merge.into = into
    other.merge.dx = (other.x - into.x) / Math.max(0.05, 1 - smooth(other.merge.t))
  }
  small.merge = { into, t: 0, r: small.r, dx: small.x - into.x }
  into.hit = Math.min(1, small.r / into.r)
  into.hitAge = 0
  into.idle = 0
  into.alpha = 1
  return into
}

/** Takes the snow between two points off the shelf and returns the area removed. */
function sweep(s: SnowScene, from: number, to: number): number {
  const { shelf, pile } = s
  const lo = Math.max(0, Math.floor((Math.min(from, to) - shelf.x) / COLUMN))
  const hi = Math.min(pile.length - 1, Math.floor((Math.max(from, to) - shelf.x) / COLUMN))
  let taken = 0
  for (let i = lo; i <= hi; i++) {
    const left = Math.min(pile[i], SWEPT_DEPTH)
    taken += (pile[i] - left) * COLUMN
    pile[i] = left
  }
  return taken
}

/** The pointer moved along the shelf from one x to another: whatever snow lay between goes with it. */
export function pushSnow(s: SnowScene, from: number, to: number): void {
  if (from === to) return
  const { shelf } = s
  const dir = to > from ? 1 : -1
  // The balls the pointer reached: the largest is pushed, and takes up the others.
  const reached = (b: Ball) => !b.falling && (b.x - from) * dir > -b.r * 0.5 && (b.x - to) * dir < b.r
  const met = s.balls.filter((b) => !b.merge && reached(b))
  let taken = sweep(s, from, to)
  // Behind a ball that is merging, the pointer pushes the one it is going into.
  const known = met.length
    ? met.reduce((a, b) => join(s, a, b))
    : s.balls.find((b) => b.merge && !b.merge.into.falling && reached(b))?.merge?.into
  if (!known && taken < 1) return
  const ball: Ball = known ?? { x: from, y: shelf.y, r: BALL_MIN, angle: 0, dir, vy: 0, idle: 0, falling: false, alpha: 1, hit: 0, hitAge: 0 }
  if (!known) s.balls.push(ball)

  // It rolls just ahead of the pointer, over the snow in front of it.
  // A pointer that comes down inside a large ball does not throw it: the ball catches up over a few moves.
  const ahead = Math.max(0, (to + dir * ball.r - ball.x) * dir)
  const x = ball.x + dir * (known ? Math.min(ahead, Math.abs(to - from) + ahead * 0.3) : ahead)
  taken += sweep(s, to, x)
  ball.r = Math.sqrt(ball.r * ball.r + (taken * PACKING) / Math.PI)
  ball.angle += (x - ball.x) / ball.r
  ball.x = x
  ball.y = shelf.y - ball.r
  ball.dir = dir
  ball.idle = 0
  ball.alpha = 1
  if (x < shelf.x || x > shelf.x + shelf.w) {
    ball.falling = true
    return
  }
  let last = ball
  for (const other of s.balls) {
    if (other === last || other.merge || other.falling) continue
    if (Math.hypot(other.x - last.x, other.y - last.y) < other.r + last.r) last = join(s, last, other)
  }
}

/** Whether a pointer at this point is in the snow: in the drift, in a ball, or just over either. */
export function touchesSnow(s: SnowScene, x: number, y: number): boolean {
  const { shelf, pile } = s
  const above = shelf.y - y
  if (above < -14) return false
  if (s.balls.some((b) => !b.falling && Math.hypot(b.x - x, b.y - y) < b.r + 8)) return true
  return above < (pile[Math.floor((x - shelf.x) / COLUMN)] ?? 0) + 14
}
