import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Alert,
  Badge,
  Button,
  Col,
  DatePicker,
  Empty,
  Form,
  Input,
  Modal,
  Pagination,
  Popover,
  Result,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  theme,
  Typography,
} from 'antd'
import { DownOutlined, FilterOutlined, FolderOutlined } from '@ant-design/icons'
import { useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import dayjs from 'dayjs'
import { api, qs } from '../api/client'
import type { HomeResp, LinkItem } from '../api/types'
import { SiteLogo, useSite } from '../site'
import { useAuth } from '../auth'
import Omnibox from '../components/Omnibox'
import ReportCard from '../components/ReportCard'
import { EntryIcon, linkIconComponent } from '../components/linkIcons'
import { PLATFORM_PIN_PREFIX, platformPinId, linkDisplayLabel, shortcutAppKey, shortcutOfUrl, shortcutPerm, triggerShortcut } from '../lib/shortcuts'
import { useAppDirectory } from '../lib/appDirectoryV2'
import { appDisplayText } from '../lib/appDisplayV2'
import { useAppAccess } from '../appAccess'
import { startVisiblePoll } from '../lib/visiblePoll'
import { useLoadFailure } from '../lib/useOnReconnect'
import { loadFailure, settleOnAnswer } from '../lib/loadFailure'
import { useHomeQuoteBatch } from '../lib/useHomeQuotes'
import { prepareCards } from '../lib/cardFields'
import { useNarrow } from '../lib/useNarrow'
import { versionLabel } from '../lib/versionLabel'
import { useFavorites } from '../favorites'
import FavoritesGrid from '../components/FavoritesGrid'

const { RangePicker } = DatePicker

export default function HomePage() {
  const { t, i18n } = useTranslation()
  const { catchLoad } = useLoadFailure()
  const { title } = useSite()
  const { token } = theme.useToken()
  const navigate = useNavigate()
  const { can, user } = useAuth()
  const appAccess = useAppAccess()
  const [sp, setSp] = useSearchParams()
  const [data, setData] = useState<HomeResp | null>(null)
  const dataRef = useRef(data)
  dataRef.current = data
  // An entry pinned to a platform installation shows only while the app can be opened, which the access list
  // alone cannot say once it is gone; so the hub's own directory is read. It is asked for alongside the home
  // page rather than after it, since that button waits for it and a second round trip in series made it appear
  // seconds after the rest of the strip on a slow link. Once the home page shows no such pin, it is dropped.
  const hasPlatformPin = (data?.links ?? []).some((l) => {
    const res = shortcutOfUrl(l.url)
    return !!res && !!shortcutAppKey(res)?.startsWith(PLATFORM_PIN_PREFIX)
  })
  const directory = useAppDirectory(user ?? null, !data || hasPlatformPin)
  const platformNames = useMemo(
    () => Object.fromEntries(directory.items.map((i) => [PLATFORM_PIN_PREFIX + i.installationId, appDisplayText(i.applicationId, i.display, i18n?.language || 'en-US').name])),
    [directory.items, i18n?.language],
  )
  // The installed apps' own icons, by pin key: an entry pinned to one with no icon chosen shows its icon.
  const platformDisplays = useMemo(
    () => Object.fromEntries(directory.items.map((i) => [PLATFORM_PIN_PREFIX + i.installationId, i.display])),
    [directory.items],
  )
  const [loading, setLoading] = useState(true)
  const [loadErr, setLoadErr] = useState('')
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [openGroups, setOpenGroups] = useState<Record<number, boolean>>({}) // per-group reveal state (expand/modal/popover)
  const [form] = Form.useForm()
  const favorites = useFavorites()
  const favoriteMode = sp.get('view') === 'favorites'

  const params = useMemo(
    () => ({
      q: sp.get('q') || '',
      kind: sp.get('kind') || '',
      rtype: sp.get('rtype') || '',
      version: sp.get('version') || '',
      date_from: sp.get('date_from') || '',
      date_to: sp.get('date_to') || '',
      sort: sp.get('sort') || 'date_desc',
      size: sp.get('size') || '30',
      page: sp.get('page') || '1',
    }),
    [sp],
  )

  const load = () => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<HomeResp>(`/api/home${qs(params)}`)
      .then((r) => {
        setData(r)
        setLoadErr('')
      })
      // Without this the rejection was dropped and the page settled on a blank strip where the
      // reports go — no cards, no message, nothing to retry. The `data &&` guard below meant it
      // did not claim "no matching reports", but it did not say anything at all either.
      // A lost connection is not an answer: the page keeps what it has (or its spinner), and the
      // poll below runs again the moment the connection returns.
      .then(...settleOnAnswer(() => setLoading(false)))
      .catch(catchLoad(setLoadErr))
  }
  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [params])

  // Auto-refresh: silently refetch the current view (no spinner) on a gentle interval while
  // the tab is visible, and the moment it becomes visible again — new reports appear without a
  // manual reload. skipLeading because the effect above already fetched this exact view on
  // mount. The hand-rolled version this replaces listened for focus AND visibilitychange, which
  // both fire on a tab switch, and had no in-flight guard: returning to the tab sent two
  // identical /api/home requests, and a slow answer could be overtaken by the next tick.
  useEffect(() => {
    // Clearing loadErr matters: the warning above the cards describes a request that has since
    // been superseded, and left alone it would sit over a list that is once again current.
    const refetch = () =>
      api
        .get<HomeResp>(`/api/home${qs(params)}`)
        .then((r) => {
          setData(r)
          setLoadErr('')
          setLoading(false)
        })
        // A background refetch stays silent while the page has something to show; before the first
        // answer it settles the page like the initial load would (a connection loss still waits).
        .catch((e) => {
          const text = loadFailure(e, t)
          if (text === null) return
          setLoading(false)
          if (!dataRef.current) setLoadErr(text)
        })
    return startVisiblePoll(refetch, 60000, { skipLeading: true })
  }, [params])

  // Keep the form's initial values in sync with the URL
  useEffect(() => {
    form.setFieldsValue({
      q: params.q,
      kind: params.kind || undefined,
      rtype: params.rtype || undefined,
      version: params.version || undefined,
      range: params.date_from && params.date_to ? [dayjs(params.date_from), dayjs(params.date_to)] : undefined,
      sort: params.sort,
    })
  }, [params, form])

  const applyFilters = () => {
    const v = form.getFieldsValue()
    const next: Record<string, string> = { size: params.size, page: '1' }
    if (v.q) next.q = v.q
    if (v.kind) next.kind = v.kind
    if (v.rtype) next.rtype = v.rtype
    if (v.version) next.version = v.version
    if (v.range?.[0]) next.date_from = v.range[0].format('YYYY-MM-DD')
    if (v.range?.[1]) next.date_to = v.range[1].format('YYYY-MM-DD')
    if (v.sort && v.sort !== 'date_desc') next.sort = v.sort
    setAdvancedOpen(false)
    setSp(next)
  }

  const reset = () => {
    form.resetFields()
    setAdvancedOpen(false)
    setSp({})
  }

  const changePage = (page: number, size: number) => {
    setSp({ ...Object.fromEntries(sp), page: String(page), size: String(size) })
  }

  // The codes on THIS page of cards, not the whole feed: the feed is paginated and a filter change
  // replaces it, so asking about anything but what is rendered would send a third-party vendor a
  // list of symbols nobody is looking at. Memo-free, like the group buttons above — a fresh array
  // per render is cheap, and it is not what keeps the request from repeating: the silent 60s
  // refetch replaces `data` even when the cards are identical, so the hook keys its request on the
  // SYMBOLS rather than on the identity of whatever array it was handed.
  //
  // Nothing below waits on the result. `quotes` starts empty and the cards render from `data`
  // alone, so a vendor outage or a switched-off feature costs the grid a price and nothing else:
  // every card that names a code holds an EMPTY reserved line, 22px of it, forever. That is not
  // free and it is the better trade — the line is reserved from the report list alone precisely so
  // a late answer drops into a hole that is already the right size instead of re-flowing the whole
  // grid under somebody who has started reading (ReportCard's QUOTE_LINE_H says the rest). Paying
  // it while the feature is off is the price of never paying it while the feature works.
  //
  // Which lines a card shows is the administrator's configuration (ADR 0052). With the price line
  // hidden and nothing computed against it, the page asks the vendor for nothing at all.
  // Parsed once per feed, not once per card.
  const cards = useMemo(() => prepareCards(data?.cards), [data?.cards])
  const phone = useNarrow()
  const { quotes, answered: quotesAnswered } = useHomeQuoteBatch(
    favoriteMode
      ? []
      : (data?.groups || []).map((g) => (g.market && g.symbol ? `${g.market}:${g.symbol}` : '')).filter(Boolean),
    cards.needsQuotes,
  )

  const kindOptions = (data?.kinds || []).map((x) => ({ value: x, label: x }))
  const typeOptions = (data?.types || []).map((x) => ({ value: x, label: x }))
  // The server sends nothing here until a second written form exists, so the filter appears the day
  // one does and never before. It is also how the reports people wrote by hand become a set you can
  // ask for, rather than something you find one at a time.
  const versionOptions = (data?.versions || []).map((v) => ({ value: v.name, label: versionLabel(v.name, v.label, t) }))
  const advancedFilterCount = [
    params.kind,
    params.rtype,
    params.version,
    params.date_from || params.date_to,
    params.sort !== 'date_desc' ? params.sort : '',
  ].filter(Boolean).length

  // Render one entry button. A shortcut link (url = "rp:<action>[:<target>]") triggers an
  // internal action, optionally pre-selected on a specific target; a shortcut whose target the
  // viewer lacks permission for (run-analysis without run_batch, or an entry pinned to a
  // permission-gated built-in app) is hidden (returns null).
  const renderLink = (l: LinkItem) => {
    const icon = <EntryIcon icon={l.icon} url={l.url} displays={platformDisplays} />
    const res = shortcutOfUrl(l.url)
    if (res) {
      const perm = shortcutPerm(res)
      if (perm && !can(perm)) return null
      // An entry button pinned to an app the reader's OU has closed (ADR 0048) is hidden like one
      // pinned to an app the reader lacks the permission for.
      const appKey = shortcutAppKey(res)
      if (appKey && !appAccess.isOpen(appKey)) return null
      const installation = platformPinId(appKey)
      if (installation) {
        // Until the directory answers nothing is shown (no flash of a button that may vanish); if it cannot be
        // read the access list alone decides. A page of the directory that does not hold the app proves nothing.
        if (directory.loading) return null
        if (!directory.failed) {
          const entry = directory.items.find((i) => i.installationId === installation)
          if (entry ? !entry.openable : !directory.nextCursor) return null
        }
      }
      return (
        <Button key={l.id} icon={icon} onClick={() => triggerShortcut(res.shortcut, navigate, res.param)}>
          {linkDisplayLabel(l, t, platformNames)}
        </Button>
      )
    }
    const newTab = l.newTab !== false // default: open in a new tab
    return (
      <Button key={l.id} icon={icon} href={l.url} target={newTab ? '_blank' : undefined} rel={newTab ? 'noreferrer' : undefined}>
        {linkDisplayLabel(l, t)}
      </Button>
    )
  }
  const allLinks = data?.links || []
  const linkGroups = [...(data?.linkGroups || [])].sort((a, b) => a.ord - b.ord)
  const topLinks = allLinks.filter((l) => !(l.groupId && l.groupId > 0))
  // A group's buttons (run-batch-gated ones dropped), memo-free: recomputed per render is cheap.
  const groupButtons = (gid: number) =>
    allLinks
      .filter((l) => l.groupId === gid)
      .sort((a, b) => a.ord - b.ord)
      .map(renderLink)
      .filter(Boolean)
  const toggleGroup = (id: number) => setOpenGroups((o) => ({ ...o, [id]: !o[id] }))
  // A folded group (expand/popover/modal) shows one trigger button: its admin-chosen icon (or a
  // folder by default) + name, with a small down caret to signal it opens more. The caret points
  // down and the popover opens downward (placement="bottom") so the two agree.
  const renderTrigger = (g: (typeof linkGroups)[number]) => {
    const buttons = groupButtons(g.id)
    if (buttons.length === 0) return null
    const label = g.name || t('home.more')
    const GroupIcon = g.icon ? linkIconComponent(g.icon) : FolderOutlined
    const inner = (
      <>
        {label} <DownOutlined style={{ fontSize: 11 }} />
      </>
    )
    if (g.mode === 'popover') {
      return (
        <Popover
          key={g.id}
          trigger="click"
          placement="bottom"
          open={!!openGroups[g.id]}
          onOpenChange={(v) => setOpenGroups((o) => ({ ...o, [g.id]: v }))}
          content={
            <Space size={[8, 8]} wrap style={{ maxWidth: 320 }} onClickCapture={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))}>
              {buttons}
            </Space>
          }
        >
          <Button icon={<GroupIcon />}>{inner}</Button>
        </Popover>
      )
    }
    return (
      <Button key={g.id} icon={<GroupIcon />} onClick={() => toggleGroup(g.id)}>
        {inner}
      </Button>
    )
  }

  // Folding-group trigger buttons (popover / expand / modal groups — 'row' groups render their
  // own line below), computed once so the triggers row only renders when there is at least one.
  const groupTriggers = linkGroups.filter((g) => g.mode !== 'row').map(renderTrigger).filter(Boolean)

  // The popover hangs off the search field's suffix, so React events from its portal bubble into
  // that antd Input, whose wrapper takes focus on any click inside it: a Select opened here lost
  // focus at once and closed, and Enter in the keyword box reached the search field too.
  const keepInPopover = (e: { stopPropagation: () => void }) => e.stopPropagation()
  const advancedSearch = (
    <div className="rp-home-advanced-popover">
      <Form form={form} layout="vertical" onFinish={applyFilters} onClick={keepInPopover} onMouseDown={keepInPopover} onKeyDown={keepInPopover}>
        <Row gutter={16}>
          <Col xs={24} md={8}>
            <Form.Item name="q" label={t('home.keyword')}>
              <Input allowClear placeholder={t('home.keyword')} onPressEnter={applyFilters} />
            </Form.Item>
          </Col>
          <Col xs={24} md={8}>
            <Form.Item name="kind" label={t('home.category')}>
              {/* Loading, not an empty list: the categories come from the same answer as the
                  cards, and an empty dropdown reads as "there are none". */}
              <Select allowClear showSearch loading={!data} options={kindOptions} placeholder={t('home.category')} />
            </Form.Item>
          </Col>
          <Col xs={24} md={8}>
            <Form.Item name="rtype" label={t('home.type')}>
              <Select allowClear showSearch loading={!data} options={typeOptions} placeholder={t('home.type')} />
            </Form.Item>
          </Col>
          {versionOptions.length > 0 && (
            <Col xs={24} md={8}>
              <Form.Item name="version" label={t('home.version')}>
                <Select allowClear showSearch loading={!data} options={versionOptions} placeholder={t('home.version')} />
              </Form.Item>
            </Col>
          )}
          <Col xs={24} md={8}>
            <Form.Item name="range" label={t('home.dateRange')}>
              <RangePicker style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col xs={24} md={8}>
            <Form.Item name="sort" label={t('home.sort')}>
              <Select
                options={[
                  { value: 'date_desc', label: t('sort.dateDesc') },
                  { value: 'date_asc', label: t('sort.dateAsc') },
                ]}
              />
            </Form.Item>
          </Col>
          <Col span={24}>
            <Space className="rp-home-advanced-popover__actions">
              <Button type="primary" htmlType="submit">
                {t('home.search')}
              </Button>
              <Button onClick={reset}>{t('home.reset')}</Button>
            </Space>
          </Col>
        </Row>
      </Form>
    </div>
  )

  return (
    <Space orientation="vertical" size={24} style={{ width: '100%' }}>
      {/* Hero: main search */}
      <div style={{ textAlign: 'center', paddingTop: 24 }}>
        <Typography.Title
          level={3}
          style={{ marginBottom: 20, display: 'inline-flex', alignItems: 'center', gap: 10 }}
        >
          <SiteLogo size={28} color={token.colorPrimary} />
          {title}
        </Typography.Title>
        <div className="rp-home-search-row">
          <div className="rp-home-search-row__input">
            <Omnibox
              initial={params.q}
              suffix={!favoriteMode ? (
                <Popover
                  trigger="click"
                  placement="bottomRight"
                  open={advancedOpen}
                  onOpenChange={setAdvancedOpen}
                  destroyOnHidden
                  title={t('home.advanced')}
                  content={advancedSearch}
                >
                  <Badge count={advancedFilterCount} size="small">
                    <Button
                      type="text"
                      size="small"
                      className="rp-home-search-row__advanced"
                      icon={<FilterOutlined />}
                      aria-label={advancedFilterCount ? `${t('home.advanced')} (${advancedFilterCount})` : t('home.advanced')}
                      aria-expanded={advancedOpen}
                      title={t('home.advanced')}
                    >
                      <span className="rp-home-search-row__advanced-label">{t('home.advanced')}</span>
                    </Button>
                  </Badge>
                </Popover>
              ) : undefined}
            />
          </div>
        </div>
      </div>

      {/* Quick links: ungrouped buttons inline + admin-defined groups, each shown per its
          own mode (own row / inline expand / floating popover / modal dialog). */}
      {(topLinks.length > 0 || linkGroups.length > 0) && (
        <div style={{ textAlign: 'center' }}>
          <Space orientation="vertical" size={12} style={{ width: '100%' }}>
            {/* Row 1: the ungrouped top-level entry buttons. */}
            {topLinks.length > 0 && (
              <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                {topLinks.map(renderLink)}
              </Space>
            )}
            {/* Row 2: the folding-group triggers on their own line, so groups can grow and wrap
                independently without crowding the entry buttons above. */}
            {groupTriggers.length > 0 && (
              <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                {groupTriggers}
              </Space>
            )}
            {/* Own-row groups, and inline-expand groups when open — each on its own line. */}
            {linkGroups.map((g) => {
              const buttons = groupButtons(g.id)
              if (buttons.length === 0) return null
              if (g.mode === 'row')
                return (
                  <Space key={g.id} size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                    {g.showLabel && g.name && (
                      <Typography.Text type="secondary" style={{ marginInlineEnd: 4 }}>
                        {g.name}
                      </Typography.Text>
                    )}
                    {buttons}
                  </Space>
                )
              if (g.mode === 'expand' && openGroups[g.id])
                return (
                  <div key={g.id} className="rp-reveal" style={{ textAlign: 'center' }}>
                    <Space size={[8, 8]} wrap style={{ justifyContent: 'center' }}>
                      {buttons}
                    </Space>
                  </div>
                )
              return null
            })}
          </Space>
        </div>
      )}

      {/* Modal-mode groups open their buttons in a centered dialog. */}
      {linkGroups
        .filter((g) => g.mode === 'modal')
        .map((g) => (
          <Modal key={g.id} open={!!openGroups[g.id]} onCancel={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))} footer={null} title={g.name || t('home.more')}>
            <Space size={[8, 8]} wrap onClickCapture={() => setOpenGroups((o) => ({ ...o, [g.id]: false }))}>
              {groupButtons(g.id)}
            </Space>
          </Modal>
        ))}

      <div style={{ display: 'flex', justifyContent: 'center' }}>
        <Segmented
          value={favoriteMode ? 'favorites' : 'reports'}
          options={[
            { label: t('favorite.reports'), value: 'reports' },
            { label: `${t('favorite.title')} (${favorites.items.length})`, value: 'favorites' },
          ]}
          onChange={(value) => {
            const next = Object.fromEntries(sp)
            if (value === 'favorites') next.view = 'favorites'
            else delete next.view
            setSp(next)
          }}
        />
      </div>

      {/* Card list */}
      {favoriteMode ? (
        <FavoritesGrid
          items={favorites.items}
          loading={!favorites.loaded || favorites.loading}
          error={favorites.error}
          reordering={favorites.reordering}
          onRetry={() => void favorites.ensureLoaded(true).catch(() => {})}
          onReorder={favorites.reorder}
        />
      ) : <Spin spinning={loading}>
        {/* A filter change that fails leaves the PREVIOUS answer on screen, which under the new
            filters is the wrong one. Say so above it rather than passing it off as the result. */}
        {loadErr && data && (
          <Alert
            type="warning"
            showIcon
            title={t('common.loadFailedContent')}
            description={loadErr}
            action={<Button size="small" onClick={load}>{t('common.retry')}</Button>}
          />
        )}
        {loadErr && !data ? (
          <Result
            status="warning"
            title={t('common.loadFailedContent')}
            subTitle={loadErr}
            extra={<Button onClick={load}>{t('common.retry')}</Button>}
          />
        ) : data && data.groups.length === 0 ? (
          <Empty description={t('home.empty')} style={{ padding: '60px 0' }} />
        ) : (
          <Row gutter={[16, 16]}>
            {data?.groups.map((g) => (
              <Col key={g.key} xs={24} sm={12} lg={8} xl={6}>
                <ReportCard
                  g={g}
                  kindColors={data.kindColors}
                  quote={quotes.get(`${g.market}${g.symbol}`)}
                  cards={cards}
                  quotesAnswered={quotesAnswered}
                  phone={phone}
                />
              </Col>
            ))}
          </Row>
        )}
      </Spin>}

      {/* Pagination — flex-centered (textAlign doesn't center antd's flex Pagination) */}
      {!favoriteMode && !!data && data.totalRuns > 0 && (
        <div style={{ display: 'flex', justifyContent: 'center', paddingTop: 8 }}>
          <Pagination
            current={data.page}
            pageSize={Number(params.size)}
            total={data.totalRuns}
            showSizeChanger
            pageSizeOptions={['15', '30', '50']}
            onChange={changePage}
            showTotal={(total) => `${total} ${t('home.reports')}`}
          />
        </div>
      )}
    </Space>
  )
}
