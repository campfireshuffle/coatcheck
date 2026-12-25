import { type ComponentProps, type ReactNode } from 'react'
import { type LucideIcon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { DialogClose, DialogFooter } from '@/components/ui/dialog'
import { Field, FieldDescription, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Pending } from '@/components/ui/spinner'
import { touch } from '@/dialogs'
import { verbatim } from '@/shared'

/** The daemon's reason, with Edit when the name it refuses is another item's. */
export function Refusal({ children, onEdit, ...rest }: { children: ReactNode; onEdit?: () => void; 'data-error'?: string }) {
  if (!onEdit) return <FieldError {...rest}>{children}</FieldError>
  return (
    <div role="alert" {...rest} data-error="exists" className="flex items-center justify-between gap-3">
      <FieldError role={undefined}>{children}</FieldError>
      <Button type="button" size="sm" variant="outline" className="text-foreground" onClick={onEdit}>
        Edit
      </Button>
    </div>
  )
}

/**
 * A labelled input with its reason or refusal under it. The field a sign-in waits for (`why`) takes focus; on touch the
 * dialog keeps it, so no keyboard comes up, and the field is marked instead while the dialog is open.
 */
export function TextField({ id, label, Icon, invalid, error, why, beside, children, ...input }: Omit<ComponentProps<'input'>, 'id'> & {
  id: string
  label: string
  Icon?: LucideIcon
  invalid?: boolean
  error?: ReactNode
  why?: string
  /** A control on the input's line. */
  beside?: ReactNode
}) {
  const props = {
    id,
    ...verbatim,
    ...(why && { autoFocus: !touch(), 'data-need': touch() || undefined, className: 'data-need:border-ring data-need:ring-3 data-need:ring-ring/50', 'aria-describedby': `${id}-why` }),
    ...input,
    'aria-invalid': invalid || undefined,
  }
  return (
    <Field data-invalid={invalid || undefined}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {Icon ? (
        <InputGroup>
          <InputGroupAddon>
            <Icon aria-hidden />
          </InputGroupAddon>
          <InputGroupInput {...props} />
        </InputGroup>
      ) : beside !== undefined ? (
        <div className="flex items-center gap-2">
          <Input {...props} />
          {beside}
        </div>
      ) : (
        <Input {...props} />
      )}
      {why && <FieldDescription id={`${id}-why`}>{why}</FieldDescription>}
      {children}
      {error}
    </Field>
  )
}

/** Cancel and the button that saves, whose label a spinner covers while it does. */
export function FormFooter({ pending, children }: { pending: boolean; children: ReactNode }) {
  return (
    <DialogFooter>
      <DialogClose asChild>
        <Button type="button" variant="outline">
          Cancel
        </Button>
      </DialogClose>
      <Button type="submit" disabled={pending}>
        <Pending pending={pending}>{children}</Pending>
      </Button>
    </DialogFooter>
  )
}
