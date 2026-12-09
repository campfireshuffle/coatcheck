import { lazy, Suspense, useState } from 'react'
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
import { profileDialog, type ProfileRequest } from '@/dialogs'
import { copyText, noAutofill, ProfileIcon } from '@/shared'
import { queryClient, refreshStatus } from '@/store'

// The picker and its data load the first time it opens.
const EmojiPicker = lazy(() => import('@/components/ui/emoji-picker').then((m) => ({ default: m.EmojiPicker })))

type Problem = { message: string; field?: 'icon' | 'name'; profile?: Profile } | null

const characters = (text: string) => [...new Intl.Segmenter().segment(text)].length

/** Creates and edits profiles; it can open on top of the server dialog. */
export function ProfileDialog({ status }: { status: Status }) {
  const request = profileDialog.use()
  const [last, setLast] = useState(request)
  if (request && request !== last) setLast(request)
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && profileDialog.close()}>
      <DialogContent {...profileDialog.focus}>{last && <ProfileForm key={last.seq} status={status} request={last} />}</DialogContent>
    </Dialog>
  )
}

/** After a rename every endpoint of the profile changes; offer them once, never stored. */
function endpointsUpdated(profile: Profile) {
  toast.success('Endpoints updated', {
    action: {
      label: 'Copy all',
      onClick: () =>
        void api.profileEndpoints(profile.id).then(
          (json) => copyText(json, `${profile.name} endpoints`),
          (e) => toast.error(describe(e, `copy ${profile.name} endpoints`)),
        ),
    },
  })
}

function ProfileForm({ status, request }: { status: Status; request: ProfileRequest }) {
  const editing = request.profile ? status.profiles.find((p) => p.id === request.profile) : undefined
  const [name, setName] = useState(editing?.name ?? '')
  const [icon, setIcon] = useState(editing?.icon ?? '')
  const [problem, setProblem] = useState<Problem>(null)

  const save = useMutation({
    mutationFn: async (next: string) => {
      const spec = { icon }
      await api.setProfile(editing?.id ?? next, editing && next !== editing.name ? { ...spec, name: next } : spec)
      await refreshStatus()
      return queryClient.getQueryData<Status>(['status'])?.profiles.find((p) => p.name === next)
    },
    onSuccess: (saved, next) => {
      profileDialog.close()
      if (editing && saved && next !== editing.name) endpointsUpdated(saved)
      else toast.success(editing ? `Saved ${next}` : `Created ${next}`)
    },
    onError: (e, next) => {
      const field = e instanceof ApiError && e.status === 400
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
        else if (characters(icon) > 8) setProblem({ field: 'icon', message: 'Use up to 8 characters for the icon.' })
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
            <div className="flex gap-1">
              <IconPicker icon={icon} onPick={(next) => { setIcon(next); setProblem(null) }} />
              {/* Typing or pasting takes any label, emoji or not. */}
              <Input
                id="profile-icon"
                value={icon}
                onChange={(e) => setIcon(e.target.value)}
                placeholder="🙂"
                {...noAutofill}
                className="w-14 text-center"
                aria-invalid={problem?.field === 'icon' || characters(icon) > 8 || undefined}
              />
            </div>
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

/** The icon tile: it opens an emoji picker that grows from the tile. */
function IconPicker({ icon, onPick }: { icon: string; onPick: (emoji: string) => void }) {
  const [open, setOpen] = useState(false)
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button type="button" variant="outline" size="icon" aria-label="Choose emoji" className="size-10 p-0">
          {icon ? <ProfileIcon profile={{ icon }} className="size-8 bg-transparent" /> : <SmileIcon aria-hidden className="text-muted-foreground" />}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-fit p-0" aria-label="Emoji">
        <Suspense fallback={<div className="h-80 w-76" />}>
          <EmojiPicker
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
