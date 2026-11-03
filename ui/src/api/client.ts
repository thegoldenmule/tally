// Typed API client (PLAN.md §9): openapi-fetch for calls, openapi-react-query for hooks. Paths are
// same-origin: the daemon serves the UI and the API, and the Vite dev server proxies /api.
import createFetchClient from 'openapi-fetch'
import createQueryHooks from 'openapi-react-query'
import type { paths } from './schema'

/** The raw typed fetch client. `baseUrl` is resolved against the page origin at call time. */
export const api = createFetchClient<paths>({ baseUrl: globalThis.location?.origin ?? '' })

/** TanStack Query hooks over {@link api}; query keys are `[method, path, init]`. */
export const $api = createQueryHooks(api)
