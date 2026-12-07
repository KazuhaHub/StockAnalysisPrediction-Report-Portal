import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Button, Collapse, Input, Space, Steps, Typography } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import type { McpTokenList } from '../api/mcp'
import LoadGate from '../components/LoadGate'
import McpTokensPanel from '../components/McpTokensPanel'
import { copyText, mcpEndpoint } from '../lib/mcp'
import {
  MCP_CLIENTS,
  TOKEN_PLACEHOLDER,
  clientHasOAuth,
  clientHasToken,
  type McpClient,
  type McpClientGroup,
  type McpSnippet,
} from '../lib/mcpClients'
import type { LoadOpts } from '../lib/loadFailure'
import { useLoadFailure } from '../lib/useOnReconnect'

// Connect an AI assistant (ADR 0050). Most readers use a chat app, not a command line, so the page leads
// with what they can do without one: copy the address, pick the app, follow the numbered clicks, sign in on
// the portal page that opens and approve. A personal token is the advanced fallback, for an assistant that
// cannot do that round trip. The route is behind RequireMcp, so nobody reaches it where MCP is unavailable.

const GROUPS: McpClientGroup[] = ['chat', 'dev']

export default function ConnectPage() {
  const { t } = useTranslation()
  const { failure, retryKey } = useLoadFailure()
  const [data, setData] = useState<McpTokenList | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [selected, setSelected] = useState<string>('')

  const load = useCallback(async (opts?: LoadOpts) => {
    try {
      setData(await api.get<McpTokenList>('/api/me/mcp/tokens'))
      setError('')
      setLoading(false)
    } catch (e) {
      const text = failure(e, opts)
      if (text !== null) { setError(text); setLoading(false) }
    }
  }, [failure])
  useEffect(() => { void load() }, [load, retryKey])

  const client = MCP_CLIENTS.find((c) => c.id === selected)
  const url = mcpEndpoint(data?.public_url)

  return (
    <div className="rp-connect-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>{t('connect.navTitle')}</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('connect.intro')}</Typography.Paragraph>
      </div>
      <LoadGate loading={loading} error={error} onRetry={() => void load()} minHeight={200} title={t('connect.loadFailed')}>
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
        <McpTokensPanel client={client} />
      </LoadGate>
    </div>
  )
}

function AddressCard({ url }: { url: string }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const copy = async () => {
    if (await copyText(url)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  return (
    <section className="rp-connect-address" aria-labelledby="rp-connect-address">
      <Typography.Text strong id="rp-connect-address">{t('connect.address')}</Typography.Text>
      <Space.Compact style={{ width: '100%' }}>
        <Input size="large" readOnly aria-labelledby="rp-connect-address" value={url} className="rp-mono" onFocus={(e) => e.currentTarget.select()} />
        <Button size="large" type="primary" icon={<CopyOutlined />} onClick={() => void copy()}>{t('common.copy')}</Button>
      </Space.Compact>
      <Typography.Text type="secondary">{t('connect.addressNote')}</Typography.Text>
      <Typography.Text type="secondary">{t('connect.whatItDoes')}</Typography.Text>
    </section>
  )
}

/** A block to paste, with its own copy button. */
function SnippetBlock({ snippet }: { snippet: McpSnippet }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const copy = async () => {
    if (await copyText(snippet.text)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  return (
    <div className="rp-connect-snippet">
      <Typography.Text type="secondary">{t(`connect.snippet.${snippet.kind}`)}</Typography.Text>
      <pre className="rp-code rp-code--nowrap">{snippet.text}</pre>
      <Button size="small" icon={<CopyOutlined />} onClick={() => void copy()}>{t('mcp.me.copySnippet')}</Button>
    </div>
  )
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
      {steps(client.steps)}
      {oauth && client.oauthSnippet && <SnippetBlock snippet={client.oauthSnippet(url)} />}
      {client.auth === 'token' && client.tokenSnippet && <SnippetBlock snippet={client.tokenSnippet(url, TOKEN_PLACEHOLDER)} />}
      {(client.notes ?? []).map((key) => <Alert key={key} type="info" showIcon title={t(key)} />)}
      <Typography.Link href={client.docUrl} target="_blank" rel="noopener noreferrer">{t('connect.docs', { name: client.name })}</Typography.Link>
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
                <Typography.Text type="secondary">{t('connect.tokenFilled')}</Typography.Text>
              </Space>
            ),
          }]}
        />
      )}
    </section>
  )
}
