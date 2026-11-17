// `#/settings/projects` (PLAN.md §8.1): clients, projects and tasks (WP I).
import { createRoute } from '@tanstack/react-router'
import { settingsRoute } from '../settings/route'
import { ProjectsView } from './ProjectsView'

/** The projects screen route. */
export const projectsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'projects',
  component: ProjectsView,
})
