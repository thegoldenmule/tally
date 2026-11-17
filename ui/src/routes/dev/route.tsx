// `#/settings/playground` (linked in development builds only; the old `#/dev/playground` redirects
// here): a developer page for the mock scenarios, theme tokens and interval maths.
import { createRoute } from '@tanstack/react-router'
import { useState } from 'react'
import { dayBounds, grid, formatInstant } from '@/lib/intervals'
import { formatDuration, zoneAbbrev } from '@/lib/time'
import { settingsRoute } from '../settings/route'

const SCENARIOS = ['meeting-overlap', 'single-repo', 'two-parallel-repos']
const DAYS = [
  ['2026-11-02', 'Fixture day (Monday, CST)'],
  ['2026-11-01', 'Fall back: 25-hour day'],
  ['2026-03-08', 'Spring forward: 23-hour day'],
]
const TOKENS = ['background', 'foreground', 'primary', 'muted', 'entry', 'conflict', 'warning', 'now', 'lane', 'repo-0', 'repo-1', 'repo-2', 'repo-3', 'repo-4', 'repo-5']

function Playground() {
  const [date, setDate] = useState('2026-11-01')
  const [tz, setTz] = useState('America/Chicago')
  let info = ''
  try {
    const b = dayBounds(date, tz)
    info = `${formatInstant(b.start)} → ${formatInstant(b.end)} (${formatDuration(b.end - b.start)}, ${grid(tz, 60, b).length} hour lines, ${zoneAbbrev(b.start, tz)} → ${zoneAbbrev(b.end - 1, tz)})`
  } catch (e) {
    info = String(e)
  }
  return (
    <div className="mx-auto flex w-full max-w-4xl flex-col gap-6 p-6">
      <h1 className="font-heading text-xl font-semibold">Developer playground</h1>
      <section aria-labelledby="pg-scen" className="flex flex-col gap-2">
        <h2 id="pg-scen" className="font-semibold">
          Mock scenarios (MSW)
        </h2>
        <p className="text-sm text-muted-foreground">
          Each link reloads the page with a fresh in-memory backend serving that C5 fixture.
        </p>
        <ul className="flex flex-col gap-1 text-sm">
          {SCENARIOS.map((s) =>
            DAYS.map(([d, what]) => (
              <li key={`${s}-${d}`}>
                <a className="underline underline-offset-2" href={`?scenario=${s}#/day/${d}`}>
                  {s} · {d}
                </a>{' '}
                <span className="text-muted-foreground">{what}</span>
              </li>
            )),
          )}
        </ul>
      </section>
      <section aria-labelledby="pg-tok" className="flex flex-col gap-2">
        <h2 id="pg-tok" className="font-semibold">
          Theme tokens
        </h2>
        <ul className="grid grid-cols-3 gap-2 text-xs sm:grid-cols-5">
          {TOKENS.map((t) => (
            <li key={t} className="flex items-center gap-2">
              <span aria-hidden className="size-5 rounded border" style={{ background: `var(--${t})` }} />
              {t}
            </li>
          ))}
        </ul>
        <div className="flex gap-2">
          <span className="tl-hatch h-6 w-24 rounded border" aria-label="Gap hatch" role="img" />
          <span className="tl-conflict-hatch h-6 w-24 rounded border-2 border-conflict" aria-label="Conflict hatch" role="img" />
        </div>
      </section>
      <section aria-labelledby="pg-iv" className="flex flex-col gap-2">
        <h2 id="pg-iv" className="font-semibold">
          Day bounds
        </h2>
        <div className="flex flex-wrap gap-2 text-sm">
          <label className="flex items-center gap-1">
            Date
            <input className="rounded border px-1" value={date} onChange={(e) => setDate(e.target.value)} />
          </label>
          <label className="flex items-center gap-1">
            Time zone
            <input className="rounded border px-1" value={tz} onChange={(e) => setTz(e.target.value)} />
          </label>
        </div>
        <output className="font-mono text-xs">{info}</output>
      </section>
    </div>
  )
}

/** The playground route. */
export const playgroundRoute = createRoute({ getParentRoute: () => settingsRoute, path: 'playground', component: Playground })
