import { useEffect, useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { ChevronsUpDownIcon, FolderIcon, GlobeIcon, TriangleAlertIcon } from 'lucide-react'
import { toast } from '@/toast'

import { api, ApiError, clearsSignIn, describe, isFallback, planServer, type Server, type ServerSpec, type Status } from '@/api'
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
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Spinner } from '@/components/ui/spinner'
import { SegmentedControl, SegmentedControlItem } from '@/components/ui/segmented-control'
import { serverDialog, touch, type ServerRequest } from '@/dialogs'
import { noAutofill, ProfileIcon, profileName } from '@/shared'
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
  const [profile, setProfile] = useState(request.profile)
  const [problem, setProblem] = useState<Problem>(null)
  const profiles = status.profiles.filter((p) => !isDeleting(pending, p.id))
  const spec: ServerSpec = kind === 'url' ? { url: address.trim(), profile } : { dir: address.trim(), profile }
  const warn = editing !== undefined && clearsSignIn(editing, spec)
  const verb = editing ? 'save' : 'add'
  // Edit from the taken-name stop swaps the form under focus; on touch the dialog takes it back.
  const form = useRef<HTMLFormElement>(null)
  useEffect(() => {
    if (touch() && !form.current?.contains(document.activeElement)) form.current?.closest<HTMLElement>('[role="dialog"]')?.focus()
  }, [])

  const save = useMutation({
    mutationFn: ({ target, spec }: { target: string; spec: ServerSpec }) => api.setServer(target, spec),
    onSuccess: () => {
      serverDialog.close()
      // A rename or a move changes the server's endpoint; the old one keeps working.
      if (editing && (name.trim() !== editing.name || profile !== editing.profile)) toast.success('Endpoint updated')
      else toast.success(editing ? `Saved ${editing.name}` : `Added ${name}`)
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

  const edit = (server: Server) => serverDialog.open({ server: server.id, profile: server.profile })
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
        const plan = planServer(status, editing, { name: name.trim(), kind, address: address.trim(), profile })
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
          <FieldLabel id="profile-label">Profile</FieldLabel>
          <ProfileSelect profiles={profiles} value={profile} onChange={setProfile} />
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

/** One profile, picked from a menu. */
function ProfileSelect({ profiles, value, onChange }: { profiles: { id: string; name: string; icon: string }[]; value: string; onChange: (id: string) => void }) {
  const chosen = profiles.find((p) => p.id === value)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="outline" aria-labelledby="profile-label profile-value" className="w-full justify-between px-2 font-normal" data-picker="profile">
          <span id="profile-value" className="flex min-w-0 items-center gap-2 pl-1 has-data-icon:pl-0">
            {chosen && !isFallback(chosen) && <ProfileIcon profile={chosen} data-icon className="size-6 rounded-md text-sm" />}
            <span className="truncate">{chosen ? profileName(chosen) : 'No profile'}</span>
          </span>
          <ChevronsUpDownIcon aria-hidden className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-(--radix-dropdown-menu-trigger-width)">
        <DropdownMenuRadioGroup value={value} onValueChange={onChange}>
          {profiles.map((p) => (
            <DropdownMenuRadioItem key={p.id} value={p.id} className={isFallback(p) ? 'text-muted-foreground' : undefined}>
              {profileName(p)}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
