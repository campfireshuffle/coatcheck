import { createContext, startTransition, use, useCallback, useEffect, useState, type ReactNode } from 'react'
import { motion } from 'motion/react'
import { useDraggable } from '@dnd-kit/react'
import {
  createColumnHelper,
  createSortedRowModel,
  rowSelectionFeature,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  tableFeatures,
  useTable,
  type Row as TableRowModel,
  type RowSelectionState,
  type SortingState,
} from '@tanstack/react-table'
import {
  ArrowDownIcon,
  ArrowUpIcon,
  CopyIcon,
  CopyPlusIcon,
  FolderIcon,
  GlobeIcon,
  LogOutIcon,
  MoreHorizontalIcon,
  PencilIcon,
  SquareTerminalIcon,
  TagsIcon,
  Trash2Icon,
  XIcon,
} from 'lucide-react'

import { source, type Profile, type Server } from '@/api'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Separator } from '@/components/ui/separator'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { serverDialog } from '@/dialogs'
import { copyMCP, copyText, CopyButton, Locked, ProfileIcon, shownOf, StatusCell, useFocusAfterLeaving, useShown } from '@/shared'
import { defer, duplicate, isSigningOut, link, named, usePending } from '@/store'

/**
 * Within one list, rows glide to a new place and fade in, with App's MotionConfig transition. A leaving
 * row goes in the same frame the rest start moving, so nothing waits for it. Another list replaces
 * this one at once: no row glides across the rows of the other.
 */
const MotionRow = motion.create(TableRow)
const rowMotion = { layout: 'position' } as const
/** Rows on the first screen are simply there; only rows that arrive later fade in. */
const Arriving = createContext(false)
const useRowMotion = () => ({ ...rowMotion, initial: use(Arriving) ? { opacity: 0 } : false })

function Arrivals({ children }: { children: ReactNode }) {
  const [later, setLater] = useState(false)
  useEffect(() => startTransition(() => setLater(true)), [])
  return <Arriving value={later}>{children}</Arriving>
}

const features = tableFeatures({
  rowSelectionFeature,
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  sortFns: { alphanumeric: sortFn_alphanumeric, basic: sortFn_basic },
})
const helper = createColumnHelper<typeof features, Server>()

/** Needs action first, then what cannot be used, then what is ready. */
const statusRank = { signedOut: 0, unavailable: 1, checking: 2, signedIn: 3, available: 3 }

/** Columns never change, so a new status never rebuilds a cell and closes its open menu. */
const columns = helper.columns([
    helper.display({
      id: 'select',
      header: ({ table }) => (
        <Checkbox
          aria-label="Select all"
          data-select-all
          className={hit}
          checked={table.getIsAllPageRowsSelected() || (table.getIsSomePageRowsSelected() && 'indeterminate')}
          onCheckedChange={(on) => table.toggleAllPageRowsSelected(on === true)}
        />
      ),
      // Shift-click selects the range from the last row clicked. The handler reads the new value off an input's
      // `checked`, which this button lacks.
      cell: ({ row }) => (
        <Checkbox
          aria-label={`Select ${row.original.name}`}
          className={hit}
          checked={row.getIsSelected()}
          onClick={(e) => row.getToggleSelectedHandler()({ shiftKey: e.shiftKey, target: { checked: !row.getIsSelected() } })}
        />
      ),
    }),
    helper.accessor((r) => r.name, {
      id: 'name',
      header: 'Name',
      sortFn: 'alphanumeric',
      cell: ({ row: { original: r } }) => <NameCell server={r} />,
    }),
    helper.accessor((r) => statusRank[shownOf(r)], {
      id: 'status',
      header: 'Status',
      sortFn: 'basic',
      sortDescFirst: false,
      cell: ({ row: { original: r } }) => <StatusCell server={r} />,
    }),
    helper.accessor((r) => typeOf(r).label, {
      id: 'type',
      header: 'Type',
      sortFn: 'alphanumeric',
      cell: ({ row: { original: r } }) => <TypeCell server={r} />,
    }),
    helper.display({
      id: 'profiles',
      header: () => <span className="text-muted-foreground text-[0.8rem] font-medium">Profiles</span>,
      cell: ({ row: { original: r } }) => <ProfilesCell server={r} />,
    }),
    helper.display({
      id: 'actions',
      header: () => <span className="sr-only">Actions</span>,
      cell: ({ row }) => <RowActions server={row.original} />,
    }),
  ])

