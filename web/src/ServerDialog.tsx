import { useRef, useState, type KeyboardEvent } from 'react'
import { useMutation } from '@tanstack/react-query'
import { ChevronsUpDownIcon, FolderIcon, GlobeIcon, TriangleAlertIcon } from 'lucide-react'
import { toast } from '@/toast'

import { api, ApiError, clearsSignIns, describe, isFallback, planServer, type Profile, type Server, type ServerSpec, type Status } from '@/api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Spinner } from '@/components/ui/spinner'
import { SegmentedControl, SegmentedControlItem } from '@/components/ui/segmented-control'
import { serverDialog, touch, type ServerRequest } from '@/dialogs'
import { label, noAutofill, ProfileIcon, profileName } from '@/shared'
import { defer, isHidden, refreshStatus, usePending } from '@/store'

type Kind = 'url' | 'dir'
type Problem = { field: 'name' | 'address' | 'profiles'; message: string } | { field: 'exists'; server: Server } | null

/** The one dialog that adds and edits servers; it stays mounted so it can animate out. */
export function ServerDialog({ status }: { status: Status }) {
  const request = serverDialog.use()
  const [last, setLast] = useState(request)
  if (request && request !== last) setLast(request)
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && serverDialog.close()}>
      <DialogContent {...serverDialog.focus}>{last && <ServerForm key={last.seq} status={status} request={last} />}</DialogContent>
    </Dialog>
  )
}

