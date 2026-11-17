// The Settings sections' old addresses (`#/projects`, `#/rules`, …, before they moved into the
// Settings area) still work: each replaces itself with its section's new address, so bookmarks,
// docs and older builds' links land on the right page and Back does not bounce through them.
import { createRoute, redirect } from '@tanstack/react-router'
import { rootRoute } from '../root'

/** Old path → its section in the Settings area. (`#/settings` is the area itself.) */
export const MOVED = {
  '/projects': '/settings/projects',
  '/rules': '/settings/rules',
  '/sources': '/settings/sources',
  '/integrations': '/settings/integrations',
  '/system': '/settings/system',
  '/dev/playground': '/settings/playground',
} as const

/** One redirecting route per old path. */
export const movedRoutes = Object.entries(MOVED).map(([from, to]) =>
  createRoute({
    getParentRoute: () => rootRoute,
    path: from,
    beforeLoad: () => {
      throw redirect({ to, replace: true })
    },
  }),
)
