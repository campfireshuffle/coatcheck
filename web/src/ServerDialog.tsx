import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useMutation } from '@tanstack/react-query'
import { ChevronDownIcon, ChevronsUpDownIcon, MinusIcon, PlusIcon } from 'lucide-react'
import { toast } from '@/toast'

import { ApiError, describe, formOf, saveServer, type Profile, type Server, type ServerForm, type Status } from '@/api'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { SegmentedControl, SegmentedControlItem } from '@/components/ui/segmented-control'
import { saveKey, serverDialog, touch, useEditing, type ServerRequest } from '@/dialogs'
import { FormFooter, Refusal, TextField } from '@/form'
import { loadPicker, NameAndIcon } from '@/IconPicker'
import { ProfileIcon, ProfileTicks, types, verbatim } from '@/shared'
import { isDeleting, usePending } from '@/store'

/** The sign-in fields, named as set_server names them; the OAuth ones sit under Advanced. */
const oauthFields = ['client_id', 'client_secret', 'scopes', 'authorization_server']
const keyFields = ['api_key', 'api_key_value']
const secretFields = ['client_secret', 'api_key_value']
/** The fields a refusal can show under; any other shows under the address. */
const fields = ['name', 'icon', 'env', 'cwd', 'profiles', ...oauthFields, ...keyFields]
/** A save that did not go through. rows: the variables at fault, by their place in the form. */
type Problem = { field: string; message: string; rows?: number[] }

/** The one dialog that adds and edits servers; it stays mounted so it can animate out. */
export function ServerDialog({ status }: { status: Status }) {
  const { open, seq, request } = serverDialog.use()
  return (
    <Dialog open={open} onOpenChange={serverDialog.close}>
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
        {request && <ServerDialogForm key={seq} status={status} request={request} />}
      </DialogContent>
    </Dialog>
  )
}

