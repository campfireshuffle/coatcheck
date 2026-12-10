import { lazy, Suspense, useEffect, useState } from 'react'
import { SmileIcon } from 'lucide-react'
import { useMutation } from '@tanstack/react-query'
import { toast } from '@/toast'

import { api, ApiError, describe, validName, type Profile, type Status } from '@/api'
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
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Spinner } from '@/components/ui/spinner'
import { profileDialog, saveKey, touch, useEditing, type ProfileRequest } from '@/dialogs'
import { noAutofill, ProfileIcon } from '@/shared'
import { queryClient, refreshStatus } from '@/store'

// The picker's code loads with the dialog, not with the page.
const loadPicker = () => import('@/components/ui/emoji-picker')
const EmojiPicker = lazy(() => loadPicker().then((m) => ({ default: m.EmojiPicker })))

type Problem = { message: string; field?: 'icon' | 'name'; profile?: Profile } | null

/** Creates and edits profiles; it can open on top of the server dialog. */
export function ProfileDialog({ status }: { status: Status }) {
  const request = profileDialog.use()
  const [last, setLast] = useState(request)
  if (request && request !== last) setLast(request)
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && profileDialog.close()}>
      <DialogContent {...profileDialog.focus}>
        {last && <ProfileForm key={last.seq} status={status} request={last} />}
      </DialogContent>
    </Dialog>
  )
}

function ProfileForm({ status, request }: { status: Status; request: ProfileRequest }) {
  const editing = useEditing(status.profiles, request.profile, profileDialog)
  const [name, setName] = useState(editing?.name ?? '')
  const [icon, setIcon] = useState(editing?.icon ?? '')
  const [problem, setProblem] = useState<Problem>(null)
  useEffect(() => void loadPicker(), [])

  const save = useMutation({
    mutationKey: saveKey(request.profile),
    mutationFn: async (next: string) => {
      await api.setProfile(editing?.id, !editing || next !== editing.name ? { icon, name: next } : { icon })
      await refreshStatus()
      return queryClient.getQueryData<Status>(['status'])?.profiles.find((p) => p.name === next)
    },
    onSuccess: (_, next) => {
      profileDialog.close()
      toast.success(editing ? `Saved ${next}` : `Created ${next}`)
    },
    onError: (e, next) => {
      const field = e instanceof ApiError && e.kind === 'tool'
        ? /^profile [^:]+: icon\b/.test(e.message) ? 'icon' : /^profile names\b/.test(e.message) ? 'name' : undefined
        : undefined
      setProblem({ field, message: field ? e.message : describe(e, `save ${next}`) })
    },
  })

  return (
    <form
      noValidate
      className="flex flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        // The PUT both creates and updates, so a taken name must never reach it.
        const next = name.trim()
        const taken = status.profiles.find((p) => p.name === next && p.id !== editing?.id)
        if (!next) setProblem({ field: 'name', message: 'Enter a name.' })
        else if (!validName(next)) setProblem({ field: 'name', message: 'Use lowercase letters, digits and dashes.' })
        else if (taken) setProblem({ field: 'name', message: `${next} already exists.`, profile: taken })
        else save.mutate(next)
      }}
    >
      <DialogHeader>
        <DialogTitle>{editing ? `Edit ${editing.name}` : 'New profile'}</DialogTitle>
        <DialogDescription className="sr-only">Name and icon of the profile.</DialogDescription>
      </DialogHeader>
      <FieldGroup className="gap-2">
        <div className="grid grid-cols-[1fr_auto] gap-3">
          <Field data-invalid={problem?.field === 'name' || undefined}>
            <FieldLabel htmlFor="profile-name">Name</FieldLabel>
            <Input
              id="profile-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="work"
              {...noAutofill}
              autoCapitalize="none"
              spellCheck={false}
              aria-invalid={problem?.field === 'name' || undefined}
            />
          </Field>
          <Field data-invalid={problem?.field === 'icon' || undefined}>
            <FieldLabel htmlFor="profile-icon">Icon</FieldLabel>
            <IconPicker
              icon={icon}
              invalid={problem?.field === 'icon'}
              onPick={(next) => {
                setIcon(next)
                setProblem(null)
              }}
            />
          </Field>
        </div>
        {problem && (
          <div role="alert" data-error={problem.profile ? 'exists' : problem.field ?? 'save'} className="flex items-center justify-between gap-3">
            <FieldError role={undefined}>{problem.message}</FieldError>
            {problem.profile && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="text-foreground"
                onClick={() => profileDialog.open({ profile: problem.profile!.id })}
              >
                Edit
              </Button>
            )}
          </div>
        )}
      </FieldGroup>
      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" disabled={save.isPending}>
          {save.isPending && <Spinner />}
          {editing ? 'Save' : 'Create'}
        </Button>
      </DialogFooter>
    </form>
  )
}

/** The one icon control: a tile showing the icon that opens an emoji picker grown from it. */
function IconPicker({ icon, invalid, onPick }: { icon: string; invalid: boolean; onPick: (emoji: string) => void }) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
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
          id="profile-icon"
          type="button"
          variant="outline"
          size="icon"
          aria-label={icon ? `Icon ${icon}` : 'Choose icon'}
          aria-invalid={invalid || undefined}
          className="size-10 p-0"
        >
          {icon ? <ProfileIcon profile={{ icon }} className="size-8 bg-transparent" /> : <SmileIcon aria-hidden className="text-muted-foreground" />}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-fit p-0" aria-label="Emoji">
        {/* Until the picker loads, its search is a plain field: keys typed straight after the click land there. */}
        <Suspense
          fallback={
            <div className="h-80 w-76">
              <div className="border-b p-1">
                <input
                  aria-label="Search emoji"
                  placeholder="Search"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  {...noAutofill}
                  autoFocus={!touch()}
                  className="placeholder:text-muted-foreground h-10 w-full rounded-md bg-transparent px-2 text-sm outline-none"
                />
              </div>
            </div>
          }
        >
          <EmojiPicker
            search={search}
            onSearch={setSearch}
            onEmojiSelect={({ emoji }) => {
              onPick(emoji)
              setOpen(false)
            }}
          />
        </Suspense>
      </PopoverContent>
    </Popover>
  )
}
