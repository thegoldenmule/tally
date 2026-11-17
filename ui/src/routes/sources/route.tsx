// `#/settings/sources` (PLAN.md §8.1, WP K): calendars (add an ICS URL, file or CalDAV source; test; approve
// redirect hosts; sync now), discovered repositories (ignore toggle) and identity emails.
import { createRoute } from '@tanstack/react-router'
import { settingsRoute } from '../settings/route'
import { SourcesPage } from './SourcesPage'

/** The sources screen route. */
export const sourcesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'sources',
  component: SourcesPage,
})
