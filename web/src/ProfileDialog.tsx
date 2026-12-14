import { useEffect, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { toast } from '@/toast'

import { api, ApiError, describe, type Profile, type Status } from '@/api'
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
import { Pending } from '@/components/ui/spinner'
import { profileDialog, saveKey, useEditing, type ProfileRequest } from '@/dialogs'
import { IconPicker, loadPicker } from '@/IconPicker'
import { noAutofill } from '@/shared'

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
    mutationFn: (next: string) => api.setProfile(editing?.id, !editing || next !== editing.name ? { icon, name: next } : { icon }),
    onSuccess: (_, next) => {
      profileDialog.close()
      toast.success(editing ? `Saved ${next}` : `Created ${next}`)
    },
    onError: (e, next) => {
      const field = e instanceof ApiError && (e.field === 'icon' || e.field === 'name') ? e.field : undefined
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
        if (taken) setProblem({ field: 'name', message: `${next} already exists.`, profile: taken })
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
              id="profile-icon"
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
          <Pending pending={save.isPending}>{editing ? 'Save' : 'Create'}</Pending>
        </Button>
      </DialogFooter>
    </form>
  )
}
