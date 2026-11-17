// The production bundle, served by the fixture daemon (no mocks): it loads, routes, and never
// violates CSP default-src 'self' (PLAN.md §8.4).
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from '@playwright/test'

test('daemon serves the embedded UI without CSP violations', async ({ page }) => {
  const violations: string[] = []
  await page.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => {
      ;(window as unknown as { __csp: string[] }).__csp ??= []
      ;(window as unknown as { __csp: string[] }).__csp.push(`${e.violatedDirective} ${e.blockedURI}`)
    })
  })
  page.on('console', (m) => {
    if (m.type() === 'error' && /Content Security Policy/i.test(m.text())) violations.push(m.text())
  })
  // Sign in as `tally open` does (PLAN.md §10.5): a bearer-only one-time code, then /auth.
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signIn } = (await res.json()) as { path: string }
  await page.goto(signIn) // sets the HttpOnly session cookie, 303 → /
  await page.goto('/')
  await expect(page).toHaveTitle('tally')
  await expect(page.getByRole('navigation', { name: 'Main' })).toBeVisible()
  await expect(page).toHaveURL(/#\/day\/\d{4}-\d{2}-\d{2}$/)
  // The built index.html carries the policy itself.
  await expect(page.locator('meta[http-equiv="Content-Security-Policy"]')).toHaveAttribute('content', "default-src 'self'")
  await page.getByRole('link', { name: 'Settings' }).click()
  await expect(page).toHaveURL(/#\/settings\/preferences$/)
  await expect(page.getByRole('heading', { name: 'Preferences', level: 1 })).toBeVisible()
  const fromPage = await page.evaluate(() => (window as unknown as { __csp?: string[] }).__csp ?? [])
  expect([...violations, ...fromPage]).toEqual([])
})