function ServerDialogForm({ status, request: { server: id, profiles: opening, need } }: { status: Status; request: ServerRequest }) {
  const pending = usePending()
  const editing = useEditing(status.servers, id, serverDialog)
  const [opened] = useState(() => formOf(editing ?? {}, opening))
  const [form, setForm] = useState({ ...opened, ...(need && { method: keyFields.includes(need.field) ? 'api_key' : 'oauth' }) })
  const [problem, setProblem] = useState<Problem | null>(null)
  const set = (change: Partial<ServerForm>) => {
    setForm((form) => ({ ...form, ...change }))
    setProblem(null)
  }
  // Secrets stay in their fields only: never in state, so never in a value attribute either.
  const [cleared, setCleared] = useState<string[]>([])
  const [signInOpen, setSignInOpen] = useState(need !== undefined)
  const [advanced, setAdvanced] = useState(oauthFields.includes(need?.field ?? '') || Boolean(opened.client_id || opened.scopes || opened.authorization_server))
  const profiles = status.profiles.filter((p) => !isDeleting(pending, p.id))
  const { Icon, label, placeholder } = types[form.transport]
  const ref = useRef<HTMLFormElement>(null)
  useEffect(() => {
    void loadPicker()
    // Edit from the taken-name stop swaps the form under focus; on touch the dialog takes it back.
    if (touch() && !ref.current?.contains(document.activeElement)) ref.current?.closest<HTMLElement>('[role="dialog"]')?.focus()
    // Opened at the field a sign-in waits for: its reason, under it, shows too.
    if (need) ref.current?.querySelector(`#${need.field}-why`)?.scrollIntoView({ block: 'nearest' })
  }, [need])
  // A rejected save focuses the first wrong field, then brings its reason into the scrolling fields.
  useEffect(() => {
    const wrong = ref.current?.querySelector<HTMLElement>('[aria-invalid="true"]')
    wrong?.focus()
    wrong?.closest('[data-slot="field"]')?.querySelector('[data-slot="field-error"]')?.scrollIntoView({ block: 'nearest' })
  }, [problem])

  const save = useMutation({
    mutationKey: saveKey(id),
    mutationFn: (secrets: Record<string, unknown>) => {
      const known = (form: ServerForm) => ({ ...form, profiles: form.profiles.filter((id) => profiles.some((p) => p.id === id)) })
      return saveServer(editing?.id, known(opened), known(form), secrets)
    },
    onSuccess: ({ name, signedOut }) => {
      serverDialog.close()
      toast.success(!editing ? `Added ${name}` : signedOut ? `Saved ${name}. It's signed out now.` : `Saved ${name}`)
    },
    onError: (e) => {
      const refused = e instanceof ApiError && e.kind === 'tool' ? e : null
      const field = refused && fields.includes(refused.field) ? refused.field : 'address'
      // A refused sign-in field shows, whatever was folded.
      if ([...oauthFields, ...keyFields].includes(field)) setSignInOpen(true)
      if (oauthFields.includes(field)) setAdvanced(true)
      setProblem({ field, message: refused?.message ?? describe(e, `${editing ? 'save' : 'add'} ${editing?.name ?? form.name}`) })
    },
  })
  const submit = () => {
    // set_server takes variables by name, so only the form can tell that one is set twice.
    const names = form.transport === 'stdio' ? form.env.map((row) => row.name.trim()) : []
    const twice = names.find((name, i) => name && names.indexOf(name) !== i)
    if (twice) return setProblem({ field: 'env', message: `${twice} is set twice.`, rows: names.flatMap((name, i) => (name === twice ? [i] : [])) })
    // The secrets whose fields show: typed in wins; else a cleared one is cleared, and one left alone kept.
    const typed = [...new FormData(ref.current!)].filter(([field, value]) => secretFields.includes(field) && (value || cleared.includes(field)))
    save.mutate(Object.fromEntries(typed))
  }

  const errorFor = (field: string) => problem?.field === field && <FieldError>{problem.message}</FieldError>
  const about = (field: string) => ({
    id: field,
    name: field,
    invalid: problem?.field === field,
    error: errorFor(field),
    why: need?.field === field ? need.why : undefined,
  })
  const text = (field: 'name' | 'address' | 'cwd' | 'client_id' | 'scopes' | 'authorization_server' | 'api_key') => ({
    ...about(field),
    value: form[field],
    onChange: (e: { target: { value: string } }) => set({ [field]: e.target.value }),
  })
  /** A write-only secret: a stored one shows only as set, with Clear; typing replaces it. */
  const secret = (field: string, label: string, stored = false, placeholder: string) => {
    const shown = stored && !cleared.includes(field)
    const clear = () => {
      setCleared([...cleared, field])
      ref.current?.querySelector<HTMLElement>(`#${field}`)?.focus()
    }
    return (
      <TextField
        {...about(field)}
        label={label}
        type="password"
        placeholder={shown ? 'Set' : placeholder}
        beside={
          shown && (
            <Button type="button" variant="outline" aria-label={`Clear ${label.toLowerCase()}`} onClick={clear}>
              Clear
            </Button>
          )
        }
      >
        {stored && !shown && <FieldDescription>Cleared when you save.</FieldDescription>}
      </TextField>
    )
  }
  const taken = problem?.field === 'name' && status.servers.find((s) => s.name === form.name.trim() && s.id !== editing?.id)
  const edit = (server: Server) => serverDialog.open({ server: server.id, profiles: server.profiles })

  return (
    <form
      ref={ref}
      noValidate
      className="flex min-h-0 flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <DialogHeader>
        <DialogTitle>{editing ? `Edit ${editing.name}` : 'Add server'}</DialogTitle>
        <DialogDescription className={editing ? 'sr-only' : undefined}>An MCP server by URL or command, or a folder of skills.</DialogDescription>
      </DialogHeader>
      <div className="-mx-4 -my-1 min-h-0 overflow-y-auto px-4 py-1">
        <FieldGroup>
          <NameAndIcon
            name={{ ...text('name'), placeholder: 'linear', error: taken ? <Refusal onEdit={() => edit(taken)}>{problem.message}</Refusal> : errorFor('name') }}
            icon={{
              id: 'server-icon',
              icon: form.icon,
              invalid: problem?.field === 'icon',
              onPick: (icon) => set({ icon }),
              onClear: () => set({ icon: '' }),
              none: <Icon aria-hidden className="text-muted-foreground" />,
            }}
          />
          {errorFor('icon')}
          <Field>
            <FieldLabel id="kind-label">Type</FieldLabel>
            <SegmentedControl value={form.transport} onValueChange={(v) => set({ transport: v as Server['transport'] })} aria-labelledby="kind-label">
              {Object.entries(types).map(([type, { Icon, name }]) => (
                <SegmentedControlItem key={type} value={type}>
                  <Icon aria-hidden /> {name}
                </SegmentedControlItem>
              ))}
            </SegmentedControl>
          </Field>
          <TextField
            {...text('address')}
            label={label}
            Icon={Icon}
            type={form.transport === 'http' ? 'url' : 'text'}
            placeholder={placeholder}
            autoFocus={editing !== undefined && !touch()}
          />
          {form.transport === 'http' && (
            <Section title="Sign-in" open={signInOpen} onOpenChange={setSignInOpen} summary={form.method === 'api_key' ? 'API key' : 'Automatic'}>
              <SegmentedControl value={form.method} onValueChange={(method) => set({ method })} aria-label="Sign-in method">
                <SegmentedControlItem value="oauth">Automatic</SegmentedControlItem>
                <SegmentedControlItem value="api_key">API key</SegmentedControlItem>
              </SegmentedControl>
              {form.method === 'oauth' ? (
                <Section title="Advanced" open={advanced} onOpenChange={setAdvanced}>
                  <TextField {...text('client_id')} label="Client ID" placeholder="Your OAuth client's ID" />
                  {secret('client_secret', 'Client secret', editing?.clientSecretSet, 'None, for a public client')}
                  <TextField {...text('scopes')} label="Scopes" placeholder="The server's">
                    <FieldDescription>Separated by spaces.</FieldDescription>
                  </TextField>
                  <TextField {...text('authorization_server')} label="Authorization server" type="url" placeholder="https://auth.example.com">
                    {need?.field !== 'authorization_server' && <FieldDescription>Only for a server that publishes no sign-in metadata.</FieldDescription>}
                  </TextField>
                </Section>
              ) : (
                <>
                  <TextField {...text('api_key')} label="Header" placeholder="Authorization">
                    <FieldDescription>Authorization sends Bearer and the key; any other header, the key as it is.</FieldDescription>
                  </TextField>
                  {secret('api_key_value', 'Key', editing?.apiKeySet, 'Paste the key')}
                </>
              )}
            </Section>
          )}
          {form.transport === 'stdio' && (
            <>
              <EnvRows
                rows={form.env}
                // A removed or added row moves the rest, so a reason by place no longer fits.
                onChange={(env) => set({ env })}
                invalid={(at) => problem?.field === 'env' && (problem.rows?.includes(at) ?? true)}
                error={errorFor('env')}
              />
              <TextField {...text('cwd')} label="Working folder" placeholder="~" />
            </>
          )}
          <Field data-invalid={problem?.field === 'profiles' || undefined}>
            <FieldLabel id="profile-label">Profiles</FieldLabel>
            <ProfilePicker profiles={profiles} value={form.profiles} onChange={(profiles) => set({ profiles })} />
            {errorFor('profiles')}
          </Field>
        </FieldGroup>
      </div>
      <FormFooter pending={save.isPending}>{editing ? 'Save' : 'Add'}</FormFooter>
    </form>
  )
}

