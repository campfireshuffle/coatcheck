import { type ReactNode } from 'react'
import { useDroppable } from '@dnd-kit/react'
import { CircleDashedIcon, LayersIcon, MoreHorizontalIcon, PencilIcon, PlusIcon, SettingsIcon, SmileIcon, Trash2Icon } from 'lucide-react'

import { type Profile, type Server } from '@/api'
import { Button } from '@/components/ui/button'
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger } from '@/components/ui/context-menu'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { profileDialog, settingsDialog } from '@/dialogs'
import { ProfileIcon } from '@/shared'
import { defer } from '@/store'

/** What the list shows: every server, those in no profile, or one profile's. */
export type Selection = 'all' | 'none' | (string & {})

/** The servers being dragged, and the profile under them; set by App's drag provider. */
export type Drag = { servers?: Server[]; over?: string }

export function AppSidebar({
  servers,
  profiles,
  selected,
  select,
  drag,
}: {
  servers: Server[]
  profiles: Profile[]
  selected: Selection
  select: (s: Selection) => void
  drag: Drag
}) {
  const { isMobile, setOpenMobile } = useSidebar()
  const pick = (s: Selection) => {
    select(s)
    setOpenMobile(false)
  }
  const count = (list: Server[]) => <SidebarMenuBadge aria-hidden>{list.length}</SidebarMenuBadge>
  return (
    // On a desktop the sidebar sits in App's resizable panel, which also hides it.
    <Sidebar collapsible={isMobile ? 'offcanvas' : 'none'} className="w-full">
      <SidebarHeader className="h-14 flex-row items-center gap-2 px-4">
        <img src="/favicon.svg" alt="" className="size-7" />
        <span className="font-semibold">CoatCheck</span>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupContent>
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton isActive={selected === 'all'} onClick={() => pick('all')}>
                  <LayersIcon aria-hidden />
                  <span>All servers</span>
                  {count(servers)}
                </SidebarMenuButton>
              </SidebarMenuItem>
              <SidebarMenuItem>
                <SidebarMenuButton isActive={selected === 'none'} onClick={() => pick('none')}>
                  <CircleDashedIcon aria-hidden />
                  <span>No profile</span>
                  {count(servers.filter((s) => !s.profiles.some((id) => profiles.some((p) => p.id === id))))}
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
        <SidebarGroup>
          <div className="flex items-center justify-between pr-0">
            <SidebarGroupLabel>Profiles</SidebarGroupLabel>
            <Button variant="ghost" size="icon" aria-label="New profile" className="text-muted-foreground" onClick={() => {
                setOpenMobile(false)
                profileDialog.open({})
              }}
            >
              <PlusIcon aria-hidden />
            </Button>
          </div>
          <SidebarGroupContent>
            <SidebarMenu>
              {profiles.map((p) => (
                <ProfileItem
                  key={p.id}
                  profile={p}
                  count={servers.filter((s) => s.profiles.includes(p.id)).length}
                  active={selected === p.id}
                  over={drag.over === p.id && drag.servers?.some((s) => !s.profiles.includes(p.id)) === true}
                  onSelect={() => pick(p.id)}
                />
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton onClick={() => {
                setOpenMobile(false)
                settingsDialog.open({})
              }}
            >
              <SettingsIcon aria-hidden />
              <span>Settings</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
    </Sidebar>
  )
}

/** A profile: select it, drop a server on it, or open its menu by right-click or ⋯. */
function ProfileItem({ profile, count, active, over, onSelect }: { profile: Profile; count: number; active: boolean; over: boolean; onSelect: () => void }) {
  const drop = useDroppable({ id: `profile:${profile.id}`, data: { profile: profile.id } })
  return (
    <SidebarMenuItem ref={drop.ref} data-profile={profile.name} data-over={over || undefined} className="flex items-center rounded-md data-over:ring-2 data-over:ring-sidebar-ring">
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <SidebarMenuButton isActive={active} onClick={onSelect}>
            <ProfileIcon profile={profile} className="size-6 rounded-md text-sm" />
            <span className="font-name truncate">{profile.name}</span>
            <SidebarMenuBadge aria-hidden>{count}</SidebarMenuBadge>
          </SidebarMenuButton>
        </ContextMenuTrigger>
        <ContextMenuContent className="min-w-44" onCloseAutoFocus={(e) => profileDialog.isOpen() && e.preventDefault()}>
          <ProfileActions profile={profile} Item={ContextMenuItem} Separator={ContextMenuSeparator} />
        </ContextMenuContent>
      </ContextMenu>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label={`Actions for ${profile.name}`} className="text-muted-foreground shrink-0">
            <MoreHorizontalIcon aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        {/* A dialog opened from the menu keeps focus; the trigger sits behind it. */}
        <DropdownMenuContent align="start" className="min-w-44" onCloseAutoFocus={(e) => profileDialog.isOpen() && e.preventDefault()}>
          <ProfileActions profile={profile} Item={DropdownMenuItem} Separator={DropdownMenuSeparator} />
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  )
}

type MenuItem = (props: { onSelect: () => void; variant?: 'destructive'; children: ReactNode }) => ReactNode

/** Rename, Icon and Delete, in either menu. */
function ProfileActions({ profile, Item, Separator }: { profile: Profile; Item: MenuItem; Separator: (props: object) => ReactNode }) {
  return (
    <>
      <Item onSelect={() => profileDialog.open({ profile: profile.id })}>
        <PencilIcon aria-hidden /> Rename
      </Item>
      <Item onSelect={() => profileDialog.open({ profile: profile.id, icon: true })}>
        <SmileIcon aria-hidden /> Icon
      </Item>
      <Separator />
      <Item variant="destructive" onSelect={() => defer('deleteProfile', [profile.id], profile.name)}>
        <Trash2Icon aria-hidden /> Delete
      </Item>
    </>
  )
}
