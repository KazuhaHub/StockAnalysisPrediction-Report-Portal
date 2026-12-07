import type { ReactNode } from 'react'
import { Navigate } from 'react-router'
import { useMcpAvailable } from '../lib/useMcpAvailable'

/** Route gate for the account-side MCP pages: where MCP is unavailable the route behaves like an unknown one. */
export default function RequireMcp({ children }: { children: ReactNode }) {
  if (!useMcpAvailable()) return <Navigate to="/" replace />
  return <>{children}</>
}
