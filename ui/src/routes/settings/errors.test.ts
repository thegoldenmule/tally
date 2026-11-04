import { describe, expect, it } from 'vitest'
import { actionFailure } from '../integrations/IntegrationsView'
import { failureOf } from './SettingsView'

describe('failureOf (settings)', () => {
  it('maps the 422 details to fields and strips the key prefix', () => {
    const f = failureOf({
      title: 'Unprocessable Entity',
      status: 422,
      detail: 'invalid settings',
      errors: [
        { message: 'ticket_regex: error parsing regexp', location: 'body.ticket_regex' },
        { message: 'update.source: "ftp://x": scheme must be github, https or file', location: 'body.update.source' },
      ],
    })
    expect(f.fields).toEqual({
      ticket_regex: 'error parsing regexp',
      'update.source': '"ftp://x": scheme must be github, https or file',
    })
    expect(f.message).toBeUndefined()
  })
  it('falls back to the problem detail when no field is named', () => {
    expect(failureOf({ detail: 'database is locked' })).toEqual({ fields: {}, message: 'database is locked' })
    expect(failureOf(undefined).message).toBe('The settings could not be saved.')
  })
})

describe('actionFailure (integrations)', () => {
  it('carries the manual commands of a 424', () => {
    const f = actionFailure(
      { detail: 'the claude CLI was not found; run these commands yourself', code: 'claude_cli_missing', errors: [{ message: 'claude plugin install tally@tally-local --scope user' }] },
      'x',
    )
    expect(f.cliMissing).toBe(true)
    expect(f.commands).toEqual(['claude plugin install tally@tally-local --scope user'])
  })
  it('uses the fallback for an unknown error', () => {
    expect(actionFailure(undefined, 'The action failed.')).toEqual({ message: 'The action failed.', commands: [], cliMissing: false })
  })
})
