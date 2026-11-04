// What to tell the user when GET /api/days/{date} fails.

/**
 * The message of an API problem response (RFC 9457 JSON: detail, else title), or undefined for a
 * network failure, where the daemon did not answer at all. openapi-fetch hands the parsed problem
 * body to the query as its error; a failed fetch is an Error.
 */
export function problemOf(error: unknown): string | undefined {
  if (!error || typeof error !== 'object' || error instanceof Error) return undefined
  const e = error as { detail?: unknown; title?: unknown }
  if (typeof e.detail === 'string' && e.detail) return e.detail
  if (typeof e.title === 'string' && e.title) return e.title
  return undefined
}
