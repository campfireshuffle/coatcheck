import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'

import { api, describe, type Status } from '@/api'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Field, FieldDescription, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { settingsDialog } from '@/dialogs'
import { CopyButton, noAutofill } from '@/shared'
import { changeKey } from '@/store'

/** Where CoatCheck listens and keeps its files, and the admin MCP. */
export function SettingsDialog({ status }: { status: Status }) {
  const request = settingsDialog.use()
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && settingsDialog.close()}>
      {/* The dialog takes focus itself, so no copy button opens its tooltip over the rest. */}
      <DialogContent
        {...settingsDialog.focus}
        onOpenAutoFocus={(e) => {
          e.preventDefault()
          ;(e.currentTarget as HTMLElement).focus()
        }}
      >
        <DialogHeader>
          <DialogTitle>Settings</DialogTitle>
          <DialogDescription className="sr-only">Where CoatCheck runs and keeps its files.</DialogDescription>
        </DialogHeader>
        <dl className="flex min-w-0 flex-col gap-3 pt-3 text-sm">
          <Setting label="Address" value={`http://${status.listen}`} />
          <Setting label="Config" value={status.config} />
          <Setting label="State" value={status.state} />
          <Setting label="Admin" value={status.admin} />
        </dl>
        <ListenForm listen={status.restart || status.listen} restart={status.restart !== ''} />
      </DialogContent>
    </Dialog>
  )
}

function Setting({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex min-w-0 items-center gap-3">
      <dt className="text-muted-foreground w-16 shrink-0">{label}</dt>
      <dd className="flex min-w-0 flex-1 items-center gap-3">
        <span className="font-name min-w-0 flex-1 truncate" title={value}>
          {value}
        </span>
        <CopyButton text={value} what={label.toLowerCase()} />
      </dd>
    </div>
  )
}

/** The address to listen on, written to the config for the next start. */
function ListenForm({ listen, restart }: { listen: string; restart: boolean }) {
  const [value, setValue] = useState(listen)
  const [error, setError] = useState('')
  // A change: the status is read again once it settles, and says whether a restart is needed.
  const save = useMutation({
    mutationKey: changeKey,
    mutationFn: (next: string) => api.setListen(next),
    onError: (e) => setError(describe(e, 'save')),
  })
  const next = value.trim()
  return (
    <form
      noValidate
      className="pt-3"
      onChange={() => setError('')}
      onSubmit={(e) => {
        e.preventDefault()
        if (next) save.mutate(next)
      }}
    >
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel htmlFor="settings-listen">Listen</FieldLabel>
        <div className="flex gap-3">
          <Input
            id="settings-listen"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            placeholder="127.0.0.1:7777"
            {...noAutofill}
            autoCapitalize="none"
            spellCheck={false}
            aria-invalid={error ? true : undefined}
          />
          <Button type="submit" variant="outline" disabled={save.isPending || !next}>
            {save.isPending && <Spinner />}
            Save
          </Button>
        </div>
        {error ? (
          <FieldError data-note="error">{error}</FieldError>
        ) : (
          <FieldDescription data-note={restart ? 'restart' : undefined} aria-live="polite">
            {restart ? 'Restart CoatCheck to apply.' : 'Applies after a restart.'}
          </FieldDescription>
        )}
      </Field>
    </form>
  )
}
