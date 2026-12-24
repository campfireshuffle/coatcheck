import { useIsMutating, useMutation } from '@tanstack/react-query'
import { CheckIcon, CopyIcon } from 'lucide-react'
import { createContext, use, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { cn } from 'cn'
import { toast } from '@/toast'

import { api, describe, mcpJSON, signInNeed, SignInFailed, type Profile, type Server, type ServerState } from '@/api'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { HoverCard, HoverCardContent, HoverCardTrigger } from '@/components/ui/hover-card'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { besides, serverDialog, standIn } from '@/dialogs'
import { isSigningOut, keepSignedIn, refreshStatus, usePending } from '@/store'

/** Whether the config file fails to load: no control offers a change to it. */
export const Locked = createContext(false)

/** The profile's label, clipped to its tile: no string can widen or wrap the row. A grid isolates its bidi text. */
export function ProfileIcon({ profile, className = '', ...rest }: { profile: Pick<Profile, 'icon'>; className?: string; 'data-icon'?: boolean }) {
  return (
    <span
      {...rest}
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

/** The clipboard takes a promise, so text still on its way keeps the click's permission to write. */
export async function copyText(text: string | Promise<string>, what: string) {
  try {
    const blob = Promise.resolve(text).then((t) => new Blob([t], { type: 'text/plain' }))
    await navigator.clipboard.write([new ClipboardItem({ 'text/plain': blob })])
    toast.success(`Copied ${what}`)
  } catch {
    toast.error(`Couldn't copy ${what}. Select it and copy by hand.`)
  }
}

/** Copies the mcpServers JSON that `coatcheck export` prints for these servers. */
export const copyMCP = (servers: Server[]) => copyText(mcpJSON(servers), 'MCP JSON')

/** An icon button that copies; its accessible name always says "Copy". */
export function CopyButton({ text, what, variant = 'ghost' }: { text: string | (() => Promise<string>); what: string; variant?: 'ghost' | 'outline' }) {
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
            await copyText(typeof text === 'string' ? text : text(), what)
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

/**
 * For a menu whose action removes its own item: `leave` names the item before it goes, and the
 * menu's onCloseAutoFocus then moves focus to the same control on the next item, else the
 * previous one, else `fallback`, never to the page.
 */
export function useFocusAfterLeaving(control: string, fallback: string) {
  const next = useRef<HTMLElement | null>(null)
  return {
    leave: (item: Element | null) => {
      next.current = (item?.nextElementSibling?.querySelector(control) ??
        item?.previousElementSibling?.querySelector(control) ??
        document.querySelector(fallback)) as HTMLElement | null
    },
    onCloseAutoFocus: (e: Event) => {
      if (!next.current) return
      e.preventDefault()
      next.current.focus()
      next.current = null
    },
  }
}

/** Keeps password managers off fields that hold names, URLs and paths, never credentials. */
export const noAutofill = {
  autoComplete: 'off',
  'data-1p-ignore': true,
  'data-lpignore': 'true',
  'data-bwignore': true,
  'data-form-type': 'other',
} as const

/** Starts a browser sign-in; the request resolves once the user finishes in the browser. */
export function useSignIn(server: Server) {
  const key = ['signIn', server.id]
  const waiting = useIsMutating({ mutationKey: key }) > 0
  const mutation = useMutation({
    mutationKey: key,
    mutationFn: () => api.signIn(server.id),
    onSuccess: (result) => toast.success(result === 'no sign-in needed' ? `${server.name} needs no sign-in` : `Signed in to ${server.name}`),
    onError: (e) =>
      toast.error(describe(e, `sign in to ${server.name}`), {
        description: e instanceof SignInFailed ? e.why.detail || undefined : undefined,
      }),
    onSettled: refreshStatus,
  })
  return {
    waiting,
    start: () => {
      keepSignedIn(server.id)
      mutation.mutate()
    },
  }
}

export type Shown = ServerState

/** What the daemon reports for the row. */
export function shownOf(server: Server): Shown {
  return server.state
}

/** What the row shows, counting a sign-out that is still inside its undo window. */
export function useShown(server: Server): Shown {
  const pending = usePending()
  const shown = shownOf(server)
  return shown === 'signedIn' && isSigningOut(pending, server.id) ? 'signedOut' : shown
}

/**
 * A ref for a status control the row swaps for another (Sign in for Waiting…, either for a dot): when it goes while
 * it has focus, focus moves to its stand-in once the row shows what replaced it, or to a neighbouring row's when the
 * whole row has left the list; never to the page.
 */
function handsOnFocus(el: HTMLElement | null) {
  if (!el) return
  return () => {
    if (document.activeElement !== el) return
    const cell = el.closest('td')
    // React removes the control, and the row with it if the row is leaving, after this: the neighbours are read now.
    const beside = besides(cell)
    // The microtask runs once the row has rendered its replacement, or has gone.
    queueMicrotask(() => {
      if (!document.activeElement || document.activeElement === document.body) (standIn(cell) ?? beside())?.focus()
    })
  }
}

/** A status word of the daemon's, such as "needs client ID", as the row shows it. */
const word = (state: string) => state.charAt(0).toUpperCase() + state.slice(1)

/**
 * One control or one dot: a row that needs a sign-in shows only the Sign in button, with an
 * amber dot and the reason when the last try failed or the sign-in needs a change first; a ready
 * row shows a green dot, and Sign in beside it when the server offers a sign-in it does not need; one that cannot be
 * used, an amber dot and a short reason. Sign in on a
 * sign-in that needs a change opens the server at the field that gives it, so it is off, as Edit is, while the config
 * does not load; off, it still takes focus and shows its reason. Sign in stays one element whether or not it has a
 * reason, so a change that ends the need (a save in the dialog it opened) keeps it, and focus with it.
 */
export function StatusCell({ server }: { server: Server }) {
  const shown = useShown(server)
  const signIn = useSignIn(server)
  const locked = use(Locked)
  if (signIn.waiting)
    return (
      <span
        ref={handsOnFocus}
        tabIndex={-1}
        className="text-muted-foreground focus-visible:ring-ring/50 inline-flex h-10 items-center gap-2 rounded-md text-sm outline-none focus-visible:ring-2"
        role="status"
      >
        <Spinner />
        <span className="truncate">Waiting…</span>
      </span>
    )
  if (shown === 'signedOut') {
    const failed = server.signInError
    const need = signInNeed(server)
    const why = need ? word(server.signInState) : failed && (failed.detail ? `${failed.cause}: ${failed.detail}` : failed.cause)
    const off = locked && need !== null
    return (
      <Reason content={why || null}>
        <Button
          ref={handsOnFocus}
          size="sm"
          variant="outline"
          aria-disabled={off || undefined}
          className="aria-disabled:opacity-50 aria-disabled:hover:bg-background aria-disabled:active:translate-y-0 dark:aria-disabled:hover:bg-input/30"
          onClick={off ? undefined : need ? () => serverDialog.open({ server: server.id, profiles: server.profiles, need }) : signIn.start}
          aria-label={`Sign in to ${server.name}`}
          aria-description={need ? word(server.signInState) : why ? `Last try failed: ${why}` : undefined}
        >
          {why && <span aria-hidden className="size-2 shrink-0 rounded-full bg-amber-500" />}
          Sign in
        </Button>
      </Reason>
    )
  }
  // A sign-in that still works but is renewing or could not be saved shows its reason in amber.
  const trouble = shown === 'signedIn' ? server.signInError : undefined
  const reason =
    shown === 'unavailable' ? server.unavailable : trouble ? (trouble.detail ? `${trouble.cause}: ${trouble.detail}` : trouble.cause) : ''
  const name =
    shown === 'unavailable'
      ? (server.dir ? 'Folder unavailable' : 'Unavailable')
      : shown === 'available' && server.signInState === 'key set'
        ? word(server.signInState)
        : { available: 'Ready', checking: 'Checking', signedIn: 'Signed in' }[shown]
  const skipped = shown === 'available' ? server.skipped.map((skip) => `Skipped ${skip}`) : []
  // A reason or a skipped skill can be read from the keyboard too: the dot takes focus and shows it. In the grid it
  // is never wider than the room between the sticky cells (--room), so focused it shows whole; its words wrap.
  // The reason lives as long as the tab stop: a dot that gains or loses one starts closed.
  const more = Boolean(reason) || skipped.length > 0
  const dot = (
    <Reason
      key={String(more)}
      className="flex-col items-start"
      content={
        <>
          <p>{reason ? reason.charAt(0).toUpperCase() + reason.slice(1) : name}</p>
          {skipped.map((line) => (
            <p key={line}>{line}</p>
          ))}
        </>
      }
    >
      <span
        role="img"
        aria-label={name}
        aria-description={reason || skipped.join('. ') || undefined}
        data-status={shown}
        tabIndex={more ? 0 : undefined}
        className="focus-visible:ring-ring/50 inline-flex h-10 max-w-[min(100%,var(--room,100%))] items-center gap-2 rounded-md text-sm outline-none focus-visible:ring-2"
      >
        <span
          aria-hidden
          className={cn(
            'size-2 shrink-0 rounded-full',
            reason || skipped.length ? 'bg-amber-500' : shown === 'checking' ? 'bg-muted-foreground/40' : 'bg-emerald-500',
          )}
        />
        {reason && <span className="text-muted-foreground leading-tight whitespace-normal">{name}</span>}
        {!reason && skipped.length > 0 && <span className="text-muted-foreground truncate">{skipped.length} skipped</span>}
      </span>
    </Reason>
  )
  // Ready without a sign-in on a server that publishes how to sign in: the dot stays green, and Sign in is offered beside it.
  if (shown !== 'available' || !server.signInOffered) return dot
  return (
    <span className="inline-flex items-center gap-2">
      {dot}
      <Button ref={handsOnFocus} size="sm" variant="outline" onClick={signIn.start} aria-label={`Sign in to ${server.name}`} aria-description="Sign-in offered">
        Sign in
      </Button>
    </span>
  )
}

/**
 * A control's reason in a bubble: under the pointer, and on keyboard focus for as long as the control keeps it, whatever
 * scrolls (a tooltip closes on any scroll around its control). Radix alone opens and closes it: on hover, focus, blur,
 * Escape and a press anywhere. The focus a mouse press gives does not reopen it. Without content there is no bubble.
 */
function Reason({ children, content, className }: { children: ReactElement; content: ReactNode; className?: string }) {
  return (
    <HoverCard>
      <HoverCardTrigger
        asChild
        onFocus={(event) => {
          if (!event.currentTarget.matches(':focus-visible')) event.preventDefault()
        }}
      >
        {children}
      </HoverCardTrigger>
      {content && (
        <HoverCardContent data-reason className={className}>
          {content}
        </HoverCardContent>
      )}
    </HoverCard>
  )
}
