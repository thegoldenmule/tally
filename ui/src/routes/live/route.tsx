// `#/live` (PLAN.md §8.1): GET /api/live, refreshed by the SSE `live.changed` event. Work package J.
import { createRoute } from '@tanstack/react-router'
import { $api } from '@/api/client'
import { useSettingsZone } from '@/timeline/review'
import { rootRoute } from '../root'
import { LiveSessions, useNow } from './LiveSessions'

function LiveView() {
  const q = $api.useQuery('get', '/api/live')
  const integration = $api.useQuery('get', '/api/integrations/claude')
  const now = useNow()
  const tz = useSettingsZone()
  return (
    <section aria-labelledby="page-title" className="mx-auto w-full max-w-3xl p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        Live
      </h1>
      <p className="mt-1 mb-6 text-sm text-muted-foreground">What is being tracked right now.</p>
      {q.isPending && <p role="status">Loading…</p>}
      {q.isError && <p role="alert">Could not load the live view.</p>}
      {q.data && <LiveSessions sessions={q.data.sessions} now={now} currentPluginVersion={integration.data?.daemon_version} tz={tz} />}
    </section>
  )
}

/** The live screen route. */
export const liveRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/live',
  component: LiveView,
})
