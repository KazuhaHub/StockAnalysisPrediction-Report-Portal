import type { ReactNode } from 'react'
import { Navigate } from 'react-router'
import { useApiAvailable } from '../lib/useApiAvailable'

/** Route gate for the account-side API page: where the API is unavailable the route behaves like an unknown one. */
export default function RequireApi({ children }: { children: ReactNode }) {
  if (!useApiAvailable()) return <Navigate to="/" replace />
  return <>{children}</>
}
