// The app-wide toast queue (React Aria). Anything may call `toast(...)`; <Toaster/> renders it.
import { UNSTABLE_ToastQueue as ToastQueue } from 'react-aria-components'
import type { ToastEvent } from '@/api/types'

/** One toast's content. `level` matches the SSE `toast` event. */
export interface ToastContent {
  level: ToastEvent['level']
  message: string
}

/** The single toast queue for the tab. */
export const toastQueue = new ToastQueue<ToastContent>({ maxVisibleToasts: 4 })

/** Shows a toast; errors stay until dismissed, others time out after 6 s. */
export function toast(message: string, level: ToastContent['level'] = 'info'): string {
  return toastQueue.add({ level, message }, level === 'error' ? undefined : { timeout: 6000 })
}
