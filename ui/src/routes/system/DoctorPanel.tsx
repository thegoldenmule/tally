// `tally doctor`'s output, run on demand inside the daemon (GET /api/system/doctor).
import { $api } from '@/api/client'
import type { components } from '@/api/schema'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

/** The doctor's report. */
export type DoctorReport = components['schemas']['DoctorReport']

const VARIANT = { ok: 'secondary', warn: 'outline', fail: 'destructive', skip: 'ghost' } as const

/** A report as a table of checks. */
export function DoctorTable({ report }: { report: DoctorReport }) {
  return (
    <>
      <p role="status" className="mt-2 text-sm">
        {report.ok ? 'No failures.' : 'Some checks failed.'}
      </p>
      <table className="mt-2 w-full text-left text-sm">
        <caption className="sr-only">Doctor checks</caption>
        <thead className="text-muted-foreground">
          <tr>
            <th scope="col" className="py-1 pr-3 font-medium">
              Check
            </th>
            <th scope="col" className="py-1 pr-3 font-medium">
              Result
            </th>
            <th scope="col" className="py-1 font-medium">
              Detail
            </th>
          </tr>
        </thead>
        <tbody>
          {report.results.map((r) => (
            <tr key={r.name} className="border-t align-top">
              <td className="py-1 pr-3 font-mono text-xs">{r.name}</td>
              <td className="py-1 pr-3">
                <Badge variant={VARIANT[r.status as keyof typeof VARIANT] ?? 'outline'}>{r.status}</Badge>
              </td>
              <td className="py-1">
                {r.detail}
                {r.fix && r.status !== 'ok' && <div className="text-muted-foreground">Fix: {r.fix}</div>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  )
}

/** The doctor section: nothing runs until the user asks. */
export function DoctorPanel() {
  const q = $api.useQuery('get', '/api/system/doctor', undefined, { enabled: false, staleTime: 0, gcTime: 0 })
  return (
    <section aria-labelledby="doctor-title" className="rounded-xl border p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="doctor-title" className="font-heading text-base font-semibold">
          Doctor
        </h2>
        <Button variant="outline" isDisabled={q.isFetching} onPress={() => void q.refetch()}>
          {q.isFetching ? 'Running…' : q.data ? 'Run again' : 'Run checks'}
        </Button>
      </div>
      <p className="mt-1 text-xs text-muted-foreground">The same checks as `tally doctor`: data directory, daemon, autostart, spool, database, settings, Claude plugin, Codex.</p>
      {q.isError && (
        <p role="alert" className="mt-2 text-sm text-destructive">
          The doctor could not run.
        </p>
      )}
      {q.data && <DoctorTable report={q.data} />}
    </section>
  )
}
