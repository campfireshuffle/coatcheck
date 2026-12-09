import { createContext, startTransition, use, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode, type RefObject } from 'react'
import { motion } from 'motion/react'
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
  ArrowUpIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CopyIcon,
  FolderIcon,
  GlobeIcon,
  LogOutIcon,
  MoreHorizontalIcon,
  PencilIcon,
  PlusIcon,
  Trash2Icon,
} from 'lucide-react'

import { isFallback, type Membership, type Profile, type Server, type Status } from '@/api'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Spinner } from '@/components/ui/spinner'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { profileDialog, serverDialog } from '@/dialogs'
import { copyText, CopyButton, label, ProfileIcon, profileName, shownOf, source, StatusCell, useCopyAll, useShown } from '@/shared'
import { defer, isHidden, usePending } from '@/store'

/** A row is one membership: a server in a profile. */
type Row = { server: Server; membership: Membership }
export type Grouping = 'profile' | 'server' | 'none'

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

/**
 * The same three columns in every grouping, so no cell moves sideways when the grouping
 * changes. By server, the name column names the profile; otherwise the server.
 */
const columnsFor = (grouping: Grouping) =>
  helper.columns([
    helper.accessor((r) => r.server.id, { id: 'server' }),
    helper.accessor((r) => r.membership.id, { id: 'profile' }),
    helper.accessor((r) => (grouping === 'server' ? profileName(r.membership) : r.server.name), {
      id: 'name',
      header: 'Name',
      sortFn: 'alphanumeric',
      cell: ({ row: { original: r } }) => <NameCell row={r} grouping={grouping} />,
    }),
    helper.accessor((r) => statusRank[shownOf(r.membership)], {
      id: 'status',
      header: 'Status',
      sortFn: 'basic',
      cell: ({ row: { original: r } }) => <StatusCell server={r.server} membership={r.membership} />,
    }),
    helper.display({
      id: 'actions',
      header: () => <span className="sr-only">Actions</span>,
      cell: ({ row }) => <RowActions row={row.original} />,
    }),
  ])

const SHOWN = ['name', 'status', 'actions']
const cellClass: Record<string, string> = {
  name: 'min-w-0',
  status: 'w-28 sm:w-36',
  // A phone shows the menu alone; wider screens add the copy button.
  actions: 'w-14 text-right sm:w-24',
}

