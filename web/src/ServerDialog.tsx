import { useEffect, useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { ChevronsUpDownIcon, FolderIcon, GlobeIcon, TriangleAlertIcon } from 'lucide-react'
import { toast } from '@/toast'

import { api, ApiError, clearsSignIn, describe, planServer, serverProblem, type Profile, type Server, type ServerSpec, type Status } from '@/api'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Spinner } from '@/components/ui/spinner'
import { SegmentedControl, SegmentedControlItem } from '@/components/ui/segmented-control'
import { serverDialog, touch, type ServerRequest } from '@/dialogs'
import { noAutofill, ProfileIcon } from '@/shared'
import { isDeleting, refreshStatus, usePending } from '@/store'

type Kind = 'url' | 'dir'
type Problem = { field: 'name' | 'address'; message: string } | { field: 'exists'; server: Server } | null
/** The one dialog that adds and edits servers; it stays mounted so it can animate out. */
export function ServerDialog({ status }: { status: Status }) {
  const request = serverDialog.use()
  const [last, setLast] = useState(request)
  if (request && request !== last) setLast(request)
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && serverDialog.close()}>
      <DialogContent
        {...serverDialog.focus}
        onOpenAutoFocus={(e) => {
          serverDialog.focus.onOpenAutoFocus(e)
          // Editing starts at the address, the field most edits change.
          if (e.defaultPrevented || !request?.server) return
          e.preventDefault()
          ;(e.currentTarget as HTMLElement).querySelector<HTMLElement>('#address')?.focus()
        }}
      >
        {last && <ServerForm key={last.seq} status={status} request={last} />}
      </DialogContent>
    </Dialog>
  )
}

function ServerForm({ status, request }: { status: Status; request: ServerRequest }) {
  const pending = usePending()
  // The server as it was when the dialog opened, so the form never turns into Add.
  const [opened] = useState(() => status.servers.find((s) => s.id === request.server))
  const current = request.server ? status.servers.find((s) => s.id === request.server) : undefined
  const editing = current ?? opened
  const [name, setName] = useState(editing?.name ?? '')
  const [kind, setKind] = useState<Kind>(editing?.dir ? 'dir' : 'url')
  const [address, setAddress] = useState(editing ? editing.dir || editing.url : '')
  const [chosen, setChosen] = useState(request.profiles)
  const [problem, setProblem] = useState<Problem>(null)
  const profiles = status.profiles.filter((p) => !isDeleting(pending, p.id))
  const spec: ServerSpec = kind === 'url' ? { url: address.trim() } : { dir: address.trim() }
  const warn = editing !== undefined && clearsSignIn(editing, spec)
  const verb = editing ? 'save' : 'add'
  // Edit from the taken-name stop swaps the form under focus; on touch the dialog takes it back.
  const form = useRef<HTMLFormElement>(null)
  useEffect(() => {
    if (touch() && !form.current?.contains(document.activeElement)) form.current?.closest<HTMLElement>('[role="dialog"]')?.focus()
  }, [])

  const save = useMutation({
    mutationFn: ({ target, spec }: { target: string | undefined; spec: ServerSpec }) => api.setServer(target, spec),
    onSuccess: () => {
      serverDialog.close()
      toast.success(editing ? `Saved ${name.trim()}` : `Added ${name}`)
      void refreshStatus()
    },
    onError: (e) => {
      // The daemon's reason, under its field; describe() words a server that has gone.
      const refused = e instanceof ApiError && e.kind === 'tool' && !/^no (server|profile) "/.test(e.message)
      setProblem(refused ? serverProblem(e.message) : { field: 'address', message: describe(e, `${verb} ${editing?.name ?? name}`) })
    },
  })

  // Removed or renamed elsewhere: saving would bring it back or undo the rename.
  const changed = request.server !== undefined && (!current || current.name !== opened?.name)
  useEffect(() => {
    if (!changed || save.isPending || !serverDialog.isOpen()) return
    serverDialog.close()
    toast(current ? `${opened?.name} is now ${current.name}` : `${opened?.name ?? 'The server'} was deleted`)
  }, [changed, current, opened, save.isPending])

  const edit = (server: Server) => serverDialog.open({ server: server.id, profiles: server.profiles })
  const errorFor = (field: 'name' | 'address') =>
    problem && problem.field === field ? <FieldError>{problem.message}</FieldError> : null

  return (
    <form
      ref={form}
      noValidate
      className="flex flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        const plan = planServer(status, editing, { name: name.trim(), kind, address: address.trim(), profiles: chosen.filter((id) => profiles.some((p) => p.id === id)) })
        if (plan.kind === 'save') save.mutate(plan)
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
              New origin: {editing?.name} will need a new sign-in.
            </p>
          )}
        </Field>
        <Field>
          <FieldLabel id="profile-label">Profiles</FieldLabel>
          <ProfilePicker profiles={profiles} value={chosen} onChange={setChosen} />
        </Field>
      </FieldGroup>
      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" variant={warn ? 'destructive' : 'default'} disabled={save.isPending}>
          {save.isPending && <Spinner />}
          {editing ? 'Save' : 'Add'}
        </Button>
      </DialogFooter>
    </form>
  )
}

/** Any number of profiles, ticked in a menu that stays open. */
function ProfilePicker({ profiles, value, onChange }: { profiles: Profile[]; value: string[]; onChange: (ids: string[]) => void }) {
  const chosen = profiles.filter((p) => value.includes(p.id))
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="outline"
          aria-labelledby="profile-label profile-value"
          className="w-full justify-between px-2 font-normal"
          data-picker="profile"
          disabled={profiles.length === 0}
        >
          <span id="profile-value" className="flex min-w-0 items-center gap-2 pl-1">
            {chosen.length === 0 ? <span className="text-muted-foreground">None</span> : chosen.map((p) => (
              <span key={p.id} data-chip className="bg-muted flex min-w-0 shrink items-center gap-1 rounded-md px-1.5 py-0.5 text-xs">
                <ProfileIcon profile={p} className="size-4 bg-transparent text-xs" />
                <span className="truncate">{p.name}</span>
              </span>
            ))}
          </span>
          <ChevronsUpDownIcon aria-hidden className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-(--radix-dropdown-menu-trigger-width)">
        {profiles.map((p) => (
          <DropdownMenuCheckboxItem
            key={p.id}
            checked={value.includes(p.id)}
            onCheckedChange={(on) => onChange(on ? [...value, p.id] : value.filter((id) => id !== p.id))}
            onSelect={(e) => e.preventDefault()}
          >
            <ProfileIcon profile={p} className="size-6 rounded-md text-sm" />
            <span className="truncate">{p.name}</span>
          </DropdownMenuCheckboxItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
