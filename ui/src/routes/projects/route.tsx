// `#/projects` (PLAN.md §8.1): clients, projects and tasks (WP I).
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { ProjectsView } from './ProjectsView'

/** The projects screen route. */
export const projectsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects',
  component: ProjectsView,
})
