import { createContext, startTransition, use, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode, type RefObject } from 'react'
import { motion } from 'motion/react'
import { DragDropProvider, DragOverlay, useDraggable, useDroppable } from '@dnd-kit/react'
import { Accessibility, PointerSensor } from '@dnd-kit/dom'
import {
  columnGroupingFeature,
  createColumnHelper,
  createGroupedRowModel,
  createSortedRowModel,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  tableFeatures,
  useTable,
  type Row as TableRowModel,
  type SortingState,
} from '@tanstack/react-table'
import {
  ArrowDownIcon,
  ArrowRightIcon,
  ArrowUpIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CopyIcon,
  CopyPlusIcon,
  FolderIcon,
  GlobeIcon,
  ListTreeIcon,
  LogOutIcon,
  MoreHorizontalIcon,
  PencilIcon,
  PlusIcon,
  SmileIcon,
  Trash2Icon,
} from 'lucide-react'

import { isFallback, type Profile, type Server, type Status } from '@/api'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { profileDialog, serverDialog } from '@/dialogs'
import { copyText, CopyButton, ProfileIcon, profileName, shownOf, source, StatusCell, useCopyAll, useShown } from '@/shared'
import { defer, duplicate, isDeleting, isRemoving, move, usePending } from '@/store'

type Row = Server
export type Grouping = 'profile' | 'none'
const GROUPINGS: Record<Grouping, string> = { profile: 'Profile', none: 'None' }

export const PAGE_SIZE = 20

/**
 * Rows glide to a new place and fade in, with App's MotionConfig transition. A leaving row goes
 * in the same frame the rest start moving: one fading in place would hold them back, and one
 * lifted out of the table reflows its cells.
 */
const MotionRow = motion.create(TableRow)
const rowMotion = { layout: 'position', animate: { opacity: 1 } } as const
/** Rows on the first screen are simply there; only rows that arrive later fade in. */
const Arriving = createContext(false)
const useRowMotion = () => ({ ...rowMotion, initial: use(Arriving) ? { opacity: 0 } : false })

function Arrivals({ children }: { children: ReactNode }) {
  const [later, setLater] = useState(false)
  useEffect(() => startTransition(() => setLater(true)), [])
  return <Arriving value={later}>{children}</Arriving>
}

const features = tableFeatures({
  columnGroupingFeature,
  rowSortingFeature,
  groupedRowModel: createGroupedRowModel(),
  sortedRowModel: createSortedRowModel(),
  sortFns: { alphanumeric: sortFn_alphanumeric, basic: sortFn_basic },
})
const helper = createColumnHelper<typeof features, Row>()

/** Needs action first, then what cannot be used, then what is ready. */
const statusRank = { signedOut: 0, unavailable: 1, signedIn: 2, available: 2 }

/** The same three columns in either grouping, so no cell moves sideways when it changes. */
const columnsFor = (grouping: Grouping, profiles: Profile[]) =>
  helper.columns([
    helper.accessor((r) => r.id, { id: 'server' }),
    helper.accessor((r) => r.profile, { id: 'profile' }),
    helper.accessor((r) => r.name, {
      id: 'name',
      header: 'Name',
      sortFn: 'alphanumeric',
      cell: ({ row: { original: r } }) => <NameCell server={r} profile={grouping === 'none' ? profiles.find((p) => p.id === r.profile) : undefined} />,
    }),
    helper.accessor((r) => statusRank[shownOf(r)], {
      id: 'status',
      header: 'Status',
      sortFn: 'basic',
      cell: ({ row: { original: r } }) => <StatusCell server={r} />,
    }),
    helper.display({
      id: 'actions',
      cell: ({ row }) => <RowActions server={row.original} profiles={profiles} />,
    }),
  ])

const SHOWN = ['name', 'status', 'actions']
const cellClass: Record<string, string> = {
  name: 'min-w-0',
  status: 'w-28 sm:w-36',
  // Room for the grouping and table menus; on a phone a row shows its menu alone.
  actions: 'w-24 text-right sm:w-40',
}

