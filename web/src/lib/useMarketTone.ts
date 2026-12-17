import { createContext, useContext } from 'react'
import { theme } from 'antd'
import { marketTone, resolveMarketColors, type MarketColors, type MarketColorsPref, type MarketTone } from './marketTone'

// The reader's price direction colours, in the theme in force. See lib/marketTone.ts.
//
// The two inputs arrive through their own small contexts, which PrefsProvider (the reader's choice)
// and SiteProvider (the site default) fill. Reading them here, rather than importing those providers,
// keeps every price component free of the providers' own imports (i18n, the API client), so a test or
// an embed that renders a component without them simply gets red_up.
export const ReaderMarketColorsContext = createContext<MarketColorsPref | undefined>(undefined)
export const SiteMarketColorsContext = createContext<MarketColors | undefined>(undefined)

/** The convention in force for this reader. Works without the providers too (tests, embeds): red_up. */
export function useMarketColors(): MarketColors {
  return resolveMarketColors(useContext(ReaderMarketColorsContext), useContext(SiteMarketColorsContext))
}

/** The site default alone, for a control that names it ("follow the site (red up)"). */
export function useSiteMarketColors(): MarketColors {
  return resolveMarketColors('site', useContext(SiteMarketColorsContext))
}

/** The direction colours for this reader, in the theme in force. */
export function useMarketTone(): MarketTone {
  const { token } = theme.useToken()
  return marketTone(token, useMarketColors())
}
