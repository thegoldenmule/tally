// Query-key helpers for invalidation. openapi-react-query keys are `[method, path, init]`.
import type { Query } from '@tanstack/react-query'

type Key = readonly [string, string, { params?: { path?: Record<string, string> } }?]

/** Matches GET queries on `path` (an OpenAPI path template such as `/api/days/{date}`). */
export function isPathQuery(path: string, pathParams?: Record<string, string>) {
  return (q: Query) => {
    const [method, p, init] = q.queryKey as unknown as Key
    if (method !== 'get' || p !== path) return false
    if (!pathParams) return true
    const actual = init?.params?.path ?? {}
    return Object.entries(pathParams).every(([k, v]) => actual[k] === v)
  }
}

/** The query key of `GET /api/days/{date}`, exactly as `$api.useQuery` builds it. */
export function dayQueryKey(date: string) {
  return ['get', '/api/days/{date}', { params: { path: { date } } }] as const
}
