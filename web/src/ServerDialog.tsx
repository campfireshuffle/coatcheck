import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useMutation } from '@tanstack/react-query'
import { ChevronsUpDownIcon, FolderIcon, GlobeIcon, MinusIcon, PlusIcon, SquareTerminalIcon } from 'lucide-react'
import { toast } from '@/toast'

import { ApiError, describe, planServer, saveServer, type Plan, type Profile, type Server, type Status } from '@/api'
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
import { saveKey, serverDialog, touch, useEditing, type ServerRequest } from '@/dialogs'
import { IconPicker, loadPicker } from '@/IconPicker'
import { noAutofill, ProfileIcon } from '@/shared'
import { isDeleting, usePending } from '@/store'

type Kind = 'url' | 'command' | 'dir'
/** The form's fields that can be wrong. */
type ServerField = 'name' | 'icon' | 'address' | 'env' | 'cwd' | 'profiles'
type Problem = { field: ServerField; message: string; rows?: number[] } | { field: 'exists'; server: Server } | null
/** The form field for each input the daemon can refuse; the rest show under the address. */
const fields: Record<string, ServerField> = { name: 'name', icon: 'icon', url: 'address', dir: 'address', command: 'address', env: 'env', cwd: 'cwd', profiles: 'profiles' }
type EnvRow = { key: number; name: string; value: string }
const kinds = {
  url: { label: 'Server URL', Icon: GlobeIcon, placeholder: 'https://mcp.linear.app/mcp' },
  command: { label: 'Command', Icon: SquareTerminalIcon, placeholder: 'npx -y @playwright/mcp' },
  dir: { label: 'Skills folder', Icon: FolderIcon, placeholder: '~/code/team-skills' },
}
/** The one dialog that adds and edits servers; it stays mounted so it can animate out. */
export function ServerDialog({ status }: { status: Status }) {
  const request = serverDialog.use()
  const [last, setLast] = useState(request)
  if (request && request !== last) setLast(request)
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && serverDialog.close()}>
      <DialogContent
        // Anchored at the top, so a growing form never moves the control under the pointer.
        // A tall form scrolls its fields; the title and buttons stay put.
        className="top-[10dvh] flex max-h-[80dvh] translate-y-0 flex-col"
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
  const editing = useEditing(status.servers, request.server, serverDialog)
  const [name, setName] = useState(editing?.name ?? '')
  const [kind, setKind] = useState<Kind>(editing?.command ? 'command' : editing?.dir ? 'dir' : 'url')
  const [address, setAddress] = useState(editing ? editing.command || editing.dir || editing.url : '')
  const [env, setEnv] = useState<EnvRow[]>(() => Object.entries(editing?.env ?? {}).map(([name, value], key) => ({ key, name, value })))
  const [cwd, setCwd] = useState(editing?.cwd ?? '')
  const [icon, setIcon] = useState(editing?.icon === 'auto' ? '' : (editing?.icon ?? ''))
  const [chosen, setChosen] = useState(request.profiles)
  const [problem, setProblem] = useState<Problem>(null)
  const profiles = status.profiles.filter((p) => !isDeleting(pending, p.id))
  const verb = editing ? 'save' : 'add'
  const { Icon } = kinds[kind]
  // Edit from the taken-name stop swaps the form under focus; on touch the dialog takes it back.
  const form = useRef<HTMLFormElement>(null)
  useEffect(() => {
    if (touch() && !form.current?.contains(document.activeElement)) form.current?.closest<HTMLElement>('[role="dialog"]')?.focus()
  }, [])
  useEffect(() => void loadPicker(), [])
  // A rejected save focuses the first wrong field, then brings its reason into the scrolling fields.
  useEffect(() => {
    const wrong = form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')
    wrong?.focus()
    wrong?.closest('[data-slot="field"]')?.querySelector('[data-slot="field-error"], [data-error]')?.scrollIntoView({ block: 'nearest' })
  }, [problem])

  const save = useMutation({
    mutationKey: saveKey(request.server),
    mutationFn: (plan: Extract<Plan, { kind: 'save' }>) => saveServer(plan),
    onSuccess: (change) => {
      serverDialog.close()
      toast.success(!editing ? `Added ${change.name}` : change.signedOut ? `Saved ${change.name}. It's signed out now.` : `Saved ${change.name}`)
    },
    onError: (e) => {
      // The daemon's reason, under the field it names; describe() words a server that has gone.
      const refused = e instanceof ApiError && e.kind === 'tool' && !/^no (server|profile) "/.test(e.message)
      setProblem(refused ? { field: fields[e.field] ?? 'address', message: e.message } : { field: 'address', message: describe(e, `${verb} ${editing?.name ?? name}`) })
    },
  })

  const edit = (server: Server) => serverDialog.open({ server: server.id, profiles: server.profiles })
  const errorFor = (field: ServerField) =>
    problem && problem.field === field ? <FieldError>{problem.message}</FieldError> : null

  return (
    <form
      ref={form}
      noValidate
      className="flex min-h-0 flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        const plan = planServer(status, editing, {
          name: name.trim(),
          kind,
          address: address.trim(),
          env: env.map((row) => [row.name.trim(), row.value]),
          cwd: cwd.trim(),
          icon,
          profiles: chosen.filter((id) => profiles.some((p) => p.id === id)),
          before: request.profiles.filter((id) => profiles.some((p) => p.id === id)),
        })
        if (plan.kind === 'save') save.mutate(plan)
        else setProblem(plan.kind === 'exists' ? { field: 'exists', server: plan.server } : plan)
      }}
    >
      <DialogHeader>
        <DialogTitle>{editing ? `Edit ${editing.name}` : 'Add server'}</DialogTitle>
        <DialogDescription className={editing ? 'sr-only' : undefined}>
          An MCP server by URL or command, or a folder of skills.
        </DialogDescription>
      </DialogHeader>
      <div className="-mx-4 -my-1 min-h-0 overflow-y-auto px-4 py-1">
        <FieldGroup>
          <div className="grid grid-cols-[1fr_auto] gap-3">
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
            <Field data-invalid={problem?.field === 'icon' || undefined}>
              <FieldLabel htmlFor="server-icon">Icon</FieldLabel>
              <IconPicker
                id="server-icon"
                icon={icon}
                invalid={problem?.field === 'icon'}
                onPick={(next) => {
                  setIcon(next)
                  setProblem(null)
                }}
                onClear={() => setIcon('')}
                none={<Icon aria-hidden className="text-muted-foreground" />}
              />
            </Field>
          </div>
          {errorFor('icon')}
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
                <GlobeIcon aria-hidden /> HTTP
              </SegmentedControlItem>
              <SegmentedControlItem value="command">
                <SquareTerminalIcon aria-hidden /> stdio
              </SegmentedControlItem>
              <SegmentedControlItem value="dir">
                <FolderIcon aria-hidden /> Skills
              </SegmentedControlItem>
            </SegmentedControl>
          </Field>
          <Field data-invalid={problem?.field === 'address' || undefined}>
            <FieldLabel htmlFor="address">{kinds[kind].label}</FieldLabel>
            <InputGroup>
              <InputGroupAddon>
                <Icon aria-hidden />
              </InputGroupAddon>
              <InputGroupInput
                id="address"
                name="address"
                type={kind === 'url' ? 'url' : 'text'}
                value={address}
                onChange={(e) => setAddress(e.target.value)}
                placeholder={kinds[kind].placeholder}
                {...noAutofill}
                autoCapitalize="none"
                spellCheck={false}
                autoFocus={editing !== undefined && !touch()}
                aria-invalid={problem?.field === 'address' || undefined}
              />
            </InputGroup>
            {errorFor('address')}
          </Field>
          {kind === 'command' && (
            <>
              <EnvRows
                rows={env}
                // A removed or added row moves the rest, so a reason by place no longer fits.
                onChange={(rows) => {
                  setEnv(rows)
                  setProblem(null)
                }}
                invalid={problem?.field === 'env' ? (problem.rows ?? env.map((_, i) => i)) : []}
                error={errorFor('env')}
              />
              <Field data-invalid={problem?.field === 'cwd' || undefined}>
                <FieldLabel htmlFor="cwd">Working folder</FieldLabel>
                <Input
                  id="cwd"
                  name="cwd"
                  value={cwd}
                  onChange={(e) => setCwd(e.target.value)}
                  placeholder="~"
                  {...noAutofill}
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-invalid={problem?.field === 'cwd' || undefined}
                />
                {errorFor('cwd')}
              </Field>
            </>
          )}
          <Field data-invalid={problem?.field === 'profiles' || undefined}>
            <FieldLabel id="profile-label">Profiles</FieldLabel>
            <ProfilePicker profiles={profiles} value={chosen} onChange={setChosen} />
            {errorFor('profiles')}
          </Field>
        </FieldGroup>
      </div>
      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" disabled={save.isPending}>
          {save.isPending && <Spinner />}
          {editing ? 'Save' : 'Add'}
        </Button>
      </DialogFooter>
    </form>
  )
}

