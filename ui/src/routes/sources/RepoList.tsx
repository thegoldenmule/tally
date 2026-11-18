// Discovered repositories (PLAN.md §7.4, §8.1) with the ignore toggle (PATCH /api/repos/{id} →
// repo.updated). An ignored repo produces no activity lanes, proposals or commit scans.
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/lib/toast'
import { problemMessage, type Repo } from './model'

function RepoRow({ repo, worktrees = [] }: { repo: Repo; worktrees?: Repo[] }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const toggle = async (ignored: boolean) => {
    setBusy(true)
    try {
      const { error } = await api.PATCH('/api/repos/{id}', { params: { path: { id: repo.id } }, body: { ignored } })
      if (error) toast(problemMessage(error, 'Could not change the repository.'), 'error')
      await qc.invalidateQueries({ predicate: (q) => isPathQuery('/api/repos')(q) || isPathQuery('/api/days/{date}')(q) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b py-2 last:border-b-0">
      <div className="flex min-w-0 flex-1 flex-col">
        <span className={repo.ignored ? 'font-medium text-muted-foreground line-through' : 'font-medium'}>{repo.name}</span>
        <span className="truncate text-xs text-muted-foreground" title={repo.root}>
          {repo.root}
          {repo.user_email ? ` · ${repo.user_email}` : ' · no git user.email'}
        </span>
      </div>
      <Switch isSelected={repo.ignored} isDisabled={busy} onChange={(on) => void toggle(on)} className="flex items-center gap-2 text-sm">
        Ignore {repo.name}
      </Switch>
      {worktrees.length > 0 && (
        <ul aria-label={`Worktrees of ${repo.name}`} className="ml-4 w-full border-l pl-3">
          {worktrees.map((worktree) => <RepoRow key={worktree.id} repo={worktree} />)}
        </ul>
      )}
    </li>
  )
}

/** The repo list. */
export function RepoList() {
  const q = $api.useQuery('get', '/api/repos')
  if (q.isPending) return <p className="text-sm text-muted-foreground">Loading repositories…</p>
  if (q.isError) return <p className="text-sm text-destructive">Repositories are unavailable: {problemMessage(q.error, 'request failed')}</p>
  if (q.data.length === 0)
    return <p className="text-sm text-muted-foreground">No repositories yet. They appear when Claude Code works in one.</p>
  const children = new Map<string, typeof q.data>()
  for (const repo of q.data) {
    if (!repo.main_repo_id) continue
    const group = children.get(repo.main_repo_id) ?? []
    group.push(repo)
    children.set(repo.main_repo_id, group)
  }
  return (
    <ul aria-label="Repositories" className="flex flex-col">
      {q.data.filter((r) => !r.main_repo_id).map((r) => (
        <RepoRow key={r.id} repo={r} worktrees={children.get(r.id)} />
      ))}
      {[...children].filter(([id]) => !q.data.some((r) => r.id === id)).map(([id, worktrees]) => (
        <li key={id} className="border-b py-2">
          <span className="font-medium">{worktrees[0].main_root || id}</span>
          <ul aria-label={`Worktrees of ${worktrees[0].main_root || id}`} className="ml-4 border-l pl-3">
            {worktrees.map((worktree) => <RepoRow key={worktree.id} repo={worktree} />)}
          </ul>
        </li>
      ))}
    </ul>
  )
}
