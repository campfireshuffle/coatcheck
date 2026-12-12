// Client for the admin MCP, the tools the CLI and agents call too.
// No path aliases here: verification/ui/check-api.mjs imports this file directly.
import type { Client } from '@modelcontextprotocol/client'

/** A server: one endpoint, one sign-in, in any number of profiles. */
export type Server = {
  id: string
  name: string
  url: string
  dir: string
  /** A stdio server's command line, its environment variables and the folder it runs in. */
  command: string
  env: Record<string, string>
  cwd: string
  icon: string
  /** The IDs of its profiles. */
  profiles: string[]
  endpoint: string
  signedIn: boolean
  /** Usable without sign-in (a skills folder). */
  available: boolean
  /** Being checked, after an add, an edit or a start: neither ready nor in trouble yet. */
  checking: boolean
  /** Why the server cannot be used now, such as a missing skills folder; empty when it can. */
  unavailable: string
  /** Skills a folder holds but does not serve, each as "folder: reason". */
  skipped: string[]
  /** Why the last sign-in failed, until the next one. */
  signInError: SignInError | null
}

/** Why a sign-in failed, in the daemon's words: one plain line and an optional detail. */
export type SignInError = { cause: string; detail: string }

/** A tag: the IDs of the servers in it. */
export type Profile = { id: string; name: string; icon: string; servers: string[] }

/** configError: why the config file does not load; the daemon refuses changes to it until it does. */
/** `restart` is a listen address saved but waiting for a restart. */
export type Status = { listen: string; admin: string; restart: string; config: string; configError: string; state: string; profiles: Profile[]; servers: Server[] }

/**
 * offline: nothing answered. refused: the daemon turned the request away (an HTTP or
 * JSON-RPC error). tool: a tool's error, with the daemon's validation message.
 */
export class ApiError extends Error {
  readonly kind: 'offline' | 'refused' | 'tool' | 'shape'
  constructor(kind: ApiError['kind'], message: string = kind) {
    super(message)
    this.kind = kind
  }
}

/** A sign-in the daemon tried and could not finish. */
export class SignInFailed extends ApiError {
  readonly why: SignInError
  constructor(why: SignInError) {
    super('tool', why.cause)
    this.why = why
  }
}

let session: Promise<Client> | undefined
/** Set while the page hides, so the last calls outlive it. */
let keepalive = false

function connect() {
  session ??= (async () => {
    // Loaded apart from the page, so the SDK never delays the first paint.
    const { Client, StreamableHTTPClientTransport } = await import('@modelcontextprotocol/client')
    const client = new Client({ name: 'coatcheck-ui', version: '1' })
    const endpoint = new URL('/v1/admin/mcp', globalThis.location?.href ?? 'http://127.0.0.1')
    await client.connect(
      new StreamableHTTPClientTransport(endpoint, {
        requestInit: { headers: { 'X-Coatcheck': '1' } },
        fetch: (url, init) => fetch(url, { ...init, keepalive }),
      }),
    )
    return client
  })().catch((e) => {
    session = undefined
    throw e
  })
  return session
}

