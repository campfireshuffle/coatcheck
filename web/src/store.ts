import { useSyncExternalStore } from 'react'
import { MutationCache, MutationObserver, QueryClient, type Mutation, type MutationObserverOptions } from '@tanstack/react-query'
import { toast } from '@/toast'

import { api, describe, type Profile, type Server, type Status } from '@/api'

/** Mutations under this key change the config. The status poll holds while one is pending. */
export const changeKey = ['change']

const isChange = (m: Mutation<unknown, unknown, unknown, unknown>) => m.options.mutationKey?.[0] === changeKey[0]

export const statusQuery = { queryKey: ['status'], queryFn: api.status }

const readStatus = () => queryClient.fetchQuery(statusQuery).then(
  () => undefined,
  () => undefined,
)

/** Reads the status again, unless a change is pending: the last one to finish reads it. */
export const refreshStatus = () => (queryClient.isMutating({ mutationKey: changeKey }) ? Promise.resolve() : readStatus())

/**
 * A change cancels status reads in flight, so none lands over its optimistic update. The last
 * change to finish reads the status, which replaces a failed change's optimistic update.
 */
const settle = async (m: Mutation<unknown, unknown, unknown, unknown>) => {
  if (isChange(m) && queryClient.isMutating({ mutationKey: changeKey }) === 1) await readStatus()
}

export const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: 1 } },
  mutationCache: new MutationCache({
    onMutate: async (_, m) => {
      if (isChange(m)) await queryClient.cancelQueries({ queryKey: statusQuery.queryKey })
    },
    onSettled: (_data, _error, _variables, _context, m) => settle(m),
  }),
})

/** Runs a change outside a component; it resolves once the change has settled. */
export function change<T>(options: MutationObserverOptions<T, Error, void>) {
  return new MutationObserver(queryClient, { mutationKey: changeKey, ...options }).mutate().then(
    () => undefined,
    () => undefined,
  )
}

/** Shows a change in the cached status at once, before the daemon answers. */
const optimistic = (update: (status: Status) => Status) => queryClient.setQueryData<Status>(statusQuery.queryKey, (status) => status && update(status))

/** A server's name, or how many there are. */
export const named = (servers: Pick<Server, 'name'>[]) => (servers.length === 1 ? servers[0]!.name : `${servers.length} servers`)

/**
 * Changes the servers' profiles, starting from the latest ones shown, so quick changes build
 * on each other. The sidebar and the list change at once; the daemon gets the changes one at a
 * time, in order. `done` is the toast for success.
 */
export function setProfiles(servers: Server[], edit: (profiles: string[]) => string[], done: string) {
  let next = new Map<string, string[]>()
  return change({
    scope: { id: 'profiles' },
    mutationFn: async () => {
      for (const [server, profiles] of next) await api.setServer(server, { profiles })
    },
    // Changes start in order, so each builds on the ones before it.
    onMutate: () => {
      const shown = queryClient.getQueryData<Status>(statusQuery.queryKey)?.servers
      next = new Map(servers.map((server) => [server.id, edit(shown?.find((s) => s.id === server.id)?.profiles ?? server.profiles)]))
      optimistic((status) => ({
        ...status,
        servers: status.servers.map((s) => ({ ...s, profiles: next.get(s.id) ?? s.profiles })),
        profiles: status.profiles.map((p) => ({
          ...p,
          servers: [...p.servers.filter((id) => !next.has(id)), ...[...next].filter(([, profiles]) => profiles.includes(p.id)).map(([id]) => id)],
        })),
      }))
    },
    onSuccess: () => toast.success(done),
    onError: (e) => toast.error(describe(e, `change the profiles of ${named(servers)}`)),
  })
}

/** Adds the servers to `to`; with `from`, takes them out of that one too, so they move. */
export function tag(servers: Server[], to: Profile, from?: Profile) {
  const verb = from && servers.some((s) => s.profiles.includes(from.id)) ? 'Moved' : 'Added'
  return setProfiles(servers, (profiles) => [...profiles.filter((id) => id !== from?.id && id !== to.id), to.id], `${verb} ${named(servers)} to ${to.name}`)
}

