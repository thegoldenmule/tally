// Vitest browser mode: the settings form in real Chromium, without the app around it.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import type { Settings } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { SettingsForm, type SaveFailure } from './SettingsForm'
import { FIELDS, type SettingsPatch } from './settingsSchema'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const settings: Settings = scenarios['sample:meeting-overlap'].day.settings
let root: Root
let host: HTMLDivElement
let onSave: ReturnType<typeof vi.fn<(patch: SettingsPatch) => Promise<SaveFailure | undefined>>>

function mount(s: Settings = settings) {
  act(() => root.render(<SettingsForm settings={s} onSave={onSave} />))
}

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  onSave = vi.fn(async () => undefined)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

const save = () => page.getByRole('button', { name: 'Save settings' })

describe('SettingsForm', () => {
  it('shows every Appendix B key with its range and work hours for each weekday', async () => {
    mount()
    for (const f of FIELDS) {
      const row = host.querySelector(`[data-setting="${f.key}"]`)
      expect(row, f.key).not.toBeNull()
      expect(row!.textContent).toContain(`Range: ${f.range}`)
    }
    expect(host.querySelector('[data-setting="work_hours"]')).not.toBeNull()
    expect(host.querySelectorAll('[data-day]').length).toBe(7)
    await expect.element(save()).toBeDisabled()
  })

  it('labels meeting precedence after agents and saves the stored value', async () => {
    mount()
    const sel = page.getByLabelText('Meeting precedence')
    const options = Array.from((sel.element() as HTMLSelectElement).querySelectorAll('option'), (o) => [o.value, o.textContent])
    expect(options).toEqual([
      ['meeting_over_claude', 'Meeting over agent'],
      ['claude_over_meeting', 'Agent over meeting'],
      ['conflict', 'conflict'],
    ])
    const other = settings.meeting_precedence === 'claude_over_meeting' ? 'meeting_over_claude' : 'claude_over_meeting'
    await sel.selectOptions(other)
    await save().click()
    await vi.waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave.mock.calls[0][0]).toEqual({ meeting_precedence: other })
  })

  it('validates as you type and saves the typed values', async () => {
    mount()
    const grid = page.getByLabelText('Grid')
    await grid.selectOptions('30')
    await expect.element(save()).toBeEnabled()

    const lead = page.getByLabelText('Lead-in')
    await lead.fill('11m')
    await expect.element(page.getByText('Must be 0 to 10m.')).toBeVisible()
    await expect.element(save()).toBeDisabled()
    await lead.fill('90s')
    await expect.element(save()).toBeEnabled()

    await save().click()
    await vi.waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    // Only the keys the user changed are sent.
    expect(onSave.mock.calls[0][0]).toEqual({ grid_minutes: 30, lead_in: '1m30s' })
  })

  it('edits work hours and rejects a reversed range', async () => {
    mount()
    await page.getByRole('button', { name: 'Add a Saturday range' }).click()
    await expect.element(save()).toBeEnabled()
    const end = page.getByLabelText('Saturday range 1 end')
    await expect.element(end).toHaveValue('5:00 pm')
    await end.fill('8am')
    await expect.element(page.getByText('9:00 am–8:00 am is empty or reversed.')).toBeVisible()
    await expect.element(save()).toBeDisabled()
    await end.fill('12:00 pm')
    await save().click()
    await vi.waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(onSave.mock.calls[0][0]).toEqual({ work_hours: { sat: [{ start: '09:00', end: '12:00' }] } })
  })

  it('shows review time in 12-hour form, saves 6PM as 18:00 and then shows 6:00 pm', async () => {
    // As SettingsView does: the saved settings are refetched before the save resolves.
    onSave.mockImplementationOnce(async (patch) => {
      mount({ ...settings, ...(patch as Partial<Settings>) })
      return undefined
    })
    mount()
    const review = page.getByLabelText('Review time')
    const status = () => host.querySelector('[role=status]')?.textContent
    await expect.element(review).toHaveValue('5:30 pm')
    await expect.element(review).toHaveAttribute('placeholder', 'e.g. 5:30 pm')
    await review.fill('25:00')
    await expect.element(page.getByText('Enter a time such as 5:30 pm.')).toBeVisible()
    await review.fill('5:30')
    await expect.element(page.getByText('Add am or pm, e.g. 5:30 pm.')).toBeVisible()
    await expect.element(save()).toBeDisabled()
    // The default typed another way is the default: no Reset, nothing to save.
    await review.fill('17:30')
    await expect.element(page.getByRole('button', { name: 'Reset Review time to its default' })).not.toBeInTheDocument()
    await expect.element(save()).toBeDisabled()
    await review.fill('6PM')
    await expect.element(page.getByRole('button', { name: 'Reset Review time to its default' })).toBeVisible()
    await expect.poll(status).toBe('Unsaved changes.')
    await save().click()
    await vi.waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(onSave.mock.calls[0][0]).toEqual({ review_time: '18:00' })
    await expect.element(review).toHaveValue('6:00 pm')
    await expect.poll(status).toBe('Saved.')
    await expect.element(save()).toBeDisabled()
  })

  it('keeps what is typed while a save is pending, and redraws only an untouched draft', async () => {
    let finish!: (f: SaveFailure | undefined) => void
    onSave.mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)))
    mount()
    const review = page.getByLabelText('Review time')
    await review.fill('6PM')
    await save().click()
    await vi.waitFor(() => expect(onSave).toHaveBeenCalled())
    await review.fill('7pm')
    await act(async () => finish(undefined))
    await expect.element(review).toHaveValue('7pm')
  })

  it('treats a field with an error as changed, so Discard restores the saved value', async () => {
    mount()
    const review = page.getByLabelText('Review time')
    await review.fill('5:30')
    await expect.element(page.getByRole('button', { name: 'Discard changes' })).toBeEnabled()
    await page.getByRole('button', { name: 'Discard changes' }).click()
    await expect.element(review).toHaveValue('5:30 pm')
  })

  it("shows the server's per-field errors and keeps the edits", async () => {
    onSave.mockResolvedValueOnce({ fields: { ticket_regex: 'error parsing regexp' } })
    mount()
    await page.getByLabelText('Ticket pattern').fill('[A-Z]+-\\d+')
    await save().click()
    await expect.element(page.getByText('error parsing regexp')).toBeVisible()
    await expect.element(page.getByLabelText('Ticket pattern')).toHaveValue('[A-Z]+-\\d+')
  })

  it('resets a field to its default and discards edits', async () => {
    mount()
    const keep = page.getByLabelText('Daily backups to keep')
    await keep.fill('21')
    await page.getByRole('button', { name: 'Reset Daily backups to keep to its default' }).click()
    await expect.element(keep).toHaveValue('7')
    await keep.fill('30')
    await page.getByRole('button', { name: 'Discard changes' }).click()
    await expect.element(keep).toHaveValue(String(settings.backups.daily_keep))
  })
})
