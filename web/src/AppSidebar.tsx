import { use, type ComponentProps, type ComponentType } from 'react'
import { useDroppable } from '@dnd-kit/react'
import { CircleDashedIcon, CopyIcon, LayersIcon, MoreHorizontalIcon, PencilIcon, PlusIcon, SettingsIcon, Trash2Icon } from 'lucide-react'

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
  SidebarMenuAction,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { profileDialog, settingsDialog } from '@/dialogs'
import { copyMCP, Locked, ProfileIcon, useFocusAfterLeaving } from '@/shared'
import { defer } from '@/store'

/** What the list shows: every server, those in no profile, or one profile's. */
export type Selection = 'all' | 'none' | (string & {})
export const lists = [
  { id: 'all', Icon: LayersIcon, name: 'All servers' },
  { id: 'none', Icon: CircleDashedIcon, name: 'No profile' },
]
export const listedIn = (list: Selection) => (s: Server) => list === 'all' || (list === 'none' ? s.profiles.length === 0 : s.profiles.includes(list))

export function AppSidebar({ servers, profiles, selected, select, over }: {
  servers: Server[]
  profiles: Profile[]
  selected: Selection
  select: (s: Selection) => void
  /** The profile a drag would add its servers to now. */
  over?: string
}) {
  const { isMobile, setOpenMobile } = useSidebar()
  const pick = (s: Selection) => {
    select(s)
    setOpenMobile(false)
  }
  // A dialog opens over the page, not over a phone's sheet.
  const open = (dialog: { open: (request: object) => void }) => {
    setOpenMobile(false)
    dialog.open({})
  }
  return (
    // On a desktop the sidebar sits in App's resizable panel, which also hides it.
    <Sidebar collapsible={isMobile ? 'offcanvas' : 'none'} className="w-full" role="navigation" aria-label="Sidebar">
      <SidebarHeader className="h-14 flex-row items-center gap-2 px-4">
        <img src="/favicon.svg" alt="" className="size-7" />
        <span className="font-semibold">CoatCheck</span>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupContent>
            <SidebarMenu>
              {lists.map(({ id, Icon, name }) => (
                <SidebarMenuItem key={id}>
                  <SidebarMenuButton isActive={selected === id} onClick={() => pick(id)}>
                    <Icon aria-hidden />
                    <span>{name}</span>
                    <SidebarMenuBadge aria-hidden>{servers.filter(listedIn(id)).length}</SidebarMenuBadge>
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
        <SidebarGroup>
          <div className="flex items-center justify-between pr-0">
            <SidebarGroupLabel>Profiles</SidebarGroupLabel>
            <Button variant="ghost" size="icon" aria-label="New profile" className="text-muted-foreground" disabled={use(Locked)} onClick={() => open(profileDialog)}>
              <PlusIcon aria-hidden />
            </Button>
          </div>
          <SidebarGroupContent>
            <SidebarMenu>
              {profiles.map((p) => (
                <ProfileItem
                  key={p.id}
                  profile={p}
                  servers={servers.filter(listedIn(p.id))}
                  active={selected === p.id}
                  over={over === p.id}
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
            <SidebarMenuButton onClick={() => open(settingsDialog)}>
              <SettingsIcon aria-hidden />
              <span>Settings</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
    </Sidebar>
  )
}

/** A profile: select it, drop a server on it, or open its menu by right-click or ⋯, which shows on hover. */
function ProfileItem({ profile, servers, active, over, onSelect }: { profile: Profile; servers: Server[]; active: boolean; over: boolean; onSelect: () => void }) {
  const drop = useDroppable({ id: `profile:${profile.id}`, data: { profile: profile.id } })
  // A dialog opened from a menu keeps focus; the trigger sits behind it. After a Delete, focus moves to a neighbour.
  const focus = useFocusAfterLeaving('[data-sidebar="menu-button"]', '[data-sidebar="menu-button"]')
  const keepFocus = (e: Event) => (profileDialog.isOpen() ? e.preventDefault() : focus.onCloseAutoFocus(e))
  return (
    <SidebarMenuItem ref={drop.ref} data-profile={profile.name} data-over={over || undefined} className="rounded-md data-over:ring-2 data-over:ring-sidebar-ring">
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <SidebarMenuButton isActive={active} onClick={onSelect}>
            <ProfileIcon icon={profile.icon} className="size-6 rounded-md text-sm" />
            <span className="font-name truncate">{profile.name}</span>
            {/* Where the ⋯ shows on hover, it takes the count's place. */}
            <SidebarMenuBadge aria-hidden className="md:pointer-fine:group-hover/menu-item:opacity-0 md:pointer-fine:group-has-focus-visible/menu-item:opacity-0 md:pointer-fine:group-has-aria-expanded/menu-item:opacity-0">
              {servers.length}
            </SidebarMenuBadge>
          </SidebarMenuButton>
        </ContextMenuTrigger>
        <ContextMenuContent className="min-w-44" onCloseAutoFocus={keepFocus}>
          <ProfileActions profile={profile} servers={servers} leave={focus.leave} Item={ContextMenuItem} Separator={ContextMenuSeparator} />
        </ContextMenuContent>
      </ContextMenu>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <SidebarMenuAction showOnHover aria-label={`Actions for ${profile.name}`}>
            <MoreHorizontalIcon aria-hidden />
          </SidebarMenuAction>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="min-w-44" onCloseAutoFocus={keepFocus}>
          <ProfileActions profile={profile} servers={servers} leave={focus.leave} Item={DropdownMenuItem} Separator={DropdownMenuSeparator} />
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  )
}

/** Edit…, Copy MCP JSON and Delete, in either menu. */
function ProfileActions({ profile, servers, leave, Item, Separator }: {
  profile: Profile
  servers: Server[]
  leave: (item: Element | null) => void
  Item: ComponentType<ComponentProps<typeof DropdownMenuItem>>
  Separator: ComponentType
}) {
  const locked = use(Locked)
  return (
    <>
      <Item disabled={locked} onSelect={() => profileDialog.open({ profile: profile.id })}>
        <PencilIcon aria-hidden /> Edit…
      </Item>
      <Item disabled={servers.length === 0} onSelect={() => copyMCP(servers)}>
        <CopyIcon aria-hidden /> Copy MCP JSON
      </Item>
      <Separator />
      <Item
        variant="destructive"
        disabled={locked}
        onSelect={() => {
          leave(document.querySelector(`[data-profile="${CSS.escape(profile.name)}"]`))
          defer('deleteProfile', [profile.id], profile.name)
        }}
      >
        <Trash2Icon aria-hidden /> Delete
      </Item>
    </>
  )
}
