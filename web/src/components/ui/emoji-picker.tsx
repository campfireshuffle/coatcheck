import { EmojiPicker as Picker, type Emoji } from "frimousse"
import { cn } from "cn"
import { noAutofill } from "@/shared"
import { touch } from "@/dialogs"

/** Emoji data ships with the app (see vite.config.ts), so the picker never fetches from a CDN. */
const EMOJIBASE_URL = "/emojibase"

/** Frimousse (MIT), styled like the rest of the UI: search, categories, skin tone, keyboard. */
function EmojiPicker({
  search,
  onSearch,
  onEmojiSelect,
  className,
}: {
  search: string
  onSearch: (search: string) => void
  onEmojiSelect: (emoji: Emoji) => void
  className?: string
}) {
  return (
    <Picker.Root
      emojibaseUrl={EMOJIBASE_URL}
      columns={8}
      onEmojiSelect={onEmojiSelect}
      className={cn("isolate flex h-80 w-fit flex-col", className)}
    >
      <div className="flex items-center gap-1 border-b p-1">
        <Picker.Search
          aria-label="Search emoji"
          placeholder="Search"
          value={search}
          onChange={(e) => onSearch(e.target.value)}
          {...noAutofill}
          // Takes focus from the field that stood in while the picker loaded, keeping what was typed. On touch no keyboard rises unasked.
          autoFocus={!touch()}
          className="h-10 min-w-0 flex-1 rounded-md bg-transparent px-2 text-sm outline-none placeholder:text-muted-foreground"
        />
        <Picker.SkinToneSelector className="grid size-10 shrink-0 place-items-center rounded-md text-lg hover:bg-muted" />
      </div>
      <Picker.Viewport className="relative flex-1 outline-none">
        <Picker.Loading className="absolute inset-0 grid place-items-center text-sm text-muted-foreground">Loading…</Picker.Loading>
        <Picker.Empty className="absolute inset-0 grid place-items-center text-sm text-muted-foreground">No emoji</Picker.Empty>
        <Picker.List
          className="pb-1 select-none"
          components={{
            CategoryHeader: ({ category, ...props }) => (
              <div className="bg-popover px-2 pt-2 pb-1 text-xs font-medium text-muted-foreground" {...props}>
                {category.label}
              </div>
            ),
            Row: ({ children, ...props }) => (
              <div className="scroll-my-1 px-1" {...props}>
                {children}
              </div>
            ),
            Emoji: ({ emoji, ...props }) => (
              <button
                className="grid size-9 place-items-center rounded-md text-xl data-active:bg-muted"
                {...props}
              >
                {emoji.emoji}
              </button>
            ),
          }}
        />
      </Picker.Viewport>
    </Picker.Root>
  )
}

export { EmojiPicker }
