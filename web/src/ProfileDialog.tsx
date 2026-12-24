import { useEffect, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { toast } from '@/toast'

import { ApiError, call, describe, type Status } from '@/api'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FieldGroup } from '@/components/ui/field'
import { profileDialog, saveKey, useEditing, type ProfileRequest } from '@/dialogs'
import { FormFooter, Refusal } from '@/form'
import { loadPicker, NameAndIcon } from '@/IconPicker'

export function ProfileDialog({ status }: { status: Status }) {
  const { open, seq, request } = profileDialog.use()
  return (
    <Dialog open={open} onOpenChange={profileDialog.close}>
      <DialogContent {...profileDialog.focus}>{request && <ProfileForm key={seq} status={status} request={request} />}</DialogContent>
    </Dialog>
  )
}

function ProfileForm({ status, request }: { status: Status; request: ProfileRequest }) {
  const editing = useEditing(status.profiles, request.profile, profileDialog)
  const [name, setName] = useState(editing?.name ?? '')
  const [icon, setIcon] = useState(editing?.icon ?? '')
  const [problem, setProblem] = useState<{ message: string; field: string } | null>(null)
  const next = name.trim()
  const taken = problem?.field === 'name' && status.profiles.find((p) => p.name === next && p.id !== editing?.id)
  useEffect(() => void loadPicker(), [])

  const save = useMutation({
    mutationKey: saveKey(request.profile),
    mutationFn: (name: string) => call('set_profile', { ...(editing && { profile: editing.id }), icon, ...(name !== editing?.name && { name }) }),
    onSuccess: (_, name) => {
      profileDialog.close()
      toast.success(editing ? `Saved ${name}` : `Created ${name}`)
    },
    onError: (e) => {
      const field = e instanceof ApiError && ['icon', 'name'].includes(e.field) ? e.field : 'save'
      setProblem({ field, message: field === 'save' ? describe(e, `save ${next}`) : e.message })
    },
  })

  return (
    <form
      noValidate
      className="flex flex-col gap-6"
      onChange={() => setProblem(null)}
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(next)
      }}
    >
      <DialogHeader>
        <DialogTitle>{editing ? `Edit ${editing.name}` : 'New profile'}</DialogTitle>
        <DialogDescription className="sr-only">Name and icon of the profile.</DialogDescription>
      </DialogHeader>
      <FieldGroup className="gap-2">
        <NameAndIcon
          name={{ id: 'profile-name', value: name, onChange: (e) => setName(e.target.value), placeholder: 'work', invalid: problem?.field === 'name' }}
          icon={{
            id: 'profile-icon',
            icon,
            invalid: problem?.field === 'icon',
            onPick: (next) => {
              setIcon(next)
              setProblem(null)
            },
          }}
        />
        {problem && (
          <Refusal data-error={problem.field} onEdit={taken ? () => profileDialog.open({ profile: taken.id }) : undefined}>
            {problem.message}
          </Refusal>
        )}
      </FieldGroup>
      <FormFooter pending={save.isPending}>{editing ? 'Save' : 'Create'}</FormFooter>
    </form>
  )
}
