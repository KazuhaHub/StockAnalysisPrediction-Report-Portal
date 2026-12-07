import { useState } from 'react'
import { Button, Tabs, Tag, Typography } from 'antd'
import { ExportOutlined, KeyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import LoadGate from '../components/LoadGate'
import McpTokensPanel from '../components/McpTokensPanel'
import CodeSnippet from '../components/CodeSnippet'
import CopyField from '../components/CopyField'
import Expand from '../components/Expand'
import { mcpEndpoint } from '../lib/mcp'
import {
  MCP_CLIENTS,
  TOKEN_PLACEHOLDER,
  clientHasOAuth,
  clientHasToken,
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
  // A chat app is chosen from the start, so the page never opens on an empty prompt.
  const [selected, setSelected] = useState<string>(MCP_CLIENTS[0].id)
  const [tab, setTab] = useState<TabKey>('add')

  const client = MCP_CLIENTS.find((c) => c.id === selected) ?? MCP_CLIENTS[0]
  const url = mcpEndpoint(data?.public_url)

  return (
    <div className="rp-connect-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>{t('connect.navTitle')}</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('connect.intro')}</Typography.Paragraph>
      </div>
      <LoadGate loading={loading} error={error} onRetry={() => void reload()} minHeight={200} title={t('connect.loadFailed')}>
        <Tabs
          activeKey={tab}
          onChange={(k) => setTab(k as TabKey)}
          items={[
            {
              key: 'add',
              label: t('connect.tab.add'),
              children: (
                <div className="rp-connect-add">
                  <Picker selected={client.id} onSelect={setSelected} />
                  <Guide key={client.id} client={client} url={url} onCreateToken={() => setTab('manage')} />
                </div>
              ),
            },
            {
              key: 'manage',
              label: t('connect.tab.manage'),
              // Rendered while hidden: the panel resumes a token creation interrupted by a sign-in round trip,
              // and a new token's dialog must be able to open from either tab.
              forceRender: true,
              children: <McpTokensPanel client={client} source={source} />,
            },
          ]}
        />
      </LoadGate>
    </div>
  )
}

/** The assistants as one compact row of choices per group; developer tools sit under their own label. */
function Picker({ selected, onSelect }: { selected: string; onSelect: (id: string) => void }) {
  const { t } = useTranslation()
  return (
    <div className="rp-connect-picker">
      {GROUPS.map((group) => (
        <div key={group} className="rp-connect-picker__group">
          <Typography.Text type="secondary" className="rp-connect-picker__label">{t(`connect.group.${group}`)}</Typography.Text>
          <div className="rp-connect-chips" role="radiogroup" aria-label={t(`connect.group.${group}`)}>
            {MCP_CLIENTS.filter((c) => c.group === group).map((c) => (
              <button
                key={c.id}
                type="button"
                role="radio"
                aria-checked={c.id === selected}
                className={c.id === selected ? 'rp-connect-chip rp-connect-chip--on' : 'rp-connect-chip'}
                onClick={() => onSelect(c.id)}
              ><ClientIcon id={c.id} />{c.name}</button>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}

/** The assistant's logo, decorative: its name is always written next to it. The markup is a bundled file. */
function ClientIcon({ id }: { id: string }) {
  const svg = MCP_CLIENT_ICONS[id]
  return svg ? <span className="rp-connect-icon" aria-hidden="true" dangerouslySetInnerHTML={{ __html: svg }} /> : null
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

function Guide({ client, url, onCreateToken }: { client: McpClient; url: string; onCreateToken: () => void }) {
  const { t } = useTranslation()
  const oauth = clientHasOAuth(client)
  const tokenOnly = client.auth === 'token'
  const token = clientHasToken(client)
  const [tokenOpen, setTokenOpen] = useState(false)
  const docs = [{ name: client.name, url: client.docUrl }, ...(client.moreDocs ?? [])]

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
      {client.tokenSnippet && !tokenOnly && <SnippetBlock snippet={client.tokenSnippet(url, TOKEN_PLACEHOLDER)} withToken />}
      {client.tokenSnippet && <Typography.Text type="secondary">{t('connect.tokenFilled')}</Typography.Text>}
    </div>
  )

  return (
    <section className="rp-connect-guide" aria-labelledby="rp-connect-guide">
      <div className="rp-connect-guide__head">
        <ClientIcon id={client.id} />
        <Typography.Title level={5} id="rp-connect-guide" style={{ margin: 0 }}>{t('connect.stepsTitle', { name: client.name })}</Typography.Title>
        {tokenOnly && <Tag>{t('connect.auth.token')}</Tag>}
      </div>
      {/* The address once, at the top of the card: every guide's steps refer to it. */}
      <CopyField label={t('connect.address')} value={url} size="middle" />
      {tokenOnly && <Typography.Text type="secondary">{t('connect.tokenOnly', { name: client.name })}</Typography.Text>}
      <StepList keys={client.steps} url={url} />
      {oauth && client.oauthSnippet && <SnippetBlock snippet={client.oauthSnippet(url)} />}
      {tokenOnly && client.tokenSnippet && <SnippetBlock snippet={client.tokenSnippet(url, TOKEN_PLACEHOLDER)} />}
      {tokenOnly && tokenBody}
      {(client.notes ?? []).length > 0 && (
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
        {token && !tokenOnly && (
          <Button type="link" size="small" className="rp-connect-guide__token" aria-expanded={tokenOpen} onClick={() => setTokenOpen((v) => !v)}>
            {t('connect.tokenSwitch')}
          </Button>
        )}
      </div>
      {token && !tokenOnly && <Expand open={tokenOpen}>{tokenBody}</Expand>}
    </section>
  )
}