async function call(name: string, args: Record<string, unknown> = {}, hiding = false) {
  let result
  try {
    keepalive = hiding
    result = await (await connect()).callTool({ name, arguments: args })
  } catch (e) {
    session = undefined
    // fetch rejects with a TypeError only when the request never got an answer.
    throw e instanceof TypeError ? new ApiError('offline') : new ApiError('refused', e instanceof Error ? e.message.trim() : String(e))
  }
  if (result.isError) {
    const why = signInError(result.structuredContent)
    if (why) throw new SignInFailed(why)
    const text = (result.content as { type: string; text?: string }[]).map((c) => c.text ?? '').join(' ')
    throw new ApiError('tool', text.trim())
  }
  return result.structuredContent as unknown
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null
const text = (v: unknown) => (typeof v === 'string' ? v : '')
const strings = (v: unknown) =>
  Array.isArray(v) ? v.filter((s): s is string => typeof s === 'string' && s !== '') : []
const objects = (v: unknown) => (Array.isArray(v) ? v.filter(isObject) : [])
const env = (v: unknown) =>
  Object.fromEntries(isObject(v) ? Object.entries(v).filter((e): e is [string, string] => typeof e[1] === 'string') : [])
const signInError = (v: unknown): SignInError | null =>
  isObject(v) && text(v.cause) ? { cause: text(v.cause), detail: text(v.detail) } : null

/** Accepts any payload: a missing list is an error, never an empty one. */
export function parseStatus(raw: unknown): Status {
  if (!isObject(raw) || !Array.isArray(raw.servers) || !Array.isArray(raw.profiles)) throw new ApiError('shape')
  const servers = objects(raw.servers).flatMap((s): Server[] => {
    const id = text(s.id)
    const name = text(s.name)
    if (!id || !name) return []
    const unavailable = text(s.unavailable)
    return [
      {
        id,
        name,
        url: text(s.url),
        dir: text(s.dir),
        command: text(s.command),
        env: env(s.env),
        cwd: text(s.cwd),
        icon: text(s.icon),
        profiles: strings(s.profiles),
        endpoint: text(s.endpoint),
        signedIn: s.signedIn === true && !unavailable,
        available: s.available === true,
        checking: s.checking === true,
        unavailable,
        skipped: strings(s.skipped),
        signInError: signInError(s.signInError),
      },
    ]
  })
  const profiles = objects(raw.profiles).flatMap((p): Profile[] =>
    text(p.id) && text(p.name)
      ? [
          {
            id: text(p.id),
            name: text(p.name),
            icon: text(p.icon),
            servers: strings(p.servers),
          },
        ]
      : [],
  )
  return { listen: text(raw.listen), admin: text(raw.admin), restart: text(raw.restart), config: text(raw.config), configError: text(raw.configError), state: text(raw.state), profiles, servers }
}

/** Fields left out keep what the server has; `profiles` replaces its profiles. */
export type ServerSpec = {
  name?: string
  url?: string
  dir?: string
  command?: string
  /** Replaces the server's variables. */
  env?: Record<string, string>
  cwd?: string
  icon?: string
  profiles?: string[]
}
export type ProfileSpec = { name?: string; icon?: string }

// Targets are IDs, so a rename elsewhere never redirects a call.
export const api = {
  status: async () => parseStatus(await call('status')),
  /** Adds a server named `spec.name`, or with `server` changes that one. */
  setServer: (server: string | undefined, spec: ServerSpec) => call('set_server', { ...(server ? { server } : {}), ...spec }),
  duplicateServer: (server: string) => call('duplicate_server', { server }),
  removeServer: (server: string, hiding = false) => call('remove_server', { server }, hiding),
  /** Puts the server in the profile, or with `unlink` takes it out; its other profiles stay. */
  link: (server: string, profile: string, unlink = false) => call('link', { server, profile, ...(unlink ? { unlink } : {}) }),
  /** Adds a profile named `spec.name`, or with `profile` changes that one. */
  setProfile: (profile: string | undefined, spec: ProfileSpec) => call('set_profile', { ...(profile ? { profile } : {}), ...spec }),
  removeProfile: (profile: string, hiding = false) => call('remove_profile', { profile }, hiding),
  signIn: async (server: string) => {
    const r = await call('sign_in', { server })
    return isObject(r) ? text(r.result) : ''
  },
  signOut: (server: string, hiding = false) => call('sign_out', { server }, hiding),
  /** Writes listen to the config, to apply after a restart. */
  setListen: (listen: string) => call('set_settings', { listen }),
}

/** The export tool's mcpServers entries for these servers, in their order, as `coatcheck export` prints them. */
export async function mcpJSON(servers: Server[]) {
  const exported = await call('export')
  const all = isObject(exported) && isObject(exported.mcpServers) ? exported.mcpServers : {}
  const entries = servers.flatMap((s) => (s.name in all ? [[s.name, all[s.name]]] : []))
  return JSON.stringify({ mcpServers: Object.fromEntries(entries) }, null, 2) + '\n'
}

/** The upstream host, the command, or the folder with a home folder written as ~, without ever throwing on odd input. */
export function source(server: Server) {
  if (server.command) return server.command
  if (server.dir) return server.dir.replace(/^\/(?:Users|home)\/[^/]+(?=\/|$)/, '~')
  try {
    return new URL(server.url).host || server.url
  } catch {
    return server.url
  }
}

/** Lowercase letters, digits and dashes, and not something that reads as an ID. */
export const validName = (name: string) =>
  /^[a-z0-9][a-z0-9-]*$/.test(name) && !/^[0-9a-f]{12}$/.test(name)

/** scheme://host:port; a sign-in belongs to it, so changing it clears the sign-in. */
export function origin(url: string) {
  try {
    return new URL(url).origin
  } catch {
    return url
  }
}

/** Whether saving this spec over the server clears its sign-in. */
export const clearsSignIn = (server: Server, spec: ServerSpec) =>
  !server.dir && server.signedIn && origin(server.url) !== origin(spec.url ?? '')

/** The server form's fields that can be wrong. */
export type ServerField = 'name' | 'address' | 'env' | 'cwd'

export type Plan =
  | { kind: 'save'; target: string | undefined; spec: ServerSpec }
  | { kind: 'exists'; server: Server }
  // rows: the variables at fault, by their place in the form.
  | { kind: 'invalid'; field: ServerField; message: string; rows?: number[] }

/**
 * What saving the server form does. Adding or renaming never touches another server:
 * a taken name returns that server so the user can edit it instead.
 */
export function planServer(
  status: Status,
  editing: Server | undefined,
  form: { name: string; kind: 'url' | 'command' | 'dir'; address: string; env?: [string, string][]; cwd?: string; profiles: string[] },
): Plan {
  const renamed = editing !== undefined && form.name !== editing.name
  if (!editing || renamed) {
    if (!form.name) return { kind: 'invalid', field: 'name', message: 'Enter a name.' }
    if (!validName(form.name))
      return { kind: 'invalid', field: 'name', message: 'Use lowercase letters, digits and dashes.' }
    const taken = status.servers.find((s) => s.name === form.name && s.id !== editing?.id)
    if (taken) return { kind: 'exists', server: taken }
  }
  let upstream: ServerSpec
  if (form.kind === 'url') {
    let ok = false
    try {
      ok = ['https:', 'http:'].includes(new URL(form.address).protocol)
    } catch {}
    if (!ok) return { kind: 'invalid', field: 'address', message: 'Enter a URL starting with https://.' }
    upstream = { url: form.address }
  } else if (form.kind === 'dir') {
    if (!form.address) return { kind: 'invalid', field: 'address', message: 'Enter a folder path.' }
    upstream = { dir: form.address }
  } else {
    if (!form.address) return { kind: 'invalid', field: 'address', message: 'Enter a command.' }
    // Blank rows are dropped; the rest replace the server's variables.
    const rows = (form.env ?? []).map(([name, value], at) => ({ name, value, at })).filter((row) => row.name || row.value)
    const bad = rows.find(({ name }) => !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))
    if (bad)
      return { kind: 'invalid', field: 'env', message: bad.name ? `${bad.name} isn't a variable name.` : 'Enter a variable name.', rows: [bad.at] }
    const twice = rows.find(({ name }, i) => rows.findIndex((other) => other.name === name) !== i)
    if (twice)
      return { kind: 'invalid', field: 'env', message: `${twice.name} is set twice.`, rows: rows.filter((row) => row.name === twice.name).map((row) => row.at) }
    const cwd = form.cwd ?? ''
    if (cwd && !/^(\/|~$|~\/)/.test(cwd)) return { kind: 'invalid', field: 'cwd', message: 'Enter a path starting with / or ~.' }
    // A cwd left out keeps the server's, so clearing one sets the default, home.
    upstream = { command: form.address, env: Object.fromEntries(rows.map((row) => [row.name, row.value])), ...(cwd || editing?.cwd ? { cwd: cwd || '~' } : {}) }
  }
  return {
    kind: 'save',
    target: editing?.id,
    spec: { ...(!editing || renamed ? { name: form.name } : {}), ...upstream, profiles: form.profiles },
  }
}

/** Why the daemon refused a server and the field it is about, without the "server NAME: " or field name it starts with. */
export function serverProblem(message: string): { field: ServerField; message: string } {
  const reason = message.replace(/^server [^\s:]+: /, '')
  const field = /^(env|cwd)\b/.exec(reason)?.[1] as ServerField | undefined
  return { field: field ?? (/\bnames?\b/.test(reason) ? 'name' : 'address'), message: reason.replace(/^(command|env): /, '') }
}

/** One sentence for any failure, with the daemon's reason when it gave one. */
export function describe(e: unknown, action: string) {
  if (!(e instanceof ApiError) || e.kind === 'shape') return `Couldn't ${action}.`
  if (e.kind === 'offline') return `Couldn't ${action}: CoatCheck isn't running. Start it with \`coatcheck serve\`.`
  if (e instanceof SignInFailed) return `Couldn't ${action}: ${e.why.cause}.`
  if (/^no (server|profile) "/.test(e.message)) return `Couldn't ${action}: it no longer exists.`
  return e.message ? `Couldn't ${action}: ${e.message}` : `Couldn't ${action}.`
}
