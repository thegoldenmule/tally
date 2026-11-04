// `#/settings` (PLAN.md §8.1). Work package J.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { SettingsView } from './SettingsView'

/** The settings screen route. */
export const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/settings',
  component: SettingsView,
})
