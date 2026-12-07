/**
 * Copies text that is still being fetched. Call it straight from the click handler: Safari only
 * lets a page write the clipboard during the user's gesture, so the text goes in as a promise
 * through ClipboardItem, which Safari and Chromium wait on. Browsers without ClipboardItem get
 * writeText once the text arrives. Rejects when `text` rejects or the browser refuses.
 */
export async function copyWhenReady(text: Promise<string>): Promise<void> {
  if (typeof ClipboardItem !== 'undefined' && typeof navigator.clipboard?.write === 'function') {
    const blob = text.then((t) => new Blob([t], { type: 'text/plain' }))
    // A rejected `text` would otherwise also be reported as unhandled through `blob`.
    blob.catch(() => {})
    await navigator.clipboard.write([new ClipboardItem({ 'text/plain': blob })])
    return
  }
  const t = await text
  // Undefined outside a secure context (e.g. the UI opened by LAN address).
  if (!navigator.clipboard) throw new Error('clipboard unavailable')
  await navigator.clipboard.writeText(t)
}
