// The Sources screen (PLAN.md §8.1, WP K): calendars, repositories and identity emails.
import { AddCalendar } from './AddCalendar'
import { CalendarList } from './CalendarList'
import { IdentityEmails } from './IdentityEmails'
import { RepoList } from './RepoList'

/** The Sources screen. */
export function SourcesPage() {
  return (
    <div className="mx-auto flex w-full max-w-3xl flex-col gap-8 p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        Sources
      </h1>
      <section aria-labelledby="calendars-title" className="flex flex-col gap-3">
        <h2 id="calendars-title" className="text-lg font-semibold">
          Calendars
        </h2>
        <p className="text-sm text-muted-foreground">
          tally reads meetings from your calendar provider only, through the hosts listed here. Calendar URLs and passwords are kept in
          the system keychain.
        </p>
        <CalendarList />
        <AddCalendar />
      </section>
      <section aria-labelledby="repos-title" className="flex flex-col gap-3">
        <h2 id="repos-title" className="text-lg font-semibold">
          Repositories
        </h2>
        <RepoList />
      </section>
      <section aria-labelledby="identity-title" className="flex flex-col gap-3">
        <h2 id="identity-title" className="text-lg font-semibold">
          Identity emails
        </h2>
        <IdentityEmails />
      </section>
    </div>
  )
}

/** The sources screen route. */
