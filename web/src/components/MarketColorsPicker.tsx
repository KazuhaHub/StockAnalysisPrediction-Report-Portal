import { Select, theme } from 'antd'
import { useTranslation } from 'react-i18next'
import { usePrefs } from '../prefs'
import { useSiteMarketColors } from '../lib/useMarketTone'
import { MARKET_COLORS_PREFS, marketTone, resolveMarketColors, type MarketColorsPref } from '../lib/marketTone'

// The reader's own price colour convention, beside the theme and the language in the account panel.
// "Follow the site" names the site's current default, so the reader knows what they would get.
export default function MarketColorsPicker() {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const { marketColors, setMarketColors } = usePrefs()
  const site = useSiteMarketColors()

  const sample = (pref: MarketColorsPref) => {
    const tone = marketTone(token, resolveMarketColors(pref, site))
    return (
      <span aria-hidden="true" style={{ marginInlineEnd: 6, fontSize: 11, letterSpacing: 1 }}>
        <span style={{ color: tone.up }}>▲</span>
        <span style={{ color: tone.down }}>▼</span>
      </span>
    )
  }

  return (
    <>
      <div style={{ fontSize: 12, color: token.colorTextTertiary, margin: '12px 4px 6px' }}>{t('marketColors.title')}</div>
      <Select
        value={marketColors}
        onChange={(v: MarketColorsPref) => setMarketColors(v)}
        style={{ width: '100%' }}
        aria-label={t('marketColors.title')}
        // Inside the popover, so picking an option is not an outside click that closes the panel.
        getPopupContainer={(trigger) => trigger.parentElement as HTMLElement}
        options={MARKET_COLORS_PREFS.map((pref) => ({
          value: pref,
          label: (
            <span>
              {sample(pref)}
              {pref === 'site' ? t('marketColors.site', { site: t(`marketColors.short.${site}`) }) : t(`marketColors.${pref}`)}
            </span>
          ),
        }))}
      />
    </>
  )
}
