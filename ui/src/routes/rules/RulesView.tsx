// `#/settings/rules` (PLAN.md §8.1, §6.4): the mapping rules, highest priority first. A rule maps evidence
// (repo, branch, path, directory, meeting title or organizer) to a project; the first match by
// priority wins, and equal priorities that both match are a configuration error.
import { useQueryClient } from '@tanstack/react-query'
import { ArrowDownIcon, ArrowUpIcon, FlaskConicalIcon, PencilIcon, PlusIcon, Trash2Icon, TriangleAlertIcon } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { Project, Rule, RuleBody, RuleTestResult, Task } from '@/api/types'
import { FieldRow, NativeSelect, TextInput, fetchVersion, problemText, useItemVersion } from '@/components/form'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Switch } from '@/components/ui/switch'
import { localDateOf } from '@/lib/intervals'
import { formatDuration, formatRange } from '@/lib/time'
import { toast } from '@/lib/toast'
import { useSettingsZone } from '@/timeline/review'
import { MATCH_KINDS, describeMatch, describeTarget, moveRule, samePriority } from './ruleModel'

/** The rules screen. */
export function RulesView() {
  const qc = useQueryClient()
  const rulesQ = $api.useQuery('get', '/api/rules')
  const projectsQ = $api.useQuery('get', '/api/projects')
  const tasksQ = $api.useQuery('get', '/api/tasks')
  // The repo list is another work package's endpoint: the screen works (with raw ids) without it.
  const reposQ = $api.useQuery('get', '/api/repos', undefined, { retry: false })
  const [editing, setEditing] = useState<Rule | 'new' | null>(null)
  const [testing, setTesting] = useState<Rule | null>(null)
  const [deleting, setDeleting] = useState<Rule | null>(null)
  const [busy, setBusy] = useState(false)

  const rules = rulesQ.data ?? []
  const projects = projectsQ.data ?? []
  const tasks = tasksQ.data ?? []
  const repos = useMemo(() => (Array.isArray(reposQ.data) ? reposQ.data : []), [reposQ.data])
  const repoName = (id: string) => repos.find((r) => r.id === id)?.name
  const ties = samePriority(rules)
  const refresh = () => void qc.invalidateQueries({ predicate: isPathQuery('/api/rules') })
  // Versions of the rows as listed, so reorder and the enable switch are conditional too.
  const versions = useRef(new Map<string, number>())
  useEffect(() => {
    let live = true
    versions.current = new Map()
    for (const r of rulesQ.data ?? []) {
      void fetchVersion('rule', r.id).then((v) => {
        if (live && v !== undefined) versions.current.set(r.id, v)
      })
    }
    return () => {
      live = false
    }
  }, [rulesQ.data])

  async function move(rule: Rule, direction: -1 | 1) {
    const changes = moveRule(rules, rule.id, direction)
    setBusy(true)
    for (const c of changes) {
      const r = rules.find((x) => x.id === c.id)!
      const { response, error } = await api.PATCH('/api/rules/{id}', {
        params: { path: { id: c.id } },
        body: { priority: c.priority, enabled: r.enabled, match: r.match, then: r.then, expected_version: versions.current.get(c.id) },
      })
      if (!response.ok) {
        toast(response.status === 409 ? 'The rules changed elsewhere: reloaded. Try again.' : problemText(error, `Could not reorder (${response.status}).`), response.status === 409 ? 'warning' : 'error')
        break
      }
    }
    setBusy(false)
    refresh()
  }

  async function toggle(rule: Rule, enabled: boolean) {
    const { response, error } = await api.PATCH('/api/rules/{id}', {
      params: { path: { id: rule.id } },
      body: { priority: rule.priority, enabled, match: rule.match, then: rule.then, expected_version: versions.current.get(rule.id) },
    })
    if (response.status === 409) toast('This rule changed elsewhere: reloaded. Try again.', 'warning')
    else if (!response.ok) toast(problemText(error, `Could not update the rule (${response.status}).`), 'error')
    refresh()
  }

  async function remove() {
    if (!deleting) return
    const { response, error } = await api.DELETE('/api/rules/{id}', { params: { path: { id: deleting.id } } })
    setDeleting(null)
    if (response.ok) toast('Rule deleted.', 'success')
    else toast(problemText(error, `Could not delete the rule (${response.status}).`), 'error')
    refresh()
  }

  return (
    <section aria-labelledby="rules-title" className="mx-auto flex w-full max-w-4xl flex-col gap-4 p-6">
      <div className="flex items-center gap-2">
        <h1 id="rules-title" className="font-heading text-xl font-semibold">
          Rules
        </h1>
        <span className="flex-1" />
        <Button size="sm" onPress={() => setEditing('new')}>
          <PlusIcon aria-hidden /> Add rule
        </Button>
      </div>
      <p className="text-sm text-muted-foreground">
        Rules decide which project a piece of evidence belongs to. The highest priority that matches wins; two enabled rules with the same priority that match the same evidence leave it
        unmapped until you fix their priorities.
      </p>

      {rulesQ.isPending && <p role="status">Loading…</p>}
      {rulesQ.isSuccess && rules.length === 0 && (
        <p className="rounded-lg border border-dashed p-6 text-center text-muted-foreground" data-testid="rules-empty">
          No rules yet. Assign a project to a block on the day view and choose &ldquo;Remember this&rdquo;, or add one here.
        </p>
      )}

      <ol className="flex flex-col gap-2" aria-label="Rules by priority">
        {rules.map((r, i) => (
          <li key={r.id} className="flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2" data-testid="rule-row" data-rule-id={r.id}>
            <span className="w-10 text-right font-mono text-sm tabular-nums" title="Priority">
              {r.priority}
            </span>
            <div className="flex min-w-0 flex-1 flex-col">
              <span className={r.enabled ? 'truncate' : 'truncate text-muted-foreground line-through'}>{describeMatch(r, repoName)}</span>
              <span className="truncate text-sm text-muted-foreground">→ {describeTarget(r, projects, tasks)}</span>
            </div>
            {ties.has(r.id) && (
              <Badge variant="destructive" title="Another enabled rule has this priority. If both match the same evidence it stays unmapped.">
                <TriangleAlertIcon aria-hidden /> Same priority as {ties.get(r.id)!.length} other
              </Badge>
            )}
            {r.then.billable !== undefined && r.then.billable !== null && <Badge variant="outline">{r.then.billable ? 'Billable' : 'Non-billable'}</Badge>}
            <Switch size="sm" isSelected={r.enabled} onChange={(v) => void toggle(r, v)} aria-label={`Enable rule ${describeMatch(r, repoName)}`} />
            <div className="flex items-center">
              <Button variant="ghost" size="icon-sm" aria-label="Raise priority" isDisabled={busy || i === 0} onPress={() => void move(r, -1)}>
                <ArrowUpIcon aria-hidden />
              </Button>
              <Button variant="ghost" size="icon-sm" aria-label="Lower priority" isDisabled={busy || i === rules.length - 1} onPress={() => void move(r, 1)}>
                <ArrowDownIcon aria-hidden />
              </Button>
              <Button variant="ghost" size="icon-sm" aria-label="Test rule on a day" onPress={() => setTesting(r)}>
                <FlaskConicalIcon aria-hidden />
              </Button>
              <Button variant="ghost" size="icon-sm" aria-label="Edit rule" onPress={() => setEditing(r)}>
                <PencilIcon aria-hidden />
              </Button>
              <Button variant="ghost" size="icon-sm" aria-label="Delete rule" onPress={() => setDeleting(r)}>
                <Trash2Icon aria-hidden />
              </Button>
            </div>
          </li>
        ))}
      </ol>

      {editing && (
        <RuleDialog
          rule={editing === 'new' ? undefined : editing}
          projects={projects}
          tasks={tasks}
          repos={repos}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            refresh()
          }}
        />
      )}
      {testing && <TestDialog projects={projects} rule={testing} describe={(r) => describeMatch(r, repoName)} rules={rules} onClose={() => setTesting(null)} />}
      <Dialog isOpen={deleting !== null} onOpenChange={(o) => !o && setDeleting(null)}>
        <DialogHeader>
          <DialogTitle>Delete this rule?</DialogTitle>
          <DialogDescription>{deleting ? describeMatch(deleting, repoName) : ''}. Days it mapped will show their evidence as unmapped.</DialogDescription>
        </DialogHeader>
        <DialogFooter showCloseButton={false}>
          <Button variant="outline" onPress={() => setDeleting(null)}>
            Cancel
          </Button>
          <Button variant="destructive" onPress={() => void remove()}>
            Delete
          </Button>
        </DialogFooter>
      </Dialog>
    </section>
  )
}

