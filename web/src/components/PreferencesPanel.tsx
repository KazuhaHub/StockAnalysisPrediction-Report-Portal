import { Button, Card, Flex, Radio, Segmented, Select, Slider, Switch, Typography, theme } from 'antd'
import { BgColorsOutlined, FontSizeOutlined, GlobalOutlined, RiseOutlined } from '@ant-design/icons'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { usePrefs, type ThemeMode } from '../prefs'
import { AutoIcon, MoonIcon, SunIcon } from './icons'
import { FONT_MAX, FONT_MIN, resetReaderPrefs, setReaderPrefs, useReaderPrefs } from '../reader'
import { useSiteMarketColors } from '../lib/useMarketTone'
import { MARKET_COLORS_PREFS, marketTone, resolveMarketColors, type MarketColorsPref } from '../lib/marketTone'

// Personal settings > Preferences: every display preference in one place. Each control writes through
// the same setter as its quick switch elsewhere (the account panel, the "Aa" reading popover), and those
// setters keep the browser copy and send the change to the account (lib/accountPrefs, ADR 0053).
// A new preference adds a row here.

function Row({ label, icon, children }: { label: string; icon?: ReactNode; children: ReactNode }) {
  return (
    <Flex className="rp-pref-row" gap={16} align="center" wrap>
      <Typography.Text className="rp-pref-label" id={`pref-${label}`}>
        {icon && <span style={{ marginInlineEnd: 8 }}>{icon}</span>}
        {label}
      </Typography.Text>
      <div className="rp-pref-control">{children}</div>
    </Flex>
  )
}

export default function PreferencesPanel() {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const { mode, setMode, lang, setLang, langs, marketColors, setMarketColors, resetDisplay } = usePrefs()
  const reader = useReaderPrefs()
  const site = useSiteMarketColors()

  const sample = (pref: MarketColorsPref) => {
    const tone = marketTone(token, resolveMarketColors(pref, site))
    return (
      <span aria-hidden="true" style={{ marginInlineEnd: 6, letterSpacing: 1 }}>
        <span style={{ color: tone.up }}>▲</span>
        <span style={{ color: tone.down }}>▼</span>
      </span>
    )
  }

  return (
    <Flex vertical gap={16} className="rp-preferences">
      <Typography.Text type="secondary">{t('prefs.followsAccount')}</Typography.Text>

      <Card
        title={t('prefs.displayTitle')}
        extra={<Button type="link" size="small" onClick={resetDisplay}>{t('prefs.resetDisplay')}</Button>}
      >
        <Flex vertical gap={20}>
          <Row label={t('nav.theme')} icon={<BgColorsOutlined />}>
            <Segmented<ThemeMode>
              value={mode}
              onChange={setMode}
              options={[
                { value: 'light', label: t('theme.light'), icon: <SunIcon /> },
                { value: 'dark', label: t('theme.dark'), icon: <MoonIcon /> },
                { value: 'auto', label: t('theme.auto'), icon: <AutoIcon /> },
              ]}
            />
          </Row>
          <Row label={t('nav.language')} icon={<GlobalOutlined />}>
            <Select
              value={lang}
              onChange={setLang}
              style={{ minWidth: 200 }}
              aria-label={t('nav.language')}
              options={langs.map((l) => ({ value: l.code, label: l.label }))}
            />
          </Row>
          <Row label={t('marketColors.title')} icon={<RiseOutlined />}>
            <Radio.Group
              value={marketColors}
              onChange={(e) => setMarketColors(e.target.value as MarketColorsPref)}
              aria-label={t('marketColors.title')}
            >
              <Flex vertical gap={8}>
                {MARKET_COLORS_PREFS.map((pref) => (
                  <Radio key={pref} value={pref}>
                    {sample(pref)}
                    {pref === 'site' ? t('marketColors.site', { site: t(`marketColors.short.${site}`) }) : t(`marketColors.${pref}`)}
                  </Radio>
                ))}
              </Flex>
            </Radio.Group>
          </Row>
        </Flex>
      </Card>

      <Card
        title={t('reader.title')}
        extra={<Button type="link" size="small" onClick={resetReaderPrefs}>{t('reader.reset')}</Button>}
      >
        <Flex vertical gap={20}>
          <Row label={t('reader.fontSize')} icon={<FontSizeOutlined />}>
            <Flex align="center" gap={12} style={{ minWidth: 240 }}>
              <Slider
                min={FONT_MIN}
                max={FONT_MAX}
                value={reader.fontSize}
                onChange={(v) => setReaderPrefs({ fontSize: v })}
                style={{ flex: 1 }}
                aria-label={t('reader.fontSize')}
              />
              <Typography.Text type="secondary" style={{ minWidth: 40 }}>{reader.fontSize}px</Typography.Text>
            </Flex>
          </Row>
          <Row label={t('reader.fontWeight')}>
            <Segmented<number>
              value={reader.fontWeight}
              onChange={(v) => setReaderPrefs({ fontWeight: v })}
              options={[
                { value: 400, label: t('reader.weightNormal') },
                { value: 500, label: t('reader.weightMedium') },
                { value: 600, label: t('reader.weightBold') },
              ]}
            />
          </Row>
          <Row label={t('reader.wide')}>
            <Switch checked={reader.wide} onChange={(v) => setReaderPrefs({ wide: v })} aria-label={t('reader.wide')} />
          </Row>
        </Flex>
      </Card>
    </Flex>
  )
}
