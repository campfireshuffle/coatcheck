import { useIsMutating, useMutation } from '@tanstack/react-query'
import { CheckIcon, CopyIcon, FolderIcon, GlobeIcon, SquareTerminalIcon } from 'lucide-react'
import { createContext, use, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { cn } from 'cn'
import { toast } from '@/toast'

import { ApiError, call, capital, describe, mcpJSON, type Profile, type Server } from '@/api'
import { Button } from '@/components/ui/button'
import { DropdownMenuCheckboxItem } from '@/components/ui/dropdown-menu'
import { HoverCard, HoverCardContent, HoverCardTrigger } from '@/components/ui/hover-card'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { besides, serverDialog, standIn } from '@/dialogs'
import { isSigningOut, keepSignedIn, refreshStatus, usePending } from '@/store'

/** Whether the config file fails to load: no control offers a change to it. */
export const Locked = createContext(false)

/** How each type of server shows: in its row, and in the form that adds it. */
export const types = {
  http: { Icon: GlobeIcon, name: 'HTTP', long: 'HTTP', label: 'Server URL', placeholder: 'https://mcp.linear.app/mcp' },
  stdio: { Icon: SquareTerminalIcon, name: 'stdio', long: 'stdio', label: 'Command', placeholder: 'npx -y @playwright/mcp' },
  skills: { Icon: FolderIcon, name: 'Skills', long: 'Skills folder', label: 'Skills folder', placeholder: '~/code/team-skills' },
}

/** An icon label, clipped to its tile: no string can widen or wrap the row. A grid isolates its bidi text. */
export function ProfileIcon({ icon, className }: { icon: string; className?: string }) {
  return (
    <span aria-hidden className={cn('grid size-8 shrink-0 place-items-center overflow-hidden rounded-lg bg-muted text-base leading-none whitespace-pre', className)}>
      {icon}
    </span>
  )
}

/** Profiles to tick in a menu that stays open. */
export function ProfileTicks({ profiles, checked, onToggle, icon }: {
  profiles: Profile[]
  checked: (p: Profile) => boolean | 'indeterminate'
  onToggle: (p: Profile, on: boolean) => void
  icon?: (p: Profile) => ReactNode
}) {
  return profiles.map((p) => (
    <DropdownMenuCheckboxItem key={p.id} checked={checked(p)} onCheckedChange={(on) => onToggle(p, on)} onSelect={(e) => e.preventDefault()}>
      {icon?.(p) ?? <span aria-hidden className="w-5 text-center">{p.icon}</span>}
      <span className="truncate">{p.name}</span>
    </DropdownMenuCheckboxItem>
  ))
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
export const copyMCP = (servers: Server[]) => void copyText(mcpJSON(servers), 'MCP JSON')

export function CopyButton({ text, what }: { text: string | (() => Promise<string>); what: string }) {
  const [done, setDone] = useState(false)
  const Icon = done ? CheckIcon : CopyIcon
  const copy = async () => {
    await copyText(typeof text === 'string' ? text : text(), what)
    setDone(true)
    window.setTimeout(() => setDone(false), 1500)
  }
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon" aria-label={`Copy ${what}`} disabled={!text} onClick={copy}>
          <Icon aria-hidden />
        </Button>
      </TooltipTrigger>
      <TooltipContent>Copy {what}</TooltipContent>
    </Tooltip>
  )
}

/**
 * For a menu whose action removes its own item: `leave` names the item before it goes, and the menu's onCloseAutoFocus
 * then moves focus to the same control on the next item, else the previous one, else `fallback`, never to the page.
 */
export function useFocusAfterLeaving(control: string, fallback: string) {
  const next = useRef<HTMLElement | null>(null)
  return {
    leave: (item: Element | null) => {
      const beside = [item?.nextElementSibling, item?.previousElementSibling].map((el) => el?.querySelector<HTMLElement>(control))
      next.current = beside.find(Boolean) ?? document.querySelector<HTMLElement>(fallback)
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
export const noAutofill = { autoComplete: 'off', 'data-1p-ignore': true, 'data-lpignore': 'true', 'data-bwignore': true, 'data-form-type': 'other' } as const
/** For a field that holds a name, an address or a secret as it is typed. */
export const verbatim = { ...noAutofill, autoCapitalize: 'none', spellCheck: false } as const

/** Starts a browser sign-in; the request resolves once the user finishes in the browser. */
function useSignIn({ id, name }: Server) {
  const mutationKey = ['signIn', id]
  const waiting = useIsMutating({ mutationKey }) > 0
  const { mutate } = useMutation({
    mutationKey,
    mutationFn: () => call('sign_in', { server: id }),
    onSuccess: ({ result }) => toast.success(result === 'no sign-in needed' ? `${name} needs no sign-in` : `Signed in to ${name}`),
    onError: (e) => toast.error(describe(e, `sign in to ${name}`), { description: (e instanceof ApiError && e.detail) || undefined }),
    onSettled: refreshStatus,
  })
  const start = () => {
    keepSignedIn(id)
    mutate()
  }
  return { waiting, start }
}

/** What the row shows, counting a sign-out that is still inside its undo window. */
export function useShown(server: Server) {
  const pending = usePending()
  return server.state === 'signedIn' && isSigningOut(pending, server.id) ? 'signedOut' : server.state
}

/**
 * A ref for a status control the row swaps for another: when it goes while it has focus, focus moves to its stand-in
 * once the row shows what replaced it, or to a neighbouring row's when the whole row has left the list.
 */
function handsOnFocus(el: HTMLElement | null) {
  if (!el) return
  return () => {
    if (document.activeElement !== el) return
    const cell = el.closest('td')
    // React removes the control, and maybe its row, after this: the neighbours are read now.
    const beside = besides(cell)
    // The microtask runs once the row has rendered its replacement, or has gone.
    queueMicrotask(() => {
      if (!document.activeElement || document.activeElement === document.body) (standIn(cell) ?? beside())?.focus()
    })
  }
}

const ready = { available: 'Ready', signedIn: 'Signed in', checking: 'Checking', unavailable: 'Unavailable' }

/**
 * One control or one dot. A row that needs a sign-in shows only Sign in, with an amber dot and the reason when the last
 * try failed or a field is needed first: then it opens the server at that field, so it is off while the config does not
 * load, yet still takes focus and says why. A ready row shows a green dot, with Sign in beside it when one is offered;
 * one that cannot be used, an amber dot and a short reason.
 */
export function StatusCell({ server }: { server: Server }) {
  const shown = useShown(server)
  const signIn = useSignIn(server)
  const locked = use(Locked)
  const { signInError: error, signInNeeds: needs } = server
  const failed = error ? [error.cause, error.detail].filter(Boolean).join(': ') : ''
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
  const button = { ref: handsOnFocus, size: 'sm', variant: 'outline', 'aria-label': `Sign in to ${server.name}` } as const
  if (shown === 'signedOut') {
    const why = needs ? capital(server.signInState) : failed
    const off = locked && needs !== ''
    const fill = () =>
      serverDialog.open({ server: server.id, profiles: server.profiles, need: { field: needs, why: `${capital(error?.cause || server.signInState)}.` } })
    // One element whether or not it has a reason, so a change that ends the need keeps it, and focus with it.
    return (
      <Reason content={why}>
        <Button
          {...button}
          aria-disabled={off || undefined}
          className="aria-disabled:opacity-50 aria-disabled:hover:bg-background aria-disabled:active:translate-y-0 dark:aria-disabled:hover:bg-input/30"
          onClick={off ? undefined : needs ? fill : signIn.start}
          aria-description={needs ? why : why ? `Last try failed: ${why}` : undefined}
        >
          {why && <span aria-hidden className="size-2 shrink-0 rounded-full bg-amber-500" />}
          Sign in
        </Button>
      </Reason>
    )
  }
  // A sign-in that still works but is renewing or could not be saved shows its reason too.
  const reason = shown === 'unavailable' ? server.unavailable : shown === 'signedIn' ? failed : ''
  const name =
    shown === 'unavailable' ? (server.transport === 'skills' ? 'Folder unavailable' : ready[shown]) : capital(server.signInState) || ready[shown]
  const skipped = shown === 'available' ? server.skipped.map((skip) => `Skipped ${skip}`) : []
  // With more to say, the dot is a tab stop. The bubble lives as long as the tab stop: a dot that gains or loses one starts closed.
  const more = Boolean(reason) || skipped.length > 0
  const dot = (
    <Reason key={String(more)} className="flex-col items-start" content={[capital(reason) || name, ...skipped].map((line) => <p key={line}>{line}</p>)}>
      <span
        role="img"
        aria-label={name}
        aria-description={reason || skipped.join('. ') || undefined}
        data-status={shown}
        tabIndex={more ? 0 : undefined}
        className="focus-visible:ring-ring/50 inline-flex h-10 max-w-[min(100%,var(--room,100%))] items-center gap-2 rounded-md text-sm outline-none focus-visible:ring-2"
      >
        <span aria-hidden className={cn('size-2 shrink-0 rounded-full', more ? 'bg-amber-500' : shown === 'checking' ? 'bg-muted-foreground/40' : 'bg-emerald-500')} />
        {reason && <span className="text-muted-foreground leading-tight whitespace-normal">{name}</span>}
        {!reason && more && <span className="text-muted-foreground truncate">{skipped.length} skipped</span>}
      </span>
    </Reason>
  )
  if (shown !== 'available' || !server.signInOffered) return dot
  return (
    <span className="inline-flex items-center gap-2">
      {dot}
      <Button {...button} onClick={signIn.start} aria-description="Sign-in offered">
        Sign in
      </Button>
    </span>
  )
}

/**
 * A control's reason in a bubble, under the pointer and on keyboard focus, whatever scrolls (a tooltip closes on any
 * scroll around its control). The focus a mouse press gives does not reopen it. Without content there is no bubble.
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
