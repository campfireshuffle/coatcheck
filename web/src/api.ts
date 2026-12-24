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
  /** An emoji or short label shown on its row, or "auto" for its type's glyph. */
  icon: string
  /** The site icon an auto icon shows, as a URL on the daemon; empty when none was found. */
  favicon: string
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
  /** What its row shows, as the daemon decides it from the fields above. */
  state: ServerState
  /** A URL server's sign-in fields, as config.toml has them. */
  clientId: string
  scopes: string[]
  authorizationServer: string
  /** The header that carries an API key: set when the server signs in with one instead of OAuth. */
  apiKeyHeader: string
  /** Whether each secret is stored; the secret itself is never sent back. */
  clientSecretSet: boolean
  apiKeySet: boolean
  /** The sign-in state in the daemon's words, such as "needs client ID"; empty for a server that needs no sign-in. */
  signInState: string
  /** Ready without a sign-in, yet the server publishes how to sign in: a sign-in is offered, not needed. */
  signInOffered: boolean
}

export type ServerState = 'available' | 'signedIn' | 'checking' | 'signedOut' | 'unavailable'
const states: readonly string[] = ['available', 'signedIn', 'checking', 'signedOut', 'unavailable'] satisfies ServerState[]

/** Why a sign-in failed, in the daemon's words: one plain line and an optional detail. */
export type SignInError = { cause: string; detail: string }

/** A tag: the IDs of the servers in it. */
export type Profile = { id: string; name: string; icon: string; servers: string[] }

/** configError: why the config file does not load; the daemon refuses changes to it until it does. */
/** `restart` is a listen address saved but waiting for a restart. */
export type Status = { listen: string; admin: string; restart: string; config: string; configError: string; state: string; profiles: Profile[]; servers: Server[] }

/**
 * offline: nothing answered. refused: the daemon turned the request away (an HTTP or
 * JSON-RPC error). tool: a tool's error, with the daemon's validation message and, when
 * one input is at fault, its name in `field`.
 */