/** Adds a copy of the server in the same profiles, signed out, under the next free name. */
export function duplicate(server: Server) {
  return change({
    mutationFn: () => api.duplicateServer(server.id),
    onSuccess: (copy) => toast.success(`Added ${(copy as { name?: string } | undefined)?.name ?? 'a copy'}`),
    onError: (e) => toast.error(describe(e, `duplicate ${server.name}`)),
  })
}

/**
 * A destructive change waits here, undoable, until its toast closes. `targets` are server
 * IDs, or profile IDs for deleteProfile; `label` names them as they were when the change was
 * asked for. An entry lives until it is undone or its requests settle.
 */
type Pending = {
  id: number
  kind: 'remove' | 'signOut' | 'deleteProfile'
  targets: string[]
  label: string
  sending?: boolean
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

const has = (list: Pending[], kind: Pending['kind'], target: string) => list.some((p) => p.kind === kind && p.targets.includes(target))

/** A profile hidden while its deletion waits to be sent. */
export const isDeleting = (list: Pending[], profile: string) => has(list, 'deleteProfile', profile)

/** A server hidden while its removal waits to be sent. */
export const isRemoving = (list: Pending[], server: string) => has(list, 'remove', server)

export const isSigningOut = (list: Pending[], server: string) => has(list, 'signOut', server)

const words: Record<Pending['kind'], [done: string, failed: string]> = {
  remove: ['Deleted', 'delete'],
  signOut: ['Signed out of', 'sign out of'],
  deleteProfile: ['Deleted', 'delete'],
}

const calls = { signOut: api.signOut, remove: api.removeServer, deleteProfile: api.removeProfile }

const run = (p: Pending, keepalive = false) => Promise.all(p.targets.map((target) => calls[p.kind](target, keepalive)))

/** What each change does to the status, shown once it is sent. */
const effects: Record<Pending['kind'], (status: Status, targets: string[]) => Status> = {
  remove: (status, gone) => ({
    ...status,
    servers: status.servers.filter((s) => !gone.includes(s.id)),
    profiles: status.profiles.map((p) => ({ ...p, servers: p.servers.filter((id) => !gone.includes(id)) })),
  }),
  deleteProfile: (status, gone) => ({
    ...status,
    profiles: status.profiles.filter((p) => !gone.includes(p.id)),
    servers: status.servers.map((s) => ({ ...s, profiles: s.profiles.filter((id) => !gone.includes(id)) })),
  }),
  signOut: (status, out) => ({ ...status, servers: status.servers.map((s) => (out.includes(s.id) ? { ...s, signedIn: false } : s)) }),
}

function commit(p: Pending) {
  if (p.sending || !pending.includes(p)) return
  p.sending = true
  return change({
    mutationFn: () => run(p),
    onMutate: () => optimistic((status) => effects[p.kind](status, p.targets)),
    onError: (e) => toast.error(describe(e, `${words[p.kind][1]} ${p.label}`)),
    onSettled: () => {
      pending = pending.filter((q) => q !== p)
      emit()
    },
  })
}

/**
 * Hides the change's targets at once and sends the requests when the toast closes. Sonner's timer
 * is the undo window: it pauses while the toast is hovered or focused and while the tab is hidden.
 * Swiping the toast away sends at once.
 */
export function defer(kind: Pending['kind'], targets: string[], label: string) {
  targets = targets.filter((target) => !has(pending, kind, target))
  if (targets.length === 0) return
  const p: Pending = { id: nextId++, kind, targets, label }
  pending.push(p)
  toast(`${words[kind][0]} ${p.label}`, {
    id: toastId(p),
    duration: UNDO_MS,
    onAutoClose: () => void commit(p),
    onDismiss: () => void commit(p),
    action: {
      label: 'Undo',
      onClick: () => {
        pending = pending.filter((q) => q !== p)
        emit()
      },
    },
  })
  emit()
}

/** Takes the server out of a sign-out still in its undo window, as Undo does, so a new sign-in survives it. */
export function keepSignedIn(server: string) {
  for (const p of pending) {
    if (p.kind !== 'signOut' || p.sending || !p.targets.includes(server)) continue
    p.targets = p.targets.filter((target) => target !== server)
    if (p.targets.length > 0) continue
    pending = pending.filter((q) => q !== p)
    toast.dismiss(toastId(p))
  }
  emit()
}

// A closing tab still sends what it owes.
window.addEventListener('pagehide', () => {
  pending.filter((p) => !p.sending).forEach((p) => void run(p, true).catch(() => {}))
})
