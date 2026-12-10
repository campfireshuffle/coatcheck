import { Component, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { CopyIcon, FileWarningIcon, MoreHorizontalIcon, PlusIcon, TriangleAlertIcon, UnplugIcon } from 'lucide-react'
import { AnimatePresence, motion, MotionConfig, useReducedMotion } from 'motion/react'
import { Modifier, type DragOperation } from '@dnd-kit/abstract'
import { DragDropProvider, DragOverlay } from '@dnd-kit/react'
import { type RowSelectionState } from '@tanstack/react-table'
import { usePanelRef } from 'react-resizable-panels'
import { Accessibility, PointerSensor } from '@dnd-kit/dom'

import { api, ApiError, type Server, type Status } from '@/api'
import { AppSidebar, type Drag, type Selection } from '@/AppSidebar'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from '@/components/ui/resizable'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import { Skeleton } from '@/components/ui/skeleton'
import { serverDialog } from '@/dialogs'
import { Grid, Lifted, SelectionBar } from '@/Grid'
import { useIsMobile } from '@/hooks/use-mobile'
import { ProfileDialog } from '@/ProfileDialog'
import { ServerDialog } from '@/ServerDialog'
import { SettingsDialog } from '@/SettingsDialog'
import { copyMCP, Locked } from '@/shared'
import { isDeleting, isRemoving, refreshStatus, tag, usePending } from '@/store'

const ease = { duration: 0.2, ease: [0.23, 1, 0.32, 1] } as const
/**
 * A change can land late in a frame; a move timed from that instant would already be under way
 * when the frame paints. Holding moves for one frame paints the first frame exactly where rows were.
 */
const transition = { ...ease, layout: { ...ease, delay: 1 / 60 } }

export default function App() {
  const status = useQuery({ queryKey: ['status'], queryFn: api.status, refetchInterval: 5000 })
  // A failed read never shows cached rows: they may be stale or gone.
  const data = status.isError ? undefined : status.data
  const reduced = useReducedMotion()
  return (
    <MotionConfig reducedMotion="user" transition={reduced ? { duration: 0 } : transition}>
      {data ? (
        <Workspace status={data} />
      ) : (
        <main className="flex min-h-svh w-full flex-col gap-3 p-6">
          {status.isError ? <Offline error={status.error} retrying={status.isFetching} /> : <Loading />}
        </main>
      )}
      {data && <ServerDialog status={data} />}
      {data && <ProfileDialog status={data} />}
      {data && <SettingsDialog status={data} />}
    </MotionConfig>
  )
}

/** Whether ⌥ was down at the last pointer event: a drop with it moves instead of adding. */
function useAltKey() {
  const alt = useRef(false)
  useEffect(() => {
    const track = (e: PointerEvent | KeyboardEvent) => (alt.current = e.altKey)
    for (const type of ['pointermove', 'keydown', 'keyup'] as const) window.addEventListener(type, track, true)
    return () => {
      for (const type of ['pointermove', 'keydown', 'keyup'] as const) window.removeEventListener(type, track, true)
    }
  }, [])
  return alt
}

/**
 * The lifted card is narrower than its row. Without this it sits at the row's left edge plus the pointer's
 * movement, so a row grabbed far from that edge drags a card the pointer has left. This holds the card's
 * left edge just behind the pointer, its middle level with it.
 */
class FollowPointer extends Modifier {
  apply({ transform, position, shape }: DragOperation) {
    if (!shape) return transform
    const { left, top } = shape.initial.boundingRectangle
    return { x: transform.x + position.initial.x - left - 24, y: transform.y + position.initial.y - top - 22 }
  }
}

/** Pointer drags start from a mouse or pen only: on touch, rows are selected and changed from the action bar. */
const sensors = [
  PointerSensor.configure({
    preventActivation: (event, source) => event.pointerType === 'touch' || PointerSensor.defaults.preventActivation!(event, source),
  }),
]

/** The sidebar's width in pixels, as last dragged: a window of another width shows it as wide. */
const widthKey = 'coatcheck-sidebar'

/**
 * Sidebar | list. On a desktop the two sit in resizable panels; the sidebar keeps its dragged width
 * across visits and hides for the visit, by the trigger or a drag to its edge. On a phone it is a sheet.
 */
function Shell({ sidebar, children }: { sidebar: ReactNode; children: ReactNode }) {
  const isMobile = useIsMobile()
  const panel = usePanelRef()
  const [open, setOpen] = useState(true)
  const [width] = useState(() => Number(localStorage.getItem(widthKey)) || 256)
  return (
    <SidebarProvider open={open} onOpenChange={(show) => (show ? panel.current?.expand() : panel.current?.collapse())}>
      {isMobile ? (
        <>
          {sidebar}
          {children}
        </>
      ) : (
        <ResizablePanelGroup
          orientation="horizontal"
          className="h-svh"
          onLayoutChanged={(_, { isUserInteraction }) => {
            const px = Math.round(panel.current?.getSize().inPixels ?? 0)
            if (isUserInteraction && px > 0) localStorage.setItem(widthKey, String(px))
          }}
        >
          <ResizablePanel id="sidebar" panelRef={panel} collapsible minSize="12rem" maxSize="24rem" defaultSize={`${width}px`} groupResizeBehavior="preserve-pixel-size" onResize={(size) => setOpen(size.inPixels > 0)}
            // A hidden sidebar takes no focus and draws nothing past its edge.
            inert={!open}
            className="overflow-hidden"
          >
            {sidebar}
          </ResizablePanel>
          <ResizableHandle />
          <ResizablePanel id="list" className="min-w-0">
            {children}
          </ResizablePanel>
        </ResizablePanelGroup>
      )}
    </SidebarProvider>
  )
}

function Workspace({ status }: { status: Status }) {
  const [selected, setSelected] = useState<Selection>('all')
  // Rows picked for the action bar; a new sidebar choice starts with none.
  const [picked, setPicked] = useState<RowSelectionState>({})
  const pending = usePending()
  const profiles = useMemo(() => status.profiles.filter((p) => !isDeleting(pending, p.id)), [status, pending])
  const known = useMemo(() => new Set(profiles.map((p) => p.id)), [profiles])
  const servers = useMemo(
    () =>
      status.servers
        .filter((s) => !isRemoving(pending, s.id))
        // A profile waiting to be deleted is already gone from its servers.
        .map((s) => ({ ...s, profiles: s.profiles.filter((id) => known.has(id)) })),
    [status, pending, known],
  )
  const profile = profiles.find((p) => p.id === selected)
  const shown = selected === 'all' || (selected !== 'none' && !profile) ? 'all' : selected
  const listed = useMemo(
    () => servers.filter((s) => (shown === 'all' ? true : shown === 'none' ? s.profiles.length === 0 : s.profiles.includes(shown))),
    [servers, shown],
  )
  const title = shown === 'all' ? 'All servers' : shown === 'none' ? 'No profile' : profile!.name
  const chosen = useMemo(() => listed.filter((s) => picked[s.id]), [listed, picked])
  const [drag, setDrag] = useState<Drag>({})
  const alt = useAltKey()
  const locked = status.configError !== ''

  return (
    <DragDropProvider
      // Pointer only, and rows stay rows: the keyboard path is Profiles in the row's menu or the action bar.
      sensors={sensors}
      modifiers={[FollowPointer]}
      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}
      // A selected row carries the whole selection with it, itself first.
      onDragStart={({ operation }) => {
        const server = operation.source?.data.server as Server
        setDrag({ servers: picked[server.id] ? [...chosen].sort((a, b) => Number(b.id === server.id) - Number(a.id === server.id)) : [server] })
      }}
      onDragOver={({ operation }) => setDrag((d) => ({ ...d, over: operation.target?.data.profile as string | undefined }))}
      onDragEnd={({ operation, canceled }) => {
        setDrag({})
        const to = profiles.find((p) => p.id === operation.target?.data.profile)
        if (canceled || !drag.servers || !to) return
        const from = alt.current ? profile : undefined
        const changed = drag.servers.filter((s) => !s.profiles.includes(to.id) || (from && from.id !== to.id))
        if (changed.length > 0) void tag(changed, to, from)
      }}
    >
      <Locked value={locked}>
      <Shell
        sidebar={
          <AppSidebar
            servers={servers}
            profiles={profiles}
            selected={shown}
            select={(s) => {
              setSelected(s)
              setPicked({})
            }}
            drag={drag}
          />
        }
      >
      <SidebarInset className="h-svh min-w-0 overflow-y-auto">
        <header className="flex h-14 shrink-0 items-center gap-2 px-3 md:px-6">
          <SidebarTrigger />
          <h1 className="font-name mr-auto truncate font-semibold" data-title>
            {title}
          </h1>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon" aria-label={`Actions for ${title}`}>
                <MoreHorizontalIcon aria-hidden />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44">
              <DropdownMenuItem onSelect={() => void copyMCP(listed)} disabled={listed.length === 0}>
                <CopyIcon aria-hidden /> Copy MCP JSON
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <Button aria-label="Add server" disabled={locked} onClick={() => serverDialog.open({ profiles: profile ? [profile.id] : [] })}>
            <PlusIcon aria-hidden />
            Server
          </Button>
        </header>
        <div className="min-w-0 flex-1 px-3 pb-6 md:px-6">
          {status.configError && <ConfigError message={status.configError} />}
          <GridBoundary>
            <Grid
              servers={listed}
              profiles={profiles}
              empty={shown === 'all' ? 'No servers' : 'No servers here'}
              selection={picked}
              onSelectionChange={setPicked}
            />
          </GridBoundary>
          <AnimatePresence>
            {chosen.length > 0 && (
              <motion.div
                className="sticky bottom-4 mt-4 flex justify-center"
                initial={{ opacity: 0, y: 8 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: 8 }}
              >
                <SelectionBar servers={chosen} profiles={profiles} clear={() => setPicked({})} />
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      </SidebarInset>
      </Shell>
      </Locked>
      <DragOverlay dropAnimation={null}>{drag.servers && <Lifted servers={drag.servers} />}</DragOverlay>
    </DragDropProvider>
  )
}

/** The running config stays; changes wait until the file loads again. */
function ConfigError({ message }: { message: string }) {
  return (
    <Alert role="status" className="mb-4" data-config-error>
      <FileWarningIcon aria-hidden />
      <AlertTitle>Changes are off until the config loads</AlertTitle>
      <AlertDescription className="break-words">{message}</AlertDescription>
    </Alert>
  )
}

function Loading() {
  return (
    <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading">
      <Skeleton className="h-10 w-full" />
      <Skeleton className="h-40 w-full" />
    </div>
  )
}

/** A render failure in the list shows a retry, never a blank page. */
class GridBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError = () => ({ failed: true })
  render() {
    if (!this.state.failed) return this.props.children
    return (
      <Empty className="border" role="alert" data-error="grid">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <TriangleAlertIcon />
          </EmptyMedia>
          <EmptyTitle>Couldn't show your servers</EmptyTitle>
        </EmptyHeader>
        <EmptyContent>
          <Button variant="outline" onClick={() => void refreshStatus().then(() => this.setState({ failed: false }))}>
            Retry
          </Button>
        </EmptyContent>
      </Empty>
    )
  }
}

function Offline({ error, retrying }: { error: unknown; retrying: boolean }) {
  const offline = error instanceof ApiError && error.kind === 'offline'
  const refused = error instanceof ApiError && error.kind === 'refused'
  return (
    <Empty className="border" role="alert">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <UnplugIcon />
        </EmptyMedia>
        <EmptyTitle>{offline ? "Can't reach CoatCheck" : "Couldn't read CoatCheck's status"}</EmptyTitle>
        <EmptyDescription>
          {offline ? (
            <>
              Start it with <code className="bg-muted rounded px-1 py-0.5 text-xs">coatcheck serve</code>, then retry.
            </>
          ) : refused ? (
            error.message
          ) : (
            'This page and the running CoatCheck may be different versions. Reload the page, or restart it.'
          )}
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button variant="outline" onClick={() => void refreshStatus()} disabled={retrying}>
          Retry
        </Button>
      </EmptyContent>
    </Empty>
  )
}