const Profiles = createContext<Profile[]>([])

/** A checkbox's target reaches the 40 px floor, 44 px on touch. */
const hit = 'after:-inset-3 pointer-coarse:after:-inset-3.5'

/**
 * Too narrow for every column, the table scrolls sideways. What says which row it is (the checkbox and
 * the name) stays on the left and its actions on the right; a line marks an edge with more behind it.
 * Sticky cells paint the row's own colour (--row-bg), so a hovered or selected row stays one colour.
 * On a phone the actions cell is narrow, so its padding is too: its ⋯ (44 px on touch) stays inside it.
 */
const sticky = 'sticky z-[1] bg-(--row-bg)'
const cellClass: Record<string, string> = {
  select: `w-10 pr-0 pl-3 sm:pl-4 left-0 ${sticky}`,
  name: `w-36 max-[24rem]:w-28 sm:w-56 lg:w-auto left-10 ${sticky} in-data-scrolled-start:shadow-[inset_-1px_0_0_var(--border)]`,
  type: 'w-24',
  profiles: 'lg:w-[28%]',
  status: 'w-28 sm:w-36',
  actions: `w-12 text-right max-sm:px-0.5 sm:w-24 right-0 ${sticky} in-data-scrolled-end:shadow-[inset_1px_0_0_var(--border)]`,
}

/** The servers of the selected sidebar item, sorted by a column, in one list; rows can be selected for the action bar. */
export function Grid({
  list,
  servers,
  profiles,
  empty,
  selection,
  onSelectionChange,
}: {
  /** Which list the servers are; a new one mounts new rows. */
  list: string
  servers: Server[]
  profiles: Profile[]
  empty: ReactNode
  selection: RowSelectionState
  onSelectionChange: (update: (old: RowSelectionState) => RowSelectionState) => void
}) {
  const [sorting, setSorting] = useState<SortingState>([{ id: 'name', desc: false }])
  const table = useTable({
    features,
    columns,
    data: servers,
    getRowId: (r) => r.id,
    state: { sorting, rowSelection: selection },
    onSortingChange: setSorting,
    onRowSelectionChange: (update) => onSelectionChange((old) => (typeof update === 'function' ? update(old) : update)),
    enableSortingRemoval: false,
  })
  const rows = table.getRowModel().rows
  const edges = useEdges()
  return (
    <Profiles value={profiles}>
    <div ref={edges} className="overflow-hidden rounded-xl border [--row-height:3.5rem] *:data-[slot=table-container]:@container">
      {/* Borders sit on cells, not collapsed between rows, so every row starts on a whole pixel. */}
      <Table className="min-w-200 table-fixed border-separate border-spacing-0 [&_td]:border-b [&_th]:border-b [&_tbody>tr:last-child>td]:border-b-0">
        <TableHeader>
          <TableRow className="[--row-bg:var(--background)] hover:bg-transparent">
            {table.getHeaderGroups()[0]!.headers.map((h) => {
              const sorted = h.column.getIsSorted()
              return (
                <TableHead
                  key={h.id}
                  className={cellClass[h.column.id]}
                  aria-sort={h.column.getCanSort() ? (sorted === 'desc' ? 'descending' : sorted ? 'ascending' : 'none') : undefined}
                >
                  {!h.column.getCanSort() && <table.FlexRender header={h} />}
                  {h.column.getCanSort() && (
                    <Button variant="ghost" size="sm" className="-ml-1 text-muted-foreground" onClick={h.column.getToggleSortingHandler()}>
                      <table.FlexRender header={h} />
                      {sorted === 'desc' ? <ArrowDownIcon aria-hidden /> : sorted ? <ArrowUpIcon aria-hidden /> : <span aria-hidden className="size-3.5" />}
                    </Button>
                  )}
                </TableHead>
              )
            })}
          </TableRow>
        </TableHeader>
        <TableBody>
          <Arrivals key={list}>
            {rows.map((row) => (
              <Leaf key={row.id} row={row} Flex={table.FlexRender} />
            ))}
          </Arrivals>
          {rows.length === 0 && (
            <TableRow className="hover:bg-transparent">
              {/* The message spans what the scroller shows, not the whole table, so a phone sees it. */}
              <TableCell colSpan={columns.length} className="p-0">
                <div className="text-muted-foreground sticky left-0 grid h-(--row-height) w-[100cqw] place-items-center px-2">{empty}</div>
              </TableCell>
            </TableRow>
          )}
        </TableBody>
      </Table>
    </div>
    </Profiles>
  )
}

