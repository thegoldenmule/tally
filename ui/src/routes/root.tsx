// The app shell: navigation, theme toggle and the routed page (PLAN.md §8.1, §8.4).
import { createRootRoute, Link, Outlet } from '@tanstack/react-router'
import { MoonIcon, SunIcon, MonitorIcon } from 'lucide-react'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Toaster } from '@/app/Toaster'
import { useEventStream } from '@/lib/sse'
import { applyTheme, storedTheme, type ThemeChoice } from '@/lib/theme'
import { isoWeekOf } from '@/lib/time'
import { useTodayReview } from '@/timeline/review'

const NAV: { to: string; label: string; params?: Record<string, string> }[] = [
  { to: '/live', label: 'Live' },
  { to: '/projects', label: 'Projects' },
  { to: '/rules', label: 'Rules' },
  { to: '/sources', label: 'Sources' },
  { to: '/integrations', label: 'Integrations' },
  { to: '/settings', label: 'Settings' },
  { to: '/system', label: 'System' },
]

const linkClass =
  'rounded-md px-2 py-1 text-sm text-muted-foreground hover:bg-muted hover:text-foreground aria-[current=page]:bg-muted aria-[current=page]:font-medium aria-[current=page]:text-foreground'

function ThemeToggle() {
  const [choice, setChoice] = useState<ThemeChoice>(storedTheme)
  const next: Record<ThemeChoice, ThemeChoice> = { system: 'light', light: 'dark', dark: 'system' }
  const Icon = choice === 'light' ? SunIcon : choice === 'dark' ? MoonIcon : MonitorIcon
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={`Theme: ${choice}. Switch to ${next[choice]}.`}
      onPress={() => {
        const n = next[choice]
        applyTheme(n)
        setChoice(n)
      }}
    >
      <Icon aria-hidden />
    </Button>
  )
}

function Shell() {
  useEventStream()
  // review_time passed and today is not approved (PLAN.md §8.3): a badge on the Day link.
  const { today, ready } = useTodayReview()
  return (
    <div className="flex min-h-svh flex-col bg-background text-foreground">
      <header className="flex items-center gap-4 border-b px-4 py-2">
        <span className="font-heading text-base font-semibold tracking-tight">tally</span>
        <nav aria-label="Main" className="flex flex-1 flex-wrap items-center gap-1">
          <Link
            to="/day/$date"
            params={{ date: today }}
            className={linkClass}
            activeOptions={{ includeSearch: false }}
            aria-label={ready ? 'Day, ready for review' : undefined}
          >
            Day
            {ready && (
              <span
                aria-hidden
                className="ml-1 inline-flex items-center rounded-full bg-secondary px-1.5 text-[10px] font-medium text-secondary-foreground"
                data-testid="nav-review-badge"
              >
                Review
              </span>
            )}
          </Link>
          <Link to="/week/$isoWeek" params={{ isoWeek: isoWeekOf(today) }} className={linkClass}>
            Week
          </Link>
          {NAV.map((n) => (
            <Link key={n.to} to={n.to} className={linkClass}>
              {n.label}
            </Link>
          ))}
          {import.meta.env.DEV && (
            <Link to="/dev/playground" className={linkClass}>
              Playground
            </Link>
          )}
        </nav>
        <ThemeToggle />
      </header>
      <main className="flex min-h-0 flex-1 flex-col">
        <Outlet />
      </main>
      <Toaster />
    </div>
  )
}

/** The root route; every screen is a child of it. */
export const rootRoute = createRootRoute({ component: Shell })
