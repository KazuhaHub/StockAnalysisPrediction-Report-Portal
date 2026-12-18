import { useRef } from 'react'
import { Alert, Button, Typography } from 'antd'
import { ExportOutlined, KeyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import LoadGate from '../components/LoadGate'
import McpTokensPanel from '../components/McpTokensPanel'
import CodeSnippet from '../components/CodeSnippet'
import CopyField from '../components/CopyField'
import { mcpRank, methodAllows } from '../api/mcp'
import { apiBaseUrl, apiCurl, API_AUTH_HEADER } from '../lib/apiGuide'
import { useMcpTokenSource } from '../lib/useMcpTokenSource'

// API access: how to call /api/v1 with a personal token. The token is created and revoked in the same panel the
// connect page uses (one creator, not two); this page adds the address, the header and examples. The route is
// behind RequireApi. The address is the origin the page was served from, so every example works from here.

export default function ApiAccessPage() {
  const { t } = useTranslation()
  const source = useMcpTokenSource()
  const { data, error, loading, reload } = source
  const tokens = useRef<HTMLDivElement>(null)
  const base = apiBaseUrl()
  const portalOff = data ? !data.enabled : false
  const unitOff = data ? mcpRank(data.policy.access) === 0 : false
  const tokensAllowed = methodAllows(data?.policy.auth_methods, 'token')
  const canCreate = !!data && !portalOff && !unitOff && tokensAllowed
  return (
    <div className="rp-connect-page">
      <div>
        <Typography.Title level={3} style={{ marginBottom: 4 }}>{t('apiAccess.navTitle')}</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('apiAccess.intro')}</Typography.Paragraph>
      </div>
      <LoadGate loading={loading} error={error} onRetry={() => void reload()} minHeight={200} title={t('connect.loadFailed')}>
        <div className="rp-connect-add">
          <section className="rp-connect-guide" aria-labelledby="rp-api-guide">
            <Typography.Title level={5} id="rp-api-guide" style={{ margin: 0 }}>{t('apiAccess.title')}</Typography.Title>
            {portalOff && <Alert type="warning" showIcon title={t('apiAccess.offPortal')} />}
            {!portalOff && unitOff && <Alert type="warning" showIcon title={t('apiAccess.offOU')} />}
            {!portalOff && !unitOff && !tokensAllowed && <Alert type="info" showIcon title={t('mcp.me.tokenOff')} />}
            <CopyField label={t('apiAccess.baseUrl')} value={base} size="middle" />
            <CodeSnippet label={t('apiAccess.auth')} text={API_AUTH_HEADER} />
            <CodeSnippet label={t('apiAccess.nowExample')} text={apiCurl('/now')} />
            <CodeSnippet label={t('apiAccess.searchExample')} text={apiCurl('/reports?symbol=600519')} />
            <Typography.Text type="secondary">{t('apiAccess.permissions')}</Typography.Text>
            <div className="rp-connect-guide__foot">
              <Typography.Link href="/api/openapi.json" target="_blank" rel="noopener noreferrer">
                {t('apiAccess.openapi')} <ExportOutlined />
              </Typography.Link>
              {canCreate && (
                <Button icon={<KeyOutlined />} onClick={() => tokens.current?.scrollIntoView({ behavior: window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' })}>
                  {t('apiAccess.createToken')}
                </Button>
              )}
            </div>
          </section>
          <div ref={tokens}>
            <McpTokensPanel source={source} surfaces={['api']} />
          </div>
        </div>
      </LoadGate>
    </div>
  )
}
