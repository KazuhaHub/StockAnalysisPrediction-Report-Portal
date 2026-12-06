import { Space } from 'antd'
import { PolicyPage } from './OUPolicyWorkspace'
import McpPolicyCard from './McpPolicyCard'
import McpPortalTokens from './McpPortalTokens'
import McpSettingsCard from './McpSettingsCard'

// MCP (ADR 0050, "Administration"): the scope rail on the left, and beside it for the chosen scope what the
// administrator comes for. Global holds the portal-wide switch, the address clients connect to and every
// account token; a unit holds its own MCP policy and the tokens of its members. The token list filters on
// the page itself, so the rail remounts the editor on a change of scope only.
export default function McpPage() {
  return (
    <PolicyPage
      section="mcp"
      remount="scope"
      renderOU={(group) => (
        <Space orientation="vertical" size={16} style={{ width: '100%' }}>
          <McpPolicyCard ou={group.id} />
          <McpPortalTokens ou={group.id} />
        </Space>
      )}
    >
      <Space orientation="vertical" size={16} style={{ width: '100%' }}>
        <McpSettingsCard />
        <McpPortalTokens />
      </Space>
    </PolicyPage>
  )
}