export function Grid({ status, grouping, setGrouping }: { status: Status; grouping: Grouping; setGrouping: (g: Grouping) => void }) {
  const pending = usePending()
  const profiles = useMemo(() => status.profiles.filter((p) => !isDeleting(pending, p.id)), [status, pending])
  const fallback = profiles.find(isFallback)
  const data = useMemo(
    () =>
      status.servers
        .filter((s) => !isRemoving(pending, s.id))
        // A server whose profile waits to be deleted shows where it will land.
        .map((s) => (isDeleting(pending, s.profile) && fallback ? { ...s, profile: fallback.id } : s)),
    [status, pending, fallback],
  )
  const [sorting, setSortingState] = useState<SortingState>([{ id: 'name', desc: false }])
  // Each group pages on its own; a new sort starts every group on its first page.
  const [pages, setPages] = useState<Record<string, number>>({})
  const columns = useMemo(() => columnsFor(grouping, profiles), [grouping, profiles])
  const table = useTable({
    features,
    columns,
    data,
    getRowId: (r) => r.id,
    state: { grouping: grouping === 'none' ? [] : [grouping], sorting },
    onSortingChange: (next) => {
      setSortingState(next)
      setPages({})
    },
    enableSortingRemoval: false,
    groupedColumnMode: false,
  })
  const rows = table.getRowModel().rows
  const span = SHOWN.length
  const leaf = (row: TableRowModel<typeof features, Row>) => <Leaf key={row.id} row={row} Flex={table.FlexRender} draggable={grouping === 'profile'} />

  /** One group's rows, a page at a time; the group keeps its height while it pages. */
  const paged = (key: string, name: string, members: TableRowModel<typeof features, Row>[]) => {
    if (members.length <= PAGE_SIZE) return members.map(leaf)
    const last = Math.ceil(members.length / PAGE_SIZE) - 1
    const page = Math.min(pages[key] ?? 0, last)
    const shown = members.slice(page * PAGE_SIZE, (page + 1) * PAGE_SIZE)
    const go = (to: number) => setPages((p) => ({ ...p, [key]: to }))
    return [
      ...shown.map(leaf),
      <tr key={`pad:${key}`} aria-hidden className="h-0" style={{ height: `calc(${PAGE_SIZE - shown.length} * var(--row-height))` }} />,
      <Pager key={`pg:${key}`} name={name} span={span} page={page} last={last} total={members.length} go={go} />,
    ]
  }

  // One flat, keyed list: a row that changes group keeps its element and glides there.
  const body =
    grouping === 'profile'
      ? // Profile groups follow the profile list, so an empty profile still shows. Servers with no profile come first, without a header.
        profiles.flatMap((profile) => {
          const members = rows.find((r) => r.groupingValue === profile.id)?.subRows ?? []
          if (isFallback(profile)) return paged(profile.id, profileName(profile), members)
          return [
            <ProfileHeader key={`p:${profile.id}`} profile={profile} empty={!members.length} span={span} />,
            ...(members.length ? paged(profile.id, profile.name, members) : [<EmptyProfile key={`e:${profile.id}`} profile={profile} span={span} />]),
          ]
        })
      : paged('all', 'all', rows)

  const [drag, setDrag] = useState<Drag>(idle)
  return (
    <DragDropProvider
      // Pointer only, and rows stay rows: the keyboard and screen-reader path is Move to in the row's menu.
      sensors={[PointerSensor]}
      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}
      onDragStart={({ operation }) => setDrag({ server: operation.source?.data.server as Server })}
      onDragOver={({ operation }) => setDrag((d) => ({ ...d, over: operation.target?.data.profile as string | undefined }))}
      onDragEnd={({ operation, canceled }) => {
        setDrag(idle)
        const server = operation.source?.data.server as Server | undefined
        const to = profiles.find((p) => p.id === operation.target?.data.profile)
        if (!canceled && server && to && to.id !== server.profile) move(server, to)
      }}
    >
    <Dragging value={drag}>
    <div className="overflow-hidden rounded-xl border [--row-height:3.5rem]" data-grouping={grouping}>
      {/* Borders sit on cells, not collapsed between rows, so every row starts on a whole pixel. */}
      <Table className="table-fixed border-separate border-spacing-0 [&_td]:border-b [&_th]:border-b [&_tbody>tr:last-child>td]:border-b-0">
        <TableHeader>
          <HeadRow profile={fallback?.id}>
            {table
              .getHeaderGroups()[0]!
              .headers.filter((h) => SHOWN.includes(h.column.id))
              .map((h) => {
                const sorted = h.column.getIsSorted()
                return (
                  <TableHead
                    key={h.id}
                    className={cellClass[h.column.id]}
                    aria-sort={h.column.getCanSort() ? (sorted === 'desc' ? 'descending' : sorted ? 'ascending' : 'none') : undefined}
                  >
                    {h.column.id === 'actions' ? (
                      <div className="flex items-center justify-end">
                        <GroupMenu grouping={grouping} setGrouping={setGrouping} />
                        <TableMenu />
                      </div>
                    ) : (
                      <Button variant="ghost" size="sm" className="-ml-1 text-muted-foreground" onClick={h.column.getToggleSortingHandler()}>
                        <table.FlexRender header={h} />
                        {sorted === 'desc' ? <ArrowDownIcon aria-hidden /> : sorted ? <ArrowUpIcon aria-hidden /> : <span aria-hidden className="size-3.5" />}
                      </Button>
                    )}
                  </TableHead>
                )
              })}
          </HeadRow>
        </TableHeader>
        <TableBody>
          <Arrivals>{body}</Arrivals>
          {body.length === 0 && (
            <TableRow className="hover:bg-transparent">
              <TableCell colSpan={span} className="text-muted-foreground py-8 text-center">
                No servers
              </TableCell>
            </TableRow>
          )}
        </TableBody>
      </Table>
    </div>
    </Dragging>
    <DragOverlay dropAnimation={null}>{(source) => <Lifted server={source.data.server as Server} />}</DragOverlay>
    </DragDropProvider>
  )
}