/** A stdio server's variables, one name = value row each. */
/** invalid: the rows at fault, by place; a refusal that names no row marks them all. */
function EnvRows({ rows, onChange, invalid, error }: { rows: EnvRow[]; onChange: (rows: EnvRow[]) => void; invalid: number[]; error: ReactNode }) {
  const [added, setAdded] = useState<number>()
  const set = (key: number, change: Partial<EnvRow>) => onChange(rows.map((row) => (row.key === key ? { ...row, ...change } : row)))
  return (
    // Only the rows at fault turn red, so the field as a whole is never marked invalid.
    <Field>
      <FieldLabel id="env-label">Environment</FieldLabel>
      <div role="group" aria-labelledby="env-label" className="flex flex-col gap-2">
        {rows.map((row, at) => (
          <div key={row.key} data-env className="flex items-center gap-2">
            <Input
              aria-label="Variable name"
              // Names are what people scan for, so they get the wider share.
              className="flex-3"
              value={row.name}
              onChange={(e) => set(row.key, { name: e.target.value })}
              placeholder="NAME"
              {...noAutofill}
              autoCapitalize="characters"
              spellCheck={false}
              aria-invalid={invalid.includes(at) || undefined}
              autoFocus={row.key === added}
            />
            <span aria-hidden className="text-muted-foreground">=</span>
            <Input
              aria-label={`Value of ${row.name.trim() || 'variable'}`}
              className="flex-2"
              value={row.value}
              onChange={(e) => set(row.key, { value: e.target.value })}
              placeholder="value"
              {...noAutofill}
              autoCapitalize="none"
              spellCheck={false}
            />
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={`Remove ${row.name.trim() || 'variable'}`}
              onClick={() => onChange(rows.filter((r) => r.key !== row.key))}
            >
              <MinusIcon aria-hidden />
            </Button>
          </div>
        ))}
        <Button
          type="button"
          variant="outline"
          className="self-start"
          onClick={() => {
            const key = Math.max(-1, ...rows.map((r) => r.key)) + 1
            onChange([...rows, { key, name: '', value: '' }])
            setAdded(key)
          }}
        >
          <PlusIcon aria-hidden /> Add variable
        </Button>
      </div>
      {error}
    </Field>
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
