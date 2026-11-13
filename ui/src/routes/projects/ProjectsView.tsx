// `#/projects` (PLAN.md §8.1): the client → project → task catalog. Archiving hides an item from
// pickers but old entries keep showing it; "Show archived" lists archived items with an Unarchive
// action (CCR MCP-2).
import { useQueryClient } from '@tanstack/react-query'
import { PencilIcon, PlusIcon, ArchiveIcon, ArchiveRestoreIcon } from 'lucide-react'
import { useRef, useState, type FormEvent } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { Client, Project, Task } from '@/api/types'
import { FieldRow, NativeSelect, TextInput, problemText, useItemVersion } from '@/components/form'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/lib/toast'
import { buildTree, formatRefs, parseRefs } from './catalogModel'

type Target =
  | { kind: 'client'; item?: Client }
  | { kind: 'project'; item?: Project; clientId?: string }
  | { kind: 'task'; item?: Task; projectId: string }

const NO_CLIENT = ''

type Kind = Target['kind']
const ITEM_PATH = { client: '/api/clients/{id}', project: '/api/projects/{id}', task: '/api/tasks/{id}' } as const
const UNARCHIVE_PATH = { client: '/api/clients/{id}/unarchive', project: '/api/projects/{id}/unarchive', task: '/api/tasks/{id}/unarchive' } as const

