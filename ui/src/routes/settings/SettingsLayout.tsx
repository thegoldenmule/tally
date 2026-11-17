// The Settings area (PLAN.md §8.1): a side list of its sections beside the section's page. From
// `md` up the list is a column on the left; below that it wraps as a row above the page.
import { Link, Outlet } from '@tanstack/react-router'

/** The Settings sections, in side-list order. */
export const SETTINGS_SECTIONS = [
  { to: '/settings/preferences', label: 'Preferences' },
  { to: '/settings/projects', label: 'Projects' },
  { to: '/settings/rules', label: 'Rules' },
  { to: '/settings/sources', label: 'Sources' },
  { to: '/settings/integrations', label: 'Integrations' },
  { to: '/settings/system', label: 'System' },
] as const

const itemClass =
  'block rounded-md px-2 py-1 text-sm text-muted-foreground hover:bg-muted hover:text-foreground aria-[current=page]:bg-muted aria-[current=page]:font-medium aria-[current=page]:text-foreground'

/** The Settings area's frame: the side list, then the routed section. */
export function SettingsLayout() {
  return (
    <div className="flex min-h-0 flex-1 flex-col md:flex-row" data-testid="settings-layout">
      <nav aria-label="Settings" className="shrink-0 border-b px-4 py-2 md:w-48 md:border-r md:border-b-0 md:py-6">
        <ul className="flex flex-wrap gap-1 md:flex-col">
          {SETTINGS_SECTIONS.map((s) => (
            <li key={s.to}>
              <Link to={s.to} className={itemClass}>
                {s.label}
              </Link>
            </li>
          ))}
          {import.meta.env.DEV && (
            <li>
              <Link to="/dev/playground" className={itemClass}>
                Playground
              </Link>
            </li>
          )}
        </ul>
      </nav>
      <div className="min-w-0 flex-1">
        <Outlet />
      </div>
    </div>
  )
}