/** The row as it follows the pointer: the server's name on a raised card. */
function Lifted({ server }: { server: Server }) {
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <div data-lifted className="bg-popover text-popover-foreground flex h-11 w-60 items-center gap-2 rounded-lg border px-3 shadow-lg">
      <Icon aria-hidden className="text-muted-foreground size-3.5 shrink-0" />
      <span className="font-name truncate font-medium">{server.name}</span>
    </div>
  )
}

/** The server being dragged and the profile it is over; one state for the grid, not a subscription per row. */
type Drag = { server?: Server; over?: string }
const idle: Drag = {}
const Dragging = createContext<Drag>(idle)

/** Whether a drag is over this profile from another, so the whole group lights up as one target. */
function useDropOver(profile: string | undefined) {
  const { server, over } = use(Dragging)
  return profile !== undefined && server !== undefined && over === profile && server.profile !== profile
}

function GroupMenu({ grouping, setGrouping }: { grouping: Grouping; setGrouping: (g: Grouping) => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="sm" className="text-muted-foreground" aria-label={`Group by ${GROUPINGS[grouping]}`}>
          <ListTreeIcon aria-hidden />
          {/* As wide as the longest choice, so nothing in the header moves when it changes. */}
          <span className="w-11 text-left max-sm:hidden">{GROUPINGS[grouping]}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-36">
        {/* A regroup can rebuild most rows; it renders in slices so no frame waits on it. */}
        <DropdownMenuRadioGroup value={grouping} onValueChange={(v) => startTransition(() => setGrouping(v as Grouping))}>
          {Object.entries(GROUPINGS).map(([value, name]) => (
            <DropdownMenuRadioItem key={value} value={value}>
              {name}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function TableMenu() {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon" aria-label="More">
          <MoreHorizontalIcon aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-44">
        <DropdownMenuItem onSelect={() => profileDialog.open({})}>
          <PlusIcon aria-hidden /> New profile
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

type Flex = ReturnType<typeof useTable<typeof features, Row>>['FlexRender']

/**
 * A server row: one height whatever it shows, so a changing status never moves a neighbour.
 * Grouped by profile it can be dragged onto another group, and is a target in its own.
 */
function Leaf({ row, Flex, draggable }: { row: TableRowModel<typeof features, Row>; Flex: Flex; draggable: boolean }) {
  const server = row.original
  const drag = useDraggable({ id: server.id, data: { server }, disabled: !draggable })
  const drop = useDroppable({ id: `row:${server.id}`, data: { profile: server.profile }, disabled: !draggable })
  const over = useDropOver(server.profile)
  const lifted = use(Dragging).server?.id === server.id
  return (
    <MotionRow
      {...useRowMotion()}
      ref={(el: HTMLTableRowElement | null) => {
        drag.ref(el)
        drop.ref(el)
      }}
      data-row={row.id}
      data-dragging={lifted || undefined}
      data-over={over || undefined}
      className="h-(--row-height) data-dragging:opacity-40 data-over:bg-accent"
    >
      {row
        .getAllCells()
        .filter((cell) => SHOWN.includes(cell.column.id))
        .map((cell) => (
          <TableCell key={cell.id} className={`py-0 ${cellClass[cell.column.id]}`}>
            <Flex cell={cell} />
          </TableCell>
        ))}
    </MotionRow>
  )
}

function NameCell({ server, profile }: { server: Server; profile?: Profile }) {
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <div className="min-w-0">
      <div className="font-name truncate font-medium">{server.name}</div>
      <div className="text-muted-foreground flex min-w-0 items-center gap-1.5 text-xs">
        <Icon aria-label={server.dir ? 'Skills folder' : 'Remote'} className="size-3 shrink-0" />
        <span className="truncate">
          {profile && !isFallback(profile) && `${profile.name} · `}
          {source(server)}
        </span>
      </div>
    </div>
  )
}

function Pager({ name, span, page, last, total, go }: { name: string; span: number; page: number; last: number; total: number; go: (page: number) => void }) {
  const first = page * PAGE_SIZE + 1
  const end = Math.min(total, (page + 1) * PAGE_SIZE)
  const previous = useRef<HTMLButtonElement>(null)
  const next = useRef<HTMLButtonElement>(null)
  // A focused button that turns disabled drops focus to the page, so the other one takes it
  // once the new page is drawn and that one is enabled.
  const handoff = useRef<RefObject<HTMLButtonElement | null>>(null)
  useLayoutEffect(() => {
    handoff.current?.current?.focus()
    handoff.current = null
  }, [page])
  const turn = (to: number) => (e: MouseEvent<HTMLButtonElement>) => {
    if (document.activeElement === e.currentTarget) handoff.current = to === 0 ? next : to === last ? previous : null
    go(to)
  }
  return (
    <MotionRow {...useRowMotion()} className="hover:bg-transparent" data-pager={name}>
      <TableCell colSpan={span} className="py-1">
        <div className="text-muted-foreground flex items-center justify-end gap-1 text-xs tabular-nums">
          <span className="mr-2">
            {first}–{end} of {total}
          </span>
          <Button variant="ghost" size="icon" ref={previous} aria-label="Previous page" disabled={page === 0} onClick={turn(page - 1)}>
            <ChevronLeftIcon aria-hidden />
          </Button>
          <Button variant="ghost" size="icon" ref={next} aria-label="Next page" disabled={page === last} onClick={turn(page + 1)}>
            <ChevronRightIcon aria-hidden />
          </Button>
        </div>
      </TableCell>
    </MotionRow>
  )
}

function EmptyProfile({ profile, span }: { profile: Profile; span: number }) {
  const drop = useDroppable({ id: `empty:${profile.id}`, data: { profile: profile.id } })
  const over = useDropOver(profile.id)
  return (
    <MotionRow {...useRowMotion()} ref={drop.ref} className="hover:bg-transparent data-over:bg-accent" data-empty={profile.name} data-over={over || undefined}>
      <TableCell colSpan={span} className="text-muted-foreground pl-4">
        No servers ·
        <Button
          variant="link"
          className="px-1.5"
          onClick={() => serverDialog.open({ profile: profile.id })}
          aria-label={`Add server to ${profile.name}`}
        >
          Add server
        </Button>
      </TableCell>
    </MotionRow>
  )
}

/** The header row doubles as the target for No profile, whose servers sit right under it with no header of their own. */
function HeadRow({ profile, children }: { profile?: string; children: ReactNode }) {
  const drop = useDroppable({ id: 'head', data: { profile }, disabled: !profile })
  const over = useDropOver(profile)
  return (
    <TableRow ref={drop.ref} className="hover:bg-transparent data-over:bg-accent" data-over={over || undefined} data-empty="none">
      {children}
    </TableRow>
  )
}

function GroupRow({ span, children, name, profile }: { span: number; children: React.ReactNode; name: string; profile: string }) {
  const drop = useDroppable({ id: `group:${profile}`, data: { profile } })
  const over = useDropOver(profile)
  return (
    <MotionRow
      {...useRowMotion()}
      ref={drop.ref}
      className="bg-muted/40 hover:bg-muted/40 data-over:bg-accent h-14"
      data-group={name}
      data-over={over || undefined}
    >
      <TableCell colSpan={span} className="py-1.5">
        <div className="flex min-w-0 items-center gap-3">{children}</div>
      </TableCell>
    </MotionRow>
  )
}

function ProfileHeader({ profile, empty, span }: { profile: Profile; empty: boolean; span: number }) {
  const copy = useCopyAll(profile)
  return (
    <GroupRow span={span} name={profile.name} profile={profile.id}>
      <ProfileIcon profile={profile} />
      <div className="font-name min-w-0 flex-1 truncate font-medium">{profile.name}</div>
      {copy.isPending && <Spinner />}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${profile.name}`}>
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        {/* A dialog opened from the menu keeps focus; the trigger sits behind it. */}
        <DropdownMenuContent align="end" className="min-w-44" onCloseAutoFocus={(e) => profileDialog.isOpen() && e.preventDefault()}>
          <DropdownMenuItem onSelect={() => copy.mutate()} disabled={empty || copy.isPending}>
            <CopyIcon aria-hidden /> Copy all
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => profileDialog.open({ profile: profile.id })}>
            <PencilIcon aria-hidden /> Rename
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => profileDialog.open({ profile: profile.id, icon: true })}>
            <SmileIcon aria-hidden /> Icon
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => defer('deleteProfile', profile.id, profile.name)}>
            <Trash2Icon aria-hidden /> Delete
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </GroupRow>
  )
}

function RowActions({ server, profiles }: { server: Server; profiles: Profile[] }) {
  const shown = useShown(server)
  return (
    <div className="flex items-center justify-end">
      <span className="hidden sm:contents">
        <CopyButton text={server.endpoint} what={`${server.name} endpoint`} />
      </span>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${server.name}`}>
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44">
          <DropdownMenuItem
            className="sm:hidden"
            onSelect={() => void copyText(server.endpoint, `${server.name} endpoint`)}
            disabled={!server.endpoint}
          >
            <CopyIcon aria-hidden /> Copy endpoint
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => serverDialog.open({ server: server.id, profile: server.profile })}>
            <PencilIcon aria-hidden /> Edit
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => duplicate(server)}>
            <CopyPlusIcon aria-hidden /> Duplicate
          </DropdownMenuItem>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <ArrowRightIcon aria-hidden /> Move to
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="min-w-40">
              <DropdownMenuRadioGroup
                value={server.profile}
                onValueChange={(id) => {
                  const to = profiles.find((p) => p.id === id)
                  if (to && id !== server.profile) move(server, to)
                }}
              >
                {profiles.map((p) => (
                  <DropdownMenuRadioItem key={p.id} value={p.id} className={isFallback(p) ? 'text-muted-foreground' : undefined}>
                    {profileName(p)}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
          {shown === 'signedIn' && (
            <DropdownMenuItem onSelect={() => defer('signOut', server.id, server.name)}>
              <LogOutIcon aria-hidden /> Sign out
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => defer('remove', server.id, server.name)}>
            <Trash2Icon aria-hidden /> Remove
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
