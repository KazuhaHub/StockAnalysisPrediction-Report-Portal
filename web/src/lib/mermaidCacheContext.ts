import { createContext, useContext } from 'react'

// Whether a rendered chart is handed to the server's session-only chart cache (/api/mermaid-cache).
// On by default. The shared report page (ADR 0049) switches it off: an anonymous visitor's upload
// would fail, and a visitor who happens to be signed in would write cache rows under their own account.
export const MermaidCacheContext = createContext(true)
export const useMermaidCacheEnabled = () => useContext(MermaidCacheContext)