interface RuleDialogProps {
  rule?: Rule
  projects: Project[]
  tasks: Task[]
  repos: { id: string; name: string; root: string }[]
  onClose: () => void
  onSaved: () => void
}

function RuleDialog({ rule, projects, tasks, repos, onClose, onSaved }: RuleDialogProps) {
  const [kind, setKind] = useState<Rule['match']['kind']>(rule?.match.kind ?? 'repo')
  const [value, setValue] = useState(rule?.match.value ?? '')
  const [projectId, setProjectId] = useState(rule?.then.project_id ?? '')
  const [taskId, setTaskId] = useState(rule?.then.task_id ?? '')
  const [billable, setBillable] = useState<'default' | 'yes' | 'no'>(rule?.then.billable == null ? 'default' : rule.then.billable ? 'yes' : 'no')
  const [template, setTemplate] = useState(rule?.then.description_template ?? '')
  const [priority, setPriority] = useState(rule ? String(rule.priority) : '')
  const [enabled, setEnabled] = useState(rule?.enabled ?? true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const version = useItemVersion('rule', rule?.id)
  const info = MATCH_KINDS.find((k) => k.kind === kind)!
  const projectTasks = tasks.filter((t) => t.project_id === projectId)

  async function submit(e: FormEvent) {
    e.preventDefault()
    const n = priority.trim() === '' ? 0 : Number(priority)
    if (!Number.isInteger(n)) {
      setError('Priority must be a whole number (blank for the default).')
      return
    }
    const body: RuleBody = {
      priority: n,
      enabled,
      match: { kind, value: value.trim(), ...(rule?.match.repo_id ? { repo_id: rule.match.repo_id } : {}) },
      then: {
        project_id: projectId,
        ...(taskId ? { task_id: taskId } : {}),
        ...(billable === 'default' ? {} : { billable: billable === 'yes' }),
        ...(template.trim() ? { description_template: template.trim() } : {}),
      },
    }
    setBusy(true)
    setError('')
    const res = rule
      ? await api.PATCH('/api/rules/{id}', { params: { path: { id: rule.id } }, body: { ...body, expected_version: version } })
      : await api.POST('/api/rules', { body })
    setBusy(false)
    if (res.response.ok) {
      toast(rule ? 'Rule saved.' : 'Rule created.', 'success')
      onSaved()
    } else if (res.response.status === 409 && rule) {
      toast('This rule changed elsewhere: reloaded. Open it again to edit.', 'warning')
      onSaved()
    } else setError(problemText(res.error, `Could not save the rule (${res.response.status}).`))
  }

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()} className="sm:max-w-lg">
      <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-3">
        <DialogHeader>
          <DialogTitle>{rule ? 'Edit rule' : 'New rule'}</DialogTitle>
        </DialogHeader>
        <FieldRow label="When the evidence is" htmlFor="rule-kind" help={info.help}>
          <NativeSelect
            id="rule-kind"
            value={kind}
            onChange={(e) => {
              setKind(e.target.value as Rule['match']['kind'])
              setValue('')
            }}
          >
            {MATCH_KINDS.map((k) => (
              <option key={k.kind} value={k.kind}>
                {k.label}
              </option>
            ))}
          </NativeSelect>
        </FieldRow>
        <FieldRow label={kind === 'repo' ? 'Repository' : 'Value'} htmlFor="rule-value">
          {kind === 'repo' && repos.length > 0 ? (
            <NativeSelect id="rule-value" value={value} onChange={(e) => setValue(e.target.value)} required>
              <option value="">Choose a repository…</option>
              {repos.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name} ({r.root})
                </option>
              ))}
            </NativeSelect>
          ) : (
            <TextInput id="rule-value" value={value} onChange={(e) => setValue(e.target.value)} placeholder={kind === 'repo' ? 'repo id' : info.placeholder} required />
          )}
        </FieldRow>
        <FieldRow label="Book it to project" htmlFor="rule-project">
          <NativeSelect
            id="rule-project"
            value={projectId}
            onChange={(e) => {
              setProjectId(e.target.value)
              setTaskId('')
            }}
            required
          >
            <option value="">Choose a project…</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.code})
              </option>
            ))}
          </NativeSelect>
        </FieldRow>
        {projectTasks.length > 0 && (
          <FieldRow label="Task" htmlFor="rule-task">
            <NativeSelect id="rule-task" value={taskId} onChange={(e) => setTaskId(e.target.value)}>
              <option value="">No task</option>
              {projectTasks.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name} ({t.code})
                </option>
              ))}
            </NativeSelect>
          </FieldRow>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <FieldRow label="Billable" htmlFor="rule-billable">
            <NativeSelect id="rule-billable" value={billable} onChange={(e) => setBillable(e.target.value as typeof billable)}>
              <option value="default">Use the project&rsquo;s default</option>
              <option value="yes">Billable</option>
              <option value="no">Non-billable</option>
            </NativeSelect>
          </FieldRow>
          <FieldRow label="Priority" htmlFor="rule-priority" help="Blank: 100 (110 for meetings).">
            <TextInput id="rule-priority" inputMode="numeric" value={priority} onChange={(e) => setPriority(e.target.value)} placeholder="default" />
          </FieldRow>
        </div>
        <FieldRow label="Description template" htmlFor="rule-template" help="Optional text for entries this rule creates.">
          <TextInput id="rule-template" value={template} onChange={(e) => setTemplate(e.target.value)} />
        </FieldRow>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>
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
            {rule ? 'Save' : 'Create'}
          </Button>
        </DialogFooter>
      </form>
    </Dialog>
  )
}

