// "Remember this" (PLAN.md §6.4, §8.2): confirms the rule a block's evidence suggests before it
// is created. The user sees the match and the target, may edit the match, and sees the rules
// API's 409 (an identical rule exists) or 422 (an invalid match) problem text in the dialog.
import { useQueryClient } from '@tanstack/react-query'
import { announce } from '@react-aria/live-announcer'
import { useId, useMemo, useState, type FormEvent } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { Rule, RuleBody } from '@/api/types'
import { FieldRow, NativeSelect, TextInput, problemText } from '@/components/form'
import { Button } from '@/components/ui/button'
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { toast } from '@/lib/toast'
import { MATCH_KINDS } from '@/routes/rules/ruleModel'
import { describeReach, dirReach, isBroad } from './dirReach'
import { keyLabel, type Catalog } from './model'

/** The priority the rules API uses for priority 0 (WP I): 110 for meetings, 100 for activity. */
function defaultPriority(kind: Rule['match']['kind']): number {
  return kind === 'calendar_title_regex' || kind === 'calendar_organizer' ? 110 : 100
}

/** Props of {@link RememberThisDialog}. */
export interface RememberThisDialogProps {
  /** The suggested rule (from the block's strongest evidence). */
  rule: RuleBody
  catalog: Catalog
  onClose: () => void
}

/** The confirmation dialog; it creates the rule on submit and closes on success. */
export function RememberThisDialog({ rule, catalog, onClose }: RememberThisDialogProps) {
  const qc = useQueryClient()
  const id = useId()
  const [kind, setKind] = useState(rule.match.kind)
  const [value, setValue] = useState(rule.match.value)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const info = MATCH_KINDS.find((k) => k.kind === kind)!
  // Repo matches take a repo id; the user sees the repo's name (WP K's GET /api/repos), and a
  // plain id field only when the list cannot be read.
  const reposQ = $api.useQuery('get', '/api/repos', undefined, { retry: false })
  const repos = useMemo(() => (Array.isArray(reposQ.data) ? reposQ.data : []), [reposQ.data])
  const repoName = (id: string) => repos.find((r) => r.id === id)?.name
  const target = keyLabel({ project_id: rule.then.project_id, task_id: rule.then.task_id, billable: false }, catalog)
  // A priority chosen for the suggested kind follows a change of kind; 0 lets the API pick it.
  const priority = kind === rule.match.kind ? rule.priority : defaultPriority(kind)
  // A directory rule that reaches the home folder, a file system root or known repos is created
  // disabled, to be tested on a day first (like the MCP server's create_rule).
  const reach = kind === 'dir' && value.trim() ? dirReach(value, repos.length ? repos : (catalog.repos ?? [])) : undefined
  const broad = !!reach && isBroad(reach)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!value.trim()) {
      setError('Enter what the rule should match.')
      return
    }
    const body: RuleBody = {
      ...rule,
      enabled: !broad,
      priority,
      match: { ...rule.match, kind, value: value.trim(), ...(kind === rule.match.kind ? {} : { repo_id: undefined }) },
    }
    setBusy(true)
    setError('')
    try {
      const { response, error: problem } = await api.POST('/api/rules', { body })
      if (!response.ok) {
        setError(problemText(problem, `Could not create the rule (${response.status}).`))
        return
      }
      void qc.invalidateQueries({ predicate: isPathQuery('/api/rules') })
      const shown = kind === 'repo' ? (repoName(body.match.value) ?? body.match.value) : body.match.value
      toast(
        broad
          ? `Rule created disabled: ${info.label.toLowerCase()} “${shown}” maps to ${target}. Test it in Settings → Rules, then enable it.`
          : `Rule created: ${info.label.toLowerCase()} “${shown}” maps to ${target}.`,
        'success',
      )
      announce(broad ? 'Rule created, disabled.' : 'Rule created.', 'polite')
      onClose()
    } catch {
      setError('Could not reach the tally daemon.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()} className="sm:max-w-md">
      <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-3" data-testid="remember-dialog">
        <DialogHeader>
          <DialogTitle>Remember this</DialogTitle>
          <DialogDescription>
            {broad ? (
              <>
                Creates a disabled rule that would book matching evidence to <strong className="text-foreground">{target}</strong> once you enable it.
              </>
            ) : (
              <>
                Creates a rule: from now on, matching evidence is booked to <strong className="text-foreground">{target}</strong>.
              </>
            )}
          </DialogDescription>
        </DialogHeader>
        <FieldRow label="When the evidence is" htmlFor={`${id}-kind`} help={info.help}>
          <NativeSelect id={`${id}-kind`} value={kind} onChange={(e) => setKind(e.target.value as Rule['match']['kind'])}>
            {MATCH_KINDS.map((k) => (
              <option key={k.kind} value={k.kind}>
                {k.label}
              </option>
            ))}
          </NativeSelect>
        </FieldRow>
        <FieldRow label="Matching" htmlFor={`${id}-value`}>
          {kind === 'repo' && repos.length > 0 ? (
            <NativeSelect id={`${id}-value`} value={value} onChange={(e) => setValue(e.target.value)} required>
              {!repoName(value) && <option value={value}>{value || 'Choose a repository…'}</option>}
              {repos.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name} ({r.root})
                </option>
              ))}
            </NativeSelect>
          ) : (
            <TextInput id={`${id}-value`} value={value} onChange={(e) => setValue(e.target.value)} placeholder={kind === 'repo' ? 'repo id' : info.placeholder} required />
          )}
        </FieldRow>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
          <dt className="text-muted-foreground">Book it to</dt>
          <dd data-testid="remember-target">{target}</dd>
          <dt className="text-muted-foreground">Priority</dt>
          <dd data-testid="remember-priority">{priority} (the default for this kind)</dd>
        </dl>
        {broad && reach && (
          <p id={`${id}-broad`} className="rounded-md border border-dashed px-2 py-1.5 text-sm text-muted-foreground" data-testid="remember-broad">
            {describeReach(reach)} So it is created disabled: test it on a day in Settings → Rules, then enable it.
          </p>
        )}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <DialogFooter showCloseButton={false}>
          <Button variant="outline" onPress={onClose}>
            Cancel
          </Button>
          <Button type="submit" isDisabled={busy} aria-describedby={broad ? `${id}-broad` : undefined}>
            Create rule
          </Button>
        </DialogFooter>
      </form>
    </Dialog>
  )
}