/** The server's type, as an icon and its name. */
const typeOf = (server: Server | undefined) =>
  server?.command
    ? { Icon: SquareTerminalIcon, label: 'stdio', short: 'stdio' }
    : server?.dir
      ? { Icon: FolderIcon, label: 'Skills folder', short: 'Skills' }
      : { Icon: GlobeIcon, label: 'HTTP', short: 'HTTP' }

/** What follows the pointer: the first server's name on a raised card, with how many are dragged. */
export function Lifted({ servers }: { servers: Server[] }) {
  const [server] = servers
  const { Icon } = typeOf(server)
  return (
    <div data-lifted className="bg-popover text-popover-foreground flex h-11 w-60 items-center gap-2 rounded-lg border px-3 shadow-lg">
      <Icon aria-hidden className="text-muted-foreground size-3.5 shrink-0" />
      <span className="font-name truncate font-medium">{server?.name}</span>
      {servers.length > 1 && (
        <span data-count className="bg-primary text-primary-foreground ml-auto rounded-full px-1.5 text-xs font-medium tabular-nums">
          {servers.length}
        </span>
      )}
    </div>
  )
}

/** Shown while rows are selected: what can be done to all of them at once. On a phone the buttons show only their icons. */
export function SelectionBar({ servers, profiles, clear }: { servers: Server[]; profiles: Profile[]; clear: () => void }) {
  const pending = usePending()
  const signedIn = servers.filter((s) => shownOf(s) === 'signedIn' && !isSigningOut(pending, s.id))
  const label = named(servers)
  const locked = use(Locked)
  const toggle = (p: Profile, on: boolean) => link(servers, p, on, on ? `Added ${label} to ${p.name}` : `Took ${label} out of ${p.name}`)
  // The bar leaves with the selection; focus moves to Select all instead of the page.
  const done = () => {
    clear()
    document.querySelector<HTMLElement>('[data-select-all]')?.focus()
  }
  return (
    <div role="group" aria-label="Selected servers" data-bar className="bg-popover text-popover-foreground flex max-w-full items-center gap-1 rounded-xl border p-1 shadow-lg">
      <span className="px-2 text-sm whitespace-nowrap tabular-nums" data-selected>
        {servers.length} selected
      </span>
      <Separator orientation="vertical" />
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" disabled={locked || profiles.length === 0} aria-label="Profiles">
            <TagsIcon aria-hidden />
            <span className="max-sm:sr-only">Profiles</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="center" side="top" className="min-w-40">
          {profiles.map((p) => {
            const tagged = servers.filter((s) => s.profiles.includes(p.id)).length
            return (
              <DropdownMenuCheckboxItem
                key={p.id}
                checked={tagged === servers.length || (tagged > 0 && 'indeterminate')}
                onCheckedChange={() => void toggle(p, tagged < servers.length)}
                onSelect={(e) => e.preventDefault()}
              >
                <span aria-hidden className="w-5 text-center">{p.icon}</span>
                <span className="truncate">{p.name}</span>
              </DropdownMenuCheckboxItem>
            )
          })}
        </DropdownMenuContent>
      </DropdownMenu>
      <Button variant="ghost" aria-label="Copy MCP JSON" onClick={() => void copyMCP(servers)}>
        <CopyIcon aria-hidden />
            <span className="max-sm:sr-only">Copy MCP JSON</span>
      </Button>
      {/* Off rather than gone, so the bar keeps its width and nothing moves under the pointer. */}
      <Button
        variant="ghost"
        aria-label="Sign out"
        disabled={signedIn.length === 0}
        onClick={() => defer('signOut', signedIn.map((s) => s.id), named(signedIn))}
      >
        <LogOutIcon aria-hidden />
            <span className="max-sm:sr-only">Sign out</span>
      </Button>
      <Button
        variant="ghost"
        aria-label="Delete"
        disabled={locked}
        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
        onClick={() => {
          defer('remove', servers.map((s) => s.id), label)
          done()
        }}
      >
        <Trash2Icon aria-hidden />
            <span className="max-sm:sr-only">Delete</span>
      </Button>
      <Separator orientation="vertical" />
      <Button variant="ghost" size="icon" aria-label="Clear selection" onClick={done}>
        <XIcon aria-hidden />
      </Button>
    </div>
  )
}

