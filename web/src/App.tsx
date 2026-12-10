import { Component, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { PlusIcon, TriangleAlertIcon, UnplugIcon } from 'lucide-react'
import { MotionConfig, useReducedMotion } from 'motion/react'
import { Modifier, type DragOperation } from '@dnd-kit/abstract'
import { DragDropProvider, DragOverlay } from '@dnd-kit/react'
import { Accessibility, PointerSensor } from '@dnd-kit/dom'

import { api, ApiError, type Server, type Status } from '@/api'
import { AppSidebar, type Drag, type Selection } from '@/AppSidebar'
import { Button } from '@/components/ui/button'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import { Skeleton } from '@/components/ui/skeleton'
import { serverDialog } from '@/dialogs'
import { Grid, Lifted } from '@/Grid'
import { ProfileDialog } from '@/ProfileDialog'
import { ServerDialog } from '@/ServerDialog'
import { SettingsDialog } from '@/SettingsDialog'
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
      <SidebarProvider>
        {data ? (
          <Workspace status={data} />
        ) : (
          <main className="flex min-h-svh w-full flex-col gap-3 p-6">
            {status.isError ? <Offline error={status.error} retrying={status.isFetching} /> : <Loading />}
          </main>
        )}
      </SidebarProvider>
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

function Workspace({ status }: { status: Status }) {
  const [selected, setSelected] = useState<Selection>('all')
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
  const [drag, setDrag] = useState<Drag>({})
  const alt = useAltKey()

  return (
    <DragDropProvider
      // Pointer only, and rows stay rows: the keyboard path is Profiles in the row's menu.
      sensors={[PointerSensor]}
      modifiers={[FollowPointer]}
      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}
      onDragStart={({ operation }) => setDrag({ server: operation.source?.data.server as Server })}
      onDragOver={({ operation }) => setDrag((d) => ({ ...d, over: operation.target?.data.profile as string | undefined }))}
      onDragEnd={({ operation, canceled }) => {
        setDrag({})
        const server = operation.source?.data.server as Server | undefined
        const to = profiles.find((p) => p.id === operation.target?.data.profile)
        if (canceled || !server || !to) return
        const from = alt.current ? profile : undefined
        if (!server.profiles.includes(to.id) || (from && from.id !== to.id)) void tag(server, to, from)
      }}
    >
      <AppSidebar servers={servers} profiles={profiles} selected={shown} select={setSelected} drag={drag} />
      <SidebarInset className="min-w-0">
        <header className="flex h-14 shrink-0 items-center gap-2 px-3 md:px-6">
          <SidebarTrigger className="md:hidden" />
          <h1 className="font-name mr-auto truncate font-semibold" data-title>
            {title}
          </h1>
          <Button aria-label="Add server" onClick={() => serverDialog.open({ profiles: profile ? [profile.id] : [] })}>
            <PlusIcon aria-hidden />
            Server
          </Button>
        </header>
        <div className="min-w-0 flex-1 px-3 pb-6 md:px-6">
          <GridBoundary>
            <Grid servers={listed} profiles={profiles} empty={shown === 'all' ? 'No servers' : 'No servers here'} />
          </GridBoundary>
        </div>
      </SidebarInset>
      <DragOverlay dropAnimation={null}>{(source) => <Lifted server={source.data.server as Server} />}</DragOverlay>
    </DragDropProvider>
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
