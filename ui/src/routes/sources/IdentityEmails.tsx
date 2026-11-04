// identity.emails (Appendix B): extra addresses for `git log --author` and calendar RSVP matching
// (PLAN.md §7.3, §7.4). Stored through the settings API; a repo with no known email is not scanned.
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { Button } from '@/components/ui/button'
import { toast } from '@/lib/toast'
import { TextInput } from './AddCalendar'
import { parseEmails, problemMessage } from './model'

/** The identity emails editor. */
export function IdentityEmails() {
  const qc = useQueryClient()
  const q = $api.useQuery('get', '/api/settings')
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  if (q.isPending) return <p className="text-sm text-muted-foreground">Loading…</p>
  if (q.isError)
    return <p className="text-sm text-destructive">Identity emails are unavailable: {problemMessage(q.error, 'request failed')}</p>

  const current = q.data.identity.emails.join(', ')
  const value = text ?? current
  const save = async () => {
    const { emails, invalid } = parseEmails(value)
    if (invalid.length) {
      setError(`Not an email address: ${invalid.join(', ')}`)
      return
    }
    setBusy(true)
    try {
      // A partial settings document: only identity.emails changes.
      const { error: err } = await api.PUT('/api/settings', { body: { identity: { emails } } })
      if (err) toast(problemMessage(err, 'Could not save the emails.'), 'error')
      else {
        toast('Identity emails saved.', 'success')
        setText(null)
      }
      await qc.invalidateQueries({ predicate: isPathQuery('/api/settings') })
    } finally {
      setBusy(false)
    }
  }
  return (
    <form
      aria-label="Identity emails"
      className="flex items-end gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        void save()
      }}
    >
      <div className="flex-1">
        <TextInput
          label="Your emails"
          value={value}
          onChange={(v) => {
            setText(v)
            setError(undefined)
          }}
          error={error}
          description="Commits by these authors (plus each repo's git user.email) count as yours."
          placeholder="me@example.com, me@work.example"
        />
      </div>
      <Button type="submit" isDisabled={busy || text === null}>
        Save emails
      </Button>
    </form>
  )
}