/** A row's colour as one opaque value, for its sticky cells: muted/50 is mixed over the page. */
const rowBg =
  'h-(--row-height) [--row-bg:var(--background)] hover:[--row-bg:color-mix(in_oklab,var(--muted)_50%,var(--background))] has-aria-expanded:[--row-bg:color-mix(in_oklab,var(--muted)_50%,var(--background))] data-[state=selected]:[--row-bg:var(--muted)]'

/**
 * Marks the table's scroll container with which edges have columns behind them. For as long as the container
 * keeps its size, its scroll padding is as wide as the sticky cells on each side and --room is what they leave
 * between them. What takes focus is scrolled into that room: the browser's own focus scroll ignores the padding
 * for a control it already shows in part.
 */
function useEdges() {
  return useCallback((wrapper: HTMLDivElement | null) => {
    const box = wrapper?.querySelector<HTMLElement>('[data-slot="table-container"]')
    if (!box) return
    const mark = () => {
      box.toggleAttribute('data-scrolled-start', box.scrollLeft > 0)
      box.toggleAttribute('data-scrolled-end', box.scrollLeft + box.clientWidth < box.scrollWidth - 1)
    }
    const measure = () => {
      const head = box.querySelector('thead tr') as HTMLTableRowElement
      let start = 0
      let end = 0
      for (const cell of head.cells) {
        const style = getComputedStyle(cell)
        if (style.position !== 'sticky') continue
        if (style.left !== 'auto') start += cell.offsetWidth
        else end += cell.offsetWidth
      }
      box.style.scrollPaddingInline = `${start}px ${end}px`
      box.style.setProperty('--room', `${box.clientWidth - start - end}px`)
    }
    const reveal = (e: FocusEvent) => {
      const target = e.target as HTMLElement
      const cell = target.closest('td, th')
      if (cell && getComputedStyle(cell).position !== 'sticky') target.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    }
    mark()
    measure()
    box.addEventListener('scroll', mark, { passive: true })
    box.addEventListener('focusin', reveal)
    const resized = new ResizeObserver(() => {
      mark()
      measure()
    })
    resized.observe(box)
    return () => {
      box.removeEventListener('scroll', mark)
      box.removeEventListener('focusin', reveal)
      resized.disconnect()
    }
  }, [])
}

type Flex = ReturnType<typeof useTable<typeof features, Server>>['FlexRender']

