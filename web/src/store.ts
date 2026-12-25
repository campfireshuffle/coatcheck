import { MutationCache, MutationObserver, notifyManager, QueryClient, type Mutation, type MutationObserverOptions } from '@tanstack/react-query'
import { create } from 'zustand'
import { toast } from '@/toast'

import { call, capital, describe, parseStatus, type Profile, type Server, type Status } from '@/api'

/** Mutations under this key change the config. The status poll holds while one is pending. */
export const changeKey = ['change']
const isChange = (m: Mutation<any, any, any, any>) => m.options.mutationKey?.[0] === changeKey[0]

export const statusQuery = { queryKey: ['status'], queryFn: async () => parseStatus(await call('status')) }

/** Drops the changes whose requests settled once the status that has them is on its way to the page. */
const readStatus = () =>
  queryClient.fetchQuery(statusQuery).then(
    () => notifyManager.schedule(() => keep((p) => !p.sent)),
    () => keep((p) => !p.sent),
  )

/** Reads the status again, unless a change is pending: the last one to finish reads it. */
export const refreshStatus = async () => {
  if (!queryClient.isMutating({ mutationKey: changeKey })) await readStatus()
}

export const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: 1 } },
  mutationCache: new MutationCache({
    // No status read in flight lands over a change's optimistic update; the last change to finish reads it again.
    onMutate: async (_, m) => {
      if (isChange(m)) await queryClient.cancelQueries({ queryKey: statusQuery.queryKey })
    },
    // A change the daemon could do only in part says so, whichever control made it.
    onSuccess: (data) => [data].flat().forEach((d: any) => d?.warning && toast.warning(capital(d.warning))),
    onSettled: async (_data, _error, _variables, _context, m) => {
      if (isChange(m) && queryClient.isMutating({ mutationKey: changeKey }) === 1) await readStatus()
    },
  }),
})

/** Runs a change outside a component. */
const change = <T,>(options: MutationObserverOptions<T, Error, void>) =>
  void new MutationObserver(queryClient, { mutationKey: changeKey, ...options }).mutate().catch(() => {})

/** A server's name, or how many there are. */
export const named = (servers: Server[]) => (servers.length === 1 ? servers[0]!.name : `${servers.length} servers`)

/**
 * Puts the servers in the profile, or takes them out, one link at a time, so a tag made elsewhere
 * meanwhile stays. The page changes at once; the daemon gets the changes in order.
 */
export function link(servers: Server[], profile: Profile, on: boolean) {
  const ids = servers.map((s) => s.id)
  const edit = (profiles: string[]) => [...profiles.filter((id) => id !== profile.id), ...(on ? [profile.id] : [])]
  change({
    scope: { id: 'profiles' },
    mutationFn: async () => {
      for (const server of ids) await call('link', { server, profile: profile.id, ...(!on && { unlink: true }) })
    },
    onMutate: () => {
      queryClient.setQueryData<Status>(statusQuery.queryKey, (status) =>
        status && { ...status, servers: status.servers.map((s) => (ids.includes(s.id) ? { ...s, profiles: edit(s.profiles) } : s)) },
      )
    },
    onSuccess: () => toast.success(on ? `Added ${named(servers)} to ${profile.name}` : `Took ${named(servers)} out of ${profile.name}`),
    onError: (e) => toast.error(describe(e, `change the profiles of ${named(servers)}`)),
  })
}

export const duplicate = (server: Server) =>
  change({
    mutationFn: () => call('duplicate_server', { server: server.id }),
    onSuccess: (copy) => toast.success(`Added ${copy.name ?? 'a copy'}`),
    onError: (e) => toast.error(describe(e, `duplicate ${server.name}`)),
  })

/** The destructive changes, which wait for their toast to close: the tool, its argument and the words around the target. */
const kinds = {
  remove: { tool: 'remove_server', target: 'server', done: 'Deleted', failed: 'delete' },
  signOut: { tool: 'sign_out', target: 'server', done: 'Signed out of', failed: 'sign out of' },
  deleteProfile: { tool: 'remove_profile', target: 'profile', done: 'Deleted', failed: 'delete' },
}
/** It lives until it is undone, or until its requests are sent and the status is read again. `targets` are IDs. */
type Pending = { id: string; kind: keyof typeof kinds; targets: string[]; label: string; sending?: boolean; sent?: boolean }

export const usePending = create<Pending[]>(() => [])
const keep = (stays: (p: Pending) => boolean) => usePending.setState(usePending.getState().filter(stays), true)

const has = (kind: Pending['kind']) => (list: Pending[], target: string) => list.some((p) => p.kind === kind && p.targets.includes(target))
/** Hidden, or shown signed out, while the change waits. */
export const isRemoving = has('remove')
export const isDeleting = has('deleteProfile')
export const isSigningOut = has('signOut')

const run = ({ kind, targets }: Pending, hiding = false) =>
  Promise.all(targets.map((target) => call(kinds[kind].tool, { [kinds[kind].target]: target }, hiding)))

function commit(p: Pending) {
  if (p.sending || !usePending.getState().includes(p)) return
  p.sending = true
  change({
    mutationFn: () => run(p).finally(() => (p.sent = true)),
    onError: (e) => toast.error(describe(e, `${kinds[p.kind].failed} ${p.label}`)),
  })
}

let nextId = 1

/**
 * Hides the targets at once and sends the requests when the toast closes. Sonner's timer is the undo
 * window: it pauses while the toast is hovered or focused and while the tab is hidden.
 */
export function defer(kind: Pending['kind'], targets: string[], label: string) {
  targets = targets.filter((target) => !has(kind)(usePending.getState(), target))
  if (targets.length === 0) return
  // Sonner numbers its own toasts, so a bare number would replace one of them.
  const p: Pending = { id: `undo-${nextId++}`, kind, targets, label }
  usePending.setState([...usePending.getState(), p], true)
  toast(`${kinds[kind].done} ${label}`, {
    id: p.id,
    duration: 5000,
    onAutoClose: () => commit(p),
    onDismiss: () => commit(p),
    action: { label: 'Undo', onClick: () => keep((q) => q !== p) },
  })
}

/** Takes the server out of a sign-out still in its undo window, as Undo does, so a new sign-in survives it. */
export function keepSignedIn(server: string) {
  for (const p of usePending.getState()) {
    if (p.kind !== 'signOut' || p.sending) continue
    p.targets = p.targets.filter((target) => target !== server)
    if (p.targets.length === 0) toast.dismiss(p.id)
  }
  keep((p) => p.targets.length > 0)
}

// A closing tab still sends what it owes.
window.addEventListener('pagehide', () => {
  for (const p of usePending.getState()) if (!p.sending) void run(p, true).catch(() => {})
})
