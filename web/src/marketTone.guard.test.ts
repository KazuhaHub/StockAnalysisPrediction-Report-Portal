import { describe, expect, it } from 'vitest'

// Which colour means a rise is the reader's convention (lib/marketTone): red in A-share, green in US
// markets. A component that picks red or green for a direction itself hard-codes one of them, and a
// reader on the other convention is told the opposite of what the market did. Every price direction
// goes through useMarketTone / marketTone; see docs/frontend-guidelines.md, "Price direction colours".
const sources = import.meta.glob('./**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const HELPER = './lib/marketTone.ts' // the one place red and green are mapped onto a direction
const production = Object.entries(sources).filter(([p]) => !/\.test\.tsx?$/.test(p) && p !== HELPER)

// A red or green colour: antd's semantic error/success tokens (and their Text variants), a red or green
// palette step, or the preset names a Tag takes.
const COLOUR = String.raw`(?:token(?:\.|\[\s*['"])color(?:Error|Success)(?:Text)?\b|token(?:\.|\[[^\]]{0,30}['"])(?:red|green)\d+\b|['"](?:red|green)['"])`
const SEMANTIC = String.raw`token(?:\.|\[\s*['"])color(?:Error|Success)(?:Text)?\b`
// A name that says a price direction, as a whole word or the head of a camelCase one: up, upColour,
// isUp, bull, positive, moveColor, direction, change. Not upload, dropdown, group or failedCount.
const DIRECTION = String.raw`\b(?:is|was)?(?:[Uu]p|[Dd]own|[Rr]is(?:e|ing)|[Rr]ose|[Ff]all(?:ing)?|[Ff]ell|[Gg]ain|[Ll]oss|[Bb]ull(?:ish)?|[Bb]ear(?:ish)?|[Pp]ositive|[Nn]egative|[Mm]ove|[Dd]irection|[Cc]hange|[Dd]elta|[Pp]ct|[Ss]ign)(?:[A-Z0-9]\w*)?\b`

const RULES: Array<[string, RegExp]> = [
  // direction > 0 ? token.colorError : ..., isUp ? token.red6 : ..., pct > 0 ? 'red' : 'green'
  ['a condition on a direction choosing red or green', new RegExp(DIRECTION + String.raw`[^?;{}]{0,60}\?\s*` + COLOUR)],
  // upColour = token.colorError, bull: token.colorError, positive: { foreground: token.red7 }
  ['a direction name bound to red or green', new RegExp(DIRECTION + String.raw`\s*[:=]\s*(?:\{[^}]{0,40})?` + COLOUR)],
  // [token.colorSuccess, ..., token.colorError]: a fall-to-rise scale
  ['a fall-to-rise scale of semantic colours', new RegExp(String.raw`\[\s*` + SEMANTIC + String.raw`\s*,[^\]]*` + SEMANTIC + String.raw`\s*\]`)],
]

// Line comments go (they often name the old convention); then each file is one line, so a ternary
// prettier wrapped over three lines is seen whole.
function flatten(src: string): string {
  return src
    .split('\n')
    .filter((line) => !/^\s*(\/\/|\*|\/\*)/.test(line))
    .join(' ')
    .replace(/\s+/g, ' ')
}

function offenders(rule: RegExp): string[] {
  return production.flatMap(([file, src]) => {
    const flat = flatten(src)
    const hit = new RegExp(rule.source, rule.flags + 'g')
    return [...flat.matchAll(hit)].map((m) => `${file}: ${flat.slice(Math.max(0, m.index - 30), m.index + m[0].length + 10)}`)
  })
}

describe('price direction colours', () => {
  it('has files to check', () => {
    expect(production.length).toBeGreaterThan(50)
    expect(sources[HELPER]).toBeTruthy()
  })

  it.each(RULES)('never pick red or green for a direction outside lib/marketTone: %s', (_, rule) => {
    expect(offenders(rule), 'use useMarketTone() / marketTone() from lib/marketTone').toEqual([])
  })

  // The rules themselves: what a regression looks like, and status colours they must leave alone.
  const caught = (line: string) => RULES.some(([, rule]) => rule.test(flatten(line)))
  it.each([
    'const moveColour = direction > 0 ? token.colorError : direction < 0 ? token.colorSuccess : token.colorText',
    'const c = isUp ? token.colorError : token.colorSuccess',
    'const c = rising ? token.colorErrorText : token.colorSuccessText',
    "const c = up ? token['colorError'] : token['colorSuccess']",
    'const c = d.change > 0 ? token.red6 : token.green6',
    "<Tag color={pct > 0 ? 'red' : 'green'}>",
    'const colour =\n  direction > 0\n    ? token.colorError\n    : token.colorSuccess',
    'const upColour = token.colorError',
    'const scenarioColor = { bear: token.colorSuccess, base: token.colorTextTertiary, bull: token.colorError }',
    "positive: { foreground: token[dark ? 'red8' : 'red7'], background: token.colorErrorBg },",
    'const bandStops = [token.colorSuccess, token.colorTextTertiary, token.colorError]',
  ])('catches %s', (line) => {
    expect(caught(line)).toBe(true)
  })
  it.each([
    'const uploadFail = token.colorError',
    'dropdownDanger: token.colorError,',
    'groupOk: token.colorSuccess,',
    'const c = failedCount > 0 ? token.colorError : undefined',
    'ok: token.colorSuccess, fail: token.colorError,',
    "<Tag color={status.state === 'attention' ? 'red' : 'default'}>",
    'const moveColour = tone.of(direction)',
  ])('leaves alone %s', (line) => {
    expect(caught(line)).toBe(false)
  })

  it.each([
    './components/ReportCard.tsx',
    './components/FavoritesGrid.tsx',
    './components/QuoteStrip.tsx',
    './components/PriceChart.tsx',
    './components/ForecastPathChart.tsx',
    './components/ForecastReadingCard.tsx',
  ])('%s takes its direction colours from the helper', (file) => {
    expect(sources[file]).toMatch(/\buseMarketTone\(/)
  })

  it('the forecast palette takes its direction colours from the helper', () => {
    expect(sources['./lib/forecastPresentation.ts']).toMatch(/from '\.\/marketTone'/)
  })
})