/** A server row: one height whatever it shows, so a changing status never moves a neighbour. It can be dragged onto a profile. */
function Leaf({ row, Flex }: { row: TableRowModel<typeof features, Server>; Flex: Flex }) {
  const server = row.original
  const drag = useDraggable({ id: server.id, data: { server }, disabled: use(Locked) })
  return (
    <MotionRow
      {...useRowMotion()}
      // A dragged row dims where it was; motion owns the row's opacity.
      animate={{ opacity: drag.isDragging ? 0.4 : 1 }}
      ref={drag.ref}
      data-row={row.id}
      data-dragging={drag.isDragging || undefined}
      data-state={row.getIsSelected() ? 'selected' : undefined}
      className={rowBg}
    >
      {row.getAllCells().map((cell) => (
        <TableCell key={cell.id} className={`py-0 ${cellClass[cell.column.id]}`}>
          <Flex cell={cell} />
        </TableCell>
      ))}
    </MotionRow>
  )
}

/** The server's type, as its glyph and a short name. */
function TypeCell({ server }: { server: Server }) {
  const { Icon, short } = typeOf(server)
  return (
    <span data-type-cell className="text-muted-foreground inline-flex items-center gap-1.5 text-sm whitespace-nowrap">
      <Icon aria-hidden className="size-3.5 shrink-0" />
      {short}
    </span>
  )
}

/**
 * The server's profiles as pills, in the sidebar's order, on one line. More than fit scroll
 * sideways, so a row keeps its height however many profiles it is in. The list is never wider than the
 * room between the sticky cells, so focused it shows whole. An edge with pills hidden past it fades out; the
 * focus ring sits on a wrapper, outside the fade.
 */
