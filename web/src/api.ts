// Client for the CoatCheck /v1 API.
// No path aliases here: verification/ui/check-api.mjs imports this file directly.

/** A server: one profile, one endpoint, one sign-in. */
export type Server = {
  id: string
  name: string
  url: string
  dir: string
  icon: string
  /** The ID of its profile. */
  profile: string
  endpoint: string
  signedIn: boolean
  /** Usable without sign-in (a skills folder). */
  available: boolean
  /** Why the server cannot be used now, such as a missing skills folder; empty when it can. */
  unavailable: string
  /** Why the last sign-in failed, until the next one. */
  signInError: SignInError | null
  clients: string[]
}

/** Why a sign-in failed, in the daemon's words: one plain line and an optional detail. */
export type SignInError = { cause: string; detail: string }

export type Profile = {
  id: string
  name: string
  icon: string
  servers: { id: string; name: string; endpoint: string }[]
}

/** The profile that is never deleted. It holds the servers in no other profile, and reads as none. */
export const isFallback = (p: { name: string }) => p.name === 'default'

export type Status = { listen: string; config: string; profiles: Profile[]; servers: Server[] }

/** HTTP errors retain the daemon's validation message for field-level feedback. */
export class ApiError extends Error {
  readonly kind: 'offline' | 'http' | 'shape'
  readonly status: number
  constructor(kind: 'offline' | 'http' | 'shape', status = 0, message: string = kind) {
    super(message)
    this.kind = kind
    this.status = status
  }
}

async function request(method: string, path: string, body?: unknown, keepalive = false) {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      keepalive,
      headers: { 'X-Coatcheck': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) },
      body: body ? JSON.stringify(body) : undefined,
    })
  } catch {
    throw new ApiError('offline')
  }
  if (!res.ok) throw new ApiError('http', res.status, (await res.text()).trim())
  if (res.status === 204) return undefined
  try {
    return (await res.json()) as unknown
  } catch {
    throw new ApiError('shape')
  }
}

/** A sign-in the daemon tried and could not finish. */
export class SignInFailed extends ApiError {
  readonly why: SignInError
  constructor(why: SignInError) {
    super('http', 502, why.cause)
    this.why = why
  }
}

const parseJSON = (s: string): unknown => {
  try {
    return JSON.parse(s)
  } catch {
    return undefined
  }
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null
const text = (v: unknown) => (typeof v === 'string' ? v : '')
const strings = (v: unknown) =>
  Array.isArray(v) ? v.filter((s): s is string => typeof s === 'string' && s !== '') : []
const objects = (v: unknown) => (Array.isArray(v) ? v.filter(isObject) : [])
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
        icon: text(s.icon),
        profile: text(s.profile),
        endpoint: text(s.endpoint),
        signedIn: s.signedIn === true && !unavailable,
        available: s.available === true,
        unavailable,
        signInError: signInError(s.signInError),
        clients: strings(s.clients),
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
            servers: objects(p.servers)
              .map((s) => ({ id: text(s.id), name: text(s.name), endpoint: text(s.endpoint) }))
              .filter((s) => s.id && s.endpoint),
          },
        ]
      : [],
  )
  return { listen: text(raw.listen), config: text(raw.config), profiles, servers }
}

export type ServerSpec = { name?: string; url?: string; dir?: string; icon?: string; profile: string }
export type ProfileSpec = { name?: string; icon: string }

const seg = encodeURIComponent

// Targets are IDs, so a rename elsewhere never redirects a request.
export const api = {
  status: async () => parseStatus(await request('GET', '/v1/status')),
  /** The profile's endpoints exactly as the daemon serves them. */
  profileEndpoints: async (profile: string) => {
    const raw = await request('GET', `/v1/profiles/${seg(profile)}`)
    if (!isObject(raw) || !Array.isArray(raw.servers)) throw new ApiError('shape')
    return JSON.stringify(raw, null, 2)
  },
  /** Creates or replaces a server: exactly one of url / dir, its icon and its profile. A new profile moves it, with its sign-in. */
  setServer: (server: string, spec: ServerSpec) => request('PUT', `/v1/servers/${seg(server)}`, spec),
  removeServer: (server: string, keepalive = false) => request('DELETE', `/v1/servers/${seg(server)}`, undefined, keepalive),
  /** Creates or replaces a profile; `name` renames it. */
  setProfile: (profile: string, spec: ProfileSpec) => request('PUT', `/v1/profiles/${seg(profile)}`, spec),
  removeProfile: (profile: string, keepalive = false) =>
    request('DELETE', `/v1/profiles/${seg(profile)}`, undefined, keepalive),
  signIn: async (server: string) => {
    try {
      const r = await request('POST', `/v1/sign-in/${seg(server)}`)
      return isObject(r) ? text(r.result) : ''
    } catch (e) {
      const why = e instanceof ApiError && e.status === 502 ? signInError(parseJSON(e.message)) : null
      throw why ? new SignInFailed(why) : e
    }
  },
  signOut: (server: string, keepalive = false) => request('POST', `/v1/sign-out/${seg(server)}`, undefined, keepalive),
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

/** The spec that recreates the server as it is, in `profile`. */
export const specOf = (server: Server, profile = server.profile): ServerSpec => ({
  ...(server.dir ? { dir: server.dir } : { url: server.url }),
  icon: server.icon,
  profile,
})

/** name-2, name-3 and so on: the first name no server has. */
export function freeName(status: Status, name: string) {
  const base = name.replace(/-\d+$/, '')
  for (let n = 2; ; n++) if (!status.servers.some((s) => s.name === `${base}-${n}`)) return `${base}-${n}`
}

export type Plan =
  | { kind: 'save'; target: string; spec: ServerSpec }
  | { kind: 'exists'; server: Server }
  | { kind: 'invalid'; field: 'name' | 'address'; message: string }

/**
 * What saving the server form does. Adding or renaming never touches another server:
 * a taken name returns that server so the user can edit it instead.
 */
export function planServer(
  status: Status,
  editing: Server | undefined,
  form: { name: string; kind: 'url' | 'dir'; address: string; profile: string },
): Plan {
  const renamed = editing !== undefined && form.name !== editing.name
  if (!editing || renamed) {
    if (!validName(form.name))
      return { kind: 'invalid', field: 'name', message: 'Use lowercase letters, digits and dashes.' }
    const taken = status.servers.find((s) => s.name === form.name && s.id !== editing?.id)
    if (taken) return { kind: 'exists', server: taken }
  }
  if (form.kind === 'url') {
    let ok = false
    try {
      ok = ['https:', 'http:'].includes(new URL(form.address).protocol)
    } catch {}
    if (!ok) return { kind: 'invalid', field: 'address', message: 'Enter a URL starting with https://.' }
  } else if (!form.address) return { kind: 'invalid', field: 'address', message: 'Enter a folder path.' }
  const source = form.kind === 'url' ? { url: form.address } : { dir: form.address }
  return {
    kind: 'save',
    target: editing?.id ?? form.name,
    spec: { ...(renamed ? { name: form.name } : {}), ...source, ...(editing ? { icon: editing.icon } : {}), profile: form.profile },
  }
}

/** One sentence for any failure; never the daemon's raw text. */
export function describe(e: unknown, action: string) {
  if (e instanceof ApiError && e.kind === 'offline')
    return `Couldn't ${action}: CoatCheck isn't running. Start it with \`coatcheck serve\`.`
  if (e instanceof ApiError && e.status === 404) return `Couldn't ${action}: it no longer exists.`
  if (e instanceof SignInFailed) return `Couldn't ${action}: ${e.why.cause}.`
  return `Couldn't ${action}.`
}
