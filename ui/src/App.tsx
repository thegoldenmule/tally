// Root component: the TanStack Query client and the router.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { router } from './router'
import { guardRefetches } from './timeline/commands'

/** The tab's query client. SSE events invalidate its queries (lib/sse.ts), so polling is off. */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: { staleTime: 30_000, refetchOnWindowFocus: true, retry: 1 },
    mutations: { retry: 0 },
  },
})
// Day data never lands under the edits a day still has in flight (timeline/commands.ts). Installed
// before any day query exists, so every one of them gets it.
guardRefetches(queryClient)

/** The app. */
export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}
