import { CopyIcon } from 'lucide-react'
import { Button as AriaButton, Dialog } from 'react-aria-components'
import { Button } from '@/components/ui/button'
import { Popover, PopoverTitle, PopoverTrigger } from '@/components/ui/popover'
import { agentName, type Agent } from '@/lib/agents'
import { toast } from '@/lib/toast'
import type { ProjectLaneInfo } from './model'

interface Props {
  label: string
  info: ProjectLaneInfo
  agents: Agent[]
  focusTrack: () => void
}

async function copyPath(path: string) {
  try {
    await navigator.clipboard.writeText(path)
    toast('Path copied.')
  } catch {
    toast('Could not copy the path. Select it to copy manually.', 'error')
  }
}

export function ProjectLanePopover({ label, info, agents, focusTrack }: Props) {
  const term = 'text-xs font-medium text-muted-foreground'
  const { path } = info
  return (
    <PopoverTrigger>
      <AriaButton
        excludeFromTabOrder
        aria-label={`Details for ${label}`}
        className="min-w-0 cursor-pointer truncate rounded-sm text-left underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
        onKeyDown={(e) => {
          if (e.key === 'ArrowRight') {
            e.preventDefault()
            focusTrack()
          } else {
            e.continuePropagation()
          }
        }}
      >
        {label}
      </AriaButton>
      <Popover placement="bottom start" className="w-80 max-w-[calc(100vw-1rem)] overflow-y-auto p-3">
        <Dialog className="space-y-3 text-sm outline-none">
          <div>
            <PopoverTitle slot="title" className="wrap-anywhere">{label}</PopoverTitle>
            <p className="text-xs text-muted-foreground">{info.kind === 'repo' ? 'Git repository' : 'Folder (not a git repository)'}</p>
          </div>
          <dl className="space-y-2">
            <div>
              <dt className={term}>Path</dt>
              <dd className="flex items-start gap-1">
                {path ? <>
                  <code className="min-w-0 text-xs wrap-anywhere select-text">{path}</code>
                  <Button variant="ghost" size="icon-xs" aria-label="Copy path" onPress={() => void copyPath(path)}>
                    <CopyIcon aria-hidden />
                  </Button>
                </> : 'Unavailable'}
              </dd>
            </div>
            {info.remote && (
              <div>
                <dt className={term}>Remote</dt>
                <dd className="font-mono text-xs wrap-anywhere select-text">{info.remote}</dd>
              </div>
            )}
            {info.checkouts.length > 0 && (
              <div>
                <dt className={term}>Also includes</dt>
                <dd>
                  <ul className="max-h-32 space-y-1 overflow-y-auto">
                    {info.checkouts.map(({ path, agentWorktree }) => (
                      <li key={path} className="text-xs wrap-anywhere">
                        <code className="select-text">{path}</code>
                        {agentWorktree && <span className="text-muted-foreground"> (agent worktree)</span>}
                      </li>
                    ))}
                  </ul>
                </dd>
              </div>
            )}
            <div>
              <dt className={term}>Activity</dt>
              <dd className="space-y-0.5">
                {agents.length > 0 && <p>{agents.map(agentName).join(' and ')}</p>}
                <p>{info.activeMinutes} min active · {info.sessions} {info.sessions === 1 ? 'session' : 'sessions'}</p>
                {info.branches.length > 0 && <p className="text-xs wrap-anywhere">Branches: {info.branches.join(', ')}</p>}
              </dd>
            </div>
          </dl>
        </Dialog>
      </Popover>
    </PopoverTrigger>
  )
}
