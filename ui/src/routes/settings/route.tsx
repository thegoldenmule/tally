// `#/settings` (PLAN.md §8.1): the Settings area. Its sections are child routes (`#/settings/rules`
// and so on, each in its own slice's route.tsx); `#/settings` itself opens Preferences.
import { createRoute, redirect } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { SettingsLayout, UnknownSection } from './SettingsLayout'
import { SettingsView } from './SettingsView'

/** The Settings area: the side list and the routed section. */
export const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/settings',
  component: SettingsLayout,
  // `#/settings/<not a section>` keeps the side list and says so (fuzzy not-found mode).
  notFoundComponent: UnknownSection,
})

/** `#/settings` opens the first section, Preferences. */
export const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/settings/preferences', replace: true })
  },
})

/** `#/settings/preferences`: the settings form (grid, thresholds, work hours, time zone, …). */
export const preferencesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'preferences',
  component: SettingsView,
})
