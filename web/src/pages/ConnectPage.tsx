import { useState } from 'react'
import { Alert, Collapse, Space, Steps, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import LoadGate from '../components/LoadGate'
import McpTokensPanel from '../components/McpTokensPanel'
import CodeSnippet from '../components/CodeSnippet'
import CopyField from '../components/CopyField'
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

// Connect an AI assistant (ADR 0050). Most readers use a chat app, not a command line, so the page leads
// with what they can do without one: copy the address, pick the app, follow the numbered clicks, sign in on
// the portal page that opens and approve. A personal token is the advanced fallback, for an assistant that
// cannot do that round trip. The route is behind RequireMcp, so nobody reaches it where MCP is unavailable.

const GROUPS: McpClientGroup[] = ['chat', 'dev']

export default function ConnectPage() {
  const { t } = useTranslation()
  // One request for the whole page: the address, the guide and the token panel all read this one answer.
  const source = useMcpTokenSource()
  const { data, error, loading, reload } = source
  const [selected, setSelected] = useState<string>('')

  const client = MCP_CLIENTS.find((c) => c.id === selected)
  const url = mcpEndpoint(data?.public_url)

  return (
    <div className="rp-connect-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>{t('connect.navTitle')}</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('connect.intro')}</Typography.Paragraph>
      </div>
      <LoadGate loading={loading} error={error} onRetry={() => void reload()} minHeight={200} title={t('connect.loadFailed')}>
        <AddressCard url={url} />
        <section className="rp-connect-section" aria-labelledby="rp-connect-choose">
          <Typography.Title level={4} id="rp-connect-choose" style={{ margin: 0 }}>{t('connect.chooseTitle')}</Typography.Title>
          <Collapse
            ghost
            defaultActiveKey={['chat']}
            items={GROUPS.map((group) => ({
              key: group,
              label: <Typography.Text strong>{t(`connect.group.${group}`)}</Typography.Text>,
              children: (
                <div className="rp-connect-cards" role="radiogroup" aria-label={t(`connect.group.${group}`)}>
                  {MCP_CLIENTS.filter((c) => c.group === group).map((c) => (
                    <button
                      key={c.id}
                      type="button"
                      role="radio"
                      aria-checked={c.id === selected}
                      className={c.id === selected ? 'rp-connect-card rp-connect-card--on' : 'rp-connect-card'}
                      onClick={() => setSelected(c.id)}
                    >
                      <span className="rp-connect-card__name">{c.name}</span>
                      <span className="rp-connect-card__auth">{t(`connect.auth.${c.auth}`)}</span>
                    </button>
                  ))}
                </div>
              ),
            }))}
          />
        </section>
        {client ? <Guide key={client.id} client={client} url={url} /> : <Typography.Text type="secondary">{t('connect.pick')}</Typography.Text>}
        {/* The account's own tokens and connected apps: create, list, revoke. One instance for the page, which
            also shows the chosen assistant's configuration with the new token filled in. */}
        <McpTokensPanel client={client} source={source} />
      </LoadGate>
    </div>
  )
}

function AddressCard({ url }: { url: string }) {
  const { t } = useTranslation()
  return (
    <section className="rp-connect-address">
      <CopyField label={t('connect.address')} value={url} />
      <Typography.Text type="secondary">{t('connect.addressNote')}</Typography.Text>
      <Typography.Text type="secondary">{t('connect.whatItDoes')}</Typography.Text>
    </section>
  )
}

/** A block to paste: collapsed when it is long, with its own copy button. */
function SnippetBlock({ snippet }: { snippet: McpSnippet }) {
  const { t } = useTranslation()
  return <CodeSnippet label={t(`connect.snippet.${snippet.kind}`)} text={snippet.text} />
}

function Guide({ client, url }: { client: McpClient; url: string }) {
  const { t } = useTranslation()
  const oauth = clientHasOAuth(client)
  const token = clientHasToken(client)
  const steps = (keys: string[]) => (
    <Steps
      orientation="vertical"
      size="small"
      items={keys.map((key) => ({ title: <span className="rp-connect-step">{t(key, { url })}</span>, status: 'process' as const }))}
    />
  )
  return (
    <section className="rp-connect-guide" aria-labelledby="rp-connect-guide">
      <Typography.Title level={4} id="rp-connect-guide" style={{ margin: 0 }}>{t('connect.stepsTitle', { name: client.name })}</Typography.Title>
      {client.auth === 'token' && <Alert type="info" showIcon title={t('connect.tokenOnly', { name: client.name })} />}
      {/* The bare address again, where the steps say to paste or fill it in: even a configuration that carries
          the address does not help a form that asks for it on its own. */}
      <CopyField label={t('connect.address')} value={url} size="middle" />
      {steps(client.steps)}
      {oauth && client.oauthSnippet && <SnippetBlock snippet={client.oauthSnippet(url)} />}
      {client.auth === 'token' && client.tokenSnippet && <SnippetBlock snippet={client.tokenSnippet(url, TOKEN_PLACEHOLDER)} />}
      {(client.notes ?? []).map((key) => <Alert key={key} type="info" showIcon title={t(key)} />)}
      <Typography.Link href={client.docUrl} target="_blank" rel="noopener noreferrer">{t('connect.docs', { name: client.name })}</Typography.Link>
      {(client.moreDocs ?? []).map((d) => (
        <Typography.Link key={d.url} href={d.url} target="_blank" rel="noopener noreferrer">{t('connect.docs', { name: d.name })}</Typography.Link>
      ))}
      {token && (
        <Collapse
          className="rp-connect-token"
          defaultActiveKey={client.auth === 'token' ? ['token'] : []}
          items={[{
            key: 'token',
            label: <Typography.Text strong>{t('connect.tokenTitle')}</Typography.Text>,
            children: (
              <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                <Typography.Text type="secondary">{t(client.auth === 'token' ? 'connect.tokenNeeded' : 'connect.tokenHint')}</Typography.Text>
                {client.tokenSteps && steps(client.tokenSteps)}
                {client.tokenSnippet && client.auth !== 'token' && <SnippetBlock snippet={client.tokenSnippet(url, TOKEN_PLACEHOLDER)} />}
                {client.tokenSnippet && <Typography.Text type="secondary">{t('connect.tokenFilled')}</Typography.Text>}
              </Space>
            ),
          }]}
        />
      )}
    </section>
  )
}
