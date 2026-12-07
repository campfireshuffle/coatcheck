import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CopyIcon, Loader2Icon, PlusIcon, Trash2Icon } from 'lucide-react'
import { toast } from 'sonner'

import { api, type Profile, type Server } from '@/api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

export default function App() {
  const status = useQuery({ queryKey: ['status'], queryFn: api.status, refetchInterval: 5000 })

  return (
    <div className="mx-auto max-w-5xl px-6 py-10">
      <header className="mb-8 flex items-end justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Coatcheck</h1>
          <p className="text-muted-foreground text-sm">
            Sign in once. Every harness gets its own URL per server.
          </p>
        </div>
        <AddServerDialog />
      </header>

      {status.isError && (
        <p className="text-destructive text-sm">Can't reach coatcheck: {String(status.error)}</p>
      )}

      <div className="space-y-6">
        {status.data?.profiles.length === 0 && <EmptyState />}
        {status.data?.profiles.map((p) => <ProfileCard key={p.name} profile={p} />)}
        <ActivityCard />
      </div>
    </div>
  )
}

function EmptyState() {
  return (
    <Card>
      <CardContent className="text-muted-foreground py-10 text-center text-sm">
        No servers yet. Add one, sign in, then paste its URL into your harness.
      </CardContent>
    </Card>
  )
}

function ProfileCard({ profile }: { profile: Profile }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="capitalize">{profile.name}</CardTitle>
        <CardDescription>{profile.servers.length} servers</CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Server</TableHead>
              <TableHead>Sign-in</TableHead>
              <TableHead>Endpoint</TableHead>
              <TableHead className="w-0" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {profile.servers.map((s) => (
              <ServerRow key={s.name} profile={profile.name} server={s} />
            ))}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  )
}

function ServerRow({ profile, server }: { profile: string; server: Server }) {
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: ['status'] })

  const login = useMutation({
    mutationFn: () => api.login(profile, server.name),
    onSuccess: (r) => toast.success(`${profile}/${server.name}: ${r.result}`),
    onError: (e) => toast.error(String(e)),
    onSettled: refresh,
  })
  const logout = useMutation({
    mutationFn: () => api.logout(profile, server.name),
    onSettled: refresh,
  })
  const remove = useMutation({
    mutationFn: () => api.removeServer(profile, server.name),
    onError: (e) => toast.error(String(e)),
    onSettled: refresh,
  })

  const copy = async () => {
    await navigator.clipboard.writeText(server.endpoint)
    toast.success('Endpoint copied')
  }

  return (
    <TableRow>
      <TableCell>
        <div className="font-medium">{server.name}</div>
        <div className="text-muted-foreground text-xs">{new URL(server.url).host}</div>
      </TableCell>
      <TableCell>
        <span className="inline-flex items-center gap-2 text-sm">
          <span className={`size-2 rounded-full ${server.signedIn ? 'bg-emerald-500' : 'bg-muted-foreground/40'}`} />
          {server.signedIn ? 'Signed in' : 'Not signed in'}
        </span>
      </TableCell>
      <TableCell>
        <button
          onClick={copy}
          className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 font-mono text-xs tabular-nums"
        >
          {server.endpoint}
          <CopyIcon className="size-3" />
        </button>
      </TableCell>
      <TableCell>
        <div className="flex justify-end gap-1">
          {server.signedIn ? (
            <Button variant="ghost" size="sm" onClick={() => logout.mutate()}>
              Sign out
            </Button>
          ) : (
            <Button size="sm" onClick={() => login.mutate()} disabled={login.isPending}>
              {login.isPending && <Loader2Icon className="animate-spin" />}
              {login.isPending ? 'Waiting for browser' : 'Sign in'}
            </Button>
          )}
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={`Remove ${server.name}`}
            onClick={() => remove.mutate()}
          >
            <Trash2Icon />
          </Button>
        </div>
      </TableCell>
    </TableRow>
  )
}

function AddServerDialog() {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const add = useMutation({
    mutationFn: (f: FormData) =>
      api.addServer(String(f.get('profile')), String(f.get('name')), String(f.get('url'))),
    onSuccess: () => {
      setOpen(false)
      qc.invalidateQueries({ queryKey: ['status'] })
    },
    onError: (e) => toast.error(String(e)),
  })

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button>
          <PlusIcon /> Add server
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            add.mutate(new FormData(e.currentTarget))
          }}
          className="space-y-4"
        >
          <DialogHeader>
            <DialogTitle>Add server</DialogTitle>
            <DialogDescription>A remote MCP server, added to a profile.</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-2 gap-3">
            <Field name="profile" label="Profile" placeholder="work" />
            <Field name="name" label="Name" placeholder="linear" />
          </div>
          <Field name="url" label="URL" placeholder="https://mcp.linear.app/mcp" type="url" />
          <DialogFooter>
            <Button type="submit" disabled={add.isPending}>
              Add
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function Field(props: { name: string; label: string; placeholder: string; type?: string }) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor={props.name}>{props.label}</Label>
      <Input
        id={props.name}
        name={props.name}
        placeholder={props.placeholder}
        type={props.type ?? 'text'}
        required
        autoComplete="off"
        spellCheck={false}
      />
    </div>
  )
}

function ActivityCard() {
  const activity = useQuery({ queryKey: ['activity'], queryFn: api.activity, refetchInterval: 2000 })
  const events = activity.data ?? []

  return (
    <Card>
      <CardHeader>
        <CardTitle>Activity</CardTitle>
        <CardDescription>Recent calls through coatcheck</CardDescription>
      </CardHeader>
      <CardContent>
        {events.length === 0 ? (
          <p className="text-muted-foreground py-6 text-center text-sm">No calls yet.</p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Time</TableHead>
                <TableHead>Target</TableHead>
                <TableHead>Call</TableHead>
                <TableHead className="text-right">Status</TableHead>
                <TableHead className="text-right">ms</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {events.slice(0, 50).map((e, i) => (
                <TableRow key={i}>
                  <TableCell className="text-muted-foreground tabular-nums">
                    {new Date(e.time).toLocaleTimeString()}
                  </TableCell>
                  <TableCell>
                    {e.profile}/{e.server}
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {e.tool ?? e.method ?? e.http}
                  </TableCell>
                  <TableCell className="text-right">
                    <Badge variant={e.status < 400 ? 'secondary' : 'destructive'}>{e.status}</Badge>
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{e.durationMs}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  )
}
