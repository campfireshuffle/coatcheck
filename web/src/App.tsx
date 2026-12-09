import { Component, startTransition, useDeferredValue, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ChevronDownIcon, ListTreeIcon, PlusIcon, TriangleAlertIcon, UnplugIcon } from 'lucide-react'
import { MotionConfig, useReducedMotion } from 'motion/react'

import { api, ApiError, isFallback } from '@/api'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty'
import { Skeleton } from '@/components/ui/skeleton'
import { profileDialog, serverDialog } from '@/dialogs'
import { Grid, type Grouping } from '@/Grid'
import { ProfileDialog } from '@/ProfileDialog'
import { ServerDialog } from '@/ServerDialog'
import { refreshStatus } from '@/store'

const ease = { duration: 0.2, ease: [0.23, 1, 0.32, 1] } as const
/**
 * A change can land late in a frame; a move timed from that instant would already be under way
 * when the frame paints. Holding moves for one frame paints the first frame exactly where rows were.
 */
const transition = { ...ease, layout: { ...ease, delay: 1 / 60 } }

const GROUPINGS: Record<Grouping, string> = { profile: 'Profile', server: 'Server', none: 'None' }

export default function App() {
  // The grouping lives for the page session; Profile is the default view.
  const [grouping, setGrouping] = useState<Grouping>('profile')
  const status = useQuery({ queryKey: ['status'], queryFn: api.status, refetchInterval: 5000 })
  // A failed read never shows cached rows: they may be stale or gone.
  const data = status.isError ? undefined : status.data
  // The grid renders in the background, a slice at a time, so a full status never holds a frame.
  const rows = useDeferredValue(data)
  const reduced = useReducedMotion()

  return (
    <MotionConfig reducedMotion="user" transition={reduced ? { duration: 0 } : transition}>
      <div className="mx-auto flex min-h-svh max-w-5xl flex-col">
        <header className="flex h-14 shrink-0 items-center gap-1 px-3 sm:gap-2 md:px-6">
          <h1 className="mr-auto flex items-center gap-2 font-semibold">
            <img src="/favicon.svg" alt="" className="size-7" />
            <span className="max-sm:sr-only">CoatCheck</span>
          </h1>
          {data && (
            <>
              <GroupMenu grouping={grouping} setGrouping={setGrouping} />
              <HeaderButton label="Profile" onClick={() => profileDialog.open({})} variant="ghost" />
              <HeaderButton
                label="Server"
                onClick={() => serverDialog.open({ profiles: data.profiles.filter(isFallback).map((p) => p.id) })}
              />
            </>
          )}
        </header>
        <main className="min-w-0 flex-1 px-3 pb-6 md:px-6">
          {status.isError ? (
            <Offline error={status.error} retrying={status.isFetching} />
          ) : !rows ? (
            <Loading />
          ) : (
            <GridBoundary>
              <Grid status={rows} grouping={grouping} />
            </GridBoundary>
          )}
        </main>
      </div>
      {data && <ServerDialog status={data} />}
      {data && <ProfileDialog status={data} />}
    </MotionConfig>
  )
}

function GroupMenu({ grouping, setGrouping }: { grouping: Grouping; setGrouping: (g: Grouping) => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" aria-label={`Group by ${GROUPINGS[grouping]}`}>
          {/* A phone has no room for the word, so an icon says the menu groups the list. */}
          <ListTreeIcon aria-hidden className="text-muted-foreground sm:hidden" />
          <span className="text-muted-foreground max-sm:hidden">Group:</span>
          {/* As wide as the longest choice, so nothing in the header moves when it changes. */}
          <span className="w-12 text-left">{GROUPINGS[grouping]}</span>
          <ChevronDownIcon aria-hidden className="text-muted-foreground" />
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

function HeaderButton({ label, onClick, variant }: { label: string; onClick: () => void; variant?: 'ghost' }) {
  return (
    <Button aria-label={`Add ${label.toLowerCase()}`} onClick={onClick} variant={variant}>
      <PlusIcon aria-hidden />
      {label}
    </Button>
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

/** A render failure in the grid shows a retry, never a blank page. */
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
