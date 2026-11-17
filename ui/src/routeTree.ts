// The route tree (PLAN.md §8.1). Each screen lives in its own `routes/<slice>/route.tsx`; Phase 4
// slices edit only their own file and line. The Settings sections are children of `settingsRoute`.
// Kept apart from router.tsx so tests can mount the same tree on a memory history.
import { dayRoute, indexRoute } from './routes/day/route'
import { playgroundRoute } from './routes/dev/route'
import { integrationsRoute } from './routes/integrations/route'
import { liveRoute } from './routes/live/route'
import { projectsRoute } from './routes/projects/route'
import { rootRoute } from './routes/root'
import { rulesRoute } from './routes/rules/route'
import { movedRoutes } from './routes/settings/redirects'
import { preferencesRoute, settingsIndexRoute, settingsRoute } from './routes/settings/route'
import { sourcesRoute } from './routes/sources/route'
import { systemRoute } from './routes/system/route'
import { weekRoute } from './routes/week/route'

/** Every route of the app. */
export const routeTree = rootRoute.addChildren([
  indexRoute,
  dayRoute,
  weekRoute,
  liveRoute,
  settingsRoute.addChildren([
    settingsIndexRoute,
    preferencesRoute,
    projectsRoute,
    rulesRoute,
    sourcesRoute,
    integrationsRoute,
    systemRoute,
    playgroundRoute,
  ]),
  ...movedRoutes,
])
