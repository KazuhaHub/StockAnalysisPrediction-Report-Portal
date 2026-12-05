import { useDeferredValue, useEffect, useRef, useState, type CSSProperties } from 'react'
import { Alert, Button, Card, Checkbox, Empty, Result, Segmented, Select, Space, Spin, Tag, Typography } from 'antd'
import { ArrowLeftOutlined, ClockCircleOutlined, DiffOutlined, DownOutlined, UpOutlined } from '@ant-design/icons'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, qs, ApiError } from '../api/client'
import { fetchQuoteWithHistory } from '../lib/quoteFetch'
import type { PredictionSet, QuoteResp, ReportPredictions, StockResp } from '../api/types'
import Markdown from '../components/Markdown'
import EditReportButton from '../components/EditReportButton'
import ShareButton from '../components/ShareButton'
import ReaderControls from '../components/ReaderControls'
import CompareModal from '../components/CompareModal'
import TimelinePanel from '../components/TimelinePanel'
import QuoteStrip from '../components/QuoteStrip'
import PriceChart from '../components/PriceChart'
import { ExportMenu } from '../components/ExportButtons'
import { useReaderPrefs } from '../reader'
import { formatReportDateTime, isInstant } from '../lib/datetime'
import { forgetPrefetched, prefetch, prefetchInFlight, readPrefetched, rememberPrefetched } from '../lib/prefetch'
import { NO_ITEM_TOOLTIP } from '../lib/segmented'
import { useLoadFailure } from '../lib/useOnReconnect'
import { notifyError } from '../lib/notify'
import {
  quoteErrorRefreshAdvice,
  quoteRefreshDelayMs,
  readQuoteRefreshAdvice,
  type QuoteRefreshAdvice,
} from '../lib/quoteRefresh'
import { startVisibleDeadline } from '../lib/visiblePoll'
import { completedBars, latestCompletedBar, readingSet } from '../lib/forecastReading'
import { chinaToday, forecastWindow } from '../lib/forecastPath'
import { FavoriteButton } from '../components/FavoriteButton'
import ForecastReadingCard from '../components/ForecastReadingCard'
import ForecastSummaryChip from '../components/ForecastSummaryChip'
import { useAuth } from '../auth'
import { useAppAccess } from '../appAccess'
import { LoadingPlaceholder } from '../components/LoadGate'
import Expand from '../components/Expand'
import { useNarrow } from '../lib/useNarrow'

// How stale a warmed report may be and still render without waiting. The live request goes out
// regardless and corrects it, so this only bounds how long a re-ingested body can linger.
const READ_WARM_MAX_AGE = 5 * 60_000

// How recent a warmed report must be to stand in for the request instead of only ahead of it. The
// common switch is "point at a tab, click it": the warm-up started a moment ago, and downloading the
// same report again the instant it lands bought nothing but a second copy on every click.
const READ_FRESH_MAX_AGE = 15_000

// The four windows the quote endpoint accepts (internal/app/quote_api.go). They are spelled out
// here rather than derived from the response so the control renders before the first fetch lands.
const QUOTE_RANGES = ['1m', '3m', '6m', '1y'] as const
type QuoteRange = (typeof QUOTE_RANGES)[number]

// The chart's height on this page, in CSS pixels, handed to PriceChart and never derived from the
// container. The chart used to be a 720x300 viewBox at width:100%/height:auto, so its height was a
// FUNCTION OF ITS WIDTH (aspect 0.417) — and this card spans the whole content area rather than the
// capped reading column below it, so a 1900px window drew it 792px tall and the report started
// under the fold. A price beside a report is useful; a chart that hides the report is not.
const QUOTE_CHART_H = 260

// Whether this browser wants the chart open on the reading page. Default CLOSED, because the
// report is the page and the chart is a decoration on it; a reader who wants it every time pays
// one click, once.
const CHART_OPEN_KEY = 'rp_read_quote_chart'
const FORECAST_OVERLAY_KEY = 'rp_read_forecast_overlay'

// Both accessors swallow everything, and the try has to wrap the PROPERTY ACCESS and not just the
// call: a private window, cleared site data or a browser configured to block storage can throw on
// `window.localStorage` itself, and a reading page must never fail to render because a preference
// could not be read. A blocked browser gets the default and keeps its choice for this page view.
function readChartOpen(): boolean {
  try {
    return window.localStorage.getItem(CHART_OPEN_KEY) === '1'
  } catch {
    return false
  }
}

function writeChartOpen(open: boolean): void {
  try {
    window.localStorage.setItem(CHART_OPEN_KEY, open ? '1' : '0')
  } catch {
    /* storage blocked — the choice holds until this page is left, and is not remembered */
  }
}

function readOverlay(): boolean {
  try {
    return window.localStorage.getItem(FORECAST_OVERLAY_KEY) !== '0'
  } catch {
    return true
  }
}