/** Fields that fold under a button, with a summary beside its title when it has one. Folded they stay mounted, so a secret typed in survives. */
function Section({ title, summary, open, onOpenChange, children }: { title: string; summary?: string; open: boolean; onOpenChange: (open: boolean) => void; children: ReactNode }) {
  const chevron = <ChevronDownIcon aria-hidden className="in-aria-expanded:rotate-180" />
  return (
    <Collapsible open={open} onOpenChange={onOpenChange} data-signin={summary && ''}>
      <CollapsibleTrigger asChild>
        {summary ? (
          <Button type="button" variant="ghost" className="-mx-2 w-[calc(100%+1rem)] justify-between px-2 aria-expanded:bg-transparent">
            {title}
            <span className="text-muted-foreground flex items-center gap-1.5 font-normal">
              {summary}
              {chevron}
            </span>
          </Button>
        ) : (
          <Button type="button" variant="ghost" className="-mx-2 self-start px-2 font-normal text-muted-foreground aria-expanded:bg-transparent">
            {title}
            {chevron}
          </Button>
        )}
      </CollapsibleTrigger>
      <CollapsibleContent forceMount className="pt-3 data-[state=closed]:hidden">
        <FieldGroup>{children}</FieldGroup>
      </CollapsibleContent>
    </Collapsible>
  )
}

