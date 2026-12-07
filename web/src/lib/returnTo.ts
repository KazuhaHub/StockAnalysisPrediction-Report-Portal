// Where to land after signing in, for the pages that cannot be reached without a session and that a person
// arrives at from outside the portal (the OAuth consent page, which an MCP client opens in the browser).
//
// Only a path inside this app is ever returned: anything that could leave the origin (absolute,
// protocol-relative, a backslash form) collapses to the empty string, as the server's safeReturnPath does.

/** The paths that remember where they were when a sign-in is needed first. */
const REMEMBERED = ['/oauth/']

/** The sign-in address for a page that needs a session: it carries the page along when the page asked for it. */
export function loginPathFor(pathname: string, search: string): string {
  if (!REMEMBERED.some((p) => pathname.startsWith(p))) return '/login'
  return `/login?next=${encodeURIComponent(pathname + search)}`
}

/** The `next` of a sign-in address, or '' when it is missing or not a path inside this app. */
export function nextFromSearch(search: string): string {
  const next = new URLSearchParams(search).get('next') ?? ''
  if (!next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return ''
  if (!REMEMBERED.some((p) => next.startsWith(p))) return ''
  return next
}

/** `?next=…` for the identity-provider start URL, or '' when there is nothing to carry. */
export function nextQuery(search: string): string {
  const next = nextFromSearch(search)
  return next ? `?next=${encodeURIComponent(next)}` : ''
}
