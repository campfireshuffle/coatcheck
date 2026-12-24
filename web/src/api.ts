// Client for the admin MCP, the tools the CLI and agents call too. The page shows what the tools answer.
// No path aliases here: verification/ui/check-api.mjs imports this file directly.
import type { Client } from '@modelcontextprotocol/client'

/** Why a sign-in failed, in the daemon's words. */
type SignInError = { cause: string; detail: string }

/** A server as the status tool reports it (ServerStatus in internal/server/server.go), with what it leaves out when empty. */
const blank = {
  id: '',
  name: '',
  transport: 'http' as 'http' | 'stdio' | 'skills',
  url: '',
  dir: '',
  command: '',
  env: {} as Record<string, string>,
  cwd: '',
  icon: 'auto',
  favicon: '',
  profiles: [] as string[],
  endpoint: '',
  unavailable: '',
  skipped: [] as string[],
  signInError: null as SignInError | null,
  state: 'unavailable' as 'available' | 'signedIn' | 'checking' | 'signedOut' | 'unavailable',
  clientId: '',
  scopes: [] as string[],
  authorizationServer: '',
  apiKeyHeader: '',
  clientSecretSet: false,
  apiKeySet: false,
  signInState: '',
  signInOffered: false,
  // The set_server field a sign-in needs filled in first, such as "client_id"; empty when Sign in can start.
  signInNeeds: '',
}
export type Server = typeof blank
export type Profile = { id: string; name: string; icon: string }
/** restart: a listen address saved but waiting for a restart. configError: why the config file does not load. */
const page = { listen: '', admin: '', restart: '', config: '', configError: '', state: '' }
export type Status = typeof page & { profiles: Profile[]; servers: Server[] }

/**
 * offline: nothing answered. refused: an HTTP or JSON-RPC error. tool: a tool's refusal, naming the input at fault
 * in `field`, or a failed sign-in with its `detail`. shape: an answer this page cannot read.
 */
export class ApiError extends Error {
  readonly kind: 'offline' | 'refused' | 'tool' | 'shape'
  readonly field: string
  readonly detail: string
  constructor(kind: ApiError['kind'], message: string = kind, field = '', detail = '') {
    super(message)
    this.kind = kind
    this.field = field
    this.detail = detail
  }
}

let session: Promise<Client> | undefined
/** Set while the page hides, so the last calls outlive it. */
let keepalive = false

async function connect() {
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
}

type Answer = Record<string, any>

/** Calls an admin tool. Targets are IDs, so a rename elsewhere never redirects a call. */
export async function call(tool: string, args: Answer = {}, hiding = false): Promise<Answer> {
  let result
  try {
    keepalive = hiding
    result = await (await (session ??= connect())).callTool({ name: tool, arguments: args })
  } catch (e) {
    session = undefined
    // fetch rejects with a TypeError only when the request never got an answer.
    throw e instanceof TypeError ? new ApiError('offline') : new ApiError('refused', (e as Error).message.trim())
  }
  const answer = (result.structuredContent ?? {}) as Answer
  if (!result.isError) return answer
  if (answer.cause) throw new ApiError('tool', `${answer.cause}.`, '', problem(answer.detail))
  throw new ApiError('tool', problem(result.content.map((c) => ('text' in c ? c.text : '')).join(' ')), answer.field)
}

/** The daemon ends some messages with the CLI's next step ("; next: coatcheck …"), which the page never shows. */
const problem = (message = '') => message.replace(/(?:^|;\s*)next: [\s\S]*$/, '').trim()

export function parseStatus(raw: Answer): Status {
  if (!Array.isArray(raw.servers) || !Array.isArray(raw.profiles)) throw new ApiError('shape')
  const servers = raw.servers.map((s: Server) => ({
    ...blank,
    ...s,
    signInError: s.signInError ? { ...s.signInError, detail: problem(s.signInError.detail) } : null,
  }))
  return { ...page, ...raw, profiles: raw.profiles, servers }
}

