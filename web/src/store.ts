import { useSyncExternalStore } from 'react'
import { QueryClient } from '@tanstack/react-query'
import { toast } from '@/toast'

import { api, describe, freeName, specOf, type Profile, type Server, type Status } from '@/api'

export const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 1 } } })

export const refreshStatus = () => queryClient.invalidateQueries({ queryKey: ['status'] })

/** Profile changes reach the daemon one at a time, in the order they were made. */
let saving = Promise.resolve()
let unsaved = 0

/**
 * Changes the server's profiles, starting from the latest ones shown, so quick changes build
 * on each other. The sidebar and the list change at once; a failed request puts them back.
 * `done` is the toast for success.
 */
export async function setProfiles(server: Server, change: (profiles: string[]) => string[], done: string) {
  await queryClient.cancelQueries({ queryKey: ['status'] })
  const shown = queryClient.getQueryData<Status>(['status'])?.servers.find((s) => s.id === server.id)
  const profiles = change(shown?.profiles ?? server.profiles)
  queryClient.setQueryData<Status>(['status'], (status) =>
    status && {
      ...status,
      servers: status.servers.map((s) => (s.id === server.id ? { ...s, profiles } : s)),
      profiles: status.profiles.map((p) => ({
        ...p,
        servers: profiles.includes(p.id) ? [...new Set([...p.servers, server.id])] : p.servers.filter((id) => id !== server.id),
      })),
    },
  )
  unsaved++
  saving = saving.then(async () => {
    try {
      await api.setServer(server.id, specOf(server, profiles))
      toast.success(done)
    } catch (e) {
      toast.error(describe(e, `change the profiles of ${server.name}`))
    }
  })
  await saving
  // A status read between two saves would show the first without the second.
  if (--unsaved === 0) await refreshStatus()
}

/** Adds the server to `to`; with `from`, takes it out of that one too, so it moves. */
export function tag(server: Server, to: Profile, from?: Profile) {
  const verb = from && server.profiles.includes(from.id) ? `Moved ${server.name} to` : `Added ${server.name} to`
  return setProfiles(server, (profiles) => [...profiles.filter((id) => id !== from?.id && id !== to.id), to.id], `${verb} ${to.name}`)
}

/** Adds a copy of the server in the same profiles, signed out, under the next free name. */
export async function duplicate(server: Server) {
  const status = queryClient.getQueryData<Status>(['status'])
  const name = status ? freeName(status, server.name) : `${server.name}-2`
  try {
    await api.setServer(name, specOf(server))
    toast.success(`Added ${name}`)
  } catch (e) {
    toast.error(describe(e, `duplicate ${server.name}`))
  }
  await refreshStatus()
}

/**
 * A destructive change waits here, undoable, until its toast times out. `target` is a server
 * ID, or a profile ID for deleteProfile; `label` is the name shown when the change was asked
 * for. An entry lives until it is undone or its request settles.
 */
type Pending = {
  id: number
  kind: 'remove' | 'signOut' | 'deleteProfile'
  target: string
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

const has = (list: Pending[], kind: Pending['kind'], target: string) => list.some((p) => p.kind === kind && p.target === target)

/** A profile hidden while its deletion waits to be sent. */
export const isDeleting = (list: Pending[], profile: string) => has(list, 'deleteProfile', profile)

/** A server hidden while its removal waits to be sent. */
export const isRemoving = (list: Pending[], server: string) => has(list, 'remove', server)

export const isSigningOut = (list: Pending[], server: string) => has(list, 'signOut', server)

const words: Record<Pending['kind'], [done: string, failed: string]> = {
  remove: ['Removed', 'remove'],
  signOut: ['Signed out of', 'sign out of'],
  deleteProfile: ['Deleted', 'delete'],
}

function run(p: Pending, keepalive = false) {
  if (p.kind === 'signOut') return api.signOut(p.target, keepalive)
  if (p.kind === 'remove') return api.removeServer(p.target, keepalive)
  return api.removeProfile(p.target, keepalive)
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
export function defer(kind: Pending['kind'], target: string, label: string) {
  if (has(pending, kind, target)) return
  const p: Pending = { id: nextId++, kind, target, label }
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