export function Grid({ status, grouping }: { status: Status; grouping: Grouping }) {
  const pending = usePending()
  const profiles = status.profiles.filter((p) => !isHidden(pending, p.id))
  const data = useMemo(
    () =>
      status.servers.flatMap((server) =>
        server.profiles.filter((m) => !isHidden(pending, m.id, server.id)).map((membership) => ({ server, membership })),
      ),
    [status, pending],
  )
  const [sorting, setSortingState] = useState<SortingState>([{ id: 'name', desc: false }])
  // Each group pages on its own; a new sort starts every group on its first page.
  const [pages, setPages] = useState<Record<string, number>>({})
  const columns = useMemo(() => columnsFor(grouping), [grouping])
  const table = useTable({
    features,
    columns,
    data,
    getRowId: (r) => `${r.server.id}/${r.membership.id}`,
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
  const leaf = (row: TableRowModel<typeof features, Row>) => <Leaf key={row.id} row={row} Flex={table.FlexRender} />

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
      : grouping === 'server'
        ? // Server groups keep the servers' own order, whatever the sort.
          status.servers.flatMap((server) => {
            const group = rows.find((r) => r.groupingValue === server.id)
            if (!group) return []
            return [<ServerHeader key={`s:${server.id}`} server={server} span={span} />, ...paged(server.id, server.name, group.subRows)]
          })
        : paged('all', 'all', rows)

  return (
    <div className="overflow-hidden rounded-xl border [--row-height:3.5rem]" data-grouping={grouping}>
      {/* Borders sit on cells, not collapsed between rows, so every row starts on a whole pixel. */}
      <Table className="table-fixed border-separate border-spacing-0 [&_td]:border-b [&_th]:border-b [&_tbody>tr:last-child>td]:border-b-0">
        <TableHeader>
          <TableRow className="hover:bg-transparent">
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
                      <table.FlexRender header={h} />
                    ) : (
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
  )
}

type Flex = ReturnType<typeof useTable<typeof features, Row>>['FlexRender']

/** A membership row: one height whatever it shows, so a changing status never moves a neighbour. */
function Leaf({ row, Flex }: { row: TableRowModel<typeof features, Row>; Flex: Flex }) {
  return (
    <MotionRow {...useRowMotion()} data-row={row.id} className="h-(--row-height)">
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

function NameCell({ row: { server, membership }, grouping }: { row: Row; grouping: Grouping }) {
  if (grouping === 'server')
    return (
      <div className="font-name truncate font-medium">{profileName(membership)}</div>
    )
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <div className="min-w-0">
      <div className="font-name truncate font-medium">{server.name}</div>
      <div className="text-muted-foreground flex min-w-0 items-center gap-1.5 text-xs">
        <Icon aria-label={server.dir ? 'Skills folder' : 'Remote'} className="size-3 shrink-0" />
        <span className="truncate">
          {grouping === 'none' && !isFallback(membership) && `${membership.name} · `}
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
  return (
    <MotionRow {...useRowMotion()} className="hover:bg-transparent" data-empty={profile.name}>
      <TableCell colSpan={span} className="text-muted-foreground pl-4">
        No servers ·
        <Button
          variant="link"
          className="px-1.5"
          onClick={() => serverDialog.open({ profiles: [profile.id] })}
          aria-label={`Add server to ${profile.name}`}
        >
          Add server
        </Button>
      </TableCell>
    </MotionRow>
  )
}

function GroupRow({ span, children, name }: { span: number; children: React.ReactNode; name: string }) {
  return (
    <MotionRow {...useRowMotion()} className="bg-muted/40 hover:bg-muted/40 h-14" data-group={name}>
      <TableCell colSpan={span} className="py-1.5">
        <div className="flex min-w-0 items-center gap-3">{children}</div>
      </TableCell>
    </MotionRow>
  )
}

function ProfileHeader({ profile, empty, span }: { profile: Profile; empty: boolean; span: number }) {
  const copy = useCopyAll(profile)
  return (
    <GroupRow span={span} name={profile.name}>
      <ProfileIcon profile={profile} />
      <div className="font-name min-w-0 flex-1 truncate font-medium">{profile.name}</div>
      {!empty && (
        <Button
          variant="ghost"
          size="sm"
          aria-label={`Copy all ${profile.name} endpoints`}
          onClick={() => copy.mutate()}
          disabled={copy.isPending}
        >
          {copy.isPending ? <Spinner /> : <CopyIcon aria-hidden />}
          <span className="hidden sm:inline">Copy all</span>
        </Button>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${profile.name}`}>
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44">
          <DropdownMenuItem onSelect={() => serverDialog.open({ profiles: [profile.id] })}>
            <PlusIcon aria-hidden /> Add server
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => profileDialog.open({ profile: profile.id })}>
            <PencilIcon aria-hidden /> Edit
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => defer('deleteProfile', { profile: profile.id, label: profile.name })}>
            <Trash2Icon aria-hidden /> Delete
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </GroupRow>
  )
}

function ServerHeader({ server, span }: { server: Server; span: number }) {
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <GroupRow span={span} name={server.name}>
      <span className="bg-muted text-muted-foreground grid size-8 shrink-0 place-items-center rounded-lg">
        <Icon aria-label={server.dir ? 'Skills folder' : 'Remote'} className="size-4" />
      </span>
      <div className="min-w-0 flex-1">
        <div className="font-name truncate font-medium">{server.name}</div>
        <div className="text-muted-foreground truncate text-xs">{source(server)}</div>
      </div>
      <Button
        variant="ghost"
        size="icon"
        aria-label={`Edit ${server.name}`}
        onClick={() => serverDialog.open({ server: server.id, profiles: server.profiles.map((p) => p.id) })}
      >
        <PencilIcon aria-hidden />
      </Button>
    </GroupRow>
  )
}

function RowActions({ row: { server, membership } }: { row: Row }) {
  const shown = useShown(server, membership)
  const name = label(server, membership)
  const target = { profile: membership.id, server: server.id, label: name }
  return (
    <div className="flex items-center justify-end">
      <span className="hidden sm:contents">
        <CopyButton text={membership.endpoint} what={`${name} endpoint`} />
      </span>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${name}`}>
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-44">
          <DropdownMenuItem
            className="sm:hidden"
            onSelect={() => void copyText(membership.endpoint, `${name} endpoint`)}
            disabled={!membership.endpoint}
          >
            <CopyIcon aria-hidden /> Copy endpoint
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => serverDialog.open({ server: server.id, profiles: server.profiles.map((p) => p.id) })}>
            <PencilIcon aria-hidden /> Edit
          </DropdownMenuItem>
          {shown === 'signedIn' && (
            <DropdownMenuItem onSelect={() => defer('signOut', target)}>
              <LogOutIcon aria-hidden /> Sign out
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => defer('leave', target)}>
            <Trash2Icon aria-hidden /> Remove
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