export class ApiError extends Error {
  readonly kind: 'offline' | 'refused' | 'tool' | 'shape'
  readonly field: string
  constructor(kind: ApiError['kind'], message: string = kind, field = '') {
    super(message)
    this.kind = kind
    this.field = field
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
    const message = (result.content as { type: string; text?: string }[]).map((c) => c.text ?? '').join(' ')
    throw new ApiError('tool', problem(message), isObject(result.structuredContent) ? text(result.structuredContent.field) : '')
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
  isObject(v) && text(v.cause) ? { cause: text(v.cause), detail: problem(text(v.detail)) } : null
/**
 * What is wrong, without the next step the daemon ends a message with for the CLI ("; next: coatcheck …"): the page
 * never shows a command; its own controls, such as Sign in opening the field a sign-in needs, are the next step.
 */
const problem = (message: string) => message.replace(/(?:^|;\s*)next: [\s\S]*$/, '').trim()

/** The daemon's warnings in one tool result or a list of them: what a change could do only in part. */
export const warnings = (results: unknown) =>
  (Array.isArray(results) ? results : [results]).flatMap((r) => (isObject(r) && text(r.warning) ? [text(r.warning)] : []))

/** Accepts any payload: a missing list is an error, never an empty one. */
export function parseStatus(raw: unknown): Status {
  if (!isObject(raw) || !Array.isArray(raw.servers) || !Array.isArray(raw.profiles)) throw new ApiError('shape')
  const servers = objects(raw.servers).flatMap((s): Server[] => {
    const id = text(s.id)
    const name = text(s.name)
    if (!id || !name) return []
    const unavailable = text(s.unavailable)
    const state = text(s.state)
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
        favicon: text(s.favicon),
        profiles: strings(s.profiles),
        endpoint: text(s.endpoint),
        signedIn: s.signedIn === true && !unavailable,
        available: s.available === true,
        checking: s.checking === true,
        unavailable,
        skipped: strings(s.skipped),
        signInError: signInError(s.signInError),
        // The daemon always sends one; a row without it shows as unusable.
        state: states.includes(state) ? (state as ServerState) : 'unavailable',
        clientId: text(s.clientId),
        scopes: strings(s.scopes),
        authorizationServer: text(s.authorizationServer),
        apiKeyHeader: text(s.apiKeyHeader),
        clientSecretSet: s.clientSecretSet === true,
        apiKeySet: s.apiKeySet === true,
        signInState: text(s.signInState),
        signInOffered: s.signInOffered === true,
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
  /** A URL server's sign-in fields, as set_server names them; an empty value clears one. */
  client_id?: string
  scopes?: string[]
  authorization_server?: string
  api_key?: string
  /** Write-only secrets: sent once, never read back. */
  client_secret?: string
  api_key_value?: string
}
export type ProfileSpec = { name?: string; icon?: string }
/** What a server change did: the name it has now, and whether it lost its sign-in. */
export type ServerChange = { name: string; signedOut: boolean; warning: string }

// Targets are IDs, so a rename elsewhere never redirects a call.
export const api = {
  status: async () => parseStatus(await call('status')),
  /** Adds a server named `spec.name`, or with `server` changes that one; says what the change did. */
  setServer: async (server: string | undefined, spec: ServerSpec): Promise<ServerChange> => {
    const r = await call('set_server', { ...(server ? { server } : {}), ...spec })
    const change = isObject(r) ? r : {}
    return { name: text(change.name), signedOut: change.signedOut === true, warning: text(change.warning) }
  },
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

/** A home folder at the start of a path, or of any word in a command line. */
const home = /(^|[\s='"])\/(?:Users|home)\/[^/\s'"]+(?=\/|$|[\s'"])/g

/** The upstream host, or the command or folder with each home folder written as ~, without ever throwing on odd input. */
export function source(server: Server) {
  if (server.command) return server.command.replace(home, '$1~')
  if (server.dir) return server.dir.replace(home, '$1~')
  try {
    return new URL(server.url).host || server.url
  } catch {
    return server.url
  }
}

/**
 * How the server form signs a URL server in. A secret is what was typed, null to clear the stored
 * one, or left out to keep it.
 */
export type SignInForm = {
  method: 'oauth' | 'apiKey'
  clientId: string
  /** Separated by spaces. */
  scopes: string
  authorizationServer: string
  clientSecret?: string | null
  header: string
  apiKey?: string | null
}

/** The header an API key goes in when the form leaves it empty, as the CLI does. */
export const defaultHeader = 'Authorization'

/** What a sign-in needs that only a change to the server gives, by the form field that gives it. */
const needs: Record<string, 'client-id' | 'authorization-server' | 'api-key'> = {
  'needs client ID': 'client-id',
  'needs sign-in metadata': 'authorization-server',
  'needs an API key': 'api-key',
}

/** The field a sign-in of this server needs filled in, and why in the daemon's words as the row's bubble shows them; null when Sign in can start. */
export function signInNeed(server: Server) {
  const field = needs[server.signInState]
  const cause = server.signInError?.cause || server.signInState
  return field ? { field, why: `${cause.charAt(0).toUpperCase()}${cause.slice(1)}.` } : null
}

/** The sign-in fields a save sends: only those changed, and those the method in use excludes cleared. */
function signInSpec(editing: Server | undefined, kind: 'url' | 'command' | 'dir', form: SignInForm | undefined): ServerSpec {
  const was = editing ?? { clientId: '', scopes: [], authorizationServer: '', apiKeyHeader: '' }
  const method = kind !== 'url' ? 'none' : form?.method
  const spec: ServerSpec = {}
  // A command or a folder takes no sign-in field; an API key goes with no OAuth field, and OAuth with no API key.
  if (method === 'none' || method === 'apiKey') {
    if (was.clientId) spec.client_id = ''
    if (was.scopes.length) spec.scopes = []
    if (was.authorizationServer) spec.authorization_server = ''
  }
  if ((method === 'none' || method === 'oauth') && was.apiKeyHeader) spec.api_key = ''
  // A URL saved without the sign-in form keeps what the server has.
  if (!form || method === 'none') return spec
  const secret = (value: string | null | undefined) => (value === null ? '' : value || undefined)
  if (method === 'apiKey') {
    const header = form.header.trim() || defaultHeader
    if (header !== was.apiKeyHeader) spec.api_key = header
    const key = secret(form.apiKey)
    if (key !== undefined) spec.api_key_value = key
    return spec
  }
  const clientId = form.clientId.trim()
  if (clientId !== was.clientId) spec.client_id = clientId
  const scopes = form.scopes.split(/\s+/).filter(Boolean)
  if (scopes.join(' ') !== was.scopes.join(' ')) spec.scopes = scopes
  const issuer = form.authorizationServer.trim()
  if (issuer !== was.authorizationServer) spec.authorization_server = issuer
  const clientSecret = secret(form.clientSecret)
  if (clientSecret !== undefined) spec.client_secret = clientSecret
  return spec
}

export type Plan =
  // link, unlink: the profiles ticked and unticked in the form, sent one by one so a tag made elsewhere stays.
  | { kind: 'save'; target: string | undefined; spec: ServerSpec; link: string[]; unlink: string[] }
  | { kind: 'exists'; server: Server }
  // rows: the variables at fault, by their place in the form.
  | { kind: 'invalid'; field: 'name' | 'address' | 'env'; message: string; rows?: number[] }

/**
 * What saving the server form does. Adding or renaming never touches another server:
 * a taken name returns that server so the user can edit it instead. Only what the form
 * alone can tell is checked here; the daemon judges the rest.
 */
export function planServer(
  status: Status,
  editing: Server | undefined,
  // before: the profiles the form opened with; icon: empty for the type's glyph.
  form: { name: string; kind: 'url' | 'command' | 'dir'; address: string; env?: [string, string][]; cwd?: string; icon?: string; profiles: string[]; before?: string[]; signIn?: SignInForm },
): Plan {
  // Each empty field says so under itself, before anything is sent.
  if (!form.name) return { kind: 'invalid', field: 'name', message: 'Enter a name.' }
  if (!form.address) return { kind: 'invalid', field: 'address', message: `Enter a ${{ url: 'URL', command: 'command', dir: 'folder' }[form.kind]}.` }
  const renamed = editing !== undefined && form.name !== editing.name
  if (!editing || renamed) {
    const taken = status.servers.find((s) => s.name === form.name && s.id !== editing?.id)
    if (taken) return { kind: 'exists', server: taken }
  }
  let upstream: ServerSpec
  if (form.kind === 'url') upstream = { url: form.address }
  else if (form.kind === 'dir') upstream = { dir: form.address }
  else {
    // Blank rows are dropped; the rest replace the server's variables.
    const rows = (form.env ?? []).map(([name, value], at) => ({ name, value, at })).filter((row) => row.name || row.value)
    const twice = rows.find(({ name }, i) => rows.findIndex((other) => other.name === name) !== i)
    if (twice)
      return { kind: 'invalid', field: 'env', message: `${twice.name} is set twice.`, rows: rows.filter((row) => row.name === twice.name).map((row) => row.at) }
    const cwd = form.cwd ?? ''
    // A cwd left out keeps the server's, so clearing one sets the default, home.
    upstream = { command: form.address, env: Object.fromEntries(rows.map((row) => [row.name, row.value])), ...(cwd || editing?.cwd ? { cwd: cwd || '~' } : {}) }
  }
  const name = !editing || renamed ? { name: form.name } : {}
  const icon = form.icon || 'auto'
  if (icon !== (editing?.icon || 'auto')) upstream = { ...upstream, icon }
  upstream = { ...upstream, ...signInSpec(editing, form.kind, form.signIn) }
  if (!editing) return { kind: 'save', target: undefined, spec: { ...name, ...upstream, profiles: form.profiles }, link: [], unlink: [] }
  const before = form.before ?? []
  return {
    kind: 'save',
    target: editing.id,
    spec: { ...name, ...upstream },
    link: form.profiles.filter((id) => !before.includes(id)),
    unlink: before.filter((id) => !form.profiles.includes(id)),
  }
}

/** Sends a planned save: the server's change, then each profile ticked or unticked. */
export async function saveServer({ target, spec, link, unlink }: Extract<Plan, { kind: 'save' }>) {
  const result = await api.setServer(target, spec)
  if (target) {
    for (const profile of link) await api.link(target, profile)
    for (const profile of unlink) await api.link(target, profile, true)
  }
  return result
}

/** Whether the daemon refused because the server or profile it was given no longer exists. */
export const gone = (e: ApiError) => e.kind === 'tool' && ['server', 'profile', 'profiles'].includes(e.field)

/** One sentence for any failure, with the daemon's reason when it gave one. */
export function describe(e: unknown, action: string) {
  if (!(e instanceof ApiError) || e.kind === 'shape') return `Couldn't ${action}.`
  if (e.kind === 'offline') return `Couldn't ${action}: CoatCheck isn't running. Start it with \`coatcheck serve\`.`
  if (e instanceof SignInFailed) return `Couldn't ${action}: ${e.why.cause}.`
  if (gone(e)) return `Couldn't ${action}: it no longer exists.`
  return e.message ? `Couldn't ${action}: ${e.message}` : `Couldn't ${action}.`
}
