import { useSyncExternalStore } from 'react'

/** A phone or tablet: focusing a text field there raises a keyboard over the content. */
export const touch = () => matchMedia('(pointer: coarse)').matches

/** On touch, an opening dialog or popover takes focus itself instead of its first field. */
function focusContent(e: Event) {
  if (!touch()) return
  e.preventDefault()
  ;(e.currentTarget as HTMLElement).focus()
}

/** What opened a dialog: a menu item stands in for its menu's trigger, which outlives it. */
function opener() {
  const active = document.activeElement
  const menu = active?.closest('[role="menu"]')
  return (menu ? document.querySelector(`[aria-controls="${menu.id}"]`) : active) as HTMLElement | null
}

/**
 * One open request per dialog, so any page or menu can open the shared dialogs.
 * A request lives from open() until the dialog closes; `seq` tells requests apart.
 * The opener is kept from the first open until close, so focus can go back to it.
 */
function slot<T>() {
  let value: (T & { seq: number }) | null = null
  let seq = 0
  let from: HTMLElement | null = null
  const listeners = new Set<() => void>()
  const set = (next: (T & { seq: number }) | null) => {
    value = next
    listeners.forEach((l) => l())
  }
  const subscribe = (l: () => void) => {
    listeners.add(l)
    return () => listeners.delete(l)
  }
  return {
    open: (next: T) => {
      if (!value) from = opener()
      set({ ...next, seq: ++seq })
    },
    close: () => set(null),
    isOpen: () => value !== null,
    use: () => useSyncExternalStore(subscribe, () => value),
    /** Props for the dialog's content: touch-aware focus on open, back to the opener on close. */
    focus: {
      onOpenAutoFocus: focusContent,
      onCloseAutoFocus: (e: Event) => {
        if (from?.isConnected) {
          e.preventDefault()
          from.focus()
        }
        from = null
      },
    },
  }
}

/** Add a server in some profiles, or edit one by ID. */
export type ServerRequest = { server?: string; profiles: string[] }
export const serverDialog = slot<ServerRequest>()

/** Create a profile, or edit one by ID; `icon` opens straight onto its icon. */
export type ProfileRequest = { profile?: string; icon?: boolean }
export const profileDialog = slot<ProfileRequest>()

export const settingsDialog = slot<object>()
