import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { useSearchParams } from 'react-router'
import { Alert, Button, Tabs, Tag, Typography } from 'antd'
import { ApiOutlined, DownOutlined, ExportOutlined, KeyOutlined, UpOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import LoadGate from '../components/LoadGate'
import McpTokensPanel from '../components/McpTokensPanel'
import CodeSnippet from '../components/CodeSnippet'
import CopyField from '../components/CopyField'
import Expand from '../components/Expand'
import type { McpAuthMethods } from '../api/mcp'
import { mcpEndpoint } from '../lib/mcp'
import {
  MCP_CLIENTS,
  TOKEN_PLACEHOLDER,
  clientName,
  clientPaths,
  clientsOf,
  tokenSnippets,
  clientUnavailableKey,
  type McpClient,
  type McpClientGroup,
  type McpSnippet,
} from '../lib/mcpClients'
import { useMcpTokenSource } from '../lib/useMcpTokenSource'
import { MCP_CLIENT_ICONS } from '../lib/mcpClientIcons'

// Connect an AI assistant (ADR 0050). Most readers use a chat app, not a command line, so the page is two
// tabs: "Add an assistant" (pick the app, then one card with the address and the numbered clicks) and the
// account's connected assistants and tokens. The address appears once, in the card, where the steps say to
// paste it. A personal token is the advanced fallback behind one link, for an assistant that cannot do the
// sign-in round trip. The route is behind RequireMcp, so nobody reaches it where MCP is unavailable.

const GROUPS: McpClientGroup[] = ['chat', 'dev']

type TabKey = 'add' | 'manage'

export default function ConnectPage() {
  const { t } = useTranslation()
  // One request for the whole page: the address, the guide and the token panel all read this one answer.
  const source = useMcpTokenSource()
  const { data, error, loading, reload } = source
  // The chosen assistant and tab live in the address: a token creation that leaves for an identity provider
  // returns to the same address, and the one-time dialog must show the assistant the reader had chosen. A chat
  // app is chosen when the address names none, so the page never opens on an empty prompt.
  const [params, setParams] = useSearchParams()
  const client = MCP_CLIENTS.find((c) => c.id === params.get('client')) ?? MCP_CLIENTS[0]
  const tab: TabKey = params.get('tab') === 'manage' ? 'manage' : 'add'
  const go = (next: { client?: string; tab?: TabKey }) => {
    const p = new URLSearchParams(params)
    const id = next.client ?? client.id
    if (id === MCP_CLIENTS[0].id) p.delete('client'); else p.set('client', id)
    if ((next.tab ?? tab) === 'manage') p.set('tab', 'manage'); else p.delete('tab')
    setParams(p, { replace: true })
  }
  const url = mcpEndpoint(data?.public_url)
  // What the account's unit lets assistants sign in with. Until the answer arrives nothing is marked.
  const methods = data?.policy.auth_methods

  return (
    <div className="rp-connect-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>{t('connect.navTitle')}</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('connect.intro')}</Typography.Paragraph>
      </div>
      <LoadGate loading={loading} error={error} onRetry={() => void reload()} minHeight={200} title={t('connect.loadFailed')}>
        <Tabs
          activeKey={tab}
          onChange={(k) => go({ tab: k as TabKey })}
          items={[
            {
              key: 'add',
              label: t('connect.tab.add'),
              children: (
                <div className="rp-connect-add">
                  <Picker selected={client.id} methods={methods} onSelect={(id) => go({ client: id })} />
                  <Guide key={client.id} client={client} url={url} methods={methods} onCreateToken={() => go({ tab: 'manage' })} />
                </div>
              ),
            },
            {
              key: 'manage',
              label: t('connect.tab.manage'),
              // Rendered while hidden: the panel resumes a token creation interrupted by a sign-in round trip,
              // and a new token's dialog must be able to open from either tab.
              forceRender: true,
              children: (
                <div className="rp-connect-add">
                  <Typography.Text type="secondary" className="rp-connect-token-for">
                    <ClientIcon id={client.id} />{t('connect.tokenFor', { name: clientName(client, t) })}
                  </Typography.Text>
                  <McpTokensPanel client={client} source={source} />
                </div>
              ),
            },
          ]}
        />
      </LoadGate>
    </div>
  )
}

/**
 * The assistants as one compact row of choices per group; developer tools sit under their own label. Each
 * group is a radio group in the WAI-ARIA sense: one tab stop (the chosen chip, or the first), arrow keys move
 * the choice.
 */
function Picker({ selected, methods, onSelect }: { selected: string; methods?: McpAuthMethods; onSelect: (id: string) => void }) {
  const { t } = useTranslation()
  return (
    <div className="rp-connect-picker">
      {GROUPS.map((group) => <PickerGroup key={group} group={group} label={t(`connect.group.${group}`)} selected={selected} methods={methods} onSelect={onSelect} />)}
    </div>
  )
}

/** How long a picker fold plays, in ms. index.css's .rp-connect-chip transition uses the same 0.2s. */
const FOLD_MS = 200
const reducedMotion = () => !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

/**
 * One group: its featured chips, the "More" toggle with the count it hides, the rest (unfolded with motion), and
 * the open-ended entry last. The group starts unfolded when the chosen assistant is one of the hidden ones.
 */
function PickerGroup({ group, label, selected, methods, onSelect }: { group: McpClientGroup; label: string; selected: string; methods?: McpAuthMethods; onSelect: (id: string) => void }) {
  const { t } = useTranslation()
  const refs = useRef(new Map<string, HTMLButtonElement>())
  const featured = clientsOf(group, 'featured')
  const more = clientsOf(group, 'more')
  const end = clientsOf(group, 'end')
  const [open, setOpen] = useState(() => more.some((c) => c.id === selected))
  // The unfolded chips flow on in the same row, so the fold is played on the chips and on the row's height:
  // chips carry rp-connect-chip--folded (faded, slightly shrunk) while closed or about to open, and a CSS
  // transition moves them between the two looks, so a toggle pressed mid-fold turns them back from where
  // they are. Closed chips are removed once the fold has played. The chosen assistant never folds: it stays
  // where it is, the same element, folded or not. Only a toggle the reader pressed animates.
  const [moreShown, setMoreShown] = useState(open)
  const [settled, setSettled] = useState(true)
  if (open && !moreShown) setMoreShown(true)
  const closing = moreShown && !open
  useEffect(() => {
    if (!closing) return
    if (reducedMotion()) { setMoreShown(false); return }
    const timer = setTimeout(() => { captureHeight(); setMoreShown(false) }, FOLD_MS)
    return () => clearTimeout(timer)
  }, [closing])
  // Opening starts from the folded look and settles on the next frame, so the transition has a start.
  useEffect(() => {
    if (settled) return
    const frame = requestAnimationFrame(() => setSettled(true))
    return () => cancelAnimationFrame(frame)
  }, [settled])
  const toggle = () => {
    // Opening mounts the chips now; closing removes them when the fade ends (captured there).
    if (!open && !moreShown) captureHeight()
    // Chips still on screen mid-fold turn straight back; only freshly mounted ones start from folded.
    if (!open && !moreShown && !reducedMotion()) setSettled(false)
    setOpen((v) => !v)
  }
  // The row's height follows its chips. It is read live just before the chips are added or removed (so a
  // reflow since, or a fold still easing, is where it starts from), then eased to the height after.
  const row = useRef<HTMLDivElement>(null)
  const fromHeight = useRef<number | null>(null)
  // The chips that stay (the chosen one, Other) are moved too, from where they were: otherwise they jump to
  // their new place the moment the folded chips leave, which reads as a flash.
  const fromRects = useRef(new Map<string, DOMRect>())
  const captureHeight = () => {
    if (!row.current || reducedMotion()) return
    fromHeight.current = row.current.getBoundingClientRect().height
    fromRects.current = new Map([...refs.current].map(([id, el]) => [id, el.getBoundingClientRect()]))
  }
  useLayoutEffect(() => {
    const el = row.current
    const from = fromHeight.current
    fromHeight.current = null
    if (!el || from === null) return
    const reset = () => { el.style.height = ''; el.style.overflow = ''; el.style.overflowClipMargin = ''; el.style.transition = '' }
    reset()
    const to = el.getBoundingClientRect().height
    const rects = fromRects.current
    fromRects.current = new Map()
    for (const [id, chip] of refs.current) {
      const was = rects.get(id)
      if (!was) continue
      const now = chip.getBoundingClientRect()
      const dx = was.left - now.left
      const dy = was.top - now.top
      if (Math.abs(dx) < 0.5 && Math.abs(dy) < 0.5) continue
      chip.style.transition = 'none'
      chip.style.transform = `translate(${dx}px, ${dy}px)`
      void chip.offsetWidth
      chip.style.transition = ''
      chip.style.transform = ''
    }
    if (from === to) return
    // clip, with a margin, rather than hidden: the chosen chip's ring and a focus outline stay visible.
    el.style.overflow = 'clip'
    el.style.overflowClipMargin = '4px'
    el.style.height = `${from}px`
    void el.offsetHeight
    el.style.transition = `height ${FOLD_MS}ms ease`
    el.style.height = `${to}px`
    const timer = setTimeout(reset, FOLD_MS + 20)
    return () => { clearTimeout(timer); reset() }
  }, [moreShown])
  const folded = (c: McpClient) => (!open || !settled) && c.id !== selected
  const panelChips = moreShown ? more : more.filter((c) => c.id === selected)
  // The chips a reader can reach now, in the order they appear: arrow keys move through exactly these.
  // Folded, the chosen hidden chip stays between the featured ones and Other, so one chip is always checked.
  const visible = [...featured, ...(open ? more : more.filter((c) => c.id === selected)), ...end]
  const ids = visible.map((c) => c.id)
  const stop = ids.includes(selected) ? selected : ids[0]
  const onKey = (e: KeyboardEvent, i: number) => {
    const step = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 0
    if (!step) return
    e.preventDefault()
    const id = ids[(i + step + ids.length) % ids.length]
    onSelect(id)
    refs.current.get(id)?.focus()
  }
  const chip = (c: McpClient, motion = '') => {
    // An assistant the unit's sign-in methods leave no way to connect stays choosable, so the reader
    // can read why, but it is marked and its reason is on the chip.
    const off = !clientPaths(c, methods).available
    const i = ids.indexOf(c.id)
    return (
      <button
        key={c.id}
        ref={(el) => { if (el) refs.current.set(c.id, el); else refs.current.delete(c.id) }}
        type="button"
        role="radio"
        aria-checked={c.id === selected}
        tabIndex={c.id === stop ? 0 : -1}
        title={off ? t(clientUnavailableKey(c, methods)) : undefined}
        className={`rp-connect-chip${c.id === selected ? ' rp-connect-chip--on' : ''}${off ? ' rp-connect-chip--off' : ''}${motion}`}
        inert={motion !== '' || undefined}
        onClick={() => onSelect(c.id)}
        onKeyDown={(e) => onKey(e, i)}
      ><ClientIcon id={c.id} />{clientName(c, t)}</button>
    )
  }
  const panelId = `rp-connect-more-${group}`
  return (
    <div className="rp-connect-picker__group">
      <Typography.Text type="secondary" className="rp-connect-picker__label">{label}</Typography.Text>
      <div className="rp-connect-chipbar">
        <div ref={row} className="rp-connect-chips" role="radiogroup" aria-label={label}>
          {featured.map((c) => chip(c))}
          <div className="rp-connect-more" id={panelId}>
            {panelChips.map((c) => chip(c, folded(c) ? ' rp-connect-chip--folded' : ''))}
          </div>
          {end.map((c) => chip(c))}
        </div>
        {more.length > 0 && (
          <button type="button" className="rp-connect-more-toggle" aria-expanded={open} aria-controls={panelId} onClick={toggle}>
            {open ? t('connect.less') : t('connect.more', { count: more.length })}
            {open ? <UpOutlined /> : <DownOutlined />}
          </button>
        )}
      </div>
    </div>
  )
}

/** The assistant's logo, decorative: its name is always written next to it. The markup is a bundled file. */
function ClientIcon({ id }: { id: string }) {
  const svg = MCP_CLIENT_ICONS[id]
  // A product with no mark in the icon package gets a neutral generic one, never an empty gap.
  return svg
    ? <span className="rp-connect-icon" aria-hidden="true" dangerouslySetInnerHTML={{ __html: svg }} />
    : <span className="rp-connect-icon" aria-hidden="true"><ApiOutlined /></span>
}

/** A block to paste: collapsed when it is long, with its own copy button. `withToken` names the token copy. */
function SnippetBlock({ snippet, withToken = false }: { snippet: McpSnippet; withToken?: boolean }) {
  const { t } = useTranslation()
  const label = t(`connect.snippet.${snippet.kind}`)
  return <CodeSnippet label={withToken ? t('connect.snippetWithToken', { label }) : label} text={snippet.text} />
}

function StepList({ keys, url }: { keys: string[]; url: string }) {
  const { t } = useTranslation()
  return (
    <ol className="rp-connect-steps">
      {keys.map((key) => <li key={key}>{t(key, { url })}</li>)}
    </ol>
  )
}

function Guide({ client, url, methods, onCreateToken }: { client: McpClient; url: string; methods?: McpAuthMethods; onCreateToken: () => void }) {
  const { t } = useTranslation()
  // The paths the client has AND the unit allows. `tokenOnly` is the token path being the only one left, whether
  // the client never had another or the unit switched it off.
  const { oauth, token, available } = clientPaths(client, methods)
  const tokenOnly = !oauth && token
  // A token-only client's own steps are already token steps; a client that merely lost OAuth has OAuth steps that no longer apply.
  const ownSteps = available && (oauth || client.auth === 'token')
  const [tokenOpen, setTokenOpen] = useState(false)
  const name = clientName(client, t)
  const docs = [{ name: client.nameKey ? 'MCP' : client.name, url: client.docUrl }, ...(client.moreDocs ?? [])]

  // The token path, as its own titled part of the card: create the token, then paste the copy that carries
  // it. A token-only client already showed its configuration above, so it is not repeated here.
  const tokenBody = (
    <div className="rp-connect-token">
      {!tokenOnly && <Typography.Text strong>{t('connect.tokenHeading')}</Typography.Text>}
      <Typography.Text type="secondary">{t('connect.tokenNeeded')}</Typography.Text>
      {client.tokenSteps && <StepList keys={client.tokenSteps} url={url} />}
      <div>
        <Button icon={<KeyOutlined />} onClick={onCreateToken}>{t('connect.tokenCreate')}</Button>
      </div>
      {!tokenOnly && tokenSnippets(client, url, TOKEN_PLACEHOLDER).map((sn) => <SnippetBlock key={sn.text} snippet={sn} withToken />)}
      {client.tokenSnippet && <Typography.Text type="secondary">{t('connect.tokenFilled')}</Typography.Text>}
    </div>
  )

  return (
    <section className="rp-connect-guide" aria-labelledby="rp-connect-guide">
      <div className="rp-connect-guide__head">
        <ClientIcon id={client.id} />
        <Typography.Title level={5} id="rp-connect-guide" style={{ margin: 0 }}>{t('connect.stepsTitle', { name })}</Typography.Title>
        {tokenOnly && <Tag>{t('connect.auth.token')}</Tag>}
      </div>
      {!available && <Alert type="warning" showIcon title={t(clientUnavailableKey(client, methods))} />}
      {/* The address once, at the top of the card: every guide's steps refer to it. */}
      {available && <CopyField label={t('connect.address')} value={url} size="middle" />}
      {tokenOnly && <Typography.Text type="secondary">{t(client.auth === 'token' ? 'connect.tokenOnly' : 'connect.oauthOff', { name })}</Typography.Text>}
      {ownSteps && <StepList keys={client.steps} url={url} />}
      {oauth && client.oauthSnippet && <SnippetBlock snippet={client.oauthSnippet(url)} />}
      {tokenOnly && tokenSnippets(client, url, TOKEN_PLACEHOLDER).map((sn) => <SnippetBlock key={sn.text} snippet={sn} />)}
      {tokenOnly && tokenBody}
      {available && (client.notes ?? []).length > 0 && (
        <ul className="rp-connect-notes">
          {(client.notes ?? []).map((key) => <li key={key}>{t(key)}</li>)}
        </ul>
      )}
      <div className="rp-connect-guide__foot">
        {docs.map((d) => (
          <Typography.Link key={d.url} href={d.url} target="_blank" rel="noopener noreferrer">
            {t('connect.docs', { name: d.name })} <ExportOutlined />
          </Typography.Link>
        ))}
        {token && oauth && (
          <Button type="link" size="small" className="rp-connect-guide__token" aria-expanded={tokenOpen} onClick={() => setTokenOpen((v) => !v)}>
            {t('connect.tokenSwitch')}
          </Button>
        )}
      </div>
      {token && oauth && <Expand open={tokenOpen}>{tokenBody}</Expand>}
    </section>
  )
}