/** The projects screen. */
export function ProjectsView() {
  const qc = useQueryClient()
  const [showArchived, setShowArchived] = useState(false)
  const list = { params: { query: showArchived ? { include_archived: true } : {} } }
  const clientsQ = $api.useQuery('get', '/api/clients', list)
  const projectsQ = $api.useQuery('get', '/api/projects', list)
  const tasksQ = $api.useQuery('get', '/api/tasks', list)
  const [target, setTarget] = useState<Target | null>(null)
  const [archive, setArchive] = useState<{ kind: Kind; id: string; label: string } | null>(null)
  // The item being unarchived: its button is disabled, and a second press is ignored.
  const [unarchiving, setUnarchiving] = useState<string | null>(null)
  const unarchivingRef = useRef(false)
  const sectionRef = useRef<HTMLElement>(null)

  const clients = clientsQ.data ?? []
  const projects = projectsQ.data ?? []
  const tasks = tasksQ.data ?? []
  const loading = clientsQ.isPending || projectsQ.isPending || tasksQ.isPending
  const tree = buildTree(clients, projects, tasks)
  const refetch = () => qc.invalidateQueries({ predicate: (q) => ['/api/clients', '/api/projects', '/api/tasks'].some((p) => isPathQuery(p)(q)) })
  const refresh = () => void refetch()

  async function doArchive() {
    if (!archive) return
    const { response, error } = await api.DELETE(ITEM_PATH[archive.kind], { params: { path: { id: archive.id } } })
    setArchive(null)
    if (response.ok) {
      toast(`Archived ${archive.label}.`, 'success')
      refresh()
    } else toast(problemText(error, `Could not archive (${response.status}).`), 'error')
  }

  /**
   * Unarchive needs no confirmation: it only brings an item back, and Archive undoes it. Once the
   * lists reload, focus moves to the item's new Archive button (the Unarchive button is gone).
   */
  async function doUnarchive(kind: Kind, id: string, label: string) {
    if (unarchivingRef.current) return
    unarchivingRef.current = true
    setUnarchiving(id)
    try {
      const { response, error } = await api.POST(UNARCHIVE_PATH[kind], { params: { path: { id } } })
      if (!response.ok) {
        toast(problemText(error, `Could not unarchive (${response.status}).`), 'error')
        return
      }
      toast(`Unarchived ${label}.`, 'success')
      await refetch()
      requestAnimationFrame(() => sectionRef.current?.querySelector<HTMLElement>(`[data-archive-item="${kind}:${id}"]`)?.focus())
    } finally {
      unarchivingRef.current = false
      setUnarchiving(null)
    }
  }

  return (
    <section ref={sectionRef} aria-labelledby="projects-title" className="mx-auto flex w-full max-w-4xl flex-col gap-4 p-6">
      <div className="flex items-center gap-2">
        <h1 id="projects-title" className="font-heading text-xl font-semibold">
          Projects
        </h1>
        <span className="flex-1" />
        <Button variant="outline" size="sm" onPress={() => setTarget({ kind: 'project' })}>
          <PlusIcon aria-hidden /> Add project
        </Button>
        <Button size="sm" onPress={() => setTarget({ kind: 'client' })}>
          <PlusIcon aria-hidden /> Add client
        </Button>
      </div>
      <p className="text-sm text-muted-foreground">
        Clients, projects and tasks you can book time to. Rules map evidence to a project; external ids tell an exporter how to find each one on the other side.
      </p>
      {/* The text is inside the switch (its label), so clicking it toggles; it sits beside the track. */}
      <div className="h-5">
        <Switch size="sm" isSelected={showArchived} onChange={setShowArchived}>
          <span className="absolute left-full ml-2 text-sm whitespace-nowrap">Show archived</span>
        </Switch>
      </div>

      {loading && <p role="status">Loading…</p>}
      {!loading && tree.length === 0 && (
        <p className="rounded-lg border border-dashed p-6 text-center text-muted-foreground" data-testid="catalog-empty">
          {showArchived ? 'No projects yet. Add a client or a project to start booking time.' : 'No active projects. Add a client or a project to start booking time, or turn on Show archived to see archived ones.'}
        </p>
      )}

      <ul className="flex flex-col gap-4" aria-label="Clients">
        {tree.map((c) => (
          <li key={c.client?.id ?? 'none'} className="rounded-lg border" data-testid={`client-${c.client?.code ?? 'none'}`}>
            <div className="flex items-center gap-2 border-b bg-muted/40 px-3 py-2">
              <h2 className="font-heading text-base font-medium">{c.client ? c.client.name : 'No client'}</h2>
              {c.client && <code className="text-xs text-muted-foreground">{c.client.code}</code>}
              {c.client?.archived && <ArchivedBadge />}
              {c.client?.billable_default && <Badge variant="secondary">Billable</Badge>}
              <Refs refs={c.client?.external_refs} />
              <span className="flex-1" />
              {c.client?.archived && (
                <UnarchiveButton
                  label={`client ${c.client.name}`}
                  pending={unarchiving === c.client.id}
                  onPress={() => void doUnarchive('client', c.client!.id, `client ${c.client!.name}`)}
                />
              )}
              {c.client && !c.client.archived && (
                <>
                  <Button variant="ghost" size="sm" onPress={() => setTarget({ kind: 'project', clientId: c.client!.id })}>
                    <PlusIcon aria-hidden /> Project
                  </Button>
                  <Button variant="ghost" size="icon-sm" aria-label={`Edit client ${c.client.name}`} onPress={() => setTarget({ kind: 'client', item: c.client! })}>
                    <PencilIcon aria-hidden />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={`Archive client ${c.client.name}`}
                    data-archive-item={`client:${c.client.id}`}
                    onPress={() => setArchive({ kind: 'client', id: c.client!.id, label: `client ${c.client!.name}` })}
                  >
                    <ArchiveIcon aria-hidden />
                  </Button>
                </>
              )}
            </div>
            {c.projects.length === 0 ? (
              <p className="px-3 py-2 text-sm text-muted-foreground">No projects for this client.</p>
            ) : (
              <ul className="divide-y">
                {c.projects.map(({ project: p, tasks: ts }) => (
                  <li key={p.id} className="px-3 py-2" data-testid={`project-${p.code}`}>
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{p.name}</span>
                      <code className="text-xs text-muted-foreground">{p.code}</code>
                      {p.archived && <ArchivedBadge />}
                      <Badge variant={p.billable_default ? 'secondary' : 'outline'}>{p.billable_default ? 'Billable' : 'Non-billable'}</Badge>
                      <Refs refs={p.external_refs} />
                      <span className="flex-1" />
                      {p.archived ? (
                        <UnarchiveButton label={`project ${p.name}`} pending={unarchiving === p.id} onPress={() => void doUnarchive('project', p.id, `project ${p.name}`)} />
                      ) : (
                        <>
                          <Button variant="ghost" size="sm" onPress={() => setTarget({ kind: 'task', projectId: p.id })}>
                            <PlusIcon aria-hidden /> Task
                          </Button>
                          <Button variant="ghost" size="icon-sm" aria-label={`Edit project ${p.name}`} onPress={() => setTarget({ kind: 'project', item: p })}>
                            <PencilIcon aria-hidden />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={`Archive project ${p.name}`}
                            data-archive-item={`project:${p.id}`}
                            onPress={() => setArchive({ kind: 'project', id: p.id, label: `project ${p.name}` })}
                          >
                            <ArchiveIcon aria-hidden />
                          </Button>
                        </>
                      )}
                    </div>
                    {ts.length > 0 && (
                      <ul className="mt-1 ml-4 flex flex-col gap-1 border-l pl-3">
                        {ts.map((t) => (
                          <li key={t.id} className="flex flex-wrap items-center gap-2 text-sm" data-testid={`task-${t.code}`}>
                            <span>{t.name}</span>
                            <code className="text-xs text-muted-foreground">{t.code}</code>
                            {t.archived && <ArchivedBadge />}
                            <Badge variant={t.billable_default ? 'secondary' : 'outline'}>{t.billable_default ? 'Billable' : 'Non-billable'}</Badge>
                            <Refs refs={t.external_refs} />
                            <span className="flex-1" />
                            {t.archived ? (
                              <UnarchiveButton
                                size="xs"
                                label={`task ${t.name}`}
                                pending={unarchiving === t.id}
                                onPress={() => void doUnarchive('task', t.id, `task ${t.name}`)}
                              />
                            ) : (
                              <>
                                <Button variant="ghost" size="icon-xs" aria-label={`Edit task ${t.name}`} onPress={() => setTarget({ kind: 'task', item: t, projectId: p.id })}>
                                  <PencilIcon aria-hidden />
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="icon-xs"
                                  aria-label={`Archive task ${t.name}`}
                                  data-archive-item={`task:${t.id}`}
                                  onPress={() => setArchive({ kind: 'task', id: t.id, label: `task ${t.name}` })}
                                >
                                  <ArchiveIcon aria-hidden />
                                </Button>
                              </>
                            )}
                          </li>
                        ))}
                      </ul>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>

      {target && (
        <ItemDialog
          target={target}
          clients={clients}
          onClose={() => setTarget(null)}
          onSaved={() => {
            setTarget(null)
            refresh()
          }}
        />
      )}
      <Dialog isOpen={archive !== null} onOpenChange={(o) => !o && setArchive(null)}>
        <DialogHeader>
          <DialogTitle>Archive {archive?.label}?</DialogTitle>
          <DialogDescription>
            It disappears from pickers and rules. Entries that already use it keep showing it. You can unarchive it later under Show archived.
          </DialogDescription>
        </DialogHeader>
        <DialogFooter showCloseButton={false}>
          <Button variant="outline" onPress={() => setArchive(null)}>
            Cancel
          </Button>
          <Button variant="destructive" onPress={() => void doArchive()}>
            Archive
          </Button>
        </DialogFooter>
      </Dialog>
    </section>
  )
}

function ArchivedBadge() {
  return <Badge variant="outline">Archived</Badge>
}

interface UnarchiveButtonProps {
  label: string
  onPress: () => void
  /** True while this item's unarchive runs: the button is disabled. */
  pending: boolean
  size?: 'sm' | 'xs'
}

function UnarchiveButton({ label, onPress, pending, size = 'sm' }: UnarchiveButtonProps) {
  return (
    <Button variant="ghost" size={size} aria-label={`Unarchive ${label}`} isDisabled={pending} onPress={onPress}>
      <ArchiveRestoreIcon aria-hidden /> {pending ? 'Unarchiving…' : 'Unarchive'}
    </Button>
  )
}

function Refs({ refs }: { refs: Record<string, string> | undefined }) {
  const entries = Object.entries(refs ?? {})
  if (entries.length === 0) return null
  return (
    <span className="flex flex-wrap gap-1" aria-label="External ids">
      {entries.map(([k, v]) => (
        <Badge key={k} variant="outline" title={`${k} id`}>
          {k}: {v}
        </Badge>
      ))}
    </span>
  )
}

interface DialogProps {
  target: Target
  clients: Client[]
  onClose: () => void
  onSaved: () => void
}

function ItemDialog({ target, clients, onClose, onSaved }: DialogProps) {
  const item = target.item
  const [code, setCode] = useState(item?.code ?? '')
  const [name, setName] = useState(item?.name ?? '')
  const [billable, setBillable] = useState(item?.billable_default ?? target.kind !== 'client')
  const [refsText, setRefsText] = useState(formatRefs(item?.external_refs))
  const [clientId, setClientId] = useState(
    target.kind === 'project' ? ((target.item as Project | undefined)?.client_id ?? target.clientId ?? NO_CLIENT) : NO_CLIENT,
  )
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const editing = item !== undefined
  const version = useItemVersion(target.kind, item?.id)
  // A project cannot move under an archived client (422); its current one stays selectable.
  const currentClientId = target.kind === 'project' ? (target.item as Project | undefined)?.client_id : undefined
  const pickable = clients.filter((c) => !c.archived || c.id === currentClientId)
  const noun = target.kind

  async function submit(e: FormEvent) {
    e.preventDefault()
    const parsed = parseRefs(refsText)
    if ('error' in parsed) {
      setError(parsed.error)
      return
    }
    setBusy(true)
    setError('')
    const common = { code: code.trim(), name: name.trim(), billable_default: billable, external_refs: parsed.refs }
    const cond = { ...common, expected_version: version }
    let res: { response: Response; error?: unknown }
    if (target.kind === 'client') {
      res = editing
        ? await api.PATCH('/api/clients/{id}', { params: { path: { id: item.id } }, body: cond })
        : await api.POST('/api/clients', { body: common })
    } else if (target.kind === 'project') {
      const body = { ...cond, client_id: clientId }
      res = editing
        ? await api.PATCH('/api/projects/{id}', { params: { path: { id: item.id } }, body })
        : await api.POST('/api/projects', { body: clientId === NO_CLIENT ? common : { ...common, client_id: clientId } })
    } else {
      res = editing
        ? await api.PATCH('/api/tasks/{id}', { params: { path: { id: item.id } }, body: cond })
        : await api.POST('/api/tasks', { body: { ...common, project_id: target.projectId } })
    }
    setBusy(false)
    if (res.response.ok) {
      toast(`${editing ? 'Saved' : 'Created'} ${noun} ${common.name}.`, 'success')
      onSaved()
    } else {
      setError(problemText(res.error, `Could not save (${res.response.status}).`))
      if (res.response.status === 409 && editing) {
        toast(`${noun[0].toUpperCase()}${noun.slice(1)} ${common.name} changed elsewhere: reloaded.`, 'warning')
        onSaved()
      }
    }
  }

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()}>
      <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-3">
        <DialogHeader>
          <DialogTitle>
            {editing ? 'Edit' : 'New'} {noun}
          </DialogTitle>
        </DialogHeader>
        <FieldRow label="Code" htmlFor="item-code" help="Short and unique, as it appears in exports.">
          <TextInput id="item-code" value={code} onChange={(e) => setCode(e.target.value)} required autoFocus />
        </FieldRow>
        <FieldRow label="Name" htmlFor="item-name">
          <TextInput id="item-name" value={name} onChange={(e) => setName(e.target.value)} required />
        </FieldRow>
        {target.kind === 'project' && (
          <FieldRow label="Client" htmlFor="item-client">
            <NativeSelect id="item-client" value={clientId} onChange={(e) => setClientId(e.target.value)}>
              <option value={NO_CLIENT}>No client</option>
              {pickable.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} ({c.code})
                </option>
              ))}
            </NativeSelect>
          </FieldRow>
        )}
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={billable} onChange={(e) => setBillable(e.target.checked)} />
          Billable by default
        </label>
        <FieldRow label="External ids" htmlFor="item-refs" help="One per line, exporter=id (for example bizinta=abc123). Leave empty for none.">
          <textarea
            id="item-refs"
            value={refsText}
            onChange={(e) => setRefsText(e.target.value)}
            rows={3}
            className="w-full rounded-lg border border-input bg-transparent px-2.5 py-1 font-mono text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 dark:bg-input/30"
          />
        </FieldRow>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <DialogFooter showCloseButton={false}>
          <Button variant="outline" onPress={onClose}>
            Cancel
          </Button>
          <Button type="submit" isDisabled={busy}>
            {editing ? 'Save' : 'Create'}
          </Button>
        </DialogFooter>
      </form>
    </Dialog>
  )
}
