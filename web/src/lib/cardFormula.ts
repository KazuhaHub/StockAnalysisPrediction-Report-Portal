// The restricted arithmetic of a home card item (ADR 0052 section 4), parsed into a tree and
// evaluated by walking it. Nothing is ever executed as code.
//
// internal/cardformula is the other implementation: the server validates a formula on save, the
// browser evaluates it (only the browser has the live price). Both run cardFormulaCases.json, so
// keep every rule here in step with formula.go — error codes and positions included.

export const FORMULA_MAX_LEN = 200
const MAX_DEPTH = 32
export const LIVE = 'live'

export type FormulaErrorCode =
  | 'empty'
  | 'too_long'
  | 'too_deep'
  | 'syntax'
  | 'unknown_key'
  | 'unknown_function'
  | 'arity'
  | 'text_in_arithmetic'

export interface FormulaError {
  code: FormulaErrorCode
  /** Offset in characters (UTF-16 units, the same as runes for everything a formula may contain). */
  pos: number
  /** The key or function the error names, when there is one. */
  subject?: string
}

type Node =
  | { kind: 'num'; num: number; pos: number }
  | { kind: 'ref'; key: string; pos: number }
  | { kind: 'neg'; arg: Node; pos: number }
  | { kind: 'op'; op: '+' | '-' | '*' | '/'; a: Node; b: Node; pos: number }
  | { kind: 'fn'; fn: string; args: Node[]; pos: number }

export interface Formula {
  root: Node
  /** Keys read, in first-appearance order, `live` included. */
  refs: string[]
  /** A single text, enum or date field, shown as is. */
  text: boolean
}

export type FormulaEnv = Record<string, number | string | undefined>

// Own keys only, as Go's maps: `constructor` or `__proto__` is neither a field nor a function.
const own = (o: object, k: string) => Object.prototype.hasOwnProperty.call(o, k)

const FUNCTIONS: Record<string, [number, number]> = { abs: [1, 1], min: [2, -1], max: [2, -1], round: [1, 2] }

export const isTextType = (t: string | undefined) => t === 'text' || t === 'enum' || t === 'date'

type Token = { kind: 'num' | 'id' | 'op' | 'end'; text: string; num: number; pos: number }

class Refusal {
  constructor(public error: FormulaError) {}
}
const refuse = (code: FormulaErrorCode, pos: number, subject?: string): never => {
  throw new Refusal({ code, pos, subject })
}

const isDigit = (c: string) => c >= '0' && c <= '9'
const isIdStart = (c: string) => (c >= 'a' && c <= 'z') || c === '_'

function tokenize(src: string): Token[] {
  const out: Token[] = []
  let i = 0
  while (i < src.length) {
    const c = src[i]
    if (c === ' ' || c === '\t') {
      i++
    } else if (isDigit(c)) {
      const start = i
      while (i < src.length && isDigit(src[i])) i++
      if (src[i] === '.') {
        i++
        if (i >= src.length || !isDigit(src[i])) refuse('syntax', start)
        while (i < src.length && isDigit(src[i])) i++
      }
      out.push({ kind: 'num', text: src.slice(start, i), num: Number(src.slice(start, i)), pos: start })
    } else if (isIdStart(c)) {
      const start = i
      while (i < src.length && (isIdStart(src[i]) || isDigit(src[i]))) i++
      out.push({ kind: 'id', text: src.slice(start, i), num: 0, pos: start })
    } else if ('+-*/(),'.includes(c)) {
      out.push({ kind: 'op', text: c, num: 0, pos: i })
      i++
    } else {
      refuse('syntax', i)
    }
  }
  out.push({ kind: 'end', text: '', num: 0, pos: src.length })
  return out
}

