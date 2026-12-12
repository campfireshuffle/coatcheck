import { toast as sonner, type ExternalToast } from 'sonner'

/**
 * Long enough to read: a second to notice, then 200 words a minute. Never under two seconds,
 * or four when there is a button to reach.
 */
export const readingTime = (message: string, options?: ExternalToast) =>
  Math.max(options?.action ? 4000 : 2000, 1000 + message.split(/\s+/).filter(Boolean).length * 300)

const timed =
  (show: (message: string, options?: ExternalToast) => string | number) =>
  (message: string, options?: ExternalToast) =>
    show(message, { duration: readingTime(message, options), ...options })

/** Sonner's toast, shown for as long as its message takes to read. */
export const toast = Object.assign(timed(sonner), {
  success: timed(sonner.success),
  error: timed(sonner.error),
  warning: timed(sonner.warning),
  dismiss: sonner.dismiss,
})
