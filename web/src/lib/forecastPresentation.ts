import type { GlobalToken } from 'antd'
import { marketTone, type MarketColors } from './marketTone'

// A significant positive result reads as a rise and a negative one as a fall, in the reader's price
// convention (lib/marketTone). Palette steps are checked on the actual algorithm's tint, including
// custom seeds.
export function forecastPalette(token: GlobalToken, convention?: MarketColors) {
  const { tint } = marketTone(token, convention)
  return {
    positive: tint.up,
    negative: tint.down,
    neutral: { foreground: token.colorText, background: token.colorFillQuaternary },
  }
}

// Agreement between forecast and outcome is good news, not a price move: it stays green whatever the
// price convention, so a green_up reader does not see "agree" painted as a fall.
export function forecastAgreePalette(token: GlobalToken) {
  const dark = token.colorBgBase !== '#fff' && token.colorBgBase !== '#ffffff'
  return { foreground: token[dark ? 'green6' : 'green8'], background: token.colorSuccessBg }
}

// The coverage bar's segments. In the default theme antd's info colour is the primary colour, so a
// bar that drew "counted" in the primary and "repeat run" in the info colour drew them identically.
// Two steps of one blue were no better: the pair measured 1.47:1 in the dark theme, which is one colour
// to most eyes. The repeat-run segment takes another hue (purple), the step that is at least 3:1 from
// the counted segment and from the surface in each theme (dark in the light theme, pale in the dark
// one, because the algorithm flips the scale). The ledger-start segment is hatched, so it is told apart
// by pattern as well as by shade, and the repeat-run and missing counts are also chips with a number.
export function coveragePalette(token: GlobalToken) {
  const dark = token.colorBgBase !== '#fff' && token.colorBgBase !== '#ffffff'
  return {
    member: token.colorPrimary,
    duplicate: dark ? token.purple10 : token.purple8,
    missing: token.colorWarning,
    other: token.colorTextQuaternary,
    preLive: `repeating-linear-gradient(135deg, ${token.colorTextTertiary} 0 3px, transparent 3px 6px)`,
  }
}

// Warning-coloured TEXT. antd's warning text colour is its gold, 1.83:1 on a warning tint and 1.9:1 on
// white in the light theme; Orange 8 measures 5.22:1 on the tint there and 8.86:1 on the dark one.
export function forecastWarningText(token: GlobalToken): string {
  return token.orange8
}

// antd's link colour is its primary colour, which measures 4.1:1 on white and 3.55:1 on the dark
// surface, under AA for body-size text in both. Blue 7 is the step the algorithm flips between themes
// (darker on white, lighter on dark), and clears 4.5:1 in each. Used for this page's own links.
export function forecastLinkColor(token: GlobalToken): string {
  return token.blue7
}

// The quick range in force: a tint, a border and a check. The label stays in the body text colour
// because the link colour, which clears AA on the plain surfaces, measures 3.62:1 on the dark theme's
// primary tint. The border and the check are graphics and only need 3:1, which the link colour gives
// on both tints.
export function forecastPressedPalette(token: GlobalToken) {
  const link = forecastLinkColor(token)
  return { border: link, icon: link, text: token.colorText, background: token.colorPrimaryBg }
}

export function formatSigned(value: number | undefined, digits = 1): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  const text = value.toFixed(digits)
  return Number(text) > 0 ? `+${text}` : Number(text) === 0 ? (0).toFixed(digits) : text
}

export function formatProbability(value: number | undefined): string {
  return value === undefined || !Number.isFinite(value) ? '—' : value < 0.001 ? '<0.001' : value.toFixed(3)
}
