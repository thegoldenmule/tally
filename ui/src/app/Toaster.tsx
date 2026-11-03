// Renders the tab's toast queue (React Aria toasts: a labelled landmark region, F6-reachable).
import { CircleAlertIcon, CircleCheckIcon, InfoIcon, TriangleAlertIcon, XIcon } from 'lucide-react'
import {
  Button as AriaButton,
  Text,
  UNSTABLE_Toast as Toast,
  UNSTABLE_ToastContent as ToastContent,
  UNSTABLE_ToastRegion as ToastRegion,
} from 'react-aria-components'
import { toastQueue, type ToastContent as Content } from '@/lib/toast'

const ICONS = { info: InfoIcon, success: CircleCheckIcon, warning: TriangleAlertIcon, error: CircleAlertIcon }

/** The toast region, bottom right. */
export function Toaster() {
  return (
    <ToastRegion queue={toastQueue} className="fixed right-4 bottom-4 z-50 flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-2 outline-none">
      {({ toast }: { toast: { key: string; content: Content } }) => {
        const Icon = ICONS[toast.content.level]
        return (
          <Toast
            toast={toast as never}
            data-level={toast.content.level}
            className="flex items-start gap-2 rounded-lg border bg-popover p-3 text-sm text-popover-foreground shadow-md outline-none data-[level=error]:border-destructive data-[level=warning]:border-[var(--warning)] focus-visible:ring-3 focus-visible:ring-ring/50"
          >
            <Icon aria-hidden className="mt-0.5 size-4 shrink-0" />
            <ToastContent className="flex-1">
              <Text slot="title">{toast.content.message}</Text>
            </ToastContent>
            <AriaButton slot="close" aria-label="Dismiss" className="rounded p-0.5 hover:bg-muted">
              <XIcon aria-hidden className="size-4" />
            </AriaButton>
          </Toast>
        )
      }}
    </ToastRegion>
  )
}
