import { lazy, Suspense, useState, type ComponentProps, type ReactNode } from 'react'
import { SmileIcon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Field, FieldLabel } from '@/components/ui/field'
import { touch } from '@/dialogs'
import { TextField } from '@/form'
import { noAutofill, ProfileIcon } from '@/shared'

/** The picker's code, loaded with a dialog that offers it, not with the page. */
export const loadPicker = () => import('@/components/ui/emoji-picker')
const EmojiPicker = lazy(() => loadPicker().then((m) => ({ default: m.EmojiPicker })))

/** An item's name beside its icon. */
export function NameAndIcon({ name, icon }: { name: Omit<ComponentProps<typeof TextField>, 'label'>; icon: ComponentProps<typeof IconPicker> }) {
  return (
    <div className="grid grid-cols-[1fr_auto] gap-3">
      <TextField label="Name" {...name} />
      <Field data-invalid={icon.invalid || undefined}>
        <FieldLabel htmlFor={icon.id}>Icon</FieldLabel>
        <IconPicker {...icon} />
      </Field>
    </div>
  )
}

/**
 * The one icon control: a tile showing the icon that opens an emoji picker grown from it.
 * Without an icon the tile shows `none`; `onClear`, when given, offers to go back to it.
 */
function IconPicker({ id, icon, invalid, onPick, onClear, none = <SmileIcon aria-hidden className="text-muted-foreground" /> }: {
  id: string
  icon: string
  invalid: boolean
  onPick: (emoji: string) => void
  onClear?: () => void
  none?: ReactNode
}) {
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
          id={id}
          type="button"
          variant="outline"
          size="icon"
          aria-label={icon ? `Icon ${icon}` : 'Choose icon'}
          aria-invalid={invalid || undefined}
          className="size-10 p-0"
        >
          {icon ? <ProfileIcon icon={icon} className="size-8 bg-transparent" /> : none}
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
        {onClear && icon && (
          <div className="border-t p-1">
            <Button
              type="button"
              variant="ghost"
              className="w-full"
              onClick={() => {
                onClear()
                setOpen(false)
              }}
            >
              Remove icon
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  )
}