function TestDialog({ rule, rules, projects, describe, onClose }: {
  rule: Rule
  rules: Rule[]
  projects: Project[]
  describe: (r: Rule) => string
  onClose: () => void
}) {
  const zone = useSettingsZone()
  // Today in the settings zone until the user picks a day (the zone may arrive after mount).
  const [picked, setDate] = useState<string | null>(null)
  const date = picked ?? localDateOf(Date.now(), zone)
  const [result, setResult] = useState<RuleTestResult | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const name = (id: string) => {
    const r = rules.find((x) => x.id === id)
    return r ? describe(r) : id
  }

  async function run(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    setResult(null)
    const { data, response, error } = await api.POST('/api/rules/{id}/test', { params: { path: { id: rule.id }, query: { date } } })
    setBusy(false)
    if (data) setResult(data)
    else setError(problemText(error, `Could not test the rule (${response.status}).`))
  }

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()} className="sm:max-w-lg">
      <form onSubmit={(e) => void run(e)} className="flex flex-col gap-3">
        <DialogHeader>
          <DialogTitle>Test rule</DialogTitle>
          <DialogDescription>{describe(rule)}. Shows what this rule maps on a past day, even if it is switched off.</DialogDescription>
        </DialogHeader>
        <div className="flex items-end gap-2">
          <FieldRow label="Day" htmlFor="test-date">
            <TextInput id="test-date" type="date" value={date} onChange={(e) => setDate(e.target.value)} required />
          </FieldRow>
          <Button type="submit" isDisabled={busy}>
            Run test
          </Button>
        </div>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        {result && (
          <div className="flex flex-col gap-2" data-testid="rule-test-result" aria-live="polite">
            <p className="text-sm">
              {result.matches.length === 0
                ? 'Nothing on that day matches this rule.'
                : `Maps ${result.matches.length} ${result.matches.length === 1 ? 'item' : 'items'}, ${formatDuration(result.seconds * 1000)} in total.`}
            </p>
            {result.matches.length > 0 && (
              <ul className="max-h-48 divide-y overflow-y-auto rounded-md border text-sm">
                {result.matches.map((m) => (
                  <li key={`${m.kind}-${m.ref}-${m.start}`} className="flex items-center gap-2 px-2 py-1">
                    <Badge variant="outline">{m.kind === 'meeting' ? 'Meeting' : 'Turn'}</Badge>
                    <div className="min-w-0 flex-1">
                      <div>{m.label} · {formatRange(Date.parse(m.start), Date.parse(m.end), zone)}</div>
                      <div className="text-muted-foreground">
                        {m.rule_id ? name(m.rule_id) : 'No winning rule'}
                        {m.project_id && ` → ${projects.find((p) => p.id === m.project_id)?.name ?? m.project_id}`}
                      </div>
                    </div>
                    <span className="tabular-nums text-muted-foreground">{formatDuration(m.seconds * 1000)}</span>
                  </li>
                ))}
              </ul>
            )}
            {result.shadowed_by.length > 0 && (
              <p className="text-sm text-muted-foreground">
                Other rules win some of these matches: {result.shadowed_by.map(name).join('; ')}.
              </p>
            )}
            {result.ties.length > 0 && (
              <p role="alert" className="text-sm text-destructive">
                Same priority and also matching: {result.ties.map(name).join('; ')}. That evidence stays unmapped; change one priority.
              </p>
            )}
          </div>
        )}
        <DialogFooter />
      </form>
    </Dialog>
  )
}