function ServerForm({ status, request }: { status: Status; request: ServerRequest }) {
  const pending = usePending()
  const editing = request.server ? status.servers.find((s) => s.id === request.server) : undefined
  const [name, setName] = useState(editing?.name ?? '')
  const [kind, setKind] = useState<Kind>(editing?.dir ? 'dir' : 'url')
  const [address, setAddress] = useState(editing ? editing.dir || editing.url : '')
  const [chosen, setChosen] = useState(request.profiles)
  // Only profiles the user picked (or the request preselected) carry over into Edit.
  const [picked, setPicked] = useState(request.profiles.length > 0)
  const [problem, setProblem] = useState<Problem>(null)
  const profiles = status.profiles.filter((p) => !isHidden(pending, p.id))
  const spec: ServerSpec = kind === 'url' ? { url: address.trim(), profiles: chosen } : { dir: address.trim(), profiles: chosen }
  const warn = editing !== undefined && clearsSignIns(editing, spec)
  // Dropping a signed-in profile signs it out, so it leaves through the undoable Remove instead.
  // No profile's sign-in moves to the profile that replaces it.
  const dropped = editing && !warn ? editing.profiles.filter((m) => m.signedIn && !chosen.includes(m.id) && !isFallback(m)) : []
  // Moving to No profile has no profile left to wait in, so it saves at once.
  const fallback = status.profiles.find(isFallback)?.id
  const deferred = chosen.some((id) => id !== fallback) ? dropped : []
  const verb = editing ? 'save' : 'add'

  const save = useMutation({
    mutationFn: ({ target, spec }: { target: string; spec: ServerSpec }) => api.setServer(target, spec),
    onSuccess: () => {
      serverDialog.close()
      // A rename changes every endpoint of the server; old ones keep working by their ID suffix.
      if (editing && name.trim() !== editing.name) toast.success('Endpoints updated')
      else toast.success(editing ? `Saved ${editing.name}` : `Added ${name}`)
      for (const m of deferred) defer('leave', { profile: m.id, server: editing!.id, label: label(editing!, m) })
      void refreshStatus()
    },
    onError: (e) => {
      const server = editing?.name ?? name
      setProblem(
        e instanceof ApiError && e.status === 400
          ? { field: 'address', message: `Couldn't ${verb} ${server}. Check the ${kind === 'url' ? 'URL' : 'folder'}.` }
          : { field: 'address', message: describe(e, `${verb} ${server}`) },
      )
    },
  })

  const edit = (server: Server) =>
    serverDialog.open({
      server: server.id,
      profiles: [...new Set([...server.profiles.map((p) => p.id), ...(picked ? chosen : [])])],
    })
  const errorFor = (field: 'name' | 'address' | 'profiles') =>
    problem && problem.field === field ? <FieldError>{problem.message}</FieldError> : null

  return (
    <form
      noValidate
      className="flex flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        const plan = planServer(status, editing, { name: name.trim(), kind, address: address.trim(), profiles: chosen })
        // The dropped memberships stay until their Remove's undo window ends.
        if (plan.kind === 'save') save.mutate({ ...plan, spec: { ...plan.spec, profiles: [...plan.spec.profiles, ...deferred.map((m) => m.id)] } })
        else setProblem(plan.kind === 'exists' ? { field: 'exists', server: plan.server } : plan)
      }}
    >
      <DialogHeader>
        <DialogTitle>{editing ? `Edit ${editing.name}` : 'Add server'}</DialogTitle>
        <DialogDescription className={editing ? 'sr-only' : undefined}>
          A remote MCP server, or a folder of skills.
        </DialogDescription>
      </DialogHeader>
      <FieldGroup>
        <Field data-invalid={problem?.field === 'name' || problem?.field === 'exists' || undefined}>
          <FieldLabel htmlFor="name">Name</FieldLabel>
          <Input
            id="name"
            name="name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="linear"
            {...noAutofill}
            autoCapitalize="none"
            spellCheck={false}
            aria-invalid={problem?.field === 'name' || problem?.field === 'exists' || undefined}
          />
          {errorFor('name')}
          {problem?.field === 'exists' && (
            <div role="alert" data-error="exists" className="flex items-center justify-between gap-3">
              <span className="text-destructive text-sm">{problem.server.name} already exists.</span>
              <Button type="button" size="sm" variant="outline" className="text-foreground" onClick={() => edit(problem.server)}>
                Edit
              </Button>
            </div>
          )}
        </Field>
        <Field>
          <FieldLabel id="kind-label">Type</FieldLabel>
          <SegmentedControl
            value={kind}
            onValueChange={(v) => {
              setKind(v as Kind)
              setProblem(null)
            }}
            aria-labelledby="kind-label"
          >
            <SegmentedControlItem value="url">
              <GlobeIcon aria-hidden /> Remote
            </SegmentedControlItem>
            <SegmentedControlItem value="dir">
              <FolderIcon aria-hidden /> Skills
            </SegmentedControlItem>
          </SegmentedControl>
        </Field>
        <Field data-invalid={problem?.field === 'address' || undefined}>
          <FieldLabel htmlFor="address">{kind === 'url' ? 'Server URL' : 'Skills folder'}</FieldLabel>
          <InputGroup>
            <InputGroupAddon>{kind === 'url' ? <GlobeIcon aria-hidden /> : <FolderIcon aria-hidden />}</InputGroupAddon>
            <InputGroupInput
              id="address"
              name="address"
              type={kind === 'url' ? 'url' : 'text'}
              value={address}
              onChange={(e) => setAddress(e.target.value)}
              placeholder={kind === 'url' ? 'https://mcp.linear.app/mcp' : '~/code/team-skills'}
              {...noAutofill}
              autoCapitalize="none"
              spellCheck={false}
              autoFocus={editing !== undefined && !touch()}
              aria-invalid={problem?.field === 'address' || undefined}
            />
          </InputGroup>
          {errorFor('address')}
          {warn && (
            <p role="alert" data-warning="origin" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
              <TriangleAlertIcon aria-hidden className="mt-0.5 size-4 shrink-0" />
              New origin: sign-ins for {editing?.name} will be cleared.
            </p>
          )}
        </Field>
        <Field data-invalid={problem?.field === 'profiles' || undefined}>
          <FieldLabel id="profiles-label">Profiles</FieldLabel>
          <ProfilePicker
            profiles={profiles}
            chosen={chosen}
            invalid={problem?.field === 'profiles'}
            onChange={(next) => {
              setChosen(next)
              setPicked(true)
              setProblem(null)
            }}
          />
          {errorFor('profiles')}
          {dropped.map((m) => (
            <p key={m.id} role="alert" data-warning="drop" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
              <TriangleAlertIcon aria-hidden className="mt-0.5 size-4 shrink-0" />
              Removing {m.name} signs out {editing!.name}/{m.name}.
            </p>
          ))}
        </Field>
      </FieldGroup>
      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" variant={warn || dropped.length ? 'destructive' : 'default'} disabled={save.isPending}>
          {save.isPending && <Spinner />}
          {editing ? 'Save' : 'Add'}
        </Button>
      </DialogFooter>
    </form>
  )
}

