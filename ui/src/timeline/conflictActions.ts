// Transient feedback for conflict commands. Only a day response supplies the cards themselves.
import { skipToken, useQuery, type QueryClient } from '@tanstack/react-query'

export interface ConflictRef {
  date: string
  id: string
}

interface ConflictAction {
  id: string
  seq: number
  status: 'writing' | 'refreshing' | 'failed'
}

const key = (date: string) => ['conflict-actions', date] as const
const empty: ConflictAction[] = []
let sequence = 0

export function useConflictActions(date: string) {
  return useQuery<ConflictAction[]>({ queryKey: key(date), queryFn: skipToken }).data ?? empty
}

export function conflictPending(qc: QueryClient, { date, id }: ConflictRef) {
  return qc.getQueryData<ConflictAction[]>(key(date))?.some((action) => action.id === id && action.status !== 'failed') ?? false
}

/** Track each write separately since a tab can undo from another day's queue. */
export function startConflictAction(qc: QueryClient, { date, id }: ConflictRef) {
  const seq = ++sequence
  qc.setQueryData<ConflictAction[]>(key(date), (actions = empty) => [
    ...actions.filter((action) => action.status !== 'failed'),
    { id, seq, status: 'writing' },
  ])
  return (success: boolean) => {
    qc.setQueryData<ConflictAction[]>(key(date), (actions) =>
      actions?.map((action) => action.seq === seq ? { ...action, status: success ? 'refreshing' : 'failed' } : action),
    )
  }
}

/** A day read succeeded or failed. Queued and in-flight writes still own their marks. */
export function finishConflictRefresh(qc: QueryClient, date: string) {
  const actions = qc.getQueryData<ConflictAction[]>(key(date))
  if (actions?.some((action) => action.status === 'refreshing')) {
    qc.setQueryData(key(date), actions.filter((action) => action.status !== 'refreshing'))
  }
}
