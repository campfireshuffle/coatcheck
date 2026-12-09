import { useIsMutating, useMutation } from '@tanstack/react-query'
import { CheckIcon, CopyIcon } from 'lucide-react'
import { useState } from 'react'
import { cn } from 'cn'
import { toast } from '@/toast'

import { api, describe, isFallback, SignInFailed, type Membership, type Profile, type Server } from '@/api'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { isSigningOut, refreshStatus, usePending } from '@/store'

/** The upstream host or folder, without ever throwing on odd input. */
export function source(server: Server) {
  if (server.dir) return server.dir
  try {
    return new URL(server.url).host || server.url
  } catch {
    return server.url
  }
}

/** The profile's label, clipped to its tile: no string can widen or wrap the row. A grid isolates its bidi text. */
export function ProfileIcon({ profile, className = '' }: { profile: Pick<Profile, 'icon'>; className?: string }) {
  return (
    <span
      aria-hidden
      className={cn(
        'grid size-8 shrink-0 place-items-center overflow-hidden rounded-lg bg-muted text-base leading-none whitespace-pre',
        className,
      )}
    >
      {profile.icon}
    </span>
  )
}

export async function copyText(text: string, what: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast.success(`Copied ${what}`)
  } catch {
    toast.error(`Couldn't copy ${what}. Select it and copy by hand.`)
  }
}

/** Copies the profile's endpoints JSON exactly as GET /v1/profiles/<id> returns it. */
export function useCopyAll(profile: Pick<Profile, 'id' | 'name'>) {
  return useMutation({
    mutationFn: () => api.profileEndpoints(profile.id),
    onSuccess: (json) => void copyText(json, `${profile.name} endpoints`),
    onError: (e) => toast.error(describe(e, `copy ${profile.name} endpoints`)),
  })
}

/** An icon button that copies; its accessible name always says "Copy". */
export function CopyButton({ text, what, variant = 'ghost' }: { text: string; what: string; variant?: 'ghost' | 'outline' }) {
  const [done, setDone] = useState(false)
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant={variant}
          size="icon"
          aria-label={`Copy ${what}`}
          disabled={!text}
          onClick={async () => {
            await copyText(text, what)
            setDone(true)
            window.setTimeout(() => setDone(false), 1500)
          }}
        >
          {done ? <CheckIcon aria-hidden /> : <CopyIcon aria-hidden />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>Copy {what}</TooltipContent>
    </Tooltip>
  )
}

/** Keeps password managers off fields that hold names, URLs and paths, never credentials. */
export const noAutofill = {
  autoComplete: 'off',
  'data-1p-ignore': true,
  'data-lpignore': 'true',
  'data-bwignore': true,
  'data-form-type': 'other',
} as const

export const label = (server: Server, membership: Membership) =>
  isFallback(membership) ? server.name : `${server.name} (${membership.name})`

/** A profile's name as people read it. */
export const profileName = (p: { name: string }) => (isFallback(p) ? 'No profile' : p.name)

/** Starts a browser sign-in; the request resolves once the user finishes in the browser. */
export function useSignIn(server: Server, membership: Membership) {
  const key = ['signIn', server.id, membership.id]
  const waiting = useIsMutating({ mutationKey: key }) > 0
  const mutation = useMutation({
    mutationKey: key,
    mutationFn: () => api.signIn(membership.id, server.id),
    onSuccess: (result) =>
      toast.success(result === 'no sign-in needed' ? `${server.name} needs no sign-in` : `Signed in to ${label(server, membership)}`),
    onError: (e) =>
      toast.error(describe(e, `sign in to ${label(server, membership)}`), {
        description: e instanceof SignInFailed ? e.why.detail || undefined : undefined,
      }),
    onSettled: refreshStatus,
  })
  return { waiting, start: () => mutation.mutate() }
}

export type Shown = 'available' | 'signedIn' | 'signedOut' | 'unavailable'

/** What the daemon reports for the row. */
export function shownOf(membership: Membership): Shown {
  if (membership.available) return 'available'
  if (membership.unavailable) return 'unavailable'
  return membership.signedIn ? 'signedIn' : 'signedOut'
}

/** What the row shows, counting a sign-out that is still inside its undo window. */
export function useShown(server: Server, membership: Membership): Shown {
  const pending = usePending()
  const shown = shownOf(membership)
  return shown === 'signedIn' && isSigningOut(pending, membership.id, server.id) ? 'signedOut' : shown
}

/**
 * One control or one dot: a row that needs a sign-in shows only the Sign in button, with an
 * amber dot and the reason when the last try failed; a ready row shows a green dot; one that
 * cannot be used, an amber dot and a short reason.
 */
export function StatusCell({ server, membership }: { server: Server; membership: Membership }) {
  const shown = useShown(server, membership)
  const signIn = useSignIn(server, membership)
  if (signIn.waiting)
    return (
      <span className="text-muted-foreground inline-flex h-10 items-center gap-2 text-sm" role="status">
        <Spinner />
        <span className="truncate">Waiting…</span>
      </span>
    )
  if (shown === 'signedOut') {
    const failed = membership.signInError
    const why = failed && (failed.detail ? `${failed.cause}: ${failed.detail}` : failed.cause)
    const button = (
      <Button
        size="sm"
        variant="outline"
        onClick={signIn.start}
        aria-label={`Sign in to ${label(server, membership)}`}
        aria-description={why ? `Last try failed: ${why}` : undefined}
      >
        {why && <span aria-hidden className="size-2 shrink-0 rounded-full bg-amber-500" />}
        Sign in
      </Button>
    )
    if (!why) return button
    return (
      <Tooltip>
        <TooltipTrigger asChild>{button}</TooltipTrigger>
        <TooltipContent>{why}</TooltipContent>
      </Tooltip>
    )
  }
  const reason = shown === 'unavailable' ? membership.unavailable : ''
  const name = shown === 'unavailable' ? (server.dir ? 'Folder unavailable' : 'Unavailable') : shown === 'available' ? 'Ready' : 'Signed in'
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          role="img"
          aria-label={name}
          aria-description={reason || undefined}
          data-status={shown}
          className="inline-flex h-10 max-w-full items-center gap-2 text-sm"
        >
          <span aria-hidden className={cn('size-2 shrink-0 rounded-full', reason ? 'bg-amber-500' : 'bg-emerald-500')} />
          {reason && <span className="text-muted-foreground truncate">{name}</span>}
        </span>
      </TooltipTrigger>
      <TooltipContent>{reason || name}</TooltipContent>
    </Tooltip>
  )
}
