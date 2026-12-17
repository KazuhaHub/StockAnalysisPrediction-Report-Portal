import type { GlobalToken } from 'antd'

// PRICE DIRECTION COLOURS. Which colour means a rise is a market convention, not a design choice:
// A-share readers see red for a rise and green for a fall (红涨绿跌), US and European readers the
// reverse. Painting a move in the other convention's colour tells the reader the opposite of what the
// market did, so every price direction in the SPA goes through this file (or its hook, useMarketTone)
// and nothing else picks red or green for one. marketTone.guard.test.ts enforces it, and
// docs/frontend-guidelines.md ("Price direction colours") states the rule.
//
// The convention is resolved as: the reader's own choice (prefs, per browser) → the site default an
// administrator set (meta 'market_colors', published on /api/site) → red_up. It is never derived from
// the UI language: a zh-TW or English reader may follow any market.

export type MarketColors = 'red_up' | 'green_up'
/** The reader's preference: follow the site default, or one convention. */
export type MarketColorsPref = 'site' | MarketColors

export const MARKET_COLORS: readonly MarketColors[] = ['red_up', 'green_up']
export const MARKET_COLORS_PREFS: readonly MarketColorsPref[] = ['site', 'red_up', 'green_up']
export const MARKET_COLORS_KEY = 'rp_market_colors'
export const DEFAULT_MARKET_COLORS: MarketColors = 'red_up'

export function isMarketColors(v: unknown): v is MarketColors {
  return v === 'red_up' || v === 'green_up'
}

export function isMarketColorsPref(v: unknown): v is MarketColorsPref {
  return v === 'site' || isMarketColors(v)
}

/** The convention in force: an explicit reader choice wins, else the site's, else red_up. */
export function resolveMarketColors(pref: MarketColorsPref | undefined, site: MarketColors | undefined): MarketColors {
  if (isMarketColors(pref)) return pref
  return isMarketColors(site) ? site : DEFAULT_MARKET_COLORS
}

export interface MarketTint {
  foreground: string
  background: string
}

export interface MarketTone {
  convention: MarketColors
  /** A rise, a fall and no move, for text and marks on the page surface. */
  up: string
  down: string
  flat: string
  /** The colour for a signed move: > 0 up, < 0 down, otherwise flat. */
  of: (sign: number) => string
  /**
   * Text on its own tint, for a filled chip or cell. The foreground is the palette step that clears
   * AA on the matching tint in each theme (checked in forecastPresentation.test.ts).
   */
  tint: { up: MarketTint; down: MarketTint }
}

function isDark(token: GlobalToken): boolean {
  return token.colorBgBase !== '#fff' && token.colorBgBase !== '#ffffff'
}

/**
 * The direction colours for a theme's tokens. antd's semantic error and success colours are already
 * tuned for contrast against each theme's surface, so both conventions use them; only the mapping onto
 * direction differs.
 */
export function marketTone(token: GlobalToken, convention: MarketColors = DEFAULT_MARKET_COLORS): MarketTone {
  const dark = isDark(token)
  const red = token.colorError
  const green = token.colorSuccess
  const redTint: MarketTint = { foreground: token[dark ? 'red8' : 'red7'], background: token.colorErrorBg }
  const greenTint: MarketTint = { foreground: token[dark ? 'green6' : 'green8'], background: token.colorSuccessBg }
  const redUp = convention !== 'green_up'
  const up = redUp ? red : green
  const down = redUp ? green : red
  const flat = token.colorText
  return {
    convention: redUp ? 'red_up' : 'green_up',
    up,
    down,
    flat,
    of: (sign: number) => (sign > 0 ? up : sign < 0 ? down : flat),
    tint: redUp ? { up: redTint, down: greenTint } : { up: greenTint, down: redTint },
  }
}