/** The export tool's entries for these servers, in their order, as `coatcheck export` prints them. */
export async function mcpJSON(servers: Server[]) {
  const { mcpServers } = await call('export')
  return JSON.stringify({ mcpServers: Object.fromEntries(servers.map((s) => [s.name, mcpServers[s.name]])) }, null, 2) + '\n'
}

/** A home folder at the start of a path, or of any word in a command line. */
const home = /(^|[\s='"])\/(?:Users|home)\/[^/\s'"]+(?=\/|$|[\s'"])/g

/** Where a server points: its command or folder with home folders as ~, or its URL's host. */
export const source = (server: Server) =>
  (server.command || server.dir).replace(home, '$1~') || URL.parse(server.url)?.host || server.url

/** The server form's fields, named as set_server names them where it has one. */
export const formOf = (server: Partial<Server>, profiles: string[]) => {
  const s = { ...blank, ...server }
  return {
    name: s.name,
    icon: s.icon === 'auto' ? '' : s.icon,
    transport: s.transport,
    address: s.command || s.dir || s.url,
    env: Object.entries(s.env).map(([name, value], key) => ({ key, name, value })),
    cwd: s.cwd,
    profiles,
    method: s.apiKeyHeader ? 'api_key' : 'oauth',
    client_id: s.clientId,
    scopes: s.scopes.join(' '),
    authorization_server: s.authorizationServer,
    api_key: s.apiKeyHeader || 'Authorization',
  }
}
export type ServerForm = ReturnType<typeof formOf>
const sources = { http: 'url', stdio: 'command', skills: 'dir' }

/** The form as set_server's arguments. The sign-in fields its type or method does not use are cleared. */
function argsOf(form: ServerForm): Answer {
  const method = form.transport === 'http' && form.method
  const oauth = (value: string) => (method === 'oauth' ? value.trim() : '')
  const rows = form.env.map((row) => [row.name.trim(), row.value]).filter(([name, value]) => name || value)
  return {
    name: form.name.trim(),
    icon: form.icon || 'auto',
    [sources[form.transport]]: form.address.trim(),
    ...(form.transport === 'stdio' && { env: Object.fromEntries(rows), cwd: form.cwd.trim() || '~' }),
    client_id: oauth(form.client_id),
    scopes: oauth(form.scopes).split(/\s+/).filter(Boolean),
    authorization_server: oauth(form.authorization_server),
    api_key: method === 'api_key' ? form.api_key.trim() || 'Authorization' : '',
  }
}

/**
 * Sends the server form: the address and what else changed since it opened, so a change made elsewhere stays.
 * Profiles go one link at a time for the same reason.
 */
export async function saveServer(server: string | undefined, opened: ServerForm, form: ServerForm, secrets: Answer = {}) {
  const was: Answer = { env: {}, cwd: '~', ...argsOf(opened) }
  const changed = Object.entries(argsOf(form)).filter(
    ([field, value]) => field === sources[form.transport] || JSON.stringify(value) !== JSON.stringify(was[field]),
  )
  const spec = { ...Object.fromEntries(changed), ...secrets }
  if (!server) return call('set_server', { ...spec, profiles: form.profiles })
  const result = await call('set_server', { server, ...spec })
  for (const profile of form.profiles) if (!opened.profiles.includes(profile)) await call('link', { server, profile })
  for (const profile of opened.profiles) if (!form.profiles.includes(profile)) await call('link', { server, profile, unlink: true })
  return result
}

export const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1)

/** One sentence for any failure, with the daemon's reason when it gave one. */
export function describe(e: unknown, action: string) {
  if (!(e instanceof ApiError) || e.kind === 'shape' || !e.message) return `Couldn't ${action}.`
  if (e.kind === 'offline') return `Couldn't ${action}: CoatCheck isn't running. Start it with \`coatcheck serve\`.`
  return `Couldn't ${action}: ${e.message}`
}