function ProfilesCell({ server }: { server: Server }) {
  const tagged = use(Profiles).filter((p) => server.profiles.includes(p.id))
  if (tagged.length === 0)
    return (
      <span className="text-muted-foreground/60 text-sm">
        <span aria-hidden>—</span>
        <span className="sr-only">No profile</span>
      </span>
    )
  return (
    <div className="max-w-(--room) rounded-md has-focus-visible:ring-2 has-focus-visible:ring-ring/50">
      <ul
        ref={markMore}
        data-profiles
        aria-label={`Profiles of ${server.name}`}
        tabIndex={0}
        className={`flex [scrollbar-width:thin] gap-1 overflow-x-auto rounded-md py-1 outline-none ${fade}`}
      >
        {tagged.map((p) => (
          <li key={p.id} className="bg-muted text-foreground inline-flex h-6 shrink-0 items-center gap-1 rounded-full px-2 text-xs whitespace-nowrap">
            <span aria-hidden className="max-w-5 overflow-hidden whitespace-pre">{p.icon}</span>
            <span className="max-w-32 truncate">{p.name}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** Fades the edge of a list with more pills past it: the end, the start, or both. */
const fade =
  'data-more-end:[mask-image:linear-gradient(to_right,#000_calc(100%-1.5rem),#0000)] data-more-start:[mask-image:linear-gradient(to_left,#000_calc(100%-1.5rem),#0000)] data-more-start:data-more-end:[mask-image:linear-gradient(to_right,#0000,#000_1.5rem,#000_calc(100%-1.5rem),#0000)]'

/**
 * Marks a scrolling list with which edges have more past them, from when it mounts until it unmounts: as it
 * scrolls, as it or a pill resizes, and as pills come and go. Marks are read after layout, in the resize
 * observer's callback (it reports every target once when first observed, and a pill again when it leaves) or on
 * scroll, never while React commits, which would force a layout per list as a long view mounts.
 */
function markMore(list: HTMLElement | null) {
  if (!list) return
  const mark = () => {
    list.toggleAttribute('data-more-start', list.scrollLeft > 0)
    list.toggleAttribute('data-more-end', list.scrollLeft + list.clientWidth < list.scrollWidth - 1)
  }
  const resized = new ResizeObserver(mark)
  const observe = () => {
    for (const item of list.children) resized.observe(item)
  }
  const changed = new MutationObserver(observe)
  resized.observe(list)
  changed.observe(list, { childList: true })
  observe()
  list.addEventListener('scroll', mark, { passive: true })
  return () => {
    list.removeEventListener('scroll', mark)
    changed.disconnect()
    resized.disconnect()
  }
}

/** The server's icon, else its site's icon, else its type's glyph, then its name over where it points. */
function NameCell({ server }: { server: Server }) {
  const { Icon, label } = typeOf(server)
  // An icon that fails to load shows the type's glyph instead, until it changes.
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [server.favicon])
  return (
    <div className="flex min-w-0 items-center gap-3">
      <span role="img" aria-label={label} data-type className="text-muted-foreground shrink-0">
        {server.icon && server.icon !== 'auto' ? (
          <ProfileIcon profile={server} />
        ) : server.favicon && !broken ? (
          <span aria-hidden className="bg-muted grid size-8 place-items-center overflow-hidden rounded-lg">
            <img data-favicon src={server.favicon} alt="" width={20} height={20} className="size-5 object-contain" onError={() => setBroken(true)} />
          </span>
        ) : (
          <span aria-hidden className="bg-muted grid size-8 place-items-center rounded-lg">
            <Icon className="size-4" />
          </span>
        )}
      </span>
      <div className="min-w-0">
        <div className="font-name truncate font-medium">{server.name}</div>
        <div data-source className="text-muted-foreground truncate text-xs">{source(server)}</div>
      </div>
    </div>
  )
}

function RowActions({ server }: { server: Server }) {
  const profiles = use(Profiles)
  const locked = use(Locked)
  const shown = useShown(server)
  const focus = useFocusAfterLeaving('[aria-label^="Actions for "]', '[data-select-all]')
  const toggle = (p: Profile, on: boolean) => link([server], p, on, on ? `Added ${server.name} to ${p.name}` : `Took ${server.name} out of ${p.name}`)
  return (
    <div className="flex items-center justify-end">
      <span className="hidden sm:contents">
        <CopyButton text={server.endpoint} what={`${server.name} URL`} />
      </span>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${server.name}`}>
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44" onCloseAutoFocus={focus.onCloseAutoFocus}>
          <DropdownMenuItem className="sm:hidden" onSelect={() => void copyText(server.endpoint, `${server.name} URL`)} disabled={!server.endpoint}>
            <CopyIcon aria-hidden /> Copy URL
          </DropdownMenuItem>
          <DropdownMenuItem disabled={locked} onSelect={() => serverDialog.open({ server: server.id, profiles: server.profiles })}>
            <PencilIcon aria-hidden /> Edit…
          </DropdownMenuItem>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger disabled={locked || profiles.length === 0}>
              <TagsIcon aria-hidden /> Profiles
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="min-w-40">
              {profiles.map((p) => (
                <DropdownMenuCheckboxItem
                  key={p.id}
                  checked={server.profiles.includes(p.id)}
                  onCheckedChange={(on) => void toggle(p, on === true)}
                  onSelect={(e) => e.preventDefault()}
                >
                  <span aria-hidden className="w-5 text-center">{p.icon}</span>
                  <span className="truncate">{p.name}</span>
                </DropdownMenuCheckboxItem>
              ))}
            </DropdownMenuSubContent>
          </DropdownMenuSub>
          <DropdownMenuItem disabled={locked} onSelect={() => duplicate(server)}>
            <CopyPlusIcon aria-hidden /> Duplicate
          </DropdownMenuItem>
          {shown === 'signedIn' && (
            <DropdownMenuItem onSelect={() => defer('signOut', [server.id], server.name)}>
              <LogOutIcon aria-hidden /> Sign out
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant="destructive"
            disabled={locked}
            onSelect={() => {
              focus.leave(document.querySelector(`[data-row="${server.id}"]`))
              defer('remove', [server.id], server.name)
            }}
          >
            <Trash2Icon aria-hidden /> Delete
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
