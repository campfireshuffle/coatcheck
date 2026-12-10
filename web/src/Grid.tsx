import { createContext, startTransition, use, useEffect, useState, type ReactNode } from 'react'
import { motion } from 'motion/react'
import { useDraggable } from '@dnd-kit/react'
import {
  createColumnHelper,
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
  CopyIcon,
  CopyPlusIcon,
  FolderIcon,
  GlobeIcon,
  LogOutIcon,
  MoreHorizontalIcon,
  PencilIcon,
  TagsIcon,
  Trash2Icon,
} from 'lucide-react'

import { type Profile, type Server } from '@/api'
import { Button } from '@/components/ui/button'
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
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { serverDialog } from '@/dialogs'
import { copyText, CopyButton, shownOf, source, StatusCell, useShown } from '@/shared'
import { defer, duplicate, setProfiles } from '@/store'

/**
 * Rows glide to a new place and fade in, with App's MotionConfig transition. A leaving row goes
 * in the same frame the rest start moving, so nothing waits for it.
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
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  sortFns: { alphanumeric: sortFn_alphanumeric, basic: sortFn_basic },
})
const helper = createColumnHelper<typeof features, Server>()

/** Needs action first, then what cannot be used, then what is ready. */
const statusRank = { signedOut: 0, unavailable: 1, signedIn: 2, available: 2 }

/** Columns never change, so a new status never rebuilds a cell and closes its open menu. */
const columns = helper.columns([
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
      cell: ({ row: { original: r } }) => <StatusCell server={r} />,
    }),
    helper.display({
      id: 'actions',
      cell: ({ row }) => <RowActions server={row.original} />,
    }),
  ])

const Profiles = createContext<Profile[]>([])

const cellClass: Record<string, string> = {
  name: 'min-w-0',
  status: 'w-28 sm:w-36',
  actions: 'w-14 text-right sm:w-24',
}

/** The servers of the selected sidebar item, sorted by a column, in one list. */
export function Grid({ servers, profiles, empty }: { servers: Server[]; profiles: Profile[]; empty: ReactNode }) {
  const [sorting, setSorting] = useState<SortingState>([{ id: 'name', desc: false }])
  const table = useTable({
    features,
    columns,
    data: servers,
    getRowId: (r) => r.id,
    state: { sorting },
    onSortingChange: setSorting,
    enableSortingRemoval: false,
  })
  const rows = table.getRowModel().rows
  return (
    <Profiles value={profiles}>
    <div className="overflow-hidden rounded-xl border [--row-height:3.5rem]">
      {/* Borders sit on cells, not collapsed between rows, so every row starts on a whole pixel. */}
      <Table className="table-fixed border-separate border-spacing-0 [&_td]:border-b [&_th]:border-b [&_tbody>tr:last-child>td]:border-b-0">
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            {table.getHeaderGroups()[0]!.headers.map((h) => {
              const sorted = h.column.getIsSorted()
              return (
                <TableHead
                  key={h.id}
                  className={cellClass[h.column.id]}
                  aria-sort={h.column.getCanSort() ? (sorted === 'desc' ? 'descending' : sorted ? 'ascending' : 'none') : undefined}
                >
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
          <Arrivals>
            {rows.map((row) => (
              <Leaf key={row.id} row={row} Flex={table.FlexRender} />
            ))}
          </Arrivals>
          {rows.length === 0 && (
            <TableRow className="hover:bg-transparent">
              <TableCell colSpan={3} className="text-muted-foreground h-(--row-height) text-center">
                {empty}
              </TableCell>
            </TableRow>
          )}
        </TableBody>
      </Table>
    </div>
    </Profiles>
  )
}

/** The row as it follows the pointer: the server's name on a raised card. */
export function Lifted({ server }: { server: Server }) {
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <div data-lifted className="bg-popover text-popover-foreground flex h-11 w-60 items-center gap-2 rounded-lg border px-3 shadow-lg">
      <Icon aria-hidden className="text-muted-foreground size-3.5 shrink-0" />
      <span className="font-name truncate font-medium">{server.name}</span>
    </div>
  )
}

type Flex = ReturnType<typeof useTable<typeof features, Server>>['FlexRender']

/** A server row: one height whatever it shows, so a changing status never moves a neighbour. It can be dragged onto a profile. */
function Leaf({ row, Flex }: { row: TableRowModel<typeof features, Server>; Flex: Flex }) {
  const server = row.original
  const drag = useDraggable({ id: server.id, data: { server } })
  return (
    <MotionRow
      {...useRowMotion()}
      ref={drag.ref}
      data-row={row.id}
      data-dragging={drag.isDragging || undefined}
      className="h-(--row-height) data-dragging:opacity-40"
    >
      {row.getAllCells().map((cell) => (
        <TableCell key={cell.id} className={`py-0 ${cellClass[cell.column.id]}`}>
          <Flex cell={cell} />
        </TableCell>
      ))}
    </MotionRow>
  )
}

function NameCell({ server }: { server: Server }) {
  const Icon = server.dir ? FolderIcon : GlobeIcon
  return (
    <div className="min-w-0">
      <div className="font-name truncate font-medium">{server.name}</div>
      <div className="text-muted-foreground flex min-w-0 items-center gap-1.5 text-xs">
        <Icon aria-label={server.dir ? 'Skills folder' : 'Remote'} className="size-3 shrink-0" />
        <span className="truncate">{source(server)}</span>
      </div>
    </div>
  )
}

function RowActions({ server }: { server: Server }) {
  const profiles = use(Profiles)
  const shown = useShown(server)
  const toggle = (p: Profile, on: boolean) =>
    setProfiles(
      server,
      (profiles) => (on ? [...new Set([...profiles, p.id])] : profiles.filter((id) => id !== p.id)),
      on ? `Added ${server.name} to ${p.name}` : `Took ${server.name} out of ${p.name}`,
    )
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
        <DropdownMenuContent align="end" className="min-w-44">
          <DropdownMenuItem className="sm:hidden" onSelect={() => void copyText(server.endpoint, `${server.name} URL`)} disabled={!server.endpoint}>
            <CopyIcon aria-hidden /> Copy URL
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => serverDialog.open({ server: server.id, profiles: server.profiles })}>
            <PencilIcon aria-hidden /> Edit
          </DropdownMenuItem>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger disabled={profiles.length === 0}>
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
          <DropdownMenuItem onSelect={() => duplicate(server)}>
            <CopyPlusIcon aria-hidden /> Duplicate
          </DropdownMenuItem>
          {shown === 'signedIn' && (
            <DropdownMenuItem onSelect={() => defer('signOut', server.id, server.name)}>
              <LogOutIcon aria-hidden /> Sign out
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={() => defer('remove', server.id, server.name)}>
            <Trash2Icon aria-hidden /> Delete server
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
