// Examples for the REST API tab of the connect page. The address is the origin the page was served from, so
// every example works from where the reader is.

export const API_AUTH_HEADER = 'Authorization: Bearer <token>'

/** The /api/v1 root of the portal the reader is on. */
export const apiBaseUrl = (): string => `${window.location.origin}/api/v1`

/** A one-line curl call to an /api/v1 path (starting with a slash), sending the token placeholder. */
export const apiCurl = (path: string): string => `curl -H "${API_AUTH_HEADER}" ${apiBaseUrl()}${path}`