/** A stdio server's variables, one name = value row each. invalid: whether the row at a place is at fault. */
function EnvRows({ rows, onChange, invalid, error }: { rows: ServerForm['env']; onChange: (rows: ServerForm['env']) => void; invalid: (at: number) => boolean; error: ReactNode }) {
  const [added, setAdded] = useState<number>()
  const set = (key: number, change: { name?: string; value?: string }) => onChange(rows.map((row) => (row.key === key ? { ...row, ...change } : row)))
  const add = () => {
    const key = Math.max(-1, ...rows.map((r) => r.key)) + 1
    onChange([...rows, { key, name: '', value: '' }])
    setAdded(key)
  }
  return (
    // Only the rows at fault turn red, so the field as a whole is never marked invalid.
    <Field>
      <FieldLabel id="env-label">Environment</FieldLabel>
      <div role="group" aria-labelledby="env-label" className="flex flex-col gap-2">
        {rows.map(({ key, name, value }, at) => (
          <div key={key} data-env className="flex items-center gap-2">
            <Input
              aria-label="Variable name"
              // Names are what people scan for, so they get the wider share.
              className="flex-3"
              value={name}
              onChange={(e) => set(key, { name: e.target.value })}
              placeholder="NAME"
              {...verbatim}
              autoCapitalize="characters"
              aria-invalid={invalid(at) || undefined}
              autoFocus={key === added}
            />
            <span aria-hidden className="text-muted-foreground">=</span>
            <Input
              aria-label={`Value of ${name.trim() || 'variable'}`}
              className="flex-2"
              value={value}
              onChange={(e) => set(key, { value: e.target.value })}
              placeholder="value"
              {...verbatim}
            />
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${name.trim() || 'variable'}`} onClick={() => onChange(rows.filter((r) => r.key !== key))}>
              <MinusIcon aria-hidden />
            </Button>
          </div>
        ))}
        <Button type="button" variant="outline" className="self-start" onClick={add}>
          <PlusIcon aria-hidden /> Add variable
        </Button>
      </div>
      {error}
    </Field>
  )
}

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
            {chosen.length === 0 && <span className="text-muted-foreground">None</span>}
            {chosen.map((p) => (
              <span key={p.id} data-chip className="bg-muted flex min-w-0 shrink items-center gap-1 rounded-md px-1.5 py-0.5 text-xs">
                <ProfileIcon icon={p.icon} className="size-4 bg-transparent text-xs" />
                <span className="truncate">{p.name}</span>
              </span>
            ))}
          </span>
          <ChevronsUpDownIcon aria-hidden className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-(--radix-dropdown-menu-trigger-width)">
        <ProfileTicks
          profiles={profiles}
          checked={(p) => value.includes(p.id)}
          onToggle={(p, on) => onChange(on ? [...value, p.id] : value.filter((id) => id !== p.id))}
          icon={(p) => <ProfileIcon icon={p.icon} className="size-6 rounded-md text-sm" />}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
