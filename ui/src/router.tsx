// The route tree (PLAN.md §8.1), hash history so the daemon needs no SPA fallback. Each screen
// lives in its own `routes/<slice>/route.tsx`; Phase 4 slices edit only their own file and line.
import { createHashHistory, createRouter } from '@tanstack/react-router'
import { dayRoute, indexRoute } from './routes/day/route'
import { playgroundRoute } from './routes/dev/route'
import { integrationsRoute } from './routes/integrations/route'
import { liveRoute } from './routes/live/route'
import { projectsRoute } from './routes/projects/route'
import { rootRoute } from './routes/root'
import { rulesRoute } from './routes/rules/route'
import { settingsRoute } from './routes/settings/route'
import { sourcesRoute } from './routes/sources/route'
import { systemRoute } from './routes/system/route'
import { weekRoute } from './routes/week/route'

const routeTree = rootRoute.addChildren([
  indexRoute,
  dayRoute,
  weekRoute,
  liveRoute,
  projectsRoute,
  rulesRoute,
  sourcesRoute,
  integrationsRoute,
  settingsRoute,
  systemRoute,
  playgroundRoute,
])

/** The app router. */
export const router = createRouter({ routeTree, history: createHashHistory() })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