/**
 * Pick one or more existing profiles; the chosen ones show as chips on the trigger.
 * Keyboard: Enter, Space or ↓ opens it with focus in the search (on touch, the list); ↑↓ move, Enter or Space
 * toggles, Backspace in an empty search drops the last chip, Esc or Tab closes back to the trigger.
 */
function ProfilePicker({
  profiles,
  chosen,
  invalid,
  onChange,
}: {
  profiles: Profile[]
  chosen: string[]
  invalid: boolean
  onChange: (next: string[]) => void
}) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [active, setActive] = useState('')
  const list = useRef<HTMLDivElement>(null)
  const selected = profiles.filter((p) => chosen.includes(p.id))
  // No profile means no other profile: picking one drops it, and clearing them all brings it back.
  const fallback = profiles.find(isFallback)?.id
  const toggle = (id: string) => {
    const next = id === fallback ? [] : chosen.includes(id) ? chosen.filter((c) => c !== id) : [...chosen.filter((c) => c !== fallback), id]
    onChange(next.length || !fallback ? next : [fallback])
  }
  const dropLast = (e: KeyboardEvent) => {
    if (e.key !== 'Backspace' || search || selected.length === 0) return
    e.preventDefault()
    toggle(selected.at(-1)!.id)
  }
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        setSearch('')
      }}
    >
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="outline"
          aria-labelledby="profiles-label"
          aria-invalid={invalid || undefined}
          className="h-auto min-h-10 w-full justify-between px-2 py-1.5 font-normal"
          data-picker="profiles"
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault()
              setOpen(true)
            } else dropLast(e)
          }}
        >
          <span className="flex min-w-0 flex-wrap gap-1">
            {selected.length ? (
              selected.map((p) => (
                <Badge key={p.id} variant="secondary" className={isFallback(p) ? 'text-muted-foreground' : 'gap-1.5 pl-1'}>
                  {!isFallback(p) && <ProfileIcon profile={p} className="size-4 rounded-sm text-[10px]" />}
                  {profileName(p)}
                </Badge>
              ))
            ) : (
              <span className="text-muted-foreground px-1">Choose profiles</span>
            )}
          </span>
          <ChevronsUpDownIcon aria-hidden className="text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-(--radix-popover-trigger-width) p-0"
        aria-labelledby="profiles-label"
        onOpenAutoFocus={(e) => {
          // On touch the list takes focus, so no keyboard covers it.
          if (!touch()) return
          e.preventDefault()
          list.current?.focus()
        }}
      >
        <Command
          label="Profiles"
          value={active}
          onValueChange={setActive}
          onKeyDown={(e) => {
            const item = profiles.find((p) => p.name === active)
            if (e.key === ' ' && !search && item) {
              e.preventDefault()
              toggle(item.id)
            } else if (e.key === 'Tab') {
              // Tab leaves the list; focus goes back to the trigger, in the form's order.
              e.preventDefault()
              setOpen(false)
            } else dropLast(e)
          }}
        >
          <CommandInput placeholder="Find a profile" value={search} onValueChange={setSearch} {...noAutofill} />
          <CommandList ref={list} aria-multiselectable tabIndex={-1}>
            <CommandEmpty>No profile</CommandEmpty>
            <CommandGroup>
              {profiles.map((p) => (
                <CommandItem
                  key={p.id}
                  value={p.name}
                  keywords={[profileName(p)]}
                  onSelect={() => toggle(p.id)}
                  aria-checked={chosen.includes(p.id)}
                  data-checked={chosen.includes(p.id)}
                  className={isFallback(p) ? 'text-muted-foreground' : undefined}
                >
                  {isFallback(p) ? <span aria-hidden className="size-5" /> : <ProfileIcon profile={p} className="size-5 rounded-md text-xs" />}
                  {profileName(p)}
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