export function parseFormula(
  src: string,
  types: Record<string, string>,
): { ok: true; formula: Formula } | { ok: false; error: FormulaError } {
  try {
    if ([...src].length > FORMULA_MAX_LEN) refuse('too_long', 0)
    if (!src.replace(/[ \t]/g, '')) refuse('empty', 0)
    const toks = tokenize(src)
    let k = 0
    let depth = 0
    const peek = () => toks[k]
    const isOp = (s: string) => toks[k].kind === 'op' && toks[k].text === s
    const enter = () => {
      if (++depth > MAX_DEPTH) refuse('too_deep', 0)
    }
    const expr = (): Node => {
      let a = term()
      while (isOp('+') || isOp('-')) {
        const t = toks[k++]
        a = { kind: 'op', op: t.text as '+' | '-', a, b: term(), pos: t.pos }
      }
      return a
    }
    const term = (): Node => {
      let a = unary()
      while (isOp('*') || isOp('/')) {
        const t = toks[k++]
        a = { kind: 'op', op: t.text as '*' | '/', a, b: unary(), pos: t.pos }
      }
      return a
    }
    const unary = (): Node => {
      if (isOp('-')) {
        const t = toks[k++]
        enter()
        const arg = unary()
        depth--
        return { kind: 'neg', arg, pos: t.pos }
      }
      return primary()
    }
    const primary = (): Node => {
      const t = peek()
      if (t.kind === 'num') {
        k++
        return { kind: 'num', num: t.num, pos: t.pos }
      }
      if (t.kind === 'op' && t.text === '(') {
        k++
        enter()
        const e = expr()
        depth--
        if (!isOp(')')) refuse('syntax', peek().pos)
        k++
        return e
      }
      if (t.kind === 'id') {
        k++
        if (isOp('(')) {
          // Own keys only: an inherited name such as `constructor` is no function, as in Go.
          if (!own(FUNCTIONS, t.text)) refuse('unknown_function', t.pos, t.text)
          const ar = FUNCTIONS[t.text]
          k++
          enter()
          const args: Node[] = []
          for (;;) {
            args.push(expr())
            if (!isOp(',')) break
            k++
          }
          depth--
          if (!isOp(')')) refuse('syntax', peek().pos)
          k++
          if (args.length < ar[0] || (ar[1] >= 0 && args.length > ar[1])) refuse('arity', t.pos, t.text)
          return { kind: 'fn', fn: t.text, args, pos: t.pos }
        }
        if (t.text !== LIVE && !own(types, t.text)) refuse('unknown_key', t.pos, t.text)
        return { kind: 'ref', key: t.text, pos: t.pos }
      }
      return refuse('syntax', t.pos)
    }
    const root = expr()
    if (peek().kind !== 'end') refuse('syntax', peek().pos)
    const refs: string[] = []
    let textAt: Extract<Node, { kind: 'ref' }> | undefined
    const walk = (n: Node) => {
      if (n.kind === 'ref') {
        if (!refs.includes(n.key)) refs.push(n.key)
        if (n.key !== LIVE && isTextType(types[n.key]) && !textAt) textAt = n
      }
      if (n.kind === 'neg') walk(n.arg)
      if (n.kind === 'op') {
        walk(n.a)
        walk(n.b)
      }
      if (n.kind === 'fn') n.args.forEach(walk)
    }
    walk(root)
    if (textAt && root.kind !== 'ref') refuse('text_in_arithmetic', textAt.pos, textAt.key)
    return { ok: true, formula: { root, refs, text: !!textAt } }
  } catch (e) {
    if (e instanceof Refusal) return { ok: false, error: e.error }
    throw e
  }
}

/** Half away from zero (-2.5 -> -3), the rule formula.go uses — not Math.round's. */
function roundHalfAway(x: number, digits: number): number {
  const p = 10 ** digits
  return (x < 0 ? -1 : 1) * (Math.floor(Math.abs(x) * p + 0.5) / p)
}

function evalNode(n: Node, env: FormulaEnv): number | null {
  switch (n.kind) {
    case 'num':
      return n.num
    case 'ref': {
      const v = env[n.key]
      return typeof v === 'number' ? v : null
    }
    case 'neg': {
      const a = evalNode(n.arg, env)
      return a === null ? null : -a
    }
    case 'op': {
      const a = evalNode(n.a, env)
      if (a === null) return null
      const b = evalNode(n.b, env)
      if (b === null) return null
      if (n.op === '+') return a + b
      if (n.op === '-') return a - b
      if (n.op === '*') return a * b
      return b === 0 ? null : a / b
    }
    case 'fn': {
      const v: number[] = []
      for (const a of n.args) {
        const x = evalNode(a, env)
        if (x === null) return null
        v.push(x)
      }
      if (n.fn === 'abs') return Math.abs(v[0])
      if (n.fn === 'min') return Math.min(...v)
      if (n.fn === 'max') return Math.max(...v)
      return roundHalfAway(v[0], v.length === 2 ? Math.max(0, Math.min(10, Math.trunc(v[1]))) : 0)
    }
  }
}

/** The formula's value, or null when an operand is missing or a division is by zero. */
export function evalFormula(f: Formula, env: FormulaEnv): number | string | null {
  if (f.text) {
    const v = env[(f.root as Extract<Node, { kind: 'ref' }>).key]
    return typeof v === 'string' ? v : null
  }
  const n = evalNode(f.root, env)
  return n === null || !Number.isFinite(n) ? null : n
}