function writeOverlay(open: boolean): void {
  try {
    window.localStorage.setItem(FORECAST_OVERLAY_KEY, open ? '1' : '0')
  } catch {
    /* storage blocked — the choice holds until this page is left */
  }
}

// Quote symbols are canonical codes; the route carries whatever the reader typed or followed.
const sameSymbol = (a: string, b: string) => a.trim().toUpperCase() === b.trim().toUpperCase()

export default function StockPage() {
  const { t } = useTranslation()
  const { failure, retryKey } = useLoadFailure()
  const { admin, forecast, forecastReader, user } = useAuth()
  const quotesOpen = useAppAccess().isOpen('builtin:quotes')
  // Older servers omit the navigation hint; preserve their existing reading-page requests.
  // An explicit none still suppresses both reads, and every server response remains authoritative.
  const forecastEnabled = forecast === undefined || forecast?.scope === 'all' || forecast?.scope === 'own'
  const forecastCardEnabled = forecastEnabled && (admin || forecastReader === undefined || forecastReader === 'card' || forecastReader === 'full')
  const forecastFullEnabled = forecastEnabled && (admin || forecastReader === 'full')
  // A still-enabled scope can become narrower. Neither loaded nor in-flight data crosses that
  // boundary; checking only the enabled boolean would keep old internal payloads on screen.
  const forecastKey = `${user ?? ''}\0${forecast?.scope ?? 'legacy'}\0${forecast?.external ?? false}\0${admin}\0${forecastReader ?? 'legacy'}`
  const { symbol = '' } = useParams()
  const [sp, setSp] = useSearchParams()
  const navigate = useNavigate()
  // unconditionally (before any early return below), not beside the data-dependent code.
  const { fontSize, fontWeight, wide } = useReaderPrefs()
  const readerVars = { '--md-fs': `${fontSize}px`, '--md-fw': String(fontWeight) } as CSSProperties
  // Optimal reading width the centered column fluidly grows up to, then caps at (so it
  // fills small screens but never runs to unreadable line lengths on ultra-wide ones);
  // "wide" mode opts into a roomier cap for those who want to use the extra space.
  const layoutVars = { '--rp-doc-max': wide ? '1440px' : '1080px' } as CSSProperties
  const [data, setData] = useState<StockResp | null>(null)
  const [dataAccess, setDataAccess] = useState('')
  // The request URL `data` answers. The page is showing what the reader asked for exactly when this
  // is the URL the query builds now; the response itself cannot say, because the server resolves a
  // link by its report id and may answer with another day than the URL names.
  const [dataFor, setDataFor] = useState('')
  // The request URL that last failed with a real error. A failure is an answer too: the page stops
  // waiting for it and goes back to showing the report it has.
  const [failedFor, setFailedFor] = useState('')
  const [summaryLoading, setSummaryLoading] = useState(true)
  const [loading, setLoading] = useState(true)
  // Which report the compare dialog is open for; null when closed.
  const [compareFor, setCompareFor] = useState<number | null>(null)
  const [notFound, setNotFound] = useState(false)
  const [loadedQuote, setLoadedQuote] = useState<QuoteResp | null>(null)
  const [quoteLoading, setQuoteLoading] = useState(true)
  const [quoteError, setQuoteError] = useState<unknown>(null)
  const [quoteRange, setQuoteRange] = useState<QuoteRange>('3m')
  const [chartOpen, setChartOpen] = useState(readChartOpen)
  const phone = useNarrow()
  // Bumped by the retry button. The quote is the one thing on this page a reader may want to
  // re-request without navigating, and a nonce is the smallest way to say "run that effect again".
  const [quoteNonce, setQuoteNonce] = useState(0)
  const [quoteRefresh, setQuoteRefresh] = useState<QuoteRefreshAdvice | null>(null)
  // A quote for another symbol is not this page's quote. The effect below clears it when the symbol
  // changes, and this guard covers the render before that effect runs, so the strip and the chart never
  // show another stock's close (the card has its own, stricter guard where `completedBar` is derived).
  const quote = loadedQuote && sameSymbol(loadedQuote.symbol, symbol) ? loadedQuote : null
  // The report's own sets, and the symbol's other sets for the panel's "other predictions" list.
  // The sets, the counted pointer and the error are ONE value keyed by the report they describe.
  // That key is what makes a stale response harmless and, more importantly, what stops the render
  // that already shows report B's header from painting report A's marks: the derived values below
  // are empty until the state's key matches the report on screen.
  const [pred, setPred] = useState<{ forId?: number; forAccess?: string; sets: PredictionSet[]; display?: number; counted?: number; paused?: boolean; covered?: boolean; sibling?: ReportPredictions['sibling']; countedEdition?: ReportPredictions['counted_edition']; loading?: boolean; unavailable?: boolean; err: string }>({
    sets: [],
    err: '',
  })
  const [predNonce, setPredNonce] = useState(0)
  const predForRef = useRef<number | undefined>(undefined)
  const [otherPred, setOtherPred] = useState<{ key: string; sets: PredictionSet[] }>({ key: '', sets: [] })
  const otherKey = `${symbol}\0${forecastKey}`
  // While the next symbol's report loads, the card on screen is still the previous stock's; the
  // route symbol's list must not be shown under it (`reportIsRouteSymbol` is defined with the overlay).
  const otherSetsFor = forecastCardEnabled && otherPred.key === otherKey ? otherPred.sets : []
  // The forecast overlay on the quote chart. On by default; the checkbox is for a reader who finds
  // the levels noise.
  const [overlay, setOverlay] = useState(readOverlay)

  // The write is here rather than inside the setState updater on purpose: an updater must be pure,
  // and StrictMode calls it twice in development.
  const toggleChart = () => {
    const next = !chartOpen
    setChartOpen(next)
    writeChartOpen(next)
  }

  const query = { date: sp.get('date') || '', kind: sp.get('kind') || '', r: sp.get('r') || '' }
  // One place builds the URL, so what gets warmed and what gets loaded cannot drift apart — a
  // prefetch under a slightly different query string is a request paid for and never used.
  const stockUrl = (q: { date?: string; kind?: string; r?: string }) => `/api/stock/${encodeURIComponent(symbol)}${qs(q)}`
  // The access each warmed URL was asked for under. A warm answer only replaces the request when it
  // was fetched under the access in force now: the cache is keyed by URL alone, and the same URL
  // answers differently once a reader's forecast access changes.
  const warmedUnder = useRef(new Map<string, string>())
  //
  // Recorded when a warm-up STARTS, and only by the warm-up that starts: one already on the wire was
  // asked for under the access recorded when it began, which may not be today's. An entry kept from
  // another access is dropped rather than relabelled.
  const warm = (url: string) => {
    if (prefetchInFlight(url)) return
    if (warmedUnder.current.get(url) !== forecastKey) forgetPrefetched(url)
    warmedUnder.current.set(url, forecastKey)
    void prefetch(url)
  }

  useEffect(() => {
    let cancelled = false
    setSummaryLoading(true)
    const url = stockUrl(query)
    setNotFound(false)
    const sameAccess = warmedUnder.current.get(url) === forecastKey
    // Fetched moments ago under this access: that is the answer, not a head start on it.
    const fresh = sameAccess ? readPrefetched<StockResp>(url, READ_FRESH_MAX_AGE) : undefined
    if (fresh) {
      setData(fresh)
      setDataFor(url)
      setDataAccess(forecastKey)
      setLoading(false)
      setSummaryLoading(false)
      return
    }
    // An older warm answer decides only whether this render waits. The request below goes out either
    // way and replaces it, so a report re-ingested a minute ago still corrects itself on screen.
    const warmData = readPrefetched<StockResp>(url, READ_WARM_MAX_AGE)
    if (warmData) {
      setData(warmData)
      setDataFor(url)
      setDataAccess('')
      setLoading(false)
    } else {
      setLoading(true)
    }
    let lost = false
    // A warm-up for this very URL still on the wire — the reader pointed at the tab and clicked
    // before it answered — is as fresh as a request sent now. Wait for it instead of downloading
    // the report a second time; if it fails, ask for real.
    const joined = !warmData && sameAccess ? prefetchInFlight(url) : undefined
    // A switch the reader has already moved on from does not fall back to downloading the report.
    const answer = joined
      ? joined.then(() => (cancelled ? null : readPrefetched<StockResp>(url, READ_FRESH_MAX_AGE) ?? api.get<StockResp>(url)))
      : api.get<StockResp>(url)
    answer
      .then((d) => {
        if (cancelled || !d) return
        setData(d)
        setDataFor(url)
        setDataAccess(forecastKey)
        // Remember what was actually read, not only what was guessed: going back to the report you
        // just left is the most predictable navigation there is.
        warmedUnder.current.set(url, forecastKey)
        rememberPrefetched(url, d)
      })
      .catch((e) => {
        if (cancelled) return
        // A lost connection is not an answer: the page keeps its spinner (or the report it has) and
        // asks again when the connection returns.
        const text = failure(e)
        if (text === null) lost = true
        else if (e instanceof ApiError && e.status === 404) setNotFound(true)
        else {
          // Any other error ends the wait: the strips go back to the report on screen and the
          // reader is told the switch failed, rather than left under a spinner that never clears.
          setFailedFor(url)
          notifyError(text)
        }
      })
      .finally(() => { if (!cancelled && !lost) { setLoading(false); setSummaryLoading(false) } })
    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [symbol, query.date, query.kind, query.r, forecastKey, retryKey])

  // The quote is deliberately NOT part of the report request. It has its own cache, its own TTL and
  // its own failure mode, and a vendor being unreachable must never keep somebody from reading the
  // report they came for — so it loads beside the page rather than in front of it.
  //
  // The cancelled flag is not decoration: switching range twice quickly, or stepping to the next
  // stock while a fetch is in flight, resolves the requests in whatever order the network feels
  // like, and without this the older answer can land last and overwrite the newer one.
  useEffect(() => {
    if (!symbol) return
    let cancelled = false
    let lost = false
    setQuoteLoading(true)
    setQuoteError(null)
    setQuoteRefresh(null)
    setLoadedQuote((prev) => (prev && sameSymbol(prev.symbol, symbol) ? prev : null))
    fetchQuoteWithHistory(`/api/quote/${encodeURIComponent(symbol)}${qs({ range: quoteRange })}`)
      .then((d) => {
        if (cancelled) return
        setLoadedQuote(d)
        setQuoteError(null)
        setQuoteRefresh(readQuoteRefreshAdvice(d))
      })
      .catch((e) => {
        if (cancelled) return
        // A lost connection is not an answer about this quote: the card keeps what it has (or its
        // spinner) and the quote is requested again when the connection returns.
        if (failure(e) === null) { lost = true; return }
        // The stale quote is dropped rather than left on screen under an error: a price with no
        // indication of when it stopped updating is the one thing worse than no price.
        setLoadedQuote(null)
        setQuoteError(e)
        setQuoteRefresh(quoteErrorRefreshAdvice(e))
      })
      .finally(() => {
        if (!cancelled && !lost) setQuoteLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [symbol, quoteRange, quoteNonce, retryKey])

  useEffect(() => {
    const delay = quoteRefreshDelayMs(quoteRefresh)
    if (delay == null) return
    return startVisibleDeadline(() => setQuoteNonce((n) => n + 1), delay)
  }, [symbol, quoteRange, quoteRefresh?.refreshAfterSecs, quoteRefresh?.refreshAt])

  // The report's predictions, in one request per selected report. include=payload is asked for here
  // rather than on every list: the payload is 2 KiB of contract and only this panel shows it.
  const repId = data?.rep?.id
  useEffect(() => {
    predForRef.current = repId
    setPred({ forId: repId, forAccess: forecastKey, sets: [], loading: true, err: '' })
    if (!repId || !forecastCardEnabled) return
    let cancelled = false
    const forId = repId
    api
      .get<ReportPredictions>(`/api/report/${forId}/predictions?include=payload`)
      .then((r) => {
        if (cancelled || predForRef.current !== forId) return
        setPred({ forId, forAccess: forecastKey, sets: r.sets ?? [], display: r.display_set_id, counted: r.counted_set_id, paused: r.settlement_paused, covered: r.covered, sibling: r.sibling, countedEdition: r.counted_edition, loading: false, err: '' })
      })
      .catch((e) => {
        if (cancelled || predForRef.current !== forId) return
        // A failed request is not "this report made no prediction". The body still renders; the
        // panel area says what happened and offers one retry.
        const unavailable = e instanceof ApiError && e.status === 403 && e.code === 'forecast_unavailable'
        // A lost connection leaves the panel loading; it asks again when the connection returns.
        const text = unavailable ? '' : failure(e)
        if (text !== null) setPred({ forId, forAccess: forecastKey, sets: [], loading: false, unavailable, err: text })
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repId, predNonce, forecastCardEnabled, forecastKey, retryKey])

  // What may be shown NOW. A state that belongs to another report is not shown at all, even for the
  // one render between the new report arriving and the effect above running.
  const predCurrent = forecastCardEnabled && pred.forId === repId && pred.forAccess === forecastKey
  const predSets = predCurrent ? pred.sets : []
  const predCounted = predCurrent ? pred.counted : undefined
  const predErr = predCurrent ? pred.err : ''
  const forecastDenied = predCurrent && pred.unavailable

  // The accepted set the card and the chart describe: the counted one when there is one, else the latest.
  const displaySet = readingSet(predSets, predCurrent ? pred.display : undefined)

  // The forecast-and-actual chart's own series: the closes over exactly the set's window, from its
  // recorded start to today (or to the window's end, once it has passed), whatever range the quote
  // chart shows. Nothing is asked until the set has a start. It follows the quote's refresh, so the
  // chart's last close moves with the card's.
  const pathWindow = displaySet?.state === 'accepted' ? forecastWindow(displaySet) : undefined
  const pathFrom = pathWindow?.from
  const today = chinaToday()
  const pathTo = pathWindow ? (pathWindow.end < today ? pathWindow.end : today) : undefined
  const [pathQuote, setPathQuote] = useState<QuoteResp | null>(null)
  useEffect(() => {
    if (!symbol || !pathFrom || !pathTo || pathTo < pathFrom) return
    let cancelled = false
    api
      .get<QuoteResp>(`/api/quote/${encodeURIComponent(symbol)}${qs({ from: pathFrom, to: pathTo })}`)
      .then((d) => {
        if (!cancelled) setPathQuote(d)
      })
      .catch(() => {
        if (!cancelled) setPathQuote(null)
      })
    return () => {
      cancelled = true
    }
  }, [symbol, pathFrom, pathTo, quoteNonce])

  // The symbol's other sets, for "this stock's other predictions". Once per symbol, not per report.
  useEffect(() => {
    setOtherPred({ key: otherKey, sets: [] })
    if (!symbol || !forecastCardEnabled) return
    let cancelled = false
    api
      .get<{ ok: boolean; sets: PredictionSet[] }>(`/api/predictions?symbol=${encodeURIComponent(symbol)}&limit=50`)
      .then((r) => {
        if (!cancelled) setOtherPred({ key: otherKey, sets: r.sets ?? [] })
      })
      .catch(() => {
        if (!cancelled) setOtherPred({ key: otherKey, sets: [] })
      })
    return () => {
      cancelled = true
    }
  }, [symbol, forecastCardEnabled, otherKey])

  // Warm the neighbours on the timeline. Stepping a day forward or back is the move a reader makes
  // most, and it is the one that costs a whole report — measured at ~96% report, ~4% navigation
  // (internal/app/stock_payload_test.go), which is why this can reuse the same endpoint rather than
  // needing one that returns the body alone. Only the two adjacent days: warming the strip would
  // download a month of reports nobody asked for.
  useEffect(() => {
    if (!data) return
    const dates = data.timeline.map((n) => n.date)
    const i = dates.indexOf(data.selDate)
    if (i < 0) return
    // This runs again whenever the report changes, and switching tabs does not change the day: a
    // neighbour already warm is not downloaded again.
    ;[dates[i - 1], dates[i + 1]].forEach((d) => {
      const url = d ? stockUrl({ date: d }) : ''
      if (url && !readPrefetched(url, READ_WARM_MAX_AGE)) warm(url)
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, symbol])

  // The report body renders a beat behind the rest of the page. Parsing a long body takes long enough
  // to hold up the whole click otherwise: the tab the reader pressed did not move, and nothing said
  // a report was on its way, until the next one had been parsed and drawn. Deferred, the tab and the
  // loading state paint first and the body follows.
  const shownRep = useDeferredValue(data?.rep ?? null)

  if (notFound) {
    return (
      <Result
        status="404"
        title={symbol}
        subTitle={t('home.empty')}
        extra={
          <Button type="primary" onClick={() => navigate('/')}>
            {t('stock.back')}
          </Button>
        }
      />
    )
  }

  if (loading && !data) {
    return (
      <LoadingPlaceholder minHeight="40vh" />
    )
  }
  if (!data) return null

  // What the reader asked for, shown before the server has answered. Until the response for the
  // current URL is in, the strips follow the URL rather than the last response, so a press moves the
  // selection at once; anything that response does not offer falls back to what the server chose.
  const answered = dataFor === stockUrl(query) || failedFor === stockUrl(query)
  const sameDay = !query.date || query.date === data.selDate
  const shownDate = !answered && query.date && data.timeline.some((n) => n.date === query.date) ? query.date : data.selDate
  const shownKind = !answered && sameDay && query.kind && data.kinds.includes(query.kind) ? query.kind : data.selKind
  const askedId = Number(query.r)
  const shownId = !answered && sameDay && shownKind === data.selKind && data.subtabs.some((tab) => tab.id === askedId) ? askedId : data.selId
  // The report card is loading until the answer to the current URL is in and its body is drawn.
  const reportPending = loading || !answered || shownRep !== (data.rep ?? null)

  const setDate = (d: string) => setSp({ date: d })
  const setKind = (k: string) => setSp({ date: data.selDate, kind: k })
  // The report id is numeric in the JSON contract but stays a string in the `?r=` query.
  const setId = (id: number) => setSp({ date: data.selDate, kind: data.selKind, r: String(id) })
  const rep = data.rep
  const selectedEdition = data.subtabs.find((tab) => tab.id === data.selId)?.version

  const acceptedSet = displaySet?.state === 'accepted' ? displaySet : undefined
  const claimOf = (s: PredictionSet, kind: string, label?: string) =>
    s.claims.find((c) => c.kind === kind && (label === undefined || c.label === label))
  const terminalFen = acceptedSet ? claimOf(acceptedSet, 'terminal_value')?.price_fen : undefined
  const entryFen = acceptedSet ? claimOf(acceptedSet, 'entry_price')?.price_fen : undefined
  // The chart draws the route symbol's bars. Until that symbol's report is the one on screen, the
  // report's levels and markers belong to another stock and are not drawn over these bars.
  const reportIsRouteSymbol = sameSymbol(data.symbol, symbol)
  const otherSets = reportIsRouteSymbol ? otherSetsFor : []
  const drawOverlay = overlay && reportIsRouteSymbol
  type Level = { price: number; label: string; tone: 'neutral' | 'primary' | 'warning' }
  const overlayLevels: Level[] =
    acceptedSet && drawOverlay
      ? [
          acceptedSet.s0_fen !== undefined
            ? { price: acceptedSet.s0_fen, label: t('forecast.chart.s0'), tone: 'neutral' as Level['tone'] }
            : null,
          terminalFen !== undefined
            ? { price: terminalFen, label: t('forecast.chart.terminal'), tone: 'primary' as Level['tone'] }
            : null,
          entryFen !== undefined
            ? { price: entryFen, label: t('forecast.chart.entry'), tone: 'warning' as Level['tone'] }
            : null,
        ].filter((v): v is Level => v !== null)
      : []
  const overlayMarkers =
    acceptedSet && drawOverlay && rep
      ? [
          { date: acceptedSet.s0_date || rep.date, label: t('forecast.chart.report'), price: acceptedSet.s0_fen, snap: acceptedSet.s0_date && acceptedSet.s0_date !== rep.date ? `${rep.date} → ${acceptedSet.s0_date}` : undefined },
          ...acceptedSet.marks
            .filter((m) => m.status === 'resolved' && (m.bar_date || m.session_date))
            .map((m) => ({
              date: (m.bar_date || m.session_date) as string,
              label: t(`forecast.cp.${m.checkpoint}`),
              price: m.close_fen,
              snap: m.bar_date && m.session_date && m.bar_date !== m.session_date ? `${m.session_date} → ${m.bar_date}` : undefined,
            })),
        ]
      : []
  const overlaySource = acceptedSet?.marks.find((m) => m.status === 'resolved' && m.source)?.source
  // The card belongs to the report on screen, and that report can still be the previous stock's while
  // the next one loads. The route-symbol guard above is not enough for it: the next symbol's quote
  // may answer first, and the previous stock's card must not be priced against that close.
  const completedBar = latestCompletedBar(quote && sameSymbol(quote.symbol, data.symbol) ? quote : null)
  // The same guard for the chart's closes.
  const pathBars = pathQuote && sameSymbol(pathQuote.symbol, data.symbol) ? completedBars(pathQuote) : undefined

  // Back + stock name/code. This is the page's identity/nav header — it sits at the very
  // top of every layout (above the timeline), so "where am I / go back" is the first thing
  // you see. Exports used to live here too, but they belong to the report you're reading,
  // so they moved down into the report card's header (see `exportControls` below).
  const navBar = (
    <Space size={12} wrap>
      <Button icon={<ArrowLeftOutlined />} onClick={() => navigate('/')}>
        {t('stock.back')}
      </Button>
      <Typography.Title level={4} style={{ margin: 0 }}>
        {data.name}{' '}
        <Typography.Text type="secondary" style={{ fontSize: 15 }}>
          {data.symbol}
        </Typography.Text>
      </Typography.Title>
      {data.market && <FavoriteButton market={data.market} symbol={data.symbol} />}
      {rep && rep.name && rep.name !== data.name && (
        <Tag color="orange">
          {t('stock.asOf')}: {rep.name}
        </Tag>
      )}
    </Space>
  )

  // Export controls, in the report card header next to the reading settings. One "Export ▾"
  // dropdown at every width: three labelled buttons ate a row on a phone, and on a desktop they
  // pushed the header into a wrap that made the card title compete with its own toolbar. The three
  // actions are one thing you do to a report, so they read better as one control anyway.
  const exportControls = shownRep ? (
    <ExportMenu
      id={shownRep.id}
      report={{ title: shownRep.displayTitle, date: shownRep.date, source: shownRep.source, html: shownRep.html, md: shownRep.md }}
      symbol={data.symbol}
      date={data.selDate}
      name={data.name}
    />
  ) : null

  return (
    <div className={`rp-reader${wide ? ' rp-reader--wide' : ''}`} style={layoutVars}>
      {/* Back + stock name/code lead every layout, above the timeline. */}
      <div style={{ marginBottom: 12 }}>{navBar}</div>

      {/* Live quote (ADR 0028), deliberately COMPACT. It sits under the identity header and above
          the timeline because it describes the STOCK, not the report being read — the report's own
          actions live in its card header further down.

          What it is not any more: a chart that filled the viewport and pushed the report off the
          bottom of it. The strip stays, because a price beside a report answers "has this thesis
          already played out"; the chart is collapsed until asked for, and the full-size one lives
          in the Quotes app linked below. */}
      <Card
        size="small"
        title={t('quote.title')}
        style={{ marginBottom: 12 }}
        styles={{ body: { paddingTop: 12 } }}
        extra={
          <Space size={4} wrap>
            {acceptedSet && (
              <Checkbox checked={overlay} onChange={(e) => { setOverlay(e.target.checked); writeOverlay(e.target.checked) }}>
                {t('forecast.chart.overlay')}
              </Checkbox>
            )}
            {/* The range switcher belongs to the chart, so it appears with the chart. Chrome for
                something that is not on screen is not free: each press re-fetches the quote, so a
                collapsed panel would spend vendor requests on bars nobody is looking at. */}
            {/* On a phone the ranges fold into a dropdown, as a dashboard's time picker does, so the
                title and its controls keep to one line. */}
            {chartOpen && (phone ? (
              <Select
                size="small"
                variant="filled"
                aria-label={t('quote.rangeLabel')}
                value={quoteRange}
                onChange={(v) => setQuoteRange(v)}
                popupMatchSelectWidth={false}
                options={QUOTE_RANGES.map((r) => ({ label: t(`quote.range.${r}`), value: r }))}
              />
            ) : (
              <Segmented
                size="small"
                value={quoteRange}
                onChange={(v) => setQuoteRange(v as QuoteRange)}
                options={QUOTE_RANGES.map((r) => ({ label: t(`quote.range.${r}`), value: r, title: NO_ITEM_TOOLTIP }))}
              />
            ))}
            <Button
              type="text"
              size="small"
              icon={chartOpen ? <UpOutlined /> : <DownOutlined />}
              aria-expanded={chartOpen}
              aria-label={chartOpen ? t('quote.collapseChart') : t('quote.expandChart')}
              title={chartOpen ? t('quote.collapseChart') : t('quote.expandChart')}
              onClick={toggleChart}
            >
              {/* On a phone only the chevron; its name stays in aria-label and the tooltip. */}
              {!phone && (chartOpen ? t('quote.collapseChart') : t('quote.expandChart'))}
            </Button>
          </Space>
        }
      >
        <QuoteStrip
          data={quote}
          loading={quoteLoading}
          error={quoteError}
          onRetry={() => setQuoteNonce((n) => n + 1)}
        />
        {/* Unmounted while collapsed (Expand) rather than hidden with CSS. A chart inside a display:none
            box measures zero width, so it would sit there rendering its own placeholder and
            observing a box it can never read — the cost of being mounted with none of the
            drawing. Expanding costs no round trip either way: the bars arrived with the snapshot
            in the same response (ADR 0028 §2). */}
        <Expand open={chartOpen}>
          <div style={{ paddingTop: 12 }}>
            <PriceChart
              bars={quote?.bars ?? []}
              loading={quoteLoading}
              unavailable={quote?.barsUnavailable}
              height={QUOTE_CHART_H}
              // The chart's price axis prints a unit and the strip above it prints the currency;
              // handing it the same field is what stops one price carrying two answers.
              currency={quote?.currency}
              levels={overlayLevels}
              markers={overlayMarkers}
              windowFrom={drawOverlay ? acceptedSet?.s0_date : undefined}
              overlayLegend={drawOverlay && acceptedSet ? t('forecast.chart.legend', { source: overlaySource || '—' }) : undefined}
            />
          </div>
        </Expand>
        {quotesOpen && (
          <div style={{ marginTop: 8, textAlign: 'right' }}>
            {/* What makes keeping this panel small fair: the full-size chart, the other ranges and
                the other markets are one click away, already pointed at the symbol being read. When
                the Quotes app is closed for the reader (ADR 0048) there is no such link to offer. */}
            <Link to={`/apps/quotes${qs({ symbol: data.symbol })}`} style={{ fontSize: 12 }}>
              {t('quote.openInApp')}
            </Link>
          </div>
        )}
      </Card>

      {/* Narrow / wide mode: the timeline is a horizontal strip on top; normal mode on a
          roomy screen floats it as a left rail (container query in index.css). */}
      <div className="rp-reader__strip">
        <Card size="small" title={t('stock.timeline')} styles={{ body: { paddingTop: 12 } }}>
          <TimelinePanel nodes={data.timeline.map((node) => ({ ...node, predicted: forecastFullEnabled && dataAccess === forecastKey && node.predicted }))} selected={shownDate} onSelect={setDate} horizontal />
        </Card>
      </div>

      <div className="rp-reader__body">
        {/* Wide: the timeline is a fixed left column beside the reading column. */}
        <div className="rp-reader__rail">
          <Card size="small" title={t('stock.timeline')} styles={{ body: { paddingTop: 16 } }}>
            <TimelinePanel nodes={data.timeline.map((node) => ({ ...node, predicted: forecastFullEnabled && dataAccess === forecastKey && node.predicted }))} selected={shownDate} onSelect={setDate} horizontal={false} />
          </Card>
        </div>

        <div className="rp-reader__doc">
          <Space orientation="vertical" size={12} style={{ width: '100%' }}>
            {data.kinds.length > 1 && (
              <div style={{ overflowX: 'auto', overscrollBehaviorX: 'contain' }}>
                <Segmented
                  value={shownKind}
                  onChange={(v) => setKind(String(v))}
                  options={data.kinds.map((k) => ({
                    // Pointing at a tab is the cheapest signal that it is about to be opened.
                    label: <span onMouseEnter={() => warm(stockUrl({ date: data.selDate, kind: k }))}>{k}</span>,
                    value: k,
                    title: NO_ITEM_TOOLTIP,
                  }))}
                />
              </div>
            )}
            {data.subtabs.length > 1 && (
              // Report-type strip: a horizontal-scroll Segmented (same pattern as the
              // category strip above) so it swipes smoothly on mobile instead of
              // dragging the whole page.
              <div style={{ overflowX: 'auto', overscrollBehaviorX: 'contain' }}>
                <Segmented
                  value={shownId}
                  onChange={(v) => setId(Number(v))}
                  options={data.subtabs.map((sub) => ({
                    label: (
                      <span onMouseEnter={() => warm(stockUrl({ date: data.selDate, kind: data.selKind, r: String(sub.id) }))}>
                        {sub.label}
                      </span>
                    ),
                    value: sub.id,
                    // A tab is named for the report type and generator version, so hovering is
                    // what says WHICH report it opens. Suppressed when the report is named exactly
                    // what the tab is called, which is the case NO_ITEM_TOOLTIP exists for.
                    title: sub.title && sub.title !== sub.label ? sub.title : NO_ITEM_TOOLTIP,
                  }))}
                />
              </div>
            )}
            {/* Only the report waits. The tabs above and the quote describe the stock and stay usable;
                a refreshing view keeps its content under antd's spinner (docs/frontend-guidelines.md). */}
            <Spin spinning={reportPending} className="rp-spin-tall">
              <Card
                className="rp-doc-card"
                styles={{ body: { paddingTop: 8 } }}
                title={shownRep?.displayTitle}
                // Report actions live in the card header: exports + reading settings, the
                // two things you do to the report you're looking at.
                extra={
                  shownRep ? (
                    <Space size={8} wrap>
                      <Button icon={<DiffOutlined />} onClick={() => setCompareFor(shownRep.id)}>
                        {t('compare.button')}
                      </Button>
                      <EditReportButton reportId={shownRep.id} />
                      <ShareButton reportId={shownRep.id} />
                      {exportControls}
                      <ReaderControls />
                    </Space>
                  ) : undefined
                }
                style={readerVars}
              >
                {shownRep && isInstant(shownRep.time) && (
                  <Typography.Text
                    type="secondary"
                    title={formatReportDateTime(shownRep.time)}
                    style={{ fontSize: 12, display: 'block', marginBottom: 8 }}
                  >
                    <ClockCircleOutlined /> {formatReportDateTime(shownRep.time)}
                  </Typography.Text>
                )}
                {rep && forecastFullEnabled && !forecastDenied && <ForecastSummaryChip prediction={dataAccess === forecastKey ? data.prediction : undefined} loading={dataAccess !== forecastKey && summaryLoading} />}
                {shownRep ? <Markdown md={shownRep.md} html={shownRep.html} /> : <Empty />}
              </Card>
            </Spin>
            {rep && predErr && (
              <Alert
                type="error"
                showIcon
                title={predErr}
                action={
                  <Button size="small" onClick={() => setPredNonce((n) => n + 1)}>
                    {t('common.retry')}
                  </Button>
                }
              />
            )}
            {rep && forecastCardEnabled && !predErr && !(predCurrent && pred.unavailable) && (
              <ForecastReadingCard
                sets={predSets}
                countedSetID={predCounted}
                displaySetID={predCurrent ? pred.display : undefined}
                settlementPaused={predCurrent ? pred.paused : undefined}
                covered={predCurrent ? pred.covered : undefined}
                otherSets={otherSets}
                latestClose={completedBar?.c}
                latestDate={completedBar?.d}
                pathBars={pathBars}
                symbol={data.symbol}
                reportDate={rep.date}
                receivedAt={rep.time}
                edition={selectedEdition}
                sibling={predCurrent ? pred.sibling : undefined}
                countedEdition={predCurrent ? pred.countedEdition : undefined}
                loading={!predCurrent || pred.loading}
                allowPayload={!forecast?.external}
                allowMembership={admin || forecast?.scope === 'all' && !forecast.external}
                allowOrphans={!forecast?.external}
                reportKind={rep.kind || data.selKind}
              />
            )}
            {/* The button set this state from the day it shipped; nothing rendered the modal, so
                pressing it did nothing at all. */}
            {compareFor !== null && (
              <CompareModal reportId={compareFor} open onClose={() => setCompareFor(null)} />
            )}
          </Space>
        </div>
      </div>
    </div>
  )
}
