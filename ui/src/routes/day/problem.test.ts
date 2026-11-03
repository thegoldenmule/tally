import { describe, expect, it } from 'vitest'
import { problemOf } from './problem'

describe('problemOf', () => {
  it('shows the problem detail, else its title', () => {
    expect(problemOf({ status: 409, title: 'Conflict', detail: 'Set the timezone setting.' })).toBe('Set the timezone setting.')
    expect(problemOf({ status: 500, title: 'Internal Server Error' })).toBe('Internal Server Error')
  })

  it('is undefined for network failures and empty bodies', () => {
    expect(problemOf(new TypeError('Failed to fetch'))).toBeUndefined()
    expect(problemOf(undefined)).toBeUndefined()
    expect(problemOf({})).toBeUndefined()
  })
})
