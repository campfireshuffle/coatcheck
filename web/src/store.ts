import { useSyncExternalStore } from 'react'
import { QueryClient } from '@tanstack/react-query'
import { toast } from '@/toast'

import { api, describe } from '@/api'

export const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 1 } } })

export const refreshStatus = () => queryClient.invalidateQueries({ queryKey: ['status'] })

/**
 * A destructive change waits here, undoable, until its toast times out. Targets are IDs;
 * `label` is the name shown when the change was asked for. An entry lives until it is
 * undone or its request settles.
 */
type Pending = {
  id: number
  kind: 'leave' | 'signOut' | 'deleteProfile'
  profile: string
  server: string
  label: string
  timer?: number
}

export const UNDO_MS = 5000
let nextId = 1
let pending: Pending[] = []
const listeners = new Set<() => void>()

// Sonner numbers its own toasts from 1 too, so a bare number would replace one of them.
const toastId = (p: Pending) => `undo-${p.id}`

function emit() {
  pending = [...pending]
  listeners.forEach((l) => l())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export const usePending = () => useSyncExternalStore(subscribe, () => pending)

const has = (list: Pending[], kind: Pending['kind'], profile: string, server = '') =>
  list.some((p) => p.kind === kind && p.profile === profile && p.server === server)

/** Hidden while its profile or its own removal waits to be sent. */
export const isHidden = (list: Pending[], profile: string, server = '') =>
  has(list, 'deleteProfile', profile) || (server !== '' && has(list, 'leave', profile, server))

export const isSigningOut = (list: Pending[], profile: string, server: string) => has(list, 'signOut', profile, server)

const words: Record<Pending['kind'], [done: string, failed: string]> = {
  leave: ['Removed', 'remove'],
  signOut: ['Signed out of', 'sign out of'],
  deleteProfile: ['Deleted', 'delete'],
}

function run(p: Pending, keepalive = false) {
  if (p.kind === 'signOut') return api.signOut(p.profile, p.server, keepalive)
  if (p.kind === 'leave') return api.leaveProfile(p.server, p.profile, keepalive)
  return api.removeProfile(p.profile, keepalive)
}

function start(p: Pending) {
  window.clearTimeout(p.timer)
  p.timer = window.setTimeout(() => void commit(p), UNDO_MS)
}

async function commit(p: Pending) {
  window.clearTimeout(p.timer)
  p.timer = undefined
  toast.dismiss(toastId(p))
  try {
    await run(p)
    await refreshStatus()
  } catch (e) {
    toast.error(describe(e, `${words[p.kind][1]} ${p.label}`))
  }
  pending = pending.filter((q) => q !== p)
  emit()
}

/** Hides the change's target at once and sends the request only after the undo window. */
export function defer(kind: Pending['kind'], target: { profile: string; server?: string; label: string }) {
  const server = target.server ?? ''
  if (has(pending, kind, target.profile, server)) return
  const p: Pending = { id: nextId++, kind, profile: target.profile, server, label: target.label }
  pending.push(p)
  toast(`${words[kind][0]} ${p.label}`, {
    id: toastId(p),
    duration: UNDO_MS,
    action: {
      label: 'Undo',
      onClick: () => {
        window.clearTimeout(p.timer)
        pending = pending.filter((q) => q !== p)
        emit()
      },
    },
  })
  if (document.hidden) p.timer = -1
  else start(p)
  emit()
}

// The undo window pauses while the tab is hidden, and a closing tab still sends what it owes.
document.addEventListener('visibilitychange', () => {
  for (const p of pending) {
    if (p.timer === undefined) continue // already sending
    if (document.hidden) {
      window.clearTimeout(p.timer)
      p.timer = -1
    } else if (p.timer === -1) start(p)
  }
})
window.addEventListener('pagehide', () => {
  pending.filter((p) => p.timer !== undefined).forEach((p) => void run(p, true).catch(() => {}))
})
